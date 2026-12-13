package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ghoti-cat/owl/internal/auth"
	"github.com/ghoti-cat/owl/internal/detector"
	"github.com/ghoti-cat/owl/internal/media"
	"github.com/ghoti-cat/owl/internal/store"
	"github.com/ghoti-cat/owl/internal/telemetry"
)

func TestRTSPAuthenticator(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "owl.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	admin, _, err := st.EnsureBootstrapAdmin(ctx, "admin", "StrongAdminPass1!", auth.HashPassword)
	if err != nil {
		t.Fatalf("bootstrap admin: %v", err)
	}
	_, rawAPIKey, err := st.CreateAPIKey(ctx, "relay-client", store.RoleRelay)
	if err != nil {
		t.Fatalf("create api key: %v", err)
	}
	_, rawSess, err := st.CreateSession(ctx, admin.ID, time.Hour)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	check := rtspAuthenticator(st)
	if !check("admin", "StrongAdminPass1!", "cam/main") {
		t.Fatal("expected active local admin credentials to succeed")
	}
	if check("admin", "wrong-password", "cam/main") {
		t.Fatal("expected wrong password to fail")
	}
	if !check("any", rawAPIKey, "cam/main") {
		t.Fatal("expected valid owl_ API key as password to succeed")
	}
	if !check("", rawAPIKey, "cam/main") {
		t.Fatal("expected valid owl_ API key via query token (empty username) to succeed")
	}
	if !check(rawAPIKey, "", "cam/main") {
		t.Fatal("expected valid owl_ API key as username to succeed")
	}
	if !check(rawAPIKey, "ignored", "cam/main") {
		t.Fatal("expected valid owl_ API key as username with dummy password to succeed")
	}
	if check("any", rawSess, "cam/main") {
		t.Fatal("expected owl_sess_ session token to be rejected as API key")
	}
	if check("", "", "cam/main") {
		t.Fatal("expected empty credentials to fail")
	}
}

