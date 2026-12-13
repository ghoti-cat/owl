package media

import (
	"bytes"
	"context"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ghoti-cat/owl/internal/media/rtsp"
)

func TestSnapshotCoalescingCachingAndDigestAuth(t *testing.T) {
	sampleJPEG, err := renderDiagnosticJPEG("upstream", false)
	if err != nil {
		t.Fatalf("renderDiagnosticJPEG: %v", err)
	}

	var authCalls atomic.Int32
	var challengeCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "Digest ") {
			challengeCalls.Add(1)
			w.Header().Set("WWW-Authenticate", `Digest realm="CamSnap", nonce="snapnonce1", qop="auth", algorithm=SHA-256`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		authCalls.Add(1)
		time.Sleep(40 * time.Millisecond)
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(sampleJPEG)
	}))
	defer srv.Close()

	hub, err := NewHub(nil, HubOptions{
		RecordingsDir:    t.TempDir(),
		SnapshotCacheTTL: 500 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	ctx := context.Background()
	hub.SyncCamera(CameraSpec{
		ID:            "cam-snap",
		Name:          "Front",
		Slug:          "front",
		Mode:          ModeWatchOnly,
		MainStreamURL: "mock://synthetic",
		SnapshotURL:   srv.URL + "/snap.jpg",
		Username:      "admin",
		Password:      "secret",
	})

	// Launch 8 concurrent snapshot requests -> must coalesce into 1 authenticated upstream fetch!
	const callers = 8
	var wg sync.WaitGroup
	errs := make(chan error, callers)
	for range callers {
		wg.Go(func() {
			data, capErr := hub.CaptureSnapshot(ctx, "cam-snap", false)
			if capErr != nil {
				errs <- capErr
				return
			}
			if !bytes.Equal(data, sampleJPEG) {
				errs <- ErrStreamUnavailable
			}
		})
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatalf("concurrent CaptureSnapshot error: %v", e)
	}
	if got := authCalls.Load(); got != 1 {
		t.Fatalf("expected 1 coalesced upstream fetch, got %d", got)
	}

	// Second call within TTL hits cache without calling upstream.
	if _, err := hub.CaptureSnapshot(ctx, "cam-snap", false); err != nil {
		t.Fatalf("cached CaptureSnapshot: %v", err)
	}
	if got := authCalls.Load(); got != 1 {
		t.Fatalf("expected cache hit (1 call), got %d", got)
	}

	// forceFresh bypasses TTL cache and reuses cached Digest nonce (no extra 401 challenge).
	if _, err := hub.CaptureSnapshot(ctx, "cam-snap", true); err != nil {
		t.Fatalf("forceFresh CaptureSnapshot: %v", err)
	}
	if got := authCalls.Load(); got != 2 {
		t.Fatalf("expected 2 upstream fetches after forceFresh, got %d", got)
	}
	if got := challengeCalls.Load(); got != 1 {
		t.Fatalf("expected 1 Digest 401 challenge (nonce reused), got %d", got)
	}
}

func TestSnapshotMockAndFallbackValidJPEG(t *testing.T) {
	hub, err := NewHub(nil, HubOptions{
		RecordingsDir: t.TempDir(),
		FFmpegBinary:  "nonexistent-ffmpeg-binary-for-test",
	})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}

	hub.SyncCamera(CameraSpec{
		ID:            "cam-mock",
		Name:          "Mock Cam",
		Slug:          "mock-cam",
		Mode:          ModeWatchOnly,
		MainStreamURL: "mock://synthetic",
	})
	hub.SyncCamera(CameraSpec{
		ID:            "cam-fallback",
		Name:          "Offline Cam",
		Slug:          "offline-cam",
		Mode:          ModeWatchOnly,
		MainStreamURL: "rtsp://127.0.0.1:1/never",
	})

	for _, id := range []string{"cam-mock", "cam-fallback"} {
		data, err := hub.CaptureSnapshot(context.Background(), id, true)
		if err != nil {
			t.Fatalf("CaptureSnapshot(%s): %v", id, err)
		}
		img, err := jpeg.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("jpeg.Decode(%s): %v", id, err)
		}
		if img.Bounds().Dx() != 320 || img.Bounds().Dy() != 180 {
			t.Errorf("%s snapshot bounds = %v, want 320x180", id, img.Bounds())
		}
	}
}

