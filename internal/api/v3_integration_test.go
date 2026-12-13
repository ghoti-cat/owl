package api_test

import (
	"bytes"
	"context"
	"fmt"
	"image/color"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ghoti-cat/owl/internal/api"
	"github.com/ghoti-cat/owl/internal/auth"
	"github.com/ghoti-cat/owl/internal/backup"
	"github.com/ghoti-cat/owl/internal/config"
	"github.com/ghoti-cat/owl/internal/detector"
	"github.com/ghoti-cat/owl/internal/media"
	"github.com/ghoti-cat/owl/internal/media/rtsp"
	"github.com/ghoti-cat/owl/internal/store"
	"github.com/ghoti-cat/owl/internal/telemetry"
)

func TestOverviewTelemetryAndSystemSettingsAPI(t *testing.T) {
	sampler := telemetry.NewSampler(500 * time.Millisecond)
	samplerCtx, cancelSampler := context.WithCancel(context.Background())
	sampler.Start(samplerCtx)
	t.Cleanup(func() {
		cancelSampler()
		sampler.Close()
	})

	env := newTestEnv(t, func(cfg *config.Config) {
		cfg.Storage.MinFreeBytes = 2 << 30
		cfg.Storage.MinFreePercent = 7.5
		cfg.Storage.MaxStorageBytes = 10 << 30
		cfg.Storage.DefaultRetentionDays = 21
		cfg.Storage.EventSnapshotMinIntervalSec = 4
	}, api.Options{
		TelemetrySampler: sampler,
	})

	// 1. Overview returns live telemetry (cpu, gpu, memory, disk, disks) and settings.
	resp := env.doJSON(http.MethodGet, "/api/v1/overview", nil, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /overview status = %d", resp.StatusCode)
	}
	ov := decodeBody[struct {
		Storage struct {
			MaxBytes             int64 `json:"max_bytes"`
			DiskFreeBytes        int64 `json:"disk_free_bytes"`
			DiskTotalBytes       int64 `json:"disk_total_bytes"`
			DefaultRetentionDays int   `json:"default_retention_days"`
		} `json:"storage"`
		Telemetry *telemetry.Snapshot   `json:"telemetry"`
		Settings  *store.SystemSettings `json:"settings"`
	}](t, resp)

	if ov.Telemetry == nil {
		t.Fatal("expected telemetry in /api/v1/overview")
	}
	if ov.Telemetry.CPU.Cores <= 0 || ov.Telemetry.Memory.TotalBytes == 0 {
		t.Fatalf("unexpected CPU/memory telemetry: %+v", ov.Telemetry)
	}
	if ov.Telemetry.Disk.TotalBytes == 0 || len(ov.Telemetry.Disks) == 0 || ov.Telemetry.SampledAt.IsZero() {
		t.Fatalf("unexpected disk/sampled_at telemetry: %+v", ov.Telemetry)
	}
	if ov.Storage.DiskTotalBytes <= 0 || ov.Storage.MaxBytes != 10<<30 || ov.Storage.DefaultRetentionDays != 21 {
		t.Fatalf("unexpected overview.storage: %+v", ov.Storage)
	}
	if ov.Settings == nil || ov.Settings.MinFreeBytes != 2<<30 || ov.Settings.MinFreePercent != 7.5 || ov.Settings.EventSnapshotMinIntervalSec != 4 {
		t.Fatalf("unexpected overview.settings: %+v", ov.Settings)
	}

	// 2. Non-admin viewer cannot read or update /api/v1/system/settings.
	_, viewerKey, err := env.store.CreateAPIKey(context.Background(), "viewer-key", store.RoleViewer)
	if err != nil {
		t.Fatalf("create viewer api key: %v", err)
	}
	viewerHdr := map[string]string{"X-API-Key": viewerKey}
	if r := env.doJSON(http.MethodGet, "/api/v1/system/settings", nil, viewerHdr); r.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer GET /system/settings status = %d, want 403", r.StatusCode)
	}
	if r := env.doJSON(http.MethodPatch, "/api/v1/system/settings", map[string]any{"min_free_percent": 10}, viewerHdr); r.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer PATCH /system/settings status = %d, want 403", r.StatusCode)
	}

	// 3. Admin GET & PATCH /api/v1/system/settings persist and reflect in /overview & audit logs.
	resp = env.doJSON(http.MethodGet, "/api/v1/system/settings", nil, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin GET /system/settings status = %d", resp.StatusCode)
	}
	initialSettings := decodeBody[store.SystemSettings](t, resp)
	if initialSettings.MinFreeBytes != 2<<30 || initialSettings.MinFreePercent != 7.5 {
		t.Fatalf("unexpected initial settings: %+v", initialSettings)
	}

	// Invalid update rejected with 400.
	if r := env.doJSON(http.MethodPatch, "/api/v1/system/settings", map[string]any{"min_free_percent": 99.5}, env.adminHeaders()); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid min_free_percent status = %d, want 400", r.StatusCode)
	}

	resp = env.doJSON(http.MethodPatch, "/api/v1/system/settings", map[string]any{
		"min_free_bytes":                  int64(3 << 30),
		"min_free_percent":                12.5,
		"max_storage_bytes":               int64(25 << 30),
		"default_retention_days":          30,
		"event_snapshot_min_interval_sec": 9,
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH /system/settings status = %d", resp.StatusCode)
	}
	updated := decodeBody[store.SystemSettings](t, resp)
	if updated.MinFreeBytes != 3<<30 || updated.MinFreePercent != 12.5 || updated.MaxStorageBytes != 25<<30 ||
		updated.DefaultRetentionDays != 30 || updated.EventSnapshotMinIntervalSec != 9 {
		t.Fatalf("unexpected updated settings: %+v", updated)
	}

	// Overview reflects updated runtime policy.
	resp = env.doJSON(http.MethodGet, "/api/v1/overview", nil, env.adminHeaders())
	ovAfter := decodeBody[struct {
		Storage struct {
			MaxBytes             int64 `json:"max_bytes"`
			DefaultRetentionDays int   `json:"default_retention_days"`
		} `json:"storage"`
		Settings *store.SystemSettings `json:"settings"`
	}](t, resp)
	if ovAfter.Storage.MaxBytes != 25<<30 || ovAfter.Storage.DefaultRetentionDays != 30 {
		t.Fatalf("overview storage did not reflect updated settings: %+v", ovAfter.Storage)
	}
	if ovAfter.Settings == nil || ovAfter.Settings.EventSnapshotMinIntervalSec != 9 || ovAfter.Settings.MinFreePercent != 12.5 {
		t.Fatalf("overview settings did not reflect updated settings: %+v", ovAfter.Settings)
	}

	// Audit log contains system.settings_update.
	logs, err := env.store.ListLogs(context.Background(), store.LogFilter{Action: "system.settings_update"})
	if err != nil || len(logs) == 0 {
		t.Fatalf("expected system.settings_update audit log, got len=%d err=%v", len(logs), err)
	}

	// Nil TelemetrySampler fallback still populates telemetry.disk & telemetry.disks in /overview.
	envNoSampler := newTestEnv(t, nil, api.Options{})
	resp = envNoSampler.doJSON(http.MethodGet, "/api/v1/overview", nil, envNoSampler.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("fallback GET /overview status = %d", resp.StatusCode)
	}
	ovFallback := decodeBody[struct {
		Telemetry *telemetry.Snapshot `json:"telemetry"`
	}](t, resp)
	if ovFallback.Telemetry == nil || ovFallback.Telemetry.Disk.TotalBytes == 0 || len(ovFallback.Telemetry.Disks) == 0 {
		t.Fatalf("expected fallback telemetry disk metrics, got %+v", ovFallback.Telemetry)
	}
}