func TestRunStartupAndGracefulShutdownFinalizesSegment(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "owl.db")
	recDir := filepath.Join(dir, "recordings")
	snapDir := filepath.Join(dir, "snapshots")
	cfgPath := filepath.Join(dir, "owl.toml")

	const adminPass = "IntegrationAdmin123!"
	const apiKey = "owl_bootstrap_integration_test_key_0123456789"
	tomlCfg := fmt.Sprintf(`
[server]
listen_addr = "127.0.0.1:0"
rtsp_relay_enabled = true
rtsp_listen_addr = "127.0.0.1:0"

[storage]
database_path = %q
recordings_dir = %q
snapshots_dir = %q
segment_duration_minutes = 15

[auth]
bootstrap_admin_username = "admin"
bootstrap_admin_password = %q
bootstrap_api_key = %q
`, dbPath, recDir, snapDir, adminPass, apiKey)

	if err := os.WriteFile(cfgPath, []byte(tomlCfg), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	runCtx, cancelRun := context.WithCancel(context.Background())
	readyCh := make(chan string, 1)
	doneCh := make(chan error, 1)

	go func() {
		doneCh <- run(runCtx, cancelRun, cfgPath, func(httpAddr, _ string) {
			readyCh <- httpAddr
		})
	}()

	var httpAddr string
	select {
	case httpAddr = <-readyCh:
	case err := <-doneCh:
		t.Fatalf("owl exited before becoming ready: %v", err)
	case <-time.After(10 * time.Second):
		cancelRun()
		t.Fatal("timed out waiting for owl to start")
	}

	baseURL := "http://" + httpAddr

	// 1. Verify /api/v1/healthz.
	resp, err := http.Get(baseURL + "/api/v1/healthz")
	if err != nil {
		cancelRun()
		t.Fatalf("GET healthz: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		cancelRun()
		t.Fatalf("healthz status = %d", resp.StatusCode)
	}

	// 2. Create a continuous mock:// camera using the bootstrap admin API key.
	createPayload := []byte(`{"name":"Shutdown Cam","protocol":"rtsp","mode":"continuous","main_stream_url":"mock://shutdown-cam"}`)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, baseURL+"/api/v1/cameras", bytes.NewReader(createPayload))
	if err != nil {
		cancelRun()
		t.Fatalf("build create camera req: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", apiKey)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		cancelRun()
		t.Fatalf("create camera: %v", err)
	}
	var createdCam struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&createdCam); err != nil {
		_ = resp.Body.Close()
		cancelRun()
		t.Fatalf("decode camera: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || createdCam.ID == "" {
		cancelRun()
		t.Fatalf("create camera failed: status=%d id=%q", resp.StatusCode, createdCam.ID)
	}

	// 3. Wait until an active recording segment is opened in SQLite by the 15-minute recorder.
	deadline := time.Now().Add(8 * time.Second)
	var activeRecID string
	for time.Now().Before(deadline) {
		listReq, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, baseURL+"/api/v1/recordings?camera_id="+createdCam.ID, nil)
		listReq.Header.Set("X-API-Key", apiKey)
		listResp, listErr := http.DefaultClient.Do(listReq)
		if listErr == nil {
			var listBody struct {
				Recordings []store.Recording `json:"recordings"`
			}
			_ = json.NewDecoder(listResp.Body).Decode(&listBody)
			_ = listResp.Body.Close()
			if len(listBody.Recordings) > 0 && listBody.Recordings[0].Status == store.RecordingActive {
				activeRecID = listBody.Recordings[0].ID
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if activeRecID == "" {
		cancelRun()
		if runErr := <-doneCh; runErr != nil {
			t.Logf("shutdown error after timeout: %v", runErr)
		}
		t.Fatal("timed out waiting for active recording segment to open")
	}

	// Let a few frames buffer before triggering graceful shutdown.
	time.Sleep(350 * time.Millisecond)

	// 4. Trigger graceful shutdown and wait for clean exit.
	cancelRun()
	select {
	case err := <-doneCh:
		if err != nil {
			t.Fatalf("graceful shutdown returned error: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for graceful shutdown")
	}

	// 5. Re-open SQLite and verify the active 15-minute segment was immediately finalized!
	st, err := store.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer func() { _ = st.Close() }()

	rec, err := st.GetRecording(context.Background(), activeRecID)
	if err != nil {
		t.Fatalf("get finalized recording: %v", err)
	}
	if rec.Status != store.RecordingCompleted {
		t.Fatalf("recording status after graceful shutdown = %q, want %q", rec.Status, store.RecordingCompleted)
	}
	if rec.EndedAt == nil || rec.SizeBytes <= 0 {
		t.Fatalf("expected non-empty finalized recording metadata, got ended_at=%v size=%d", rec.EndedAt, rec.SizeBytes)
	}
	data, err := os.ReadFile(rec.Path)
	if err != nil {
		t.Fatalf("read finalized segment file %s: %v", rec.Path, err)
	}
	if !bytes.Contains(data, []byte("ftyp")) || !bytes.Contains(data, []byte("moov")) || !bytes.Contains(data, []byte("moof")) {
		t.Fatalf("finalized segment missing fMP4 boxes (len=%d)", len(data))
	}
}

func TestResolveDetectorScriptPathAndOverviewWiring(t *testing.T) {
	// Custom existing file path is preserved.
	customScript := filepath.Join(t.TempDir(), "custom_detector.py")
	if err := os.WriteFile(customScript, []byte("#!/usr/bin/env python3\n"), 0o600); err != nil {
		t.Fatalf("write custom script: %v", err)
	}
	if got := resolveDetectorScriptPath(customScript); got != customScript {
		t.Fatalf("resolveDetectorScriptPath(custom) = %q, want %q", got, customScript)
	}

	// Non-existent explicit custom path is returned as-is.
	missingCustom := filepath.Join(t.TempDir(), "missing.py")
	if got := resolveDetectorScriptPath(missingCustom); got != missingCustom {
		t.Fatalf("resolveDetectorScriptPath(missing) = %q, want %q", got, missingCustom)
	}

	// Remote mock YOLO server wired through full cmd/owl run() config.
	yoloSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/healthz" {
			_, _ = w.Write([]byte(`{"ready":true,"engine":"onnxruntime","active_device":"CPU"}`))
			return
		}
		_, _ = w.Write([]byte(`{"detections":[]}`))
	}))
	defer yoloSrv.Close()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "owl.toml")
	const apiKey = "owl_overview_wiring_test_key_0123456789"
	tomlCfg := fmt.Sprintf(`
[server]
listen_addr = "127.0.0.1:0"
rtsp_relay_enabled = false

[storage]
database_path = %q
recordings_dir = %q
snapshots_dir = %q

[media]
hwaccel = "none"

[detector]
enabled = true
backend = "remote"
endpoint = %q

[backup]
worker_concurrency = 1
poll_interval_sec = 5

[auth]
bootstrap_admin_username = "admin"
bootstrap_admin_password = "WiringAdminPass1!"
bootstrap_api_key = %q
`, filepath.Join(dir, "owl.db"), filepath.Join(dir, "recordings"), filepath.Join(dir, "snapshots"), yoloSrv.URL, apiKey)

	if err := os.WriteFile(cfgPath, []byte(tomlCfg), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	runCtx, cancelRun := context.WithCancel(context.Background())
	readyCh := make(chan string, 1)
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- run(runCtx, cancelRun, cfgPath, func(httpAddr, _ string) {
			readyCh <- httpAddr
		})
	}()

	var httpAddr string
	select {
	case httpAddr = <-readyCh:
	case err := <-doneCh:
		t.Fatalf("owl exited early: %v", err)
	case <-time.After(10 * time.Second):
		cancelRun()
		t.Fatal("timed out waiting for owl")
	}

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+httpAddr+"/api/v1/overview", nil)
	req.Header.Set("X-API-Key", apiKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancelRun()
		t.Fatalf("GET overview: %v", err)
	}
	var ov struct {
		HWAccel   *media.HWAccelStatus      `json:"hwaccel"`
		Detector  *detector.Status          `json:"detector"`
		Backup    *store.BackupQueueSummary `json:"backup"`
		Telemetry *telemetry.Snapshot       `json:"telemetry"`
		Settings  *store.SystemSettings     `json:"settings"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&ov); err != nil {
		_ = resp.Body.Close()
		cancelRun()
		t.Fatalf("decode overview: %v", err)
	}
	_ = resp.Body.Close()

	if ov.HWAccel == nil || ov.HWAccel.Configured != "none" {
		cancelRun()
		t.Fatalf("unexpected hwaccel in overview: %+v", ov.HWAccel)
	}
	if ov.Detector == nil || !ov.Detector.Enabled || !ov.Detector.Ready || ov.Detector.Engine != "onnxruntime" {
		cancelRun()
		t.Fatalf("unexpected detector in overview: %+v", ov.Detector)
	}
	if ov.Backup == nil {
		cancelRun()
		t.Fatal("expected backup summary in overview")
	}
	if ov.Telemetry == nil || ov.Telemetry.CPU.Cores <= 0 || ov.Telemetry.Memory.TotalBytes == 0 || len(ov.Telemetry.Disks) == 0 {
		cancelRun()
		t.Fatalf("unexpected telemetry in overview: %+v", ov.Telemetry)
	}
	if ov.Settings == nil || ov.Settings.DefaultRetentionDays != 14 || ov.Settings.MinFreePercent != 5 {
		cancelRun()
		t.Fatalf("unexpected seeded settings in overview: %+v", ov.Settings)
	}

	cancelRun()
	select {
	case err := <-doneCh:
		if err != nil {
			t.Fatalf("shutdown error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for shutdown")
	}
}