func TestSnapshotFirstCallerCancelDoesNotFailWaiter(t *testing.T) {
	sampleJPEG, err := renderDiagnosticJPEG("shared", false)
	if err != nil {
		t.Fatalf("renderDiagnosticJPEG: %v", err)
	}

	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		select {
		case <-started:
		default:
			close(started)
		}
		<-release
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(sampleJPEG)
	}))
	defer srv.Close()

	hub, err := NewHub(nil, HubOptions{RecordingsDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	hub.SyncCamera(CameraSpec{
		ID:            "cam-shared",
		Name:          "Shared",
		Slug:          "shared",
		Mode:          ModeWatchOnly,
		MainStreamURL: "mock://synthetic",
		SnapshotURL:   srv.URL + "/snap.jpg?q=1#frag",
	})

	ctx1, cancel1 := context.WithCancel(t.Context())
	err1Ch := make(chan error, 1)
	go func() {
		_, e := hub.CaptureSnapshot(ctx1, "cam-shared", true)
		err1Ch <- e
	}()
	<-started

	res2Ch := make(chan []byte, 1)
	err2Ch := make(chan error, 1)
	go func() {
		data, e := hub.CaptureSnapshot(t.Context(), "cam-shared", false)
		res2Ch <- data
		err2Ch <- e
	}()
	time.Sleep(25 * time.Millisecond)

	// Cancel first caller mid-flight; second coalesced waiter must still succeed.
	cancel1()
	if err := <-err1Ch; err == nil {
		t.Errorf("expected first canceled caller to get context error")
	}

	close(release)
	if err := <-err2Ch; err != nil {
		t.Fatalf("second coalesced caller failed after first canceled: %v", err)
	}
	if !bytes.Equal(<-res2Ch, sampleJPEG) {
		t.Errorf("second coalesced caller received wrong snapshot bytes")
	}
}

func TestSnapshotWatchOnlyRTSPWakeAndDirectFallback(t *testing.T) {
	tmpDir := t.TempDir()
	pipeJPEG, err := renderDiagnosticJPEG("from-keyframe-pipe", true)
	if err != nil {
		t.Fatalf("render pipeJPEG: %v", err)
	}
	directJPEG, err := renderDiagnosticJPEG("from-direct-rtsp", false)
	if err != nil {
		t.Fatalf("render directJPEG: %v", err)
	}
	pipePath := filepath.Join(tmpDir, "pipe.jpg")
	directPath := filepath.Join(tmpDir, "direct.jpg")
	argsLogPath := filepath.Join(tmpDir, "ffmpeg_args.log")
	if err := os.WriteFile(pipePath, pipeJPEG, 0o600); err != nil {
		t.Fatalf("write pipeJPEG: %v", err)
	}
	if err := os.WriteFile(directPath, directJPEG, 0o600); err != nil {
		t.Fatalf("write directJPEG: %v", err)
	}

	fakeFFmpeg := filepath.Join(tmpDir, "fake-ffmpeg.sh")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "` + argsLogPath + `"
case "$*" in
  *"-i pipe:0"*)
    input_bytes=$(wc -c)
    if [ "$input_bytes" -gt 0 ]; then
      cat "` + pipePath + `"
      exit 0
    fi
    exit 1
    ;;
  *"-rtsp_transport tcp"*)
    cat "` + directPath + `"
    exit 0
    ;;
