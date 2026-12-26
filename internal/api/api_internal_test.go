package api

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ghoti-cat/owl/internal/config"
	"github.com/ghoti-cat/owl/internal/store"
)

func TestAttachStreamProbeInfoParallel(t *testing.T) {
	srv := &Server{
		cfg:    config.Default(),
		logger: slog.Default(),
	}

	// 1. Both mock:// main and sub streams populate concurrently.
	var res cameraProbeResult
	srv.attachStreamProbeInfo(context.Background(), &res, "mock://main-cam", "mock://sub-cam", "", "")
	if res.MainStreamInfo == nil || res.SubStreamInfo == nil {
		t.Fatalf("expected both MainStreamInfo and SubStreamInfo to be populated, got main=%v sub=%v warnings=%v",
			res.MainStreamInfo, res.SubStreamInfo, res.Warnings)
	}

	// 2. Prove main and sub probes execute concurrently using a rendezvous barrier:
	// neither listener closes its accepted socket until BOTH listeners have received
	// a connection. Sequential execution would block until context cancellation.
	lnMain, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen main: %v", err)
	}
	defer func() { _ = lnMain.Close() }()

	lnSub, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen sub: %v", err)
	}
	defer func() { _ = lnSub.Close() }()

	mainAccepted := make(chan struct{})
	subAccepted := make(chan struct{})
	release := make(chan struct{})

	acceptOne := func(ln net.Listener, ready chan<- struct{}) {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		close(ready)
		<-release
		_ = conn.Close()
	}
	go acceptOne(lnMain, mainAccepted)
	go acceptOne(lnSub, subAccepted)

	go func() {
		<-mainAccepted
		<-subAccepted
		close(release)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	var parallelRes cameraProbeResult
	srv.attachStreamProbeInfo(
		ctx,
		&parallelRes,
		"rtsp://"+lnMain.Addr().String()+"/main",
		"rtsp://"+lnSub.Addr().String()+"/sub",
		"",
		"",
	)

	select {
	case <-release:
	default:
		t.Fatal("expected main and sub probes to connect concurrently before release")
	}
	if len(parallelRes.Warnings) != 2 {
		t.Fatalf("expected 2 warnings (main then sub), got %v", parallelRes.Warnings)
	}
	if !strings.HasPrefix(parallelRes.Warnings[0], "Main stream format probe failed:") ||
		!strings.HasPrefix(parallelRes.Warnings[1], "Sub stream format probe failed:") {
		t.Fatalf("expected deterministic main-then-sub warning order, got %v", parallelRes.Warnings)
	}
}

func TestWriteEventSnapshotFileAtomic(t *testing.T) {
	snapRoot := t.TempDir()
	cfg := config.Default()
	cfg.Storage.SnapshotsDir = snapRoot
	srv := &Server{
		cfg:    cfg,
		logger: slog.Default(),
	}

	payload := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0xff, 0xd9}
	gotPath := srv.writeEventSnapshotFile("cam-1", "evt-1", payload)
	wantPath := filepath.Join(snapRoot, "cam-1", "evt-1.jpg")
	if gotPath != wantPath {
		t.Fatalf("writeEventSnapshotFile path = %q, want %q", gotPath, wantPath)
	}
	data, err := os.ReadFile(gotPath)
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	if !bytes.Equal(data, payload) {
		t.Fatalf("snapshot bytes mismatch: got %x want %x", data, payload)
	}
	entries, err := os.ReadDir(filepath.Join(snapRoot, "cam-1"))
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "evt-1.jpg" {
		t.Fatalf("expected no leftover temp files, got %v", entries)
	}
}

