package api

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ghoti-cat/owl/internal/store"
	"github.com/ghoti-cat/owl/internal/telemetry"
)

func TestBuildDiskPressuresSharedDeviceIDMultiRoot(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(dir, "owl.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	rootDev1Empty := filepath.Join(dir, "dev1-empty")
	rootDev1Pop := filepath.Join(dir, "dev1-pop")
	rootDev2 := filepath.Join(dir, "dev2")

	camDev1Empty, err := st.CreateCamera(ctx, store.CameraInput{
		Name:        "Dev1 Empty Cam",
		Protocol:    store.ProtocolRTSP,
		Mode:        store.ModeContinuous,
		StoragePath: rootDev1Empty,
	})
	if err != nil {
		t.Fatalf("create camDev1Empty: %v", err)
	}
	camDev1Pop, err := st.CreateCamera(ctx, store.CameraInput{
		Name:        "Dev1 Populated Cam",
		Protocol:    store.ProtocolRTSP,
		Mode:        store.ModeContinuous,
		StoragePath: rootDev1Pop,
	})
	if err != nil {
		t.Fatalf("create camDev1Pop: %v", err)
	}
	camDev2, err := st.CreateCamera(ctx, store.CameraInput{
		Name:        "Dev2 Cam",
		Protocol:    store.ProtocolRTSP,
		Mode:        store.ModeContinuous,
		StoragePath: rootDev2,
	})
	if err != nil {
		t.Fatalf("create camDev2: %v", err)
	}

	now := time.Now().UTC()
	dateStr := now.Format("2006-01-02")
	mkSeg := func(camID, root, name string, offset time.Duration, size int64) store.Recording {
		t.Helper()
		start := now.Add(offset)
		end := start.Add(15 * time.Minute)
		rec, err := st.CreateRecordingSegment(ctx, store.Recording{
			CameraID:  camID,
			Path:      filepath.Join(root, camID, dateStr, name),
			Status:    store.RecordingCompleted,
			StartedAt: start,
			EndedAt:   &end,
			SizeBytes: size,
		})
		if err != nil {
			t.Fatalf("create seg %s: %v", name, err)
		}
		return rec
	}

	// dev1-empty has 0 bytes; dev1-pop has three 400-byte segments (1200 total);
	// dev2 has one 1000-byte segment and plenty of free space (must NOT be evicted).
	segA := mkSeg(camDev1Pop.ID, rootDev1Pop, "01.mp4", -3*time.Hour, 400)
	segB := mkSeg(camDev1Pop.ID, rootDev1Pop, "02.mp4", -2*time.Hour, 400)
	segC := mkSeg(camDev1Pop.ID, rootDev1Pop, "03.mp4", -1*time.Hour, 400)
	segDev2 := mkSeg(camDev2.ID, rootDev2, "01.mp4", -4*time.Hour, 1000)

	// dev1 needs 700 bytes freed (min_free_bytes = 1000, free = 300); dev2 is healthy (free = 9000).
	usageFn := func(path string) (telemetry.DiskMetrics, bool) {
		switch filepath.Clean(path) {
		case filepath.Clean(rootDev1Empty), filepath.Clean(rootDev1Pop):
			return telemetry.DiskMetrics{
				Path:       path,
				DeviceID:   "dev-1",
				TotalBytes: 10000,
				FreeBytes:  300,
			}, true
		case filepath.Clean(rootDev2):
			return telemetry.DiskMetrics{
				Path:       path,
				DeviceID:   "dev-2",
				TotalBytes: 10000,
				FreeBytes:  9000,
			}, true
		default:
			return telemetry.DiskMetrics{}, false
		}
	}

	settings := store.SystemSettings{
		MinFreeBytes:         1000,
		MinFreePercent:       0,
		DefaultRetentionDays: 14,
	}
	pressures := buildDiskPressuresWithUsage([]string{rootDev1Empty, rootDev1Pop, rootDev2}, settings, usageFn)
	want := []store.DiskPressure{
		{RootDir: rootDev1Empty, DeviceID: "dev-1", BytesToFree: 700},
		{RootDir: rootDev1Pop, DeviceID: "dev-1", BytesToFree: 700},
		{RootDir: rootDev2, DeviceID: "dev-2"},
	}
	if !slices.Equal(pressures, want) {
		t.Fatalf("pressures=%+v, want %+v", pressures, want)
	}

	// Case 1: Empty + populated root on dev-1 frees full 700 bytes from populated root (segA + segB = 800 >= 700),
	// leaving segC and segDev2 untouched.
	evict1, err := st.SelectRecordingsForRetentionPlan(ctx, store.RetentionPlanInput{
		Now:                  now,
		DefaultRetentionDays: 14,
		GlobalRecordingsDir:  rootDev1Empty,
		DiskPressures:        pressures,
	})
	if err != nil {
		t.Fatalf("SelectRecordingsForRetentionPlan (empty+pop): %v", err)
	}
	if len(evict1) != 2 || evict1[0].ID != segA.ID || evict1[1].ID != segB.ID {
		t.Fatalf("expected [segA, segB] evicted (full 700B satisfied without touching segC or dev2), got %+v", evict1)
	}

	// Case 2: Now also populate rootDev1Empty with an older 800-byte segment.
	// Because both roots share DeviceID "dev-1", freeing that single 800-byte segment satisfies the
	// entire 700-byte dev-1 budget — zero 2x over-eviction on rootDev1Pop!
	segEmptyOld := mkSeg(camDev1Empty.ID, rootDev1Empty, "00.mp4", -5*time.Hour, 800)
	evict2, err := st.SelectRecordingsForRetentionPlan(ctx, store.RetentionPlanInput{
		Now:                  now,
		DefaultRetentionDays: 14,
		GlobalRecordingsDir:  rootDev1Empty,
		DiskPressures:        pressures,
	})
	if err != nil {
		t.Fatalf("SelectRecordingsForRetentionPlan (no 2x over-eviction): %v", err)
	}
	if len(evict2) != 1 || evict2[0].ID != segEmptyOld.ID {
		t.Fatalf("expected ONLY segEmptyOld (800B >= 700B shared dev-1 budget) evicted without 2x over-eviction, got %+v (segC=%s segDev2=%s)", evict2, segC.ID, segDev2.ID)
	}
}

func TestDiskPressureAfterStorageMove(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "owl.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	current := filepath.Join(dir, "current")
	previous := filepath.Join(dir, "previous")
	nested := filepath.Join(current, "archive")
	cam, err := st.CreateCamera(ctx, store.CameraInput{Name: "Porch", StoragePath: previous})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	add := func(root string, age time.Duration) store.Recording {
		t.Helper()
		rec, err := st.CreateRecordingSegment(ctx, store.Recording{
			CameraID: cam.ID, Status: store.RecordingCompleted, SizeBytes: 800,
			Path: filepath.Join(root, cam.ID, "2026-12-01", "seg.mp4"), StartedAt: now.Add(-age),
		})
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}
	oldest := add(previous, 3*time.Hour)
	add(nested, 2*time.Hour)
	if _, err := st.UpdateCamera(ctx, cam.ID, store.CameraUpdate{StoragePath: &current}); err != nil {
		t.Fatal(err)
	}
	newest := add(current, time.Hour)
	roots, err := st.ListRecordingStorageRoots(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, known := range []bool{true, false} {
		usage := func(path string) (telemetry.DiskMetrics, bool) {
			if path == current {
				return telemetry.DiskMetrics{DeviceID: "full", TotalBytes: 10000, FreeBytes: 300}, true
			}
			return telemetry.DiskMetrics{DeviceID: "archive", TotalBytes: 10000, FreeBytes: 9000}, known
		}
		pressures := buildDiskPressuresWithUsage(roots, store.SystemSettings{MinFreeBytes: 1000}, usage)
		selected, err := st.SelectRecordingsForRetentionPlan(ctx, store.RetentionPlanInput{
			Now: now, DiskPressures: pressures, GlobalRecordingsDir: current,
		})
		if err != nil || len(selected) != 1 || selected[0].ID != newest.ID {
			t.Fatalf("archive usage known=%t: expected only current segment, got %+v, err=%v", known, selected, err)
		}
	}
	selected, err := st.SelectRecordingsForRetention(ctx, now, 0, 0, 700)
	if err != nil || len(selected) != 1 || selected[0].ID != oldest.ID {
		t.Fatalf("explicit global pressure should select oldest segment, got %+v, err=%v", selected, err)
	}
}