func TestPerCameraStoragePathRangePlaybackAndCustomBackupRouting(t *testing.T) {
	var (
		uploadsMu sync.Mutex
		uploadsA  []string
		uploadsB  []string
	)
	mockOctopus := func(dst *[]string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPut || r.Method == http.MethodPost {
				_, _ = io.Copy(io.Discard, r.Body)
				uploadsMu.Lock()
				*dst = append(*dst, r.URL.Path)
				uploadsMu.Unlock()
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"ok":true}`))
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
	}
	srvA := mockOctopus(&uploadsA)
	defer srvA.Close()
	srvB := mockOctopus(&uploadsB)
	defer srvB.Close()

	dir := t.TempDir()
	customDir := filepath.Join(dir, "custom-cam-disk")
	if err := os.MkdirAll(customDir, 0o750); err != nil {
		t.Fatalf("mkdir custom dir: %v", err)
	}

	cfg := config.Default()
	cfg.Server.ListenAddr = "127.0.0.1:0"
	cfg.Server.RTSPRelayEnabled = false
	cfg.Storage.DatabasePath = filepath.Join(dir, "owl.db")
	cfg.Storage.RecordingsDir = filepath.Join(dir, "recordings")
	cfg.Storage.SnapshotsDir = filepath.Join(dir, "snapshots")
	cfg.Auth.BootstrapAdminUsername = "admin"
	cfg.Auth.BootstrapAdminPassword = "AdminPassword123!"
	_ = os.MkdirAll(cfg.Storage.RecordingsDir, 0o750)
	_ = os.MkdirAll(cfg.Storage.SnapshotsDir, 0o750)

	ctx := context.Background()
	st, err := store.Open(ctx, cfg.Storage.DatabasePath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	adminUser, _, err := st.EnsureBootstrapAdmin(ctx, cfg.Auth.BootstrapAdminUsername, cfg.Auth.BootstrapAdminPassword, auth.HashPassword)
	if err != nil {
		t.Fatalf("bootstrap admin: %v", err)
	}
	_, adminTok, err := st.CreateSession(ctx, adminUser.ID, cfg.Auth.SessionTTL())
	if err != nil {
		t.Fatalf("create admin session: %v", err)
	}

	backupMgr := backup.NewManager(st, backup.Options{
		WorkerConcurrency: 1,
		PollInterval:      100 * time.Millisecond,
		HTTPClient:        srvA.Client(),
	})
	bCtx, cancelBackup := context.WithCancel(context.Background())
	if err := backupMgr.Start(bCtx); err != nil {
		t.Fatalf("start backup manager: %v", err)
	}

	hub, err := media.NewHub(api.NewStoreCatalog(st, backupMgr), media.HubOptions{
		RecordingsDir:     cfg.Storage.RecordingsDir,
		SegmentDuration:   15 * time.Minute,
		RTSPRelayEnabled:  false,
		SnapshotCacheTTL:  50 * time.Millisecond,
		ReconnectMaxDelay: time.Second,
	})
	if err != nil {
		t.Fatalf("new hub: %v", err)
	}
	hubCtx, cancelHub := context.WithCancel(context.Background())
	if err := hub.Start(hubCtx); err != nil {
		t.Fatalf("start hub: %v", err)
	}

	srv := api.New(st, hub, cfg, api.Options{BackupManager: backupMgr})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		srv.Close()
		ts.Close()
		cancelHub()
		_ = hub.Close()
		cancelBackup()
		backupMgr.Close()
		_ = st.Close()
	})

	env := &testEnv{t: t, dir: dir, cfg: cfg, store: st, hub: hub, server: srv, httpServer: ts, adminUser: adminUser, adminToken: adminTok}

	// Create two enabled backup targets: targetA and targetB.
	targetA, err := st.CreateBackupTarget(ctx, store.BackupTargetInput{
		Name:          "Target A",
		Type:          store.BackupTypeOctopus,
		Endpoint:      srvA.URL,
		Prefix:        "owl-a",
		OctopusPool:   "pool-a",
		OctopusAPIKey: "oct-key-a",
	})
	if err != nil {
		t.Fatalf("create target A: %v", err)
	}
	targetB, err := st.CreateBackupTarget(ctx, store.BackupTargetInput{
		Name:          "Target B",
		Type:          store.BackupTypeOctopus,
		Endpoint:      srvB.URL,
		Prefix:        "owl-b",
		OctopusPool:   "pool-b",
		OctopusAPIKey: "oct-key-b",
	})
	if err != nil {
		t.Fatalf("create target B: %v", err)
	}

	// Create camera with custom storage_path, backup_mode="custom" -> only targetA, and AI/snapshot overrides.
	resp := env.doJSON(http.MethodPost, "/api/v1/cameras", map[string]any{
		"name":                        "Custom Storage Cam",
		"protocol":                    "rtsp",
		"mode":                        "continuous",
		"main_stream_url":             "mock://custom-storage-cam",
		"storage_path":                customDir,
		"max_storage_bytes":           int64(2 << 30),
		"backup_mode":                 "custom",
		"backup_target_ids":           []string{targetA.ID},
		"event_snapshot_mode":         "on",
		"event_snapshot_interval_sec": 7,
		"ai_min_confidence":           0.75,
		"ai_labels":                   []string{"cat", "person"},
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create camera status = %d", resp.StatusCode)
	}
	cam := decodeBody[struct {
		ID                       string   `json:"id"`
		StoragePath              string   `json:"storage_path"`
		MaxStorageBytes          int64    `json:"max_storage_bytes"`
		BackupMode               string   `json:"backup_mode"`
		BackupTargetIDs          []string `json:"backup_target_ids"`
		EventSnapshotMode        string   `json:"event_snapshot_mode"`
		EventSnapshotIntervalSec int      `json:"event_snapshot_interval_sec"`
		AIMinConfidence          float64  `json:"ai_min_confidence"`
		AILabels                 []string `json:"ai_labels"`
	}](t, resp)

	if cam.StoragePath != customDir || cam.MaxStorageBytes != 2<<30 || cam.BackupMode != "custom" ||
		!slices.Equal(cam.BackupTargetIDs, []string{targetA.ID}) || cam.EventSnapshotMode != "on" ||
		cam.EventSnapshotIntervalSec != 7 || cam.AIMinConfidence != 0.75 || !slices.Equal(cam.AILabels, []string{"cat", "person"}) {
		t.Fatalf("unexpected created camera override fields: %+v", cam)
	}

	// Wait for an active segment to open under customDir.
	var recID string
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		recs, _, _ := st.ListRecordings(ctx, store.RecordingFilter{CameraID: cam.ID})
		if len(recs) > 0 && recs[0].Status == store.RecordingActive {
			recID = recs[0].ID
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if recID == "" {
		t.Fatal("timed out waiting for active recording segment in customDir")
	}
	time.Sleep(300 * time.Millisecond)

	// Switch camera to disabled so the active segment flushes, finalizes, and enqueues backups.
	patchResp := env.doJSON(http.MethodPatch, "/api/v1/cameras/"+cam.ID, map[string]any{
		"mode":      "disabled",
		"ai_labels": []string{"cat"},
	}, env.adminHeaders())
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH camera status = %d", patchResp.StatusCode)
	}
	patched := decodeBody[struct {
		AILabels []string `json:"ai_labels"`
	}](t, patchResp)
	if !slices.Equal(patched.AILabels, []string{"cat"}) {
		t.Fatalf("expected updated ai_labels=[cat], got %v", patched.AILabels)
	}

	var completedRec store.Recording
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rec, err := st.GetRecording(ctx, recID)
		if err == nil && rec.Status == store.RecordingCompleted {
			completedRec = rec
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if completedRec.Status != store.RecordingCompleted || completedRec.SizeBytes <= 0 {
		t.Fatalf("recording did not finalize cleanly: %+v", completedRec)
	}
	if !strings.HasPrefix(filepath.Clean(completedRec.Path), filepath.Clean(customDir)+string(filepath.Separator)) {
		t.Fatalf("recording path %q not under custom storage_path %q", completedRec.Path, customDir)
	}

	// Stream recording with Range header from custom storage_path.
	rangeHdr := env.adminHeaders()
	rangeHdr["Range"] = "bytes=0-63"
	streamResp := env.doJSON(http.MethodGet, "/api/v1/recordings/"+completedRec.ID+"/stream", nil, rangeHdr)
	if streamResp.StatusCode != http.StatusPartialContent {
		t.Fatalf("Range stream from custom storage_path status = %d, want 206", streamResp.StatusCode)
	}
	partialBytes, _ := io.ReadAll(streamResp.Body)
	_ = streamResp.Body.Close()
	if len(partialBytes) != 64 || !bytes.Contains(partialBytes, []byte("ftyp")) {
		t.Fatalf("unexpected Range stream payload: len=%d", len(partialBytes))
	}

	// Verify multi-root containment still blocks files outside configured roots.
	outsideFile := filepath.Join(t.TempDir(), "escape.mp4")
	_ = os.WriteFile(outsideFile, []byte("not-allowed"), 0o640)
	escapedRec, err := st.CreateRecordingSegment(ctx, store.Recording{
		CameraID:  cam.ID,
		Path:      outsideFile,
		Status:    store.RecordingCompleted,
		StartedAt: time.Now().UTC().Add(-time.Minute),
		SizeBytes: 11,
	})
	if err != nil {
		t.Fatalf("insert escaped recording: %v", err)
	}
	if r := env.doJSON(http.MethodGet, "/api/v1/recordings/"+escapedRec.ID+"/stream", nil, env.adminHeaders()); r.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for escaped recording path, got %d", r.StatusCode)
	}

	// Verify backup_mode="custom" routed upload ONLY to targetA, never targetB.
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		jobs, _, _ := st.ListBackupJobs(ctx, store.BackupJobFilter{RecordingID: completedRec.ID})
		if len(jobs) == 1 && jobs[0].Status == store.BackupStatusSucceeded {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	jobs, _, err := st.ListBackupJobs(ctx, store.BackupJobFilter{RecordingID: completedRec.ID})
	if err != nil {
		t.Fatalf("list backup jobs: %v", err)
	}
	if len(jobs) != 1 || jobs[0].TargetID != targetA.ID || jobs[0].Status != store.BackupStatusSucceeded {
		t.Fatalf("expected exactly 1 succeeded backup job for targetA (%s), got %+v", targetA.ID, jobs)
	}
	uploadsMu.Lock()
	gotA, gotB := len(uploadsA), len(uploadsB)
	uploadsMu.Unlock()
	if gotA == 0 || gotB != 0 {
		t.Fatalf("expected uploads only on targetA (%s), got targetA=%d targetB=%d (targetB=%s)", targetA.ID, gotA, gotB, targetB.ID)
	}
}

func TestMinFreePercentFIFOCascadesEventsAndScreenshotsWithoutBackup(t *testing.T) {
	env := newTestEnv(t, func(cfg *config.Config) {
		cfg.Storage.MinFreeBytes = 0
		cfg.Storage.MinFreePercent = 0
		cfg.Storage.MaxStorageBytes = 0
		cfg.Storage.DefaultRetentionDays = 14
		cfg.Storage.EventSnapshotMinIntervalSec = 0
	}, api.Options{})

	ctx := context.Background()
	customDir := filepath.Join(env.dir, "cam-fifo-disk")
	if err := os.MkdirAll(customDir, 0o750); err != nil {
		t.Fatalf("mkdir customDir: %v", err)
	}

	// Create an enabled backup target so we can also assert events/screenshots are NEVER queued for backup.
	_, err := env.store.CreateBackupTarget(ctx, store.BackupTargetInput{
		Name:          "Archive Target",
		Type:          store.BackupTypeOctopus,
		Endpoint:      "http://127.0.0.1:19999",
		Prefix:        "owl",
		OctopusPool:   "pool",
		OctopusAPIKey: "secret-key",
	})
	if err != nil {
		t.Fatalf("create backup target: %v", err)
	}

	cam, err := env.store.CreateCamera(ctx, store.CameraInput{
		Name:          "FIFO Cam",
		Protocol:      store.ProtocolRTSP,
		Mode:          store.ModeWatchOnly,
		MainStreamURL: "mock://fifo-cam",
		StoragePath:   customDir,
	})
	if err != nil {
		t.Fatalf("create camera: %v", err)
	}

	now := time.Now().UTC()
	seg1Start := now.Add(-2 * time.Hour)
	seg1End := now.Add(-1*time.Hour - 45*time.Minute)
	seg1Path := filepath.Join(customDir, "seg1.mp4")
	if err := os.WriteFile(seg1Path, bytes.Repeat([]byte("a"), 4096), 0o640); err != nil {
		t.Fatalf("write seg1: %v", err)
	}
	seg1, err := env.store.CreateRecordingSegment(ctx, store.Recording{
		CameraID:   cam.ID,
		Path:       seg1Path,
		Status:     store.RecordingCompleted,
		StartedAt:  seg1Start,
		EndedAt:    &seg1End,
		DurationMS: 15 * 60 * 1000,
		SizeBytes:  4096,
	})
	if err != nil {
		t.Fatalf("create seg1: %v", err)
	}

	// Create event snapshots inside SnapshotsDir.
	snapDir := filepath.Join(env.cfg.Storage.SnapshotsDir, cam.ID)
	if err := os.MkdirAll(snapDir, 0o750); err != nil {
		t.Fatalf("mkdir snapDir: %v", err)
	}
	jpegBytes := makeTestJPEG(t, 64, 48, color.RGBA{R: 40, G: 180, B: 140, A: 255})

	writeSnap := func(name string) string {
		p := filepath.Join(snapDir, name)
		if err := os.WriteFile(p, jpegBytes, 0o640); err != nil {
			t.Fatalf("write snap %s: %v", name, err)
		}
		return p
	}
	linkedSnap := writeSnap("linked.jpg")
	windowSnap := writeSnap("window.jpg")
	keepSnap := writeSnap("keep.jpg")
	orphanSnap := writeSnap("orphan.jpg")

	evLinked, err := env.store.CreateEvent(ctx, store.Event{
		CameraID:     cam.ID,
		Type:         "person",
		Source:       store.EventSourceAI,
		Summary:      "linked to seg1",
		SnapshotPath: linkedSnap,
		RecordingID:  seg1.ID,
		OccurredAt:   seg1Start.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("create linked event: %v", err)
	}
	evWindow, err := env.store.CreateEvent(ctx, store.Event{
		CameraID:     cam.ID,
		Type:         "motion",
		Source:       store.EventSourceONVIF,
		Summary:      "inside seg1 window",
		SnapshotPath: windowSnap,
		OccurredAt:   seg1Start.Add(5 * time.Minute),
	})
	if err != nil {
		t.Fatalf("create window event: %v", err)
	}
	evKeep, err := env.store.CreateEvent(ctx, store.Event{
		CameraID:     cam.ID,
		Type:         "pet",
		Source:       store.EventSourceAI,
		Summary:      "recent unrelated event",
		SnapshotPath: keepSnap,
		OccurredAt:   now.Add(-5 * time.Minute),
	})
	if err != nil {
		t.Fatalf("create keep event: %v", err)
	}
	evOrphan, err := env.store.CreateEvent(ctx, store.Event{
		CameraID:     cam.ID,
		Type:         "motion",
		Source:       store.EventSourceONVIF,
		Summary:      "expired orphan event",
		SnapshotPath: orphanSnap,
		OccurredAt:   now.Add(-30 * 24 * time.Hour),
	})
	if err != nil {
		t.Fatalf("create orphan event: %v", err)
	}

	// Verify events/screenshots are never enqueued as remote backup jobs.
	jobsBefore, _, err := env.store.ListBackupJobs(ctx, store.BackupJobFilter{})
	if err != nil {
		t.Fatalf("list backup jobs: %v", err)
	}
	if len(jobsBefore) != 0 {
		t.Fatalf("expected 0 backup jobs for events/screenshots, got %d", len(jobsBefore))
	}

	// Determine a free-space threshold guaranteed to force eviction on the test filesystem:
	// primarily test min_free_percent = 95, and if the host tmpfs somehow has >= 95% free,
	// also set min_free_bytes above total disk capacity so the test remains deterministic.
	disks := telemetry.DiskUsage([]telemetry.DiskTarget{{Path: customDir}})
	if len(disks) == 0 || disks[0].TotalBytes == 0 {
		t.Fatal("failed to read disk usage for customDir")
	}
	settingsPatch := map[string]any{"min_free_percent": 95.0}
	if float64(disks[0].FreeBytes)/float64(disks[0].TotalBytes)*100.0 >= 95.0 {
		settingsPatch["min_free_bytes"] = int64(disks[0].TotalBytes)
	}

	// Update settings via API (which also triggers TriggerAutoPrune) and call explicit prune to assert response.
	if r := env.doJSON(http.MethodPatch, "/api/v1/system/settings", settingsPatch, env.adminHeaders()); r.StatusCode != http.StatusOK {
		t.Fatalf("PATCH /system/settings status = %d", r.StatusCode)
	}
	// Run explicit prune synchronously (idempotent if auto-prune already evicted seg1).
	pruneResp := env.doJSON(http.MethodPost, "/api/v1/system/storage/prune", nil, env.adminHeaders())
	if pruneResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /system/storage/prune status = %d", pruneResp.StatusCode)
	}
	_ = decodeBody[struct {
		DeletedSegments int   `json:"deleted_segments"`
		ReclaimedBytes  int64 `json:"reclaimed_bytes"`
	}](t, pruneResp)

	// Recording seg1 must be evicted from DB and disk.
	if _, err := env.store.GetRecording(ctx, seg1.ID); err == nil {
		t.Fatal("expected seg1 to be evicted from store")
	}
	if _, err := os.Stat(seg1Path); !os.IsNotExist(err) {
		t.Fatalf("expected seg1 file to be removed, stat err = %v", err)
	}

	// Associated events (both recording_id-linked and time-window-linked) and expired orphan event
	// must be removed from SQLite AND their .jpg files deleted on disk!
	for _, tc := range []struct {
		name string
		id   string
		path string
	}{
		{"linked", evLinked.ID, linkedSnap},
		{"window", evWindow.ID, windowSnap},
		{"orphan", evOrphan.ID, orphanSnap},
	} {
		if _, err := env.store.GetEvent(ctx, tc.id); err == nil {
			t.Fatalf("expected %s event %s to be deleted", tc.name, tc.id)
		}
		if _, err := os.Stat(tc.path); !os.IsNotExist(err) {
			t.Fatalf("expected %s snapshot %s to be removed on disk, stat err = %v", tc.name, tc.path, err)
		}
	}

	// Unrelated recent event and its snapshot must survive.
	if _, err := env.store.GetEvent(ctx, evKeep.ID); err != nil {
		t.Fatalf("expected unrelated recent event %s to survive: %v", evKeep.ID, err)
	}
	if _, err := os.Stat(keepSnap); err != nil {
		t.Fatalf("expected unrelated recent snapshot %s to survive: %v", keepSnap, err)
	}

	// Also verify manual DELETE /api/v1/recordings/{id} cascades its linked event & snapshot.
	seg2Path := filepath.Join(customDir, "seg2.mp4")
	_ = os.WriteFile(seg2Path, []byte("manual-del"), 0o640)
	seg2End := now.Add(-1 * time.Minute)
	seg2, err := env.store.CreateRecordingSegment(ctx, store.Recording{
		CameraID:  cam.ID,
		Path:      seg2Path,
		Status:    store.RecordingCompleted,
		StartedAt: now.Add(-2 * time.Minute),
		EndedAt:   &seg2End,
		SizeBytes: 10,
	})
	if err != nil {
		t.Fatalf("create seg2: %v", err)
	}
	manualSnap := writeSnap("manual.jpg")
	evManual, err := env.store.CreateEvent(ctx, store.Event{
		CameraID:     cam.ID,
		Type:         "person",
		Source:       store.EventSourceAI,
		SnapshotPath: manualSnap,
		RecordingID:  seg2.ID,
		OccurredAt:   now.Add(-90 * time.Second),
	})
	if err != nil {
		t.Fatalf("create manual event: %v", err)
	}
	delResp := env.doJSON(http.MethodDelete, "/api/v1/recordings/"+seg2.ID, nil, env.adminHeaders())
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE recording status = %d, want 204", delResp.StatusCode)
	}
	if _, err := os.Stat(seg2Path); !os.IsNotExist(err) {
		t.Fatalf("expected seg2 file removed, stat err = %v", err)
	}
	if _, err := env.store.GetEvent(ctx, evManual.ID); err == nil {
		t.Fatal("expected manually deleted recording's event to be cascaded")
	}
	if _, err := os.Stat(manualSnap); !os.IsNotExist(err) {
		t.Fatalf("expected manually deleted recording's event snapshot to be removed, stat err = %v", err)
	}
}

func TestEventSnapshotMinIntervalThrottling(t *testing.T) {
	env := newTestEnv(t, func(cfg *config.Config) {
		cfg.Storage.EventSnapshotMinIntervalSec = 1
	}, api.Options{})

	// Create a continuous mock:// camera with inherit event snapshot mode.
	resp := env.doJSON(http.MethodPost, "/api/v1/cameras", map[string]any{
		"name":                "Throttle Cam",
		"protocol":            "rtsp",
		"mode":                "watch_only",
		"main_stream_url":     "mock://throttle-cam",
		"event_snapshot_mode": "inherit",
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create camera status = %d", resp.StatusCode)
	}
	cam := decodeBody[struct {
		ID string `json:"id"`
	}](t, resp)

	type eventResp struct {
		ID          string `json:"id"`
		HasSnapshot bool   `json:"has_snapshot"`
		SnapshotURL string `json:"snapshot_url"`
	}

	// 1. First event captures JPEG snapshot and returns snapshot_url.
	r1 := env.doJSON(http.MethodPost, "/api/v1/cameras/"+cam.ID+"/events", map[string]any{
		"type":    "motion",
		"summary": "first event",
	}, env.adminHeaders())
	if r1.StatusCode != http.StatusCreated {
		t.Fatalf("first event status = %d", r1.StatusCode)
	}
	ev1 := decodeBody[eventResp](t, r1)
	if !ev1.HasSnapshot || ev1.SnapshotURL != "/api/v1/events/"+ev1.ID+"/snapshot.jpg" {
		t.Fatalf("expected first event to capture snapshot with snapshot_url, got %+v", ev1)
	}

	// 2. Immediate second event within 1s interval skips snapshot while still persisting the event row.
	r2 := env.doJSON(http.MethodPost, "/api/v1/cameras/"+cam.ID+"/events", map[string]any{
		"type":    "motion",
		"summary": "throttled event",
	}, env.adminHeaders())
	if r2.StatusCode != http.StatusCreated {
		t.Fatalf("second event status = %d", r2.StatusCode)
	}
	ev2 := decodeBody[eventResp](t, r2)
	if ev2.HasSnapshot || ev2.SnapshotURL != "" {
		t.Fatalf("expected second event within interval to skip snapshot, got %+v", ev2)
	}

	// 3. YOLO HandleDetectionEvent within the same interval also skips writing its annotated JPEG.
	env.server.HandleDetectionEvent(cam.ID, "cat", "cat (91%)", makeTestJPEG(t, 64, 48, color.RGBA{R: 255, A: 255}), []detector.Detection{
		{Label: "cat", Confidence: 0.91, Box: [4]float64{0.1, 0.1, 0.5, 0.5}},
	})
	eventsInWindow, _, err := env.store.ListEvents(context.Background(), store.EventFilter{CameraID: cam.ID, Source: store.EventSourceAI})
	if err != nil || len(eventsInWindow) != 1 || eventsInWindow[0].SnapshotPath != "" {
		t.Fatalf("expected YOLO event within cooldown to skip snapshot, got %+v err=%v", eventsInWindow, err)
	}

	// 4. After waiting > 1s, next event captures a JPEG snapshot again.
	time.Sleep(1100 * time.Millisecond)
	r3 := env.doJSON(http.MethodPost, "/api/v1/cameras/"+cam.ID+"/events", map[string]any{
		"type":    "motion",
		"summary": "after cooldown",
	}, env.adminHeaders())
	if r3.StatusCode != http.StatusCreated {
		t.Fatalf("third event status = %d", r3.StatusCode)
	}
	ev3 := decodeBody[eventResp](t, r3)
	if !ev3.HasSnapshot || ev3.SnapshotURL != "/api/v1/events/"+ev3.ID+"/snapshot.jpg" {
		t.Fatalf("expected event after cooldown to capture snapshot, got %+v", ev3)
	}

	// 5. Explicit capture_snapshot=false skips snapshot even after cooldown.
	time.Sleep(1100 * time.Millisecond)
	r4 := env.doJSON(http.MethodPost, "/api/v1/cameras/"+cam.ID+"/events", map[string]any{
		"type":             "motion",
		"summary":          "explicitly no snapshot",
		"capture_snapshot": false,
	}, env.adminHeaders())
	if r4.StatusCode != http.StatusCreated {
		t.Fatalf("fourth event status = %d", r4.StatusCode)
	}
	ev4 := decodeBody[eventResp](t, r4)
	if ev4.HasSnapshot || ev4.SnapshotURL != "" {
		t.Fatalf("expected capture_snapshot=false to skip snapshot, got %+v", ev4)
	}

	// 6. Camera with event_snapshot_mode="off" skips snapshots even after cooldown.
	if r := env.doJSON(http.MethodPatch, "/api/v1/cameras/"+cam.ID, map[string]any{
		"event_snapshot_mode": "off",
	}, env.adminHeaders()); r.StatusCode != http.StatusOK {
		t.Fatalf("patch event_snapshot_mode=off status = %d", r.StatusCode)
	}
	r5 := env.doJSON(http.MethodPost, "/api/v1/cameras/"+cam.ID+"/events", map[string]any{
		"type":             "motion",
		"summary":          "mode off",
		"capture_snapshot": true,
	}, env.adminHeaders())
	if r5.StatusCode != http.StatusCreated {
		t.Fatalf("fifth event status = %d", r5.StatusCode)
	}
	ev5 := decodeBody[eventResp](t, r5)
	if ev5.HasSnapshot {
		t.Fatalf("expected event_snapshot_mode=off to skip snapshot, got %+v", ev5)
	}
}

func TestScenarios3And4SnapshotAndEventExtractionAPI(t *testing.T) {
	env := newTestEnv(t, func(cfg *config.Config) {
		cfg.Storage.EventSnapshotMinIntervalSec = 0
	}, api.Options{})

	ctx := context.Background()
	_, viewerAPIKey, err := env.store.CreateAPIKey(ctx, "automation-viewer", store.RoleViewer)
	if err != nil {
		t.Fatalf("create viewer api key: %v", err)
	}
	apiKeyHdr := map[string]string{"X-API-Key": viewerAPIKey}

	// Create watch_only camera with explicit slug.
	resp := env.doJSON(http.MethodPost, "/api/v1/cameras", map[string]any{
		"name":            "Cat Balcony",
		"slug":            "cat-balcony",
		"protocol":        "rtsp",
		"mode":            "watch_only",
		"main_stream_url": "mock://cat-balcony",
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create camera status = %d", resp.StatusCode)
	}
	cam := decodeBody[struct {
		ID   string `json:"id"`
		Slug string `json:"slug"`
	}](t, resp)

	// Scenario 3: GET /api/v1/cameras/{slug}/snapshot.jpg with X-API-Key on a watch_only camera.
	snapResp := env.doJSON(http.MethodGet, "/api/v1/cameras/"+cam.Slug+"/snapshot.jpg", nil, apiKeyHdr)
	if snapResp.StatusCode != http.StatusOK {
		t.Fatalf("Scenario 3 snapshot status = %d, want 200", snapResp.StatusCode)
	}
	if ct := snapResp.Header.Get("Content-Type"); ct != "image/jpeg" {
		t.Fatalf("Scenario 3 content-type = %q, want image/jpeg", ct)
	}
	snapBytes, _ := io.ReadAll(snapResp.Body)
	_ = snapResp.Body.Close()
	if len(snapBytes) < 4 || snapBytes[0] != 0xFF || snapBytes[1] != 0xD8 {
		t.Fatalf("Scenario 3 response is not a valid JPEG (len=%d)", len(snapBytes))
	}

	// Scenario 4: Record cat (with snapshot), dog (with snapshot), and cat (without snapshot).
	catJPEG := makeTestJPEG(t, 80, 60, color.RGBA{R: 0, G: 184, B: 148, A: 255})
	dogJPEG := makeTestJPEG(t, 80, 60, color.RGBA{R: 220, G: 120, B: 40, A: 255})

	env.server.HandleDetectionEvent(cam.ID, "cat", "cat (95%)", catJPEG, []detector.Detection{
		{Label: "cat", Confidence: 0.95, Box: [4]float64{0.1, 0.1, 0.6, 0.6}},
	})
	env.server.HandleDetectionEvent(cam.ID, "dog", "dog (89%)", dogJPEG, []detector.Detection{
		{Label: "dog", Confidence: 0.89, Box: [4]float64{0.2, 0.2, 0.7, 0.7}},
	})
	if _, err := env.store.CreateEvent(ctx, store.Event{
		CameraID: cam.ID,
		Type:     "pet",
		Source:   store.EventSourceAI,
		Summary:  "cat without snapshot",
		Detections: []store.EventDetection{
			{Label: "cat", Confidence: 0.88, Box: [4]float64{0.1, 0.1, 0.4, 0.4}},
		},
		OccurredAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("create no-snapshot cat event: %v", err)
	}

	// Query GET /api/v1/events?camera_id={slug}&label=cat&has_snapshot=true with X-API-Key.
	evResp := env.doJSON(http.MethodGet, "/api/v1/events?camera_id="+cam.Slug+"&label=cat&has_snapshot=true", nil, apiKeyHdr)
	if evResp.StatusCode != http.StatusOK {
		t.Fatalf("Scenario 4 GET /events status = %d", evResp.StatusCode)
	}
	evList := decodeBody[struct {
		Events []struct {
			ID          string                 `json:"id"`
			Type        string                 `json:"type"`
			Summary     string                 `json:"summary"`
			HasSnapshot bool                   `json:"has_snapshot"`
			SnapshotURL string                 `json:"snapshot_url"`
			Detections  []store.EventDetection `json:"detections"`
		} `json:"events"`
		Total int `json:"total"`
	}](t, evResp)

	if evList.Total != 1 || len(evList.Events) != 1 {
		t.Fatalf("Scenario 4 expected exactly 1 matching cat event with snapshot, got total=%d events=%+v", evList.Total, evList.Events)
	}
	gotEv := evList.Events[0]
	wantURL := "/api/v1/events/" + gotEv.ID + "/snapshot.jpg"
	if !gotEv.HasSnapshot || gotEv.SnapshotURL != wantURL {
		t.Fatalf("unexpected Scenario 4 event DTO: %+v", gotEv)
	}

	// Download snapshot_url directly with X-API-Key.
	dlResp := env.doJSON(http.MethodGet, gotEv.SnapshotURL, nil, apiKeyHdr)
	if dlResp.StatusCode != http.StatusOK {
		t.Fatalf("Scenario 4 download snapshot_url status = %d", dlResp.StatusCode)
	}
	dlBytes, _ := io.ReadAll(dlResp.Body)
	_ = dlResp.Body.Close()
	if !bytes.Equal(dlBytes, catJPEG) {
		t.Fatalf("downloaded event snapshot bytes mismatch (got %d bytes, want %d bytes)", len(dlBytes), len(catJPEG))
	}
}

func TestScenario5RTSPRelayWatchOnlyAPIKeyAuth(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(dir, "owl.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	_, relayAPIKey, err := st.CreateAPIKey(ctx, "external-relay-script", store.RoleRelay)
	if err != nil {
		t.Fatalf("create relay api key: %v", err)
	}

	// Use the same owl_ API key authenticator contract wired in cmd/owl/main.go.
	rtspAuth := func(username, password, _ string) bool {
		checkKey := func(tok string) bool {
			if !strings.HasPrefix(tok, "owl_") || strings.HasPrefix(tok, "owl_sess_") {
				return false
			}
			_, authErr := st.AuthenticateAPIKey(context.Background(), tok)
			return authErr == nil
		}
		return checkKey(password) || checkKey(username)
	}

	hub, err := media.NewHub(api.NewStoreCatalog(st, nil), media.HubOptions{
		RecordingsDir:     filepath.Join(dir, "recordings"),
		SegmentDuration:   15 * time.Minute,
		RTSPRelayEnabled:  true,
		RTSPListenAddr:    "127.0.0.1:0",
		RTSPAuthenticator: rtspAuth,
		WatchIdleTimeout:  2 * time.Second,
	})
	if err != nil {
		t.Fatalf("new hub: %v", err)
	}
	hubCtx, cancelHub := context.WithCancel(context.Background())
	if err := hub.Start(hubCtx); err != nil {
		t.Fatalf("start hub: %v", err)
	}
	defer func() {
		cancelHub()
		_ = hub.Close()
	}()

	cam, err := st.CreateCamera(ctx, store.CameraInput{
		Name:          "Watch Relay Cam",
		Slug:          "watch-relay-cam",
		Protocol:      store.ProtocolRTSP,
		Mode:          store.ModeWatchOnly,
		MainStreamURL: "mock://scenario5-watch-relay",
	})
	if err != nil {
		t.Fatalf("create camera: %v", err)
	}

	cfg := config.Default()
	cfg.Server.RTSPRelayEnabled = true
	cfg.Server.RTSPListenAddr = hub.RTSPRelayAddr()
	cfg.Storage.RecordingsDir = filepath.Join(dir, "recordings")
	cfg.Storage.SnapshotsDir = filepath.Join(dir, "snapshots")
	srv := api.New(st, hub, cfg, api.Options{})
	defer srv.Close()
	if err := srv.SyncAllCameras(ctx); err != nil {
		t.Fatalf("sync cameras: %v", err)
	}

	relayAddr := hub.RTSPRelayAddr()
	if relayAddr == "" {
		t.Fatal("expected non-empty RTSP relay listen addr")
	}

	// Unauthorized RTSP dial must fail.
	unauthCtx, cancelUnauth := context.WithTimeout(ctx, 3*time.Second)
	defer cancelUnauth()
	if c, dialErr := rtsp.Dial(unauthCtx, fmt.Sprintf("rtsp://%s/%s/main", relayAddr, cam.Slug), rtsp.ClientOptions{
		Transport:   "tcp",
		DialTimeout: 2 * time.Second,
		ReadTimeout: 2 * time.Second,
	}); dialErr == nil {
		_ = c.Close()
		t.Fatal("expected unauthenticated RTSP dial to fail")
	}

	// Verify all three owl_... API key passing styles on a watch_only camera:
	// 1) password (rtsp://api:<key>@host/slug/main)
	// 2) username (rtsp://<key>@host/slug/main)
	// 3) query param (rtsp://host/slug/main?api_key=<key>)
	urls := []struct {
		name string
		raw  string
	}{
		{"password", fmt.Sprintf("rtsp://api:%s@%s/%s/main", relayAPIKey, relayAddr, cam.Slug)},
		{"username", fmt.Sprintf("rtsp://%s@%s/%s/main", relayAPIKey, relayAddr, cam.Slug)},
		{"query", fmt.Sprintf("rtsp://%s/%s/main?api_key=%s", relayAddr, cam.Slug, relayAPIKey)},
	}

	for _, tc := range urls {
		t.Run(tc.name, func(t *testing.T) {
			dialCtx, cancelDial := context.WithTimeout(ctx, 6*time.Second)
			defer cancelDial()

			client, err := rtsp.Dial(dialCtx, tc.raw, rtsp.ClientOptions{
				Transport:   "tcp",
				DialTimeout: 4 * time.Second,
				ReadTimeout: 4 * time.Second,
			})
			if err != nil {
				t.Fatalf("rtsp.Dial(%s) failed: %v", tc.name, err)
			}
			defer func() { _ = client.Close() }()

			if client.SDP().VideoTrack() == nil {
				t.Fatalf("expected H.264/H.265 video track in relay SDP, got %+v", client.SDP())
			}

			readCtx, cancelRead := context.WithTimeout(ctx, 4*time.Second)
			defer cancelRead()
			var rtpCount atomic.Int32
			_ = client.Run(readCtx, func(_ uint8, pkt rtsp.RTPPacket) {
				if len(pkt.Payload) > 0 && rtpCount.Add(1) >= 3 {
					cancelRead()
				}
			})
			if rtpCount.Load() < 3 {
				t.Fatalf("expected >= 3 relayed RTP packets over %s auth, got %d", tc.name, rtpCount.Load())
			}
		})
	}
}

func TestHistoricalStoragePathAfterEditAndCameraDeleteCleanup(t *testing.T) {
	env := newTestEnv(t, func(cfg *config.Config) {
		cfg.Storage.MinFreeBytes = 0
		cfg.Storage.MinFreePercent = 0
		cfg.Storage.MaxStorageBytes = 0
		cfg.Storage.DefaultRetentionDays = 14
		cfg.Storage.EventSnapshotMinIntervalSec = 0
	}, api.Options{})

	ctx := context.Background()
	dirA := filepath.Join(env.dir, "disk-a")
	dirB := filepath.Join(env.dir, "disk-b")
	if err := os.MkdirAll(dirA, 0o750); err != nil {
		t.Fatalf("mkdir dirA: %v", err)
	}
	if err := os.MkdirAll(dirB, 0o750); err != nil {
		t.Fatalf("mkdir dirB: %v", err)
	}

	// 1. Create camera configured on custom storage_path dirA.
	createResp := env.doJSON(http.MethodPost, "/api/v1/cameras", map[string]any{
		"name":            "Migrated Cam",
		"protocol":        "rtsp",
		"mode":            "watch_only",
		"main_stream_url": "mock://migrated-cam",
		"storage_path":    dirA,
	}, env.adminHeaders())
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("create camera status = %d", createResp.StatusCode)
	}
	cam := decodeBody[struct {
		ID string `json:"id"`
	}](t, createResp)

	// Seed two historical segments under dirA/<camID>/<YYYY-MM-DD>/<file>.mp4 (one expired for FIFO prune, one recent).
	now := time.Now().UTC()
	dateStr := now.Format("2006-01-02")
	segDirA := filepath.Join(dirA, cam.ID, dateStr)
	if err := os.MkdirAll(segDirA, 0o750); err != nil {
		t.Fatalf("mkdir segDirA: %v", err)
	}
	oldSegPath := filepath.Join(segDirA, "00-00-00.mp4")
	recentSegPath := filepath.Join(segDirA, "12-00-00.mp4")
	if err := os.WriteFile(oldSegPath, []byte("ftyp-old-segment"), 0o640); err != nil {
		t.Fatalf("write old segment: %v", err)
	}
	if err := os.WriteFile(recentSegPath, []byte("ftyp-recent-segment"), 0o640); err != nil {
		t.Fatalf("write recent segment: %v", err)
	}

	oldStart := now.Add(-30 * 24 * time.Hour)
	oldEnd := oldStart.Add(15 * time.Minute)
	oldRec, err := env.store.CreateRecordingSegment(ctx, store.Recording{
		CameraID:   cam.ID,
		Path:       oldSegPath,
		Status:     store.RecordingCompleted,
		StartedAt:  oldStart,
		EndedAt:    &oldEnd,
		DurationMS: 15 * 60 * 1000,
		SizeBytes:  int64(len("ftyp-old-segment")),
	})
	if err != nil {
		t.Fatalf("insert old recording: %v", err)
	}

	recentStart := now.Add(-1 * time.Hour)
	recentEnd := recentStart.Add(15 * time.Minute)
	recentRec, err := env.store.CreateRecordingSegment(ctx, store.Recording{
		CameraID:   cam.ID,
		Path:       recentSegPath,
		Status:     store.RecordingCompleted,
		StartedAt:  recentStart,
		EndedAt:    &recentEnd,
		DurationMS: 15 * 60 * 1000,
		SizeBytes:  int64(len("ftyp-recent-segment")),
	})
	if err != nil {
		t.Fatalf("insert recent recording: %v", err)
	}

	// Create an event with a snapshot under SnapshotsDir/<camID>/ so we can verify delete cleanup.
	evResp := env.doJSON(http.MethodPost, "/api/v1/cameras/"+cam.ID+"/events", map[string]any{
		"type":    "motion",
		"summary": "pre-delete event",
	}, env.adminHeaders())
	if evResp.StatusCode != http.StatusCreated {
		t.Fatalf("create event status = %d", evResp.StatusCode)
	}
	camSnapDir := filepath.Join(env.cfg.Storage.SnapshotsDir, cam.ID)
	if entries, err := os.ReadDir(camSnapDir); err != nil || len(entries) == 0 {
		t.Fatalf("expected snapshot file in %s, entries=%d err=%v", camSnapDir, len(entries), err)
	}

	// 2. Edit camera storage_path from dirA -> dirB (historical recordings remain in dirA).
	if r := env.doJSON(http.MethodPatch, "/api/v1/cameras/"+cam.ID, map[string]any{
		"storage_path": dirB,
	}, env.adminHeaders()); r.StatusCode != http.StatusOK {
		t.Fatalf("PATCH storage_path status = %d", r.StatusCode)
	}

	// 3. Streaming the historical dirA segment must return 200 (not 403).
	streamResp := env.doJSON(http.MethodGet, "/api/v1/recordings/"+recentRec.ID+"/stream", nil, env.adminHeaders())
	if streamResp.StatusCode != http.StatusOK {
		t.Fatalf("GET historical recording stream status = %d, want 200", streamResp.StatusCode)
	}
	body, _ := io.ReadAll(streamResp.Body)
	_ = streamResp.Body.Close()
	if string(body) != "ftyp-recent-segment" {
		t.Fatalf("unexpected historical stream body %q", string(body))
	}

	// 4. PruneStorage evicts the expired historical dirA segment without wedging FIFO.
	pruneResp := env.doJSON(http.MethodPost, "/api/v1/system/storage/prune", nil, env.adminHeaders())
	if pruneResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /system/storage/prune status = %d", pruneResp.StatusCode)
	}
	pruned := decodeBody[struct {
		DeletedSegments int `json:"deleted_segments"`
	}](t, pruneResp)
	if pruned.DeletedSegments != 1 {
		t.Fatalf("expected 1 evicted historical segment, got %d", pruned.DeletedSegments)
	}
	if _, err := env.store.GetRecording(ctx, oldRec.ID); err == nil {
		t.Fatal("expected expired historical dirA recording row to be removed")
	}
	if _, err := os.Stat(oldSegPath); !os.IsNotExist(err) {
		t.Fatalf("expected expired historical dirA file to be deleted, stat err = %v", err)
	}

	// 5. Deleting camera with delete_recordings=true removes the remaining historical dirA file
	// AND removes SnapshotsDir/<cam.ID> so no orphaned event .jpgs remain on disk.
	delResp := env.doJSON(http.MethodDelete, "/api/v1/cameras/"+cam.ID+"?delete_recordings=true", nil, env.adminHeaders())
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE camera status = %d, want 204", delResp.StatusCode)
	}
	if _, err := os.Stat(recentSegPath); !os.IsNotExist(err) {
		t.Fatalf("expected remaining historical dirA file to be deleted on camera removal, stat err = %v", err)
	}
	if _, err := os.Stat(camSnapDir); !os.IsNotExist(err) {
		t.Fatalf("expected camera snapshot dir %s to be removed on camera deletion, stat err = %v", camSnapDir, err)
	}
}

func TestLiveEventSnapshotModeUpdateOnActiveONVIFWatcher(t *testing.T) {
	var (
		subCount  atomic.Int32
		pullCount atomic.Int32
		gateCh    = make(chan struct{})
		gateOnce  sync.Once
	)

	var onvifSrv *httptest.Server
	onvifSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		body := string(bodyBytes)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
		switch {
		case strings.Contains(body, "GetCapabilities"):
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tds:GetCapabilitiesResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl"><tds:Capabilities><tt:Events xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/events</tt:XAddr></tt:Events></tds:Capabilities></tds:GetCapabilitiesResponse></s:Body></s:Envelope>`, onvifSrv.URL)
		case strings.Contains(body, "CreatePullPointSubscription"):
			subCount.Add(1)
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tev:CreatePullPointSubscriptionResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl"><tev:SubscriptionReference><wsa:Address xmlns:wsa="http://www.w3.org/2005/08/addressing">%s/sub</wsa:Address></tev:SubscriptionReference></tev:CreatePullPointSubscriptionResponse></s:Body></s:Envelope>`, onvifSrv.URL)
		case strings.Contains(body, "PullMessages"):
			n := pullCount.Add(1)
			switch n {
			case 1:
				_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tev:PullMessagesResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl"><wsnt:NotificationMessage xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"><wsnt:Topic>tns1:RuleEngine/CellMotionDetector/Motion</wsnt:Topic><wsnt:Message><tt:Message xmlns:tt="http://www.onvif.org/ver10/schema" UtcTime="%s"><tt:Source><tt:SimpleItem Name="Rule" Value="FirstMotion"/></tt:Source><tt:Data><tt:SimpleItem Name="IsMotion" Value="true"/></tt:Data></tt:Message></wsnt:Message></wsnt:NotificationMessage></tev:PullMessagesResponse></s:Body></s:Envelope>`, time.Now().UTC().Format(time.RFC3339))
			case 2:
				// Hold second pull until test patches event_snapshot_mode="off" on the live camera.
				select {
				case <-gateCh:
				case <-r.Context().Done():
					return
				}
				_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tev:PullMessagesResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl"><wsnt:NotificationMessage xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"><wsnt:Topic>tns1:RuleEngine/CellMotionDetector/Motion</wsnt:Topic><wsnt:Message><tt:Message xmlns:tt="http://www.onvif.org/ver10/schema" UtcTime="%s"><tt:Source><tt:SimpleItem Name="Rule" Value="FirstMotion"/></tt:Source><tt:Data><tt:SimpleItem Name="IsMotion" Value="false"/></tt:Data></tt:Message></wsnt:Message></wsnt:NotificationMessage><wsnt:NotificationMessage xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"><wsnt:Topic>tns1:RuleEngine/CellMotionDetector/Motion</wsnt:Topic><wsnt:Message><tt:Message xmlns:tt="http://www.onvif.org/ver10/schema" UtcTime="%s"><tt:Source><tt:SimpleItem Name="Rule" Value="AfterOffMotion"/></tt:Source><tt:Data><tt:SimpleItem Name="IsMotion" Value="true"/></tt:Data></tt:Message></wsnt:Message></wsnt:NotificationMessage></tev:PullMessagesResponse></s:Body></s:Envelope>`, time.Now().UTC().Format(time.RFC3339), time.Now().UTC().Format(time.RFC3339))
			default:
				select {
				case <-r.Context().Done():
				case <-time.After(2 * time.Second):
				}
				_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tev:PullMessagesResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl"/></s:Body></s:Envelope>`))
			}
		default:
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body/></s:Envelope>`))
		}
	}))
	defer func() {
		gateOnce.Do(func() { close(gateCh) })
		onvifSrv.Close()
	}()

	u, _ := url.Parse(onvifSrv.URL)
	onvifPort, _ := strconv.Atoi(u.Port())

	env := newTestEnv(t, func(cfg *config.Config) {
		cfg.Storage.EventSnapshotMinIntervalSec = 0
	}, api.Options{
		ONVIFHTTPClient: onvifSrv.Client(),
	})

	// Create ONVIF camera with event_snapshot_mode="on" and native motion events enabled.
	createResp := env.doJSON(http.MethodPost, "/api/v1/cameras", map[string]any{
		"name":                  "Live ONVIF Watcher",
		"protocol":              "onvif",
		"mode":                  "watch_only",
		"host":                  "127.0.0.1",
		"onvif_port":            onvifPort,
		"main_stream_url":       "mock://live-onvif-watcher",
		"native_events_enabled": true,
		"event_snapshot_mode":   "on",
		"capabilities":          map[string]any{"motion_events": true},
	}, env.adminHeaders())
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("create camera status = %d", createResp.StatusCode)
	}
	cam := decodeBody[struct {
		ID string `json:"id"`
	}](t, createResp)

	// Wait for the first ONVIF event to land with a captured snapshot.
	deadline := time.Now().Add(6 * time.Second)
	var firstEv store.Event
	for time.Now().Before(deadline) {
		evs, _, _ := env.store.ListEvents(context.Background(), store.EventFilter{CameraID: cam.ID})
		if len(evs) >= 1 {
			firstEv = evs[0]
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if firstEv.ID == "" {
		t.Fatal("timed out waiting for first ONVIF event")
	}
	if firstEv.SnapshotPath == "" {
		t.Fatalf("expected first ONVIF event to capture snapshot when event_snapshot_mode=on, got %+v", firstEv)
	}

	// Live-patch event_snapshot_mode to "off" without changing watcher connection keys.
	if r := env.doJSON(http.MethodPatch, "/api/v1/cameras/"+cam.ID, map[string]any{
		"event_snapshot_mode": "off",
	}, env.adminHeaders()); r.StatusCode != http.StatusOK {
		t.Fatalf("PATCH event_snapshot_mode=off status = %d", r.StatusCode)
	}

	// Release the second PullMessages event on the SAME active subscription.
	gateOnce.Do(func() { close(gateCh) })

	var secondEv store.Event
	deadline = time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		evs, _, _ := env.store.ListEvents(context.Background(), store.EventFilter{CameraID: cam.ID})
		for _, ev := range evs {
			if strings.Contains(ev.Summary, "AfterOffMotion") {
				secondEv = ev
				break
			}
		}
		if secondEv.ID != "" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if secondEv.ID == "" {
		t.Fatal("timed out waiting for second ONVIF event after PATCH")
	}
	if secondEv.SnapshotPath != "" {
		t.Fatalf("expected second ONVIF event after live PATCH to event_snapshot_mode=off to skip snapshot, got %q", secondEv.SnapshotPath)
	}
	if subs := subCount.Load(); subs != 1 {
		t.Fatalf("expected watcher to stay alive without re-subscribing, CreatePullPointSubscription calls = %d", subs)
	}
}