esac
exit 1
`
	if err := os.WriteFile(fakeFFmpeg, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}

	t.Run("wakes idle watch_only RTSP camera on CaptureSnapshot and stops after idle timeout", func(t *testing.T) {
		camSrv, err := rtsp.NewTestServer(rtsp.TestServerOptions{
			FPS:        25,
			GOPSize:    5,
			StreamPath: "garage",
		})
		if err != nil {
			t.Fatalf("NewTestServer: %v", err)
		}
		defer func() { _ = camSrv.Close() }()

		hub, err := NewHub(nil, HubOptions{
			RecordingsDir:    t.TempDir(),
			FFmpegBinary:     fakeFFmpeg,
			WatchIdleTimeout: 120 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewHub: %v", err)
		}
		ctx := t.Context()
		if err := hub.Start(ctx); err != nil {
			t.Fatalf("hub.Start: %v", err)
		}
		defer func() { _ = hub.Close() }()

		hub.SyncCamera(CameraSpec{
			ID:            "cam-garage",
			Name:          "Garage",
			Slug:          "garage",
			Mode:          ModeWatchOnly,
			MainStreamURL: camSrv.URL(),
			RTSPTransport: "tcp",
		})

		if st := hub.Stats("cam-garage"); st.State != "offline" {
			t.Fatalf("initial watch_only state = %q, want offline", st.State)
		}

		snap, err := hub.CaptureSnapshot(ctx, "cam-garage", true)
		if err != nil {
			t.Fatalf("CaptureSnapshot: %v", err)
		}
		if !bytes.Equal(snap, pipeJPEG) {
			t.Fatalf("expected live keyframe pipe JPEG (%d bytes), got %d bytes", len(pipeJPEG), len(snap))
		}

		// After WatchIdleTimeout with no further viewers/polls, pipeline must stop cleanly.
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if st := hub.Stats("cam-garage"); st.State == "offline" {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("watch_only camera did not return to offline after snapshot idle timeout; state=%q", hub.Stats("cam-garage").State)
	})

	t.Run("falls back to direct single-frame RTSP ffmpeg grab when keyframe buffer is empty", func(t *testing.T) {
		mgr := newSnapshotManager(time.Second, fakeFFmpeg, nil)
		spec := CameraSpec{
			ID:            "cam-direct",
			Name:          "Direct RTSP",
			Slug:          "direct-rtsp",
			Mode:          ModeWatchOnly,
			MainStreamURL: "rtsp://127.0.0.1:554/stream1",
			Username:      "camuser",
			Password:      "campass",
		}
		snap, err := mgr.capture(t.Context(), spec, true, func() []byte { return nil })
		if err != nil {
			t.Fatalf("capture direct fallback: %v", err)
		}
		if !bytes.Equal(snap, directJPEG) {
			t.Fatalf("expected direct RTSP fallback JPEG (%d bytes), got %d bytes", len(directJPEG), len(snap))
		}
		logged, err := os.ReadFile(argsLogPath)
		if err != nil {
			t.Fatalf("read args log: %v", err)
		}
		if !strings.Contains(string(logged), "-timeout 4000000 -rtsp_transport tcp -i rtsp://camuser:campass@127.0.0.1:554/stream1") {
			t.Errorf("expected -timeout 4000000 and authenticated RTSP URL in direct ffmpeg fallback args, got:\n%s", string(logged))
		}

		// Verify UDP transport preference is honored rather than hardcoded to tcp.
		specUDP := spec
		specUDP.ID = "cam-direct-udp"
		specUDP.RTSPTransport = "udp"
		_, _ = mgr.capture(t.Context(), specUDP, true, func() []byte { return nil })
		logged2, err := os.ReadFile(argsLogPath)
		if err != nil {
			t.Fatalf("read args log udp: %v", err)
		}
		if !strings.Contains(string(logged2), "-timeout 4000000 -rtsp_transport udp -i rtsp://camuser:campass@127.0.0.1:554/stream1") {
			t.Errorf("expected -timeout 4000000 -rtsp_transport udp in snapshot args, got:\n%s", string(logged2))
		}
	})
}
