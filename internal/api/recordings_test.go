package api_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ghoti-cat/owl/internal/api"
	"github.com/ghoti-cat/owl/internal/store"
)

func TestRecordingProgressInListAndDetail(t *testing.T) {
	env := newTestEnv(t, nil, api.Options{})
	resp := env.doJSON(http.MethodPost, "/api/v1/cameras", map[string]any{
		"name": "Driveway", "mode": "continuous", "main_stream_url": "mock://driveway?fps=30&gop=3",
	}, env.adminHeaders())
	cam := decodeBody[store.Camera](t, resp)
	if resp.StatusCode != http.StatusCreated || cam.ID == "" {
		t.Fatalf("create camera: status %d", resp.StatusCode)
	}

	var listed store.Recording
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		resp = env.doJSON(http.MethodGet, "/api/v1/recordings?camera_id="+cam.ID, nil, env.adminHeaders())
		page := decodeBody[struct {
			Recordings []store.Recording `json:"recordings"`
		}](t, resp)
		if len(page.Recordings) == 1 {
			listed = page.Recordings[0]
			if listed.DurationMS > 0 && listed.SizeBytes > 0 {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if listed.Status != store.RecordingActive || listed.EndedAt != nil || listed.DurationMS <= 0 || listed.SizeBytes <= 0 {
		t.Fatalf("expected active recording progress in list: %+v", listed)
	}
	detail := func(id string) store.Recording {
		t.Helper()
		res := env.doJSON(http.MethodGet, "/api/v1/recordings/"+id, nil, env.adminHeaders())
		return decodeBody[store.Recording](t, res)
	}
	got := detail(listed.ID)
	if got.Status != store.RecordingActive || got.EndedAt != nil || got.DurationMS < listed.DurationMS || got.SizeBytes < listed.SizeBytes {
		t.Fatalf("active recording detail regressed: list=%+v detail=%+v", listed, got)
	}
	saved, err := env.store.GetRecording(t.Context(), listed.ID)
	if err != nil || saved.DurationMS != 0 || saved.SizeBytes != 0 || saved.EndedAt != nil {
		t.Fatalf("progress changed the stored row: %+v, err=%v", saved, err)
	}
	info, err := os.Stat(saved.Path)
	if err != nil || info.Size() < got.SizeBytes {
		t.Fatalf("reported bytes exceed recorded data: file=%v err=%v detail=%+v", info, err, got)
	}

	// A stale or finalized segment on the same camera must keep its own values.
	for _, status := range []string{store.RecordingActive, store.RecordingCompleted} {
		other := store.Recording{
			CameraID: cam.ID, Status: status, Path: filepath.Join(env.cfg.Storage.RecordingsDir, status+".mp4"),
			StartedAt: listed.StartedAt.Add(-time.Hour), DurationMS: 1234, SizeBytes: 5678,
		}
		if status == store.RecordingCompleted {
			other.EndedAt = new(other.StartedAt.Add(1234 * time.Millisecond))
		}
		other, err := env.store.CreateRecordingSegment(t.Context(), other)
		if err != nil {
			t.Fatal(err)
		}
		row := detail(other.ID)
		if row.Status != status || row.DurationMS != other.DurationMS || row.SizeBytes != other.SizeBytes {
			t.Fatalf("unexpected progress on %s segment: %+v", status, row)
		}
		if other.EndedAt != nil && (row.EndedAt == nil || !row.EndedAt.Equal(*other.EndedAt)) {
			t.Fatalf("unexpected end time: got %v, want %v", row.EndedAt, other.EndedAt)
		}
	}
}

func TestEventRecordingStartsBeforeSnapshotCompletes(t *testing.T) {
	env := newTestEnv(t, nil, api.Options{})
	started := make(chan string, 1)
	camera := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Keep the snapshot in flight while the stream delivers its first keyframe.
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
			rows, _, err := env.store.ListRecordings(r.Context(), store.RecordingFilter{Status: store.RecordingActive})
			if err != nil || r.Context().Err() != nil {
				return
			}
			if len(rows) > 0 {
				started <- rows[0].ID
				w.Header().Set("Content-Type", "image/jpeg")
				_, _ = w.Write([]byte{0xff, 0xd8, 0xff, 0xd9})
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer camera.Close()
	resp := env.doJSON(http.MethodPost, "/api/v1/cameras", map[string]any{
		"name": "Door", "protocol": "rtsp", "mode": "event",
		"main_stream_url": "mock://door?fps=10&gop=5", "snapshot_url": camera.URL + "/snapshot.jpg",
	}, env.adminHeaders())
	cam := decodeBody[store.Camera](t, resp)
	resp = env.doJSON(http.MethodPost, "/api/v1/cameras/"+cam.ID+"/events", map[string]any{"type": "motion"}, env.adminHeaders())
	ev := decodeBody[store.Event](t, resp)
	select {
	case recID := <-started:
		if ev.RecordingID != recID {
			t.Fatalf("event recording_id = %q, want %q", ev.RecordingID, recID)
		}
	default:
		t.Fatal("snapshot blocked event recording")
	}
}

func TestDeleteRecordingRequiresFinalization(t *testing.T) {
	ctx := t.Context()
	env := newTestEnv(t, nil, api.Options{})
	cam, err := env.store.CreateCamera(ctx, store.CameraInput{Name: "Driveway"})
	if err != nil {
		t.Fatal(err)
	}
	video := filepath.Join(env.cfg.Storage.RecordingsDir, "active.mp4")
	snapshot := filepath.Join(env.cfg.Storage.SnapshotsDir, "event.jpg")
	for _, path := range []string{video, snapshot} {
		if err := os.WriteFile(path, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rec, err := env.store.CreateRecordingSegment(ctx, store.Recording{CameraID: cam.ID, Path: video})
	if err != nil {
		t.Fatal(err)
	}
	ev, err := env.store.CreateEvent(ctx, store.Event{
		CameraID: cam.ID, Type: "motion", RecordingID: rec.ID, SnapshotPath: snapshot,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/recordings/" + rec.ID
	resp := env.doJSON(http.MethodDelete, path, nil, env.adminHeaders())
	assertErrorCode(t, resp, http.StatusConflict, "conflict")
	if got, err := env.store.GetRecording(ctx, rec.ID); err != nil || got.Status != store.RecordingActive {
		t.Fatalf("active recording changed: %+v, err=%v", got, err)
	}
	if _, err := env.store.GetEvent(ctx, ev.ID); err != nil {
		t.Fatalf("linked event missing: %v", err)
	}
	for _, file := range []string{video, snapshot} {
		if _, err := os.Stat(file); err != nil {
			t.Fatalf("file missing after rejected deletion: %v", err)
		}
	}

	if _, err := env.store.FinalizeRecordingSegment(ctx, rec.ID, rec.StartedAt.Add(time.Second), 1000, 7, store.RecordingCompleted); err != nil {
		t.Fatal(err)
	}
	resp = env.doJSON(http.MethodDelete, path, nil, env.adminHeaders())
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete completed recording: got %d, want 204", resp.StatusCode)
	}
	if _, err := env.store.GetRecording(ctx, rec.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("recording after deletion: %v", err)
	}
	if _, err := env.store.GetEvent(ctx, ev.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("linked event after deletion: %v", err)
	}
	for _, file := range []string{video, snapshot} {
		if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected %s to be removed, err=%v", file, err)
		}
	}
}
