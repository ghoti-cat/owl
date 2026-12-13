package detector

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ghoti-cat/owl/internal/procutil"
)

func makeSyntheticJPEG(t *testing.T, w, h int, bg color.RGBA, rect *image.Rectangle, rectColor color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, bg)
		}
	}
	if rect != nil {
		for y := max(rect.Min.Y, 0); y < min(rect.Max.Y, h); y++ {
			for x := max(rect.Min.X, 0); x < min(rect.Max.X, w); x++ {
				img.SetRGBA(x, y, rectColor)
			}
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("encode synthetic jpeg: %v", err)
	}
	return buf.Bytes()
}

func TestMotionGateStaticVsMoving(t *testing.T) {
	t.Parallel()

	gate := NewMotionGate()
	staticFrame := makeSyntheticJPEG(t, 320, 180, color.RGBA{R: 40, G: 40, B: 40, A: 255}, nil, color.RGBA{})
	movingRect := image.Rect(40, 30, 160, 130)
	movingFrame := makeSyntheticJPEG(t, 320, 180, color.RGBA{R: 40, G: 40, B: 40, A: 255}, &movingRect, color.RGBA{R: 230, G: 230, B: 230, A: 255})

	// First frame establishes baseline without triggering.
	moved, ratio, err := gate.EvaluateJPEG("cam-1", staticFrame)
	if err != nil {
		t.Fatalf("EvaluateJPEG baseline: %v", err)
	}
	if moved || ratio != 0 {
		t.Fatalf("baseline frame: moved=%v ratio=%f, want false/0", moved, ratio)
	}

	// Second identical static frame must not trigger.
	moved, ratio, err = gate.EvaluateJPEG("cam-1", staticFrame)
	if err != nil {
		t.Fatalf("EvaluateJPEG static: %v", err)
	}
	if moved || ratio > 0.001 {
		t.Fatalf("static frame: moved=%v ratio=%f, want false/~0", moved, ratio)
	}

	// Large bright moving object must trigger motion gate.
	moved, ratio, err = gate.EvaluateJPEG("cam-1", movingFrame)
	if err != nil {
		t.Fatalf("EvaluateJPEG moving: %v", err)
	}
	if !moved || ratio < motionChangedRatio {
		t.Fatalf("moving frame: moved=%v ratio=%f, want true and >= %f", moved, ratio, motionChangedRatio)
	}

	// Resetting clears camera background so next frame behaves as baseline again.
	gate.Reset("cam-1")
	moved, ratio, err = gate.EvaluateJPEG("cam-1", movingFrame)
	if err != nil {
		t.Fatalf("EvaluateJPEG post-reset: %v", err)
	}
	if moved || ratio != 0 {
		t.Fatalf("post-reset frame: moved=%v ratio=%f, want false/0", moved, ratio)
	}
}

func TestAnnotateJPEGDrawsBoxesAndPills(t *testing.T) {
	t.Parallel()

	raw := makeSyntheticJPEG(t, 640, 360, color.RGBA{R: 20, G: 24, B: 28, A: 255}, nil, color.RGBA{})

	// Empty detections preserves input unchanged.
	unchanged, err := AnnotateJPEG(raw, nil)
	if err != nil {
		t.Fatalf("AnnotateJPEG empty: %v", err)
	}
	if !bytes.Equal(unchanged, raw) {
		t.Fatal("expected unchanged JPEG bytes when detections slice is empty")
	}

	dets := []Detection{
		{Label: "person", Confidence: 0.92, Box: [4]float64{0.10, 0.20, 0.40, 0.80}},
		{Label: "cat", Confidence: 0.88, Box: [4]float64{0.50, 0.25, 0.72, 0.65}},
		{Label: "car", Confidence: 0.81, Box: [4]float64{0.75, 0.30, 0.95, 0.70}},
	}

	annotated, err := AnnotateJPEG(raw, dets)
	if err != nil {
		t.Fatalf("AnnotateJPEG: %v", err)
	}
	if bytes.Equal(annotated, raw) {
		t.Fatal("expected annotated JPEG to differ from raw JPEG")
	}

	decoded, err := jpeg.Decode(bytes.NewReader(annotated))
	if err != nil {
		t.Fatalf("decode annotated jpeg: %v", err)
	}
	if decoded.Bounds().Dx() != 640 || decoded.Bounds().Dy() != 360 {
		t.Fatalf("unexpected annotated dimensions: %v", decoded.Bounds())
	}

	// Verify teal border pixel on the person box (x=0.10*640=64, y=0.50*360=180).
	pr, pg, pb, _ := decoded.At(64, 180).RGBA()
	if (pg>>8) < 120 || (pb>>8) < 100 || (pr>>8) > 80 {
		t.Fatalf("person box border not teal-colored at (64,180): rgb=(%d,%d,%d)", pr>>8, pg>>8, pb>>8)
	}

	// Verify amber border pixel on the cat box (x=0.50*640=320, y=0.45*360=162).
	cr, cg, cb, _ := decoded.At(320, 162).RGBA()
	if (cr>>8) < 180 || (cg>>8) < 110 || (cb>>8) > 80 {
		t.Fatalf("cat box border not amber-colored at (320,162): rgb=(%d,%d,%d)", cr>>8, cg>>8, cb>>8)
	}

	// Verify sky-blue border pixel on the car box (x=0.75*640=480, y=0.50*360=180).
	vr, vg, vb, _ := decoded.At(480, 180).RGBA()
	if (vb>>8) < 180 || (vg>>8) < 140 || (vr>>8) > 120 {
		t.Fatalf("car box border not sky-blue at (480,180): rgb=(%d,%d,%d)", vr>>8, vg>>8, vb>>8)
	}
}

