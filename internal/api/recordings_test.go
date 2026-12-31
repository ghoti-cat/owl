package api_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ghoti-cat/owl/internal/api"
	"github.com/ghoti-cat/owl/internal/store"
)

type recordingDetail struct {
	store.Recording
	Playback *struct {
		InitBytes int64  `json:"init_bytes"`
		InitData  []byte `json:"init_data"`
		EndOffset int64  `json:"end_offset"`
		Offset    int64  `json:"offset"`
		MimeCodec string `json:"mime_codec"`
	} `json:"playback"`
}

func activeRecording(t *testing.T, env *testEnv) store.Recording {
	t.Helper()
	resp := env.doJSON(http.MethodPost, "/api/v1/cameras", map[string]any{
		"name": "Driveway", "mode": "continuous", "main_stream_url": "mock://driveway?fps=30&gop=3",
	}, env.adminHeaders())
	cam := decodeBody[store.Camera](t, resp)
	if resp.StatusCode != http.StatusCreated || cam.ID == "" {
		t.Fatalf("create camera: status %d", resp.StatusCode)
	}

	var listed recordingDetail
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		resp = env.doJSON(http.MethodGet, "/api/v1/recordings?camera_id="+cam.ID, nil, env.adminHeaders())
		page := decodeBody[struct {
			Recordings []recordingDetail `json:"recordings"`
		}](t, resp)
		if len(page.Recordings) == 1 {
			listed = page.Recordings[0]
			// Wait for multiple 100 ms GOPs so a seek can skip the first one.
			if listed.DurationMS >= 300 && listed.SizeBytes > 0 {
				if listed.Status != store.RecordingActive || listed.EndedAt != nil || listed.Playback != nil {
					t.Fatalf("unexpected active recording in list: %+v", listed)
				}
				return listed.Recording
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("expected active recording progress in list: %+v", listed)
	return store.Recording{}
}

func TestRecordingProgressInListAndDetail(t *testing.T) {
	env := newTestEnv(t, nil, api.Options{})
	listed := activeRecording(t, env)
	res := env.doJSON(http.MethodGet, "/api/v1/recordings/"+listed.ID, nil, env.adminHeaders())
	got := decodeBody[recordingDetail](t, res)
	if got.Status != store.RecordingActive || got.EndedAt != nil || got.DurationMS < listed.DurationMS || got.SizeBytes < listed.SizeBytes || got.Playback != nil {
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
			CameraID: listed.CameraID, Status: status, Path: filepath.Join(env.cfg.Storage.RecordingsDir, status+".mp4"),
			StartedAt: listed.StartedAt.Add(-time.Hour), DurationMS: 1234, SizeBytes: 5678,
		}
		if status == store.RecordingCompleted {
			other.EndedAt = new(other.StartedAt.Add(1234 * time.Millisecond))
		}
		other, err := env.store.CreateRecordingSegment(t.Context(), other)
		if err != nil {
			t.Fatal(err)
		}
		for _, query := range []string{"", "?at_ms=0"} {
			res := env.doJSON(http.MethodGet, "/api/v1/recordings/"+other.ID+query, nil, env.adminHeaders())
			row := decodeBody[recordingDetail](t, res)
			if row.ID != other.ID || row.Status != status || row.Playback != nil ||
				row.DurationMS != other.DurationMS || row.SizeBytes != other.SizeBytes {
				t.Fatalf("unexpected progress on %s segment: %+v", status, row)
			}
			if other.EndedAt != nil && (row.EndedAt == nil || !row.EndedAt.Equal(*other.EndedAt)) {
				t.Fatalf("unexpected end time: got %v, want %v", row.EndedAt, other.EndedAt)
			}
		}
	}
}

func TestActiveRecordingPlaybackRanges(t *testing.T) {
	env := newTestEnv(t, nil, api.Options{})
	rec := activeRecording(t, env)
	path := "/api/v1/recordings/" + rec.ID
	for _, value := range []string{"", "-1", "1.2", "9223372036854775808", "0&at_ms=1"} {
		res := env.doJSON(http.MethodGet, path+"?at_ms="+value, nil, env.adminHeaders())
		assertErrorCode(t, res, http.StatusBadRequest, "bad_request")
	}

	checkRange := func(start, end int64, box string) {
		t.Helper()
		headers := env.adminHeaders()
		headers["Range"] = fmt.Sprintf("bytes=%d-%d", start, end-1)
		res := env.doJSON(http.MethodGet, path+"/stream", nil, headers)
		data, err := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if err != nil || res.StatusCode != http.StatusPartialContent || int64(len(data)) != end-start || len(data) < 8 || string(data[4:8]) != box {
			t.Fatalf("expected %s at %s, got status=%d bytes=%d err=%v", box, headers["Range"], res.StatusCode, len(data), err)
		}
	}
	for _, atMS := range []int64{0, rec.DurationMS - 1} {
		res := env.doJSON(http.MethodGet, fmt.Sprintf("%s?at_ms=%d", path, atMS), nil, env.adminHeaders())
		row := decodeBody[recordingDetail](t, res)
		if row.ID != rec.ID || row.Status != store.RecordingActive || row.DurationMS < rec.DurationMS || row.SizeBytes < rec.SizeBytes {
			t.Fatalf("invalid active recording detail: %+v", row)
		}
		p := row.Playback
		if p == nil || !strings.HasPrefix(p.MimeCodec, "avc1.") || p.InitBytes <= 0 || p.InitBytes != int64(len(p.InitData)) || p.Offset >= p.EndOffset || p.EndOffset > row.SizeBytes {
			t.Fatalf("invalid playback metadata at %d ms: %+v", atMS, p)
		}
		if (atMS == 0 && p.Offset != p.InitBytes) || (atMS > 0 && p.Offset <= p.InitBytes) {
			t.Fatalf("unexpected fragment offset at %d ms: %+v", atMS, p)
		}
		checkRange(0, p.InitBytes, "ftyp")
		checkRange(p.Offset, row.SizeBytes, "moof")
	}
}

func TestCompletedRecordingPlayback(t *testing.T) {
	env := newTestEnv(t, nil, api.Options{})
	rec := activeRecording(t, env)
	env.hub.RemoveCamera(rec.CameraID)
	data, err := os.ReadFile(rec.Path)
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/recordings/" + rec.ID
	// The seek index and header must be available without touching the file.
	if err := os.Rename(rec.Path, rec.Path+".offline"); err != nil {
		t.Fatal(err)
	}
	lookup := func(suffix string) recordingDetail {
		t.Helper()
		resp := env.doJSON(http.MethodGet, path+suffix, nil, env.adminHeaders())
		return decodeBody[recordingDetail](t, resp)
	}
	plain := lookup("")
	if plain.Status != store.RecordingCompleted || plain.Playback != nil || plain.SizeBytes != int64(len(data)) {
		t.Fatalf("completed detail = %+v", plain)
	}
	first := lookup("?at_ms=0").Playback
	next := lookup("?at_ms=150").Playback
	if first == nil || next == nil || first.Offset != first.InitBytes || first.EndOffset != next.Offset || next.Offset <= first.Offset || next.EndOffset > plain.SizeBytes {
		t.Fatalf("invalid adjacent GOPs: first=%+v next=%+v", first, next)
	}
	if !bytes.Equal(next.InitData, data[:first.Offset]) || !strings.HasPrefix(next.MimeCodec, "avc1.") {
		t.Fatal("stored initialization differs from the recording")
	}
	if err := os.Rename(rec.Path+".offline", rec.Path); err != nil {
		t.Fatal(err)
	}
	headers := env.adminHeaders()
	headers["Range"] = fmt.Sprintf("bytes=%d-%d", next.Offset, next.EndOffset-1)
	resp := env.doJSON(http.MethodGet, path+"/stream", nil, headers)
	got, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusPartialContent || !bytes.Equal(got, data[next.Offset:next.EndOffset]) || len(got) < 8 || string(got[4:8]) != "moof" {
		t.Fatalf("unexpected GOP range: status=%d len=%d err=%v", resp.StatusCode, len(got), err)
	}
	resp = env.doJSON(http.MethodDelete, path, nil, env.adminHeaders())
	_ = resp.Body.Close()
	index, err := env.store.RecordingSeekIndex(t.Context(), rec.ID)
	if resp.StatusCode != http.StatusNoContent || err != nil || len(index) != 0 {
		t.Fatalf("recording eviction: status=%d index=%d err=%v", resp.StatusCode, len(index), err)
	}
}

func TestUnindexedCompletedRecordingPlaybackAndCache(t *testing.T) {
	env := newTestEnv(t, nil, api.Options{})
	rec := activeRecording(t, env)
	env.hub.RemoveCamera(rec.CameraID)
	done, err := env.store.GetRecording(t.Context(), rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Strip the stored seek index to simulate a pre-upgrade recording.
	if _, err := env.store.FinalizeRecordingSegment(t.Context(), done.ID, *done.EndedAt, done.DurationMS, done.SizeBytes, store.RecordingCompleted, nil); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/recordings/" + done.ID
	lookup := func(atMS int64) recordingDetail {
		t.Helper()
		resp := env.doJSON(http.MethodGet, fmt.Sprintf("%s?at_ms=%d", path, atMS), nil, env.adminHeaders())
		return decodeBody[recordingDetail](t, resp)
	}
	first := lookup(150).Playback
	if first == nil || first.InitBytes <= 0 || first.Offset < first.InitBytes || first.EndOffset <= first.Offset || !strings.HasPrefix(first.MimeCodec, "avc1.") {
		t.Fatalf("unindexed first seek failed: %+v", first)
	}
	// Second seek hits the cached RecordingInit path (including at_ms=0).
	atZero := lookup(0).Playback
	if atZero == nil || atZero.Offset != first.InitBytes || !bytes.Equal(atZero.InitData, first.InitData) {
		t.Fatalf("unindexed cached at_ms=0 seek failed: %+v", atZero)
	}
	again := lookup(150).Playback
	if again == nil || again.Offset != first.Offset || again.EndOffset != first.EndOffset {
		t.Fatalf("unindexed cached repeat seek mismatch: got %+v, want %+v", again, first)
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

func TestPendingRecordingRecoveryBlocksPlaybackAndDeletion(t *testing.T) {
	ctx := t.Context()
	env := newTestEnv(t, nil, api.Options{})
	cam, err := env.store.CreateCamera(ctx, store.CameraInput{Name: "Porch"})
	if err != nil {
		t.Fatal(err)
	}
	video := filepath.Join(env.cfg.Storage.RecordingsDir, "pending.mp4")
	if err := os.WriteFile(video, []byte("incomplete"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec, err := env.store.CreateRecordingSegment(ctx, store.Recording{
		CameraID: cam.ID, Path: video, Status: store.RecordingRecoveryPending,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/recordings/" + rec.ID
	for _, suffix := range []string{"/stream", "/stream?download=true"} {
		resp := env.doJSON(http.MethodGet, path+suffix, nil, env.adminHeaders())
		assertErrorCode(t, resp, http.StatusConflict, "conflict")
	}
	resp := env.doJSON(http.MethodDelete, path, nil, env.adminHeaders())
	assertErrorCode(t, resp, http.StatusConflict, "conflict")
	resp = env.doJSON(http.MethodGet, path+"?at_ms=0", nil, env.adminHeaders())
	detail := decodeBody[recordingDetail](t, resp)
	if detail.Status != store.RecordingRecoveryPending || detail.Playback != nil {
		t.Fatalf("expected pending metadata with no playback: %+v", detail)
	}
	if data, err := os.ReadFile(video); err != nil || string(data) != "incomplete" {
		t.Fatalf("pending file changed: %q, err=%v", data, err)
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

	if _, err := env.store.FinalizeRecordingSegment(ctx, rec.ID, rec.StartedAt.Add(time.Second), 1000, 7, store.RecordingCompleted, nil); err != nil {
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