func TestApplyStoredProbeCredentialsPreservesSubStreamURL(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "owl.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	cam, err := st.CreateCamera(ctx, store.CameraInput{
		Name:          "Dual RTSP Cam",
		Protocol:      store.ProtocolRTSP,
		Mode:          store.ModeDisabled,
		MainStreamURL: "rtsp://camuser:MainSecret1@192.0.2.50:554/stream1",
		SubStreamURL:  "rtsp://camuser:SubSecret2@192.0.2.50:554/stream2",
	})
	if err != nil {
		t.Fatalf("create camera: %v", err)
	}

	srv := &Server{
		cfg:    config.Default(),
		store:  st,
		logger: slog.Default(),
	}
	req := cameraProbeRequest{
		CameraID:      cam.ID,
		Protocol:      store.ProtocolRTSP,
		MainStreamURL: "rtsp://camuser:xxxxx@192.0.2.50:554/stream1",
		SubStreamURL:  "rtsp://camuser:xxxxx@192.0.2.50:554/stream2",
	}
	if err := srv.applyStoredProbeCredentials(ctx, &req); err != nil {
		t.Fatalf("applyStoredProbeCredentials: %v", err)
	}
	if req.MainStreamURL != "rtsp://camuser:MainSecret1@192.0.2.50:554/stream1" {
		t.Fatalf("restored MainStreamURL = %q", req.MainStreamURL)
	}
	if req.SubStreamURL != "rtsp://camuser:SubSecret2@192.0.2.50:554/stream2" {
		t.Fatalf("restored SubStreamURL = %q", req.SubStreamURL)
	}
}

func TestSanitizeONVIFEventTime(t *testing.T) {
	now := time.Date(2026, 12, 10, 21, 0, 0, 0, time.UTC)

	cases := []struct {
		name string
		in   time.Time
		want time.Time
	}{
		{
			name: "within 5 minute window preserved",
			in:   now.Add(-90 * time.Second),
			want: now.Add(-90 * time.Second),
		},
		{
			name: "zero timestamp clamped to now",
			in:   time.Time{},
			want: now,
		},
		{
			name: "1970 offline camera timestamp clamped to now",
			in:   time.Date(1970, 1, 1, 0, 5, 0, 0, time.UTC),
			want: now,
		},
		{
			name: "wrong timezone +8h timestamp clamped to now",
			in:   now.Add(8 * time.Hour),
			want: now,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := sanitizeONVIFEventTime(tc.in, now); !got.Equal(tc.want) {
				t.Fatalf("sanitizeONVIFEventTime(%v) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestBuildCameraInputAndUpdateProtocolDefaults(t *testing.T) {
	in := buildCameraInput(cameraCreateRequest{
		Name:          "Garage Tapo",
		Protocol:      store.ProtocolTapo,
		MainStreamURL: "rtsp://localuser:LocalPass9@192.0.2.88:554/stream1",
	})
	if in.Host != "192.0.2.88" || in.Username != "localuser" || in.Password != "LocalPass9" {
		t.Fatalf("unexpected extracted credentials/host: host=%q user=%q pass=%q", in.Host, in.Username, in.Password)
	}
	if in.ONVIFPort != 2020 || in.TapoPort != 443 {
		t.Fatalf("unexpected tapo ports: onvif=%d tapo=%d", in.ONVIFPort, in.TapoPort)
	}
	if in.SubStreamURL != "rtsp://localuser:LocalPass9@192.0.2.88:554/stream2" {
		t.Fatalf("unexpected derived sub stream: %q", in.SubStreamURL)
	}

	existing := store.Camera{
		ID:            "cam-1",
		Name:          "Porch",
		Protocol:      store.ProtocolRTSP,
		ONVIFPort:     80,
		MainStreamURL: "rtsp://camadmin:Secret88@192.0.2.99:554/stream1",
	}
	tapoProto := store.ProtocolTapo
	upd := buildCameraUpdate(existing, cameraUpdateRequest{
		Protocol: &tapoProto,
	})
	if upd.Host == nil || *upd.Host != "192.0.2.99" {
		t.Fatalf("expected extracted host 192.0.2.99, got %v", upd.Host)
	}
	if upd.Username == nil || *upd.Username != "camadmin" {
		t.Fatalf("expected extracted username camadmin, got %v", upd.Username)
	}
	if upd.Password == nil || *upd.Password != "Secret88" {
		t.Fatalf("expected extracted password, got %v", upd.Password)
	}
	if upd.ONVIFPort == nil || *upd.ONVIFPort != 2020 {
		t.Fatalf("expected default Tapo ONVIF port 2020, got %v", upd.ONVIFPort)
	}
	if upd.SubStreamURL == nil || *upd.SubStreamURL != "rtsp://camadmin:Secret88@192.0.2.99:554/stream2" {
		t.Fatalf("expected derived Tapo sub stream, got %v", upd.SubStreamURL)
	}
}