func TestServiceRemoteClientMotionGateAndCooldown(t *testing.T) {
	t.Parallel()

	var detectCalls atomic.Int32
	var respMu sync.Mutex
	currentDets := []Detection{
		{Label: "person", Confidence: 0.92, Box: [4]float64{0.1, 0.1, 0.5, 0.9}},
		{Label: "chair", Confidence: 0.95, Box: [4]float64{0.6, 0.4, 0.8, 0.8}}, // filtered out by Labels allowlist
		{Label: "cat", Confidence: 0.30, Box: [4]float64{0.2, 0.5, 0.4, 0.8}},   // filtered out by MinConfidence
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/healthz":
			_ = json.NewEncoder(w).Encode(healthResponse{
				Ready:        true,
				Engine:       "openvino",
				ActiveDevice: "GPU",
				DeviceName:   "Intel(R) HD Graphics 630 (iGPU)",
				ModelPath:    "/var/lib/owl/models/yolov8n.onnx",
			})
		case "/detect":
			detectCalls.Add(1)
			respMu.Lock()
			detsCopy := append([]Detection(nil), currentDets...)
			respMu.Unlock()
			_ = json.NewEncoder(w).Encode(detectResponse{
				Engine:       "openvino",
				ActiveDevice: "GPU",
				InferenceMS:  19.8,
				Detections:   detsCopy,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	staticFrame := makeSyntheticJPEG(t, 320, 180, color.RGBA{R: 35, G: 35, B: 35, A: 255}, nil, color.RGBA{})
	rect := image.Rect(60, 40, 200, 150)
	movingFrame := makeSyntheticJPEG(t, 320, 180, color.RGBA{R: 35, G: 35, B: 35, A: 255}, &rect, color.RGBA{R: 225, G: 225, B: 225, A: 255})

	var frameMu sync.Mutex
	activeFrame := staticFrame

	type emittedEvent struct {
		cameraID string
		primary  string
		summary  string
		jpegLen  int
		dets     []Detection
	}
	var eventsMu sync.Mutex
	var events []emittedEvent
	eventCh := make(chan emittedEvent, 8)

	fakeNow := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex

	svc := NewService(Options{
		Enabled:       true,
		Backend:       "remote",
		Endpoint:      srv.URL,
		SampleFPS:     10,
		MinConfidence: 0.50,
		MotionGated:   true,
		Labels:        []string{"person", "cat"},
		EventCooldown: 30 * time.Second,
		HTTPClient:    srv.Client(),
		FetchFrame: func(_ context.Context, _ string) ([]byte, error) {
			frameMu.Lock()
			defer frameMu.Unlock()
			return activeFrame, nil
		},
		OnDetection: func(cameraID, primaryLabel, summary string, annotatedJPEG []byte, dets []Detection) {
			ev := emittedEvent{
				cameraID: cameraID,
				primary:  primaryLabel,
				summary:  summary,
				jpegLen:  len(annotatedJPEG),
				dets:     dets,
			}
			eventsMu.Lock()
			events = append(events, ev)
			eventsMu.Unlock()
			eventCh <- ev
		},
	})
	svc.nowFn = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return fakeNow
	}

	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		if err := svc.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	st := svc.Status()
	if !st.Enabled || !st.Ready || st.Engine != "openvino" || st.ActiveDevice != "GPU" {
		t.Fatalf("unexpected status: %+v", st)
	}

	// Manually drive processCameraFrame to verify motion gating, filtering, and cooldown deterministically.
	ctx := context.Background()
	svc.processCameraFrame(ctx, "cam-front") // baseline static frame
	svc.processCameraFrame(ctx, "cam-front") // second static frame -> gated
	if got := detectCalls.Load(); got != 0 {
		t.Fatalf("expected 0 /detect calls on static frames, got %d", got)
	}

	// Hardware motion notification opens the gate immediately even on static frame.
	svc.NotifyCameraMotion("cam-front")
	svc.processCameraFrame(ctx, "cam-front")
	if got := detectCalls.Load(); got != 1 {
		t.Fatalf("expected 1 /detect call after NotifyCameraMotion, got %d", got)
	}
	ev1 := <-eventCh
	if ev1.cameraID != "cam-front" || ev1.primary != "person" || ev1.summary != "person (92%)" || len(ev1.dets) != 1 || ev1.jpegLen == 0 {
		t.Fatalf("unexpected first event: %+v", ev1)
	}

	// Immediate second frame with visual motion hits /detect, but cooldown suppresses duplicate "person".
	frameMu.Lock()
	activeFrame = movingFrame
	frameMu.Unlock()
	svc.processCameraFrame(ctx, "cam-front")
	if got := detectCalls.Load(); got != 2 {
		t.Fatalf("expected 2 /detect calls, got %d", got)
	}
	select {
	case dup := <-eventCh:
		t.Fatalf("expected cooldown to suppress duplicate person event, got %+v", dup)
	default:
	}

	// Different label ("cat") on same camera is not blocked by "person" cooldown.
	respMu.Lock()
	currentDets = []Detection{
		{Label: "cat", Confidence: 0.88, Box: [4]float64{0.2, 0.2, 0.6, 0.7}},
	}
	respMu.Unlock()
	svc.processCameraFrame(ctx, "cam-front")
	ev2 := <-eventCh
	if ev2.primary != "cat" || ev2.summary != "cat (88%)" {
		t.Fatalf("unexpected cat event: %+v", ev2)
	}

	// Advance clock past EventCooldown and verify "person" emits again.
	clockMu.Lock()
	fakeNow = fakeNow.Add(35 * time.Second)
	clockMu.Unlock()
	respMu.Lock()
	currentDets = []Detection{
		{Label: "person", Confidence: 0.91, Box: [4]float64{0.1, 0.1, 0.5, 0.9}},
	}
	respMu.Unlock()
	svc.NotifyCameraMotion("cam-front")
	svc.processCameraFrame(ctx, "cam-front")
	ev3 := <-eventCh
	if ev3.primary != "person" {
		t.Fatalf("expected person event after cooldown elapsed, got %+v", ev3)
	}

	// Also exercise SyncCamera background scheduling + clean shutdown.
	svc.SyncCamera("cam-live", true)
	svc.NotifyCameraMotion("cam-live")
	select {
	case evLive := <-eventCh:
		if evLive.cameraID != "cam-live" || evLive.primary != "person" {
			t.Fatalf("unexpected SyncCamera event: %+v", evLive)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for SyncCamera worker event")
	}
	svc.SyncCamera("cam-live", false)
}

func TestServiceManagedSubprocessLifecycle(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}

	scriptPath, err := filepath.Abs(filepath.Join("..", "..", "tools", "owl-detector", "owl_detector.py"))
	if err != nil {
		t.Fatalf("resolve script path: %v", err)
	}

	missingModel := filepath.Join(t.TempDir(), "missing-yolov8n.onnx")
	svc := NewService(Options{
		Enabled:      true,
		Backend:      "managed",
		PythonBinary: "python3",
		ScriptPath:   scriptPath,
		ModelPath:    missingModel,
		CacheDir:     t.TempDir(),
		Device:       "CPU",
	})

	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("Start managed service: %v", err)
	}
	defer func() {
		if closeErr := svc.Close(); closeErr != nil {
			t.Errorf("Close managed service: %v", closeErr)
		}
	}()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st := svc.Status()
		if strings.Contains(st.LastError, "model file not found") {
			if st.Ready {
				t.Fatalf("expected Ready=false for missing model, got %+v", st)
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for managed worker /healthz; last status: %+v", svc.Status())
}

func TestNormalizeSampleFPSAndStderrRingBuffer(t *testing.T) {
	t.Parallel()

	if got := normalizeOptions(Options{SampleFPS: 15}).SampleFPS; got != 15 {
		t.Fatalf("SampleFPS(15) = %d, want 15", got)
	}
	if got := normalizeOptions(Options{SampleFPS: 25}).SampleFPS; got != 15 {
		t.Fatalf("SampleFPS(25) = %d, want 15", got)
	}

	ring := procutil.NewTailBuffer(8)
	_, _ = ring.Write([]byte("12345"))
	if got := ring.String(); got != "12345" {
		t.Fatalf("ring after 5 bytes = %q, want 12345", got)
	}
	_, _ = ring.Write([]byte("67890"))
	if got := ring.String(); got != "34567890" {
		t.Fatalf("ring after wrap = %q, want 34567890", got)
	}
	_, _ = ring.Write([]byte("abcdefghijkl"))
	if got := ring.String(); got != "efghijkl" {
		t.Fatalf("ring after oversized write = %q, want efghijkl", got)
	}
}

func TestServiceManagedStderrCaptureAndUnixGracefulCancel(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}

	t.Run("captures stderr on unexpected worker exit", func(t *testing.T) {
		t.Parallel()

		badScript := filepath.Join(t.TempDir(), "fail_worker.py")
		if err := os.WriteFile(badScript, []byte("import sys\nsys.stderr.write('boom: missing openvino runtime\\n')\nsys.exit(2)\n"), 0o600); err != nil {
			t.Fatalf("write failing script: %v", err)
		}

		svc := NewService(Options{
			Enabled:      true,
			Backend:      "managed",
			PythonBinary: "python3",
			ScriptPath:   badScript,
		})
		if err := svc.Start(context.Background()); err != nil {
			t.Fatalf("Start: %v", err)
		}
		defer func() { _ = svc.Close() }()

		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if lastErr := svc.Status().LastError; strings.Contains(lastErr, "boom: missing openvino runtime") {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("expected stderr traceback in LastError, got %q", svc.Status().LastError)
	})

	t.Run("context cancel sends SIGTERM and unlinks unix socket", func(t *testing.T) {
		t.Parallel()

		scriptPath, err := filepath.Abs(filepath.Join("..", "..", "tools", "owl-detector", "owl_detector.py"))
		if err != nil {
			t.Fatalf("resolve script path: %v", err)
		}

		sockPath := filepath.Join(t.TempDir(), "det.sock")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		svc := NewService(Options{
			Enabled:      true,
			Backend:      "managed",
			PythonBinary: "python3",
			ScriptPath:   scriptPath,
			Endpoint:     "unix://" + sockPath,
			ModelPath:    filepath.Join(t.TempDir(), "missing.onnx"),
			CacheDir:     t.TempDir(),
			Device:       "CPU",
		})
		if err := svc.Start(ctx); err != nil {
			t.Fatalf("Start: %v", err)
		}
		defer func() { _ = svc.Close() }()

		// Wait until worker binds the Unix socket and answers /healthz.
		deadline := time.Now().Add(5 * time.Second)
		readyObserved := false
		for time.Now().Before(deadline) {
			if strings.Contains(svc.Status().LastError, "model file not found") {
				readyObserved = true
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if !readyObserved {
			t.Fatalf("worker did not come up on unix socket; status=%+v", svc.Status())
		}

		// Cancel parent context without calling Close() yet: cmd.Cancel must send SIGTERM
		// so owl_detector.py cleanly removes sockPath in its finally block.
		cancel()

		unlinkDeadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(unlinkDeadline) {
			if _, statErr := os.Stat(sockPath); os.IsNotExist(statErr) {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("expected unix socket %s to be unlinked after SIGTERM on context cancel", sockPath)
	})
}

func TestServicePerCameraConfigOverrides(t *testing.T) {
	t.Parallel()

	var minConfMu sync.Mutex
	var recordedMinConfs []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/healthz":
			_ = json.NewEncoder(w).Encode(healthResponse{
				Ready:        true,
				Engine:       "onnxruntime",
				ActiveDevice: "CPU",
			})
		case "/detect":
			minConfMu.Lock()
			recordedMinConfs = append(recordedMinConfs, r.URL.Query().Get("min_conf"))
			minConfMu.Unlock()
			_ = json.NewEncoder(w).Encode(detectResponse{
				Engine:       "onnxruntime",
				ActiveDevice: "CPU",
				InferenceMS:  8.5,
				Detections: []Detection{
					{Label: "person", Confidence: 0.85, Box: [4]float64{0.1, 0.1, 0.4, 0.8}},
					{Label: "cat", Confidence: 0.72, Box: [4]float64{0.4, 0.4, 0.6, 0.7}},
					{Label: "car", Confidence: 0.55, Box: [4]float64{0.5, 0.2, 0.9, 0.8}},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	frame := makeSyntheticJPEG(t, 320, 180, color.RGBA{R: 50, G: 50, B: 50, A: 255}, nil, color.RGBA{})

	type emitted struct {
		cameraID string
		primary  string
		labels   []string
	}
	eventCh := make(chan emitted, 8)

	svc := NewService(Options{
		Enabled:       true,
		Backend:       "remote",
		Endpoint:      srv.URL,
		SampleFPS:     1,
		MinConfidence: 0.50,
		MotionGated:   false,
		Labels:        []string{"person", "car"},
		EventCooldown: 1 * time.Millisecond,
		HTTPClient:    srv.Client(),
		FetchFrame: func(_ context.Context, _ string) ([]byte, error) {
			return frame, nil
		},
		OnDetection: func(cameraID, primaryLabel, _ string, _ []byte, dets []Detection) {
			labels := make([]string, 0, len(dets))
			for _, d := range dets {
				labels = append(labels, d.Label)
			}
			eventCh <- emitted{cameraID: cameraID, primary: primaryLabel, labels: labels}
		},
	})

	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = svc.Close() }()

	// Register per-camera overrides without relying on background ticker timing by invoking processCameraFrame directly.
	svc.SyncCameraConfig("cam-strict", CameraConfig{
		Enabled:       true,
		MinConfidence: 0.80,
		Labels:        []string{"person"},
	})
	svc.SyncCameraConfig("cam-pets", CameraConfig{
		Enabled:       true,
		MinConfidence: 0.65,
		Labels:        []string{"Cat"},
	})
	svc.SyncCamera("cam-global", true)

	// SampleFPS=1 gives 1s before the first background tick, so direct calls run deterministically.
	ctx := context.Background()

	directDets, err := svc.Detect(ctx, frame)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if len(directDets) != 3 {
		t.Fatalf("Detect returned %d raw detections, want 3", len(directDets))
	}

	svc.processCameraFrame(ctx, "cam-strict")
	evStrict := <-eventCh
	if evStrict.cameraID != "cam-strict" || evStrict.primary != "person" || len(evStrict.labels) != 1 || evStrict.labels[0] != "person" {
		t.Fatalf("cam-strict event = %+v, want [person]", evStrict)
	}

	svc.processCameraFrame(ctx, "cam-pets")
	evPets := <-eventCh
	if evPets.cameraID != "cam-pets" || evPets.primary != "cat" || len(evPets.labels) != 1 || evPets.labels[0] != "cat" {
		t.Fatalf("cam-pets event = %+v, want [cat]", evPets)
	}

	svc.processCameraFrame(ctx, "cam-global")
	evGlobal := <-eventCh
	if evGlobal.cameraID != "cam-global" || evGlobal.primary != "person" || len(evGlobal.labels) != 2 || evGlobal.labels[0] != "person" || evGlobal.labels[1] != "car" {
		t.Fatalf("cam-global event = %+v, want [person car]", evGlobal)
	}

	// Raise cam-strict MinConfidence above 0.85 -> no detection should pass filter.
	svc.SyncCameraConfig("cam-strict", CameraConfig{
		Enabled:       true,
		MinConfidence: 0.90,
		Labels:        []string{"person"},
	})
	time.Sleep(5 * time.Millisecond)
	svc.processCameraFrame(ctx, "cam-strict")
	select {
	case unexpected := <-eventCh:
		t.Fatalf("expected cam-strict with MinConfidence=0.90 to filter out 0.85 person, got %+v", unexpected)
	default:
	}

	minConfMu.Lock()
	gotConfs := append([]string(nil), recordedMinConfs...)
	minConfMu.Unlock()

	wantConfs := []string{"0.5", "0.8", "0.65", "0.5", "0.9"}
	if len(gotConfs) < len(wantConfs) {
		t.Fatalf("recorded min_conf queries = %v, want prefix %v", gotConfs, wantConfs)
	}
	for i, want := range wantConfs {
		if gotConfs[i] != want {
			t.Errorf("detect[%d] min_conf = %q, want %q (all=%v)", i, gotConfs[i], want, gotConfs)
		}
	}
}
