package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/mpeg4audio"
	mfmp4 "github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
	"github.com/pion/rtp"

	"github.com/ghoti-cat/owl/internal/media/fmp4"
	"github.com/ghoti-cat/owl/internal/media/rtsp"
)

type memoryCatalog struct {
	mu        sync.Mutex
	started   []SegmentRecord
	completed []SegmentRecord
	ctxErrs   []error
}

func (c *memoryCatalog) OnSegmentStarted(_ context.Context, seg SegmentRecord) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.started = append(c.started, seg)
	return nil
}

func (c *memoryCatalog) OnSegmentCompleted(ctx context.Context, seg SegmentRecord) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ctxErrs = append(c.ctxErrs, ctx.Err())
	c.completed = append(c.completed, seg)
	return nil
}

func (c *memoryCatalog) counts() (started, completed int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.started), len(c.completed)
}

func (c *memoryCatalog) completedCopy() []SegmentRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]SegmentRecord, len(c.completed))
	copy(out, c.completed)
	return out
}

func TestHubRTSPIngestLiveFMP4AndRelay(t *testing.T) {
	camSrv, err := rtsp.NewTestServer(rtsp.TestServerOptions{
		FPS:        25,
		GOPSize:    5,
		FragmentFU: true,
		Username:   "cam",
		Password:   "pass",
		UseDigest:  true,
		StreamPath: "live",
	})
	if err != nil {
		t.Fatalf("NewTestServer: %v", err)
	}
	defer func() { _ = camSrv.Close() }()

	cat := &memoryCatalog{}
	hub, err := NewHub(cat, HubOptions{
		RecordingsDir:    t.TempDir(),
		SegmentDuration:  15 * time.Minute,
		RTSPRelayEnabled: true,
		RTSPListenAddr:   "127.0.0.1:0",
		RTSPAuthenticator: func(user, pass, path string) bool {
			return user == "viewer" && pass == "secret" && path == "lobby/main"
		},
	})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}

	ctx := t.Context()
	if err := hub.Start(ctx); err != nil {
		t.Fatalf("hub.Start: %v", err)
	}
	defer func() { _ = hub.Close() }()

	if hub.RTSPRelayAddr() == "" {
		t.Fatalf("expected non-empty RTSPRelayAddr")
	}

	hub.SyncCamera(CameraSpec{
		ID:            "cam-1",
		Name:          "Lobby",
		Slug:          "lobby",
		Mode:          ModeContinuous,
		MainStreamURL: camSrv.URL(),
		Username:      "cam",
		Password:      "pass",
		RTSPTransport: "tcp",
	})

	// Sub falls back to main when SubStreamURL is empty.
	mime, vCodec, _, err := hub.StreamCodecInfo("cam-1", "sub")
	if err != nil {
		t.Fatalf("StreamCodecInfo: %v", err)
	}
	if mime != "avc1.42E01E" || vCodec != "h264" {
		t.Errorf("StreamCodecInfo = (%q, %q), want (avc1.42E01E, h264)", mime, vCodec)
	}

	// StreamLiveFMP4 emits init segment + GOP burst + live fragments.
	var liveBuf bytes.Buffer
	streamCtx, streamCancel := context.WithCancel(ctx)
	flushes := 0
	err = hub.StreamLiveFMP4(streamCtx, "cam-1", "main", &liveBuf, func() {
		flushes++
		if flushes >= 4 {
			streamCancel()
		}
	})
	if err != nil {
		t.Fatalf("StreamLiveFMP4: %v", err)
	}
	boxes, err := fmp4.ParseBoxes(liveBuf.Bytes())
	if err != nil {
		t.Fatalf("ParseBoxes live stream: %v", err)
	}
	if len(boxes) < 4 || boxes[0].Type != "ftyp" || boxes[1].Type != "moov" || boxes[2].Type != "moof" || boxes[3].Type != "mdat" {
		t.Fatalf("unexpected live fMP4 boxes: %+v", boxes)
	}

	// Verify RTSP Relay Server fans out packets to downstream RTSP client.
	relayCtx, relayCancel := context.WithTimeout(ctx, 4*time.Second)
	defer relayCancel()
	downClient, err := rtsp.Dial(relayCtx, "rtsp://"+hub.RTSPRelayAddr()+"/lobby/main", rtsp.ClientOptions{
		Username: "viewer",
		Password: "secret",
	})
	if err != nil {
		t.Fatalf("relay Dial: %v", err)
	}
	defer func() { _ = downClient.Close() }()

	gotPackets := 0
	runCtx, runCancel := context.WithCancel(relayCtx)
	_ = downClient.Run(runCtx, func(_ uint8, _ rtsp.RTPPacket) {
		gotPackets++
		if gotPackets >= 3 {
			runCancel()
		}
	})
	if gotPackets < 3 {
		t.Fatalf("expected >=3 relayed RTP packets, got %d", gotPackets)
	}

	st := hub.Stats("cam-1")
	if st.Width != 320 || st.Height != 180 || st.VideoCodec != "h264" {
		t.Errorf("unexpected runtime stats: %+v", st)
	}
}

func TestHubWatchOnlyAndPrivacyMode(t *testing.T) {
	hub, err := NewHub(nil, HubOptions{
		RecordingsDir:    t.TempDir(),
		WatchIdleTimeout: 100 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	ctx := t.Context()
	if err := hub.Start(ctx); err != nil {
		t.Fatalf("hub.Start: %v", err)
	}
	defer func() { _ = hub.Close() }()

	spec := CameraSpec{
		ID:            "cam-watch",
		Name:          "Porch",
		Slug:          "porch",
		Mode:          ModeWatchOnly,
		MainStreamURL: "mock://synthetic?fps=20&gop=5",
	}
	hub.SyncCamera(spec)

	// Watch-only camera should start idle until requested.
	if st := hub.Stats("cam-watch"); st.State != "offline" {
		t.Errorf("initial watch_only state = %q, want offline", st.State)
	}

	// Requesting codec info wakes the on-demand stream.
	mime, _, _, err := hub.StreamCodecInfo("cam-watch", "main")
	if err != nil {
		t.Fatalf("StreamCodecInfo watch_only: %v", err)
	}
	if mime != "avc1.42E01E" {
		t.Errorf("mime = %q, want avc1.42E01E", mime)
	}

	// Enable privacy mode -> pauses stream and blocks live & snapshot access.
	spec.PrivacyActive = true
	hub.SyncCamera(spec)

	if st := hub.Stats("cam-watch"); st.State != "privacy" || !st.PrivacyActive {
		t.Errorf("privacy stats = %+v, want state=privacy PrivacyActive=true", st)
	}
	if _, _, _, err := hub.StreamCodecInfo("cam-watch", "main"); !errors.Is(err, ErrCameraPrivacy) {
		t.Errorf("StreamCodecInfo in privacy = %v, want ErrCameraPrivacy", err)
	}
	if _, err := hub.CaptureSnapshot(ctx, "cam-watch", true); !errors.Is(err, ErrCameraPrivacy) {
		t.Errorf("CaptureSnapshot in privacy = %v, want ErrCameraPrivacy", err)
	}

	// RemoveCamera unregisters the camera cleanly.
	hub.RemoveCamera("cam-watch")
	if _, _, _, err := hub.StreamCodecInfo("cam-watch", "main"); !errors.Is(err, ErrCameraNotFound) {
		t.Errorf("StreamCodecInfo after RemoveCamera = %v, want ErrCameraNotFound", err)
	}
}

func TestRetiredPipelineCannotRestart(t *testing.T) {
	for _, action := range []string{"privacy", "remove"} {
		t.Run(action, func(t *testing.T) {
			catalog := &memoryCatalog{}
			hub, err := NewHub(catalog, HubOptions{RecordingsDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			if err := hub.Start(t.Context()); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = hub.Close() }()

			spec := CameraSpec{ID: "porch", Mode: ModeContinuous, MainStreamURL: "mock://synthetic?fps=30"}
			hub.SyncCamera(spec)
			// Two viewers pause, one after lookup and one just before subscribing.
			old, root, err := hub.resolveStream(spec.ID, "main")
			if err != nil {
				t.Fatal(err)
			}
			old.claimPendingViewer()
			if err := old.waitReady(t.Context(), root, time.Second); err != nil {
				t.Fatal(err)
			}
			if action == "privacy" {
				private := spec
				private.PrivacyActive = true
				hub.SyncCamera(private)
			} else {
				hub.RemoveCamera(spec.ID)
			}
			if _, _, _, err := old.codecInfo(root); !errors.Is(err, ErrStreamUnavailable) {
				t.Fatalf("retired pipeline codecInfo returned %v", err)
			}
			if sub, _, _ := old.promotePendingToSubscriber(); sub != nil {
				t.Fatal("viewer joined a retired pipeline")
			}
			if starts, stops := catalog.counts(); starts != 1 || stops != 1 {
				t.Fatalf("recording starts=%d stops=%d after retirement", starts, stops)
			}

			hub.SyncCamera(spec)
			if _, video, _, err := hub.StreamCodecInfo(spec.ID, "main"); err != nil || video != "h264" {
				t.Fatalf("replacement stream codec=%q err=%v", video, err)
			}
		})
	}
}

func TestHubEventTriggeredRecording(t *testing.T) {
	cat := &memoryCatalog{}
	hub, err := NewHub(cat, HubOptions{
		RecordingsDir:   t.TempDir(),
		SegmentDuration: 15 * time.Minute,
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
		ID:            "cam-event",
		Name:          "Gate",
		Slug:          "gate",
		Mode:          ModeEvent,
		MainStreamURL: "mock://synthetic?fps=25&gop=5",
	})

	// Wait for stream to come online without recording yet.
	if _, _, _, err := hub.StreamCodecInfo("cam-event", "main"); err != nil {
		t.Fatalf("StreamCodecInfo: %v", err)
	}
	if started, _ := cat.counts(); started != 0 {
		t.Fatalf("event camera recorded before trigger: started=%d", started)
	}

	hub.TriggerEventRecording("cam-event", 250*time.Millisecond)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, completed := cat.counts(); completed >= 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	segs := cat.completedCopy()
	if len(segs) == 0 {
		t.Fatalf("expected event recording to complete after hold window")
	}
	if segs[0].Trigger != TriggerEvent {
		t.Errorf("segment trigger = %q, want %q", segs[0].Trigger, TriggerEvent)
	}
	data, err := os.ReadFile(segs[0].Path)
	if err != nil {
		t.Fatalf("read event segment: %v", err)
	}
	boxes, err := fmp4.ParseBoxes(data)
	if err != nil || len(boxes) < 4 {
		t.Fatalf("invalid event fmp4 boxes: err=%v boxes=%+v", err, boxes)
	}
}

func TestStreamPTSContinuityAcrossReconnect(t *testing.T) {
	recDir := t.TempDir()
	cat := &memoryCatalog{}
	rec := newSegmentRecorder(recDir, "cam-rec", 15*time.Minute, cat, nil)
	p := newStreamPipeline(streamConfig{
		cameraID: "cam-rec",
		slug:     "cam-rec",
		variant:  "main",
		mode:     ModeContinuous,
	}, nil, rec, func() (string, bool) {
		return TriggerContinuous, true
	}, nil)

	ctx := t.Context()
	makeAU := func(pts uint64, key bool) rtsp.AccessUnit {
		nalu := rtsp.SyntheticH264PSlice
		if key {
			nalu = rtsp.SyntheticH264IDR
		}
		avcc := binary.BigEndian.AppendUint32(nil, uint32(len(nalu)))
		avcc = append(avcc, nalu...)
		return rtsp.AccessUnit{
			PTS90k:     pts,
			DataAVCC:   avcc,
			IsKeyframe: key,
			Codec:      "h264",
			SPS:        rtsp.SyntheticH264SPS,
			PPS:        rtsp.SyntheticH264PPS,
			Width:      320,
			Height:     180,
		}
	}

	var liveFrags [][]byte
	// Session 1: PTS 0, 3000, 6000
	p.beginSession()
	for i, pts := range []uint64{0, 3000, 6000} {
		_, sample, meta, frags, _, ok := p.processAccessUnit(makeAU(pts, i == 0))
		if !ok {
			t.Fatalf("session 1 frame %d failed", i)
		}
		liveFrags = append(liveFrags, frags...)
		if err := rec.WriteSample(ctx, sample, p.initSeg, meta, TriggerContinuous); err != nil {
			t.Fatalf("WriteSample session 1: %v", err)
		}
	}
	if flushed := p.endSession(); len(flushed) > 0 {
		liveFrags = append(liveFrags, flushed)
	}

	if len(p.latestGOP) != 0 || len(p.latestKeyframe) != 0 {
		t.Fatal("disconnected session still has a playback burst")
	}

	// Simulated RTSP reconnect -> depacketizer resets PTS back to 0!
	p.beginSession()
	for i, pts := range []uint64{0, 3000, 6000} {
		_, sample, meta, frags, _, ok := p.processAccessUnit(makeAU(pts, i == 0))
		if !ok {
			t.Fatalf("session 2 frame %d failed", i)
		}
		liveFrags = append(liveFrags, frags...)
		if err := rec.WriteSample(ctx, sample, p.initSeg, meta, TriggerContinuous); err != nil {
			t.Fatalf("WriteSample session 2: %v", err)
		}
	}
	if flushed := p.endSession(); len(flushed) > 0 {
		liveFrags = append(liveFrags, flushed)
	}
	rec.Finalize()

	if len(liveFrags) != 6 {
		t.Fatalf("expected 6 live fragments across 2 sessions, got %d", len(liveFrags))
	}

	// Every live fragment's tfdt must be strictly monotonic and contiguous across the reconnect boundary.
	var prevEnd uint64
	for i, frag := range liveFrags {
		tfdt, dur := extractFragmentTiming(t, frag)
		if i > 0 && tfdt != prevEnd {
			t.Fatalf("live fragment[%d] gap/overlap across reconnect: tfdt=%d != prevEnd=%d", i, tfdt, prevEnd)
		}
		prevEnd = tfdt + dur
	}

	segs := cat.completedCopy()
	if len(segs) != 1 {
		t.Fatalf("expected 1 completed segment, got %d", len(segs))
	}
	if segs[0].DurationMS < 150 {
		t.Errorf("recorded duration across reconnect = %dms, want >= 150ms", segs[0].DurationMS)
	}
}

func TestWatchOnlyIdleStopAndRestart(t *testing.T) {
	hub, err := NewHub(nil, HubOptions{
		RecordingsDir:    t.TempDir(),
		WatchIdleTimeout: 80 * time.Millisecond,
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
		ID:            "cam-restart",
		Name:          "Side Door",
		Slug:          "side-door",
		Mode:          ModeWatchOnly,
		MainStreamURL: "mock://synthetic?fps=25&gop=5",
	})

	streamSome := func() []byte {
		var buf bytes.Buffer
		sCtx, sCancel := context.WithTimeout(ctx, 2*time.Second)
		defer sCancel()
		flushes := 0
		if err := hub.StreamLiveFMP4(sCtx, "cam-restart", "main", &buf, func() {
			flushes++
			if flushes >= 4 {
				sCancel()
			}
		}); err != nil {
			t.Fatalf("StreamLiveFMP4: %v", err)
		}
		return buf.Bytes()
	}

	firstStream := streamSome()
	if boxes, err := fmp4.ParseBoxes(firstStream); err != nil || len(boxes) < 4 {
		t.Fatalf("first watch_only stream invalid: err=%v boxes=%d", err, len(boxes))
	}

	// Wait for idle timeout to cleanly stop the pipeline.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if st := hub.Stats("cam-restart"); st.State == "offline" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if st := hub.Stats("cam-restart"); st.State != "offline" {
		t.Fatalf("watch_only did not transition to offline after idle timeout: state=%q", st.State)
	}

	// Restart on second viewer: must wait for fresh stream and start cleanly at tfdt=0 with monotonic fragments.
	secondStream := streamSome()
	boxes, err := fmp4.ParseBoxes(secondStream)
	if err != nil || len(boxes) < 6 {
		t.Fatalf("restarted watch_only stream invalid: err=%v boxes=%d", err, len(boxes))
	}
	var moofTFDTs []uint64
	for _, b := range boxes {
		if b.Type == "moof" {
			moofTFDTs = append(moofTFDTs, extractFragmentTFDT(t, secondStream[b.Offset:b.Offset+b.Size]))
		}
	}
	if len(moofTFDTs) < 2 {
		t.Fatalf("expected >=2 moof boxes after restart, got %d", len(moofTFDTs))
	}
	if moofTFDTs[0] != 0 {
		t.Errorf("first moof tfdt after restart = %d, want 0", moofTFDTs[0])
	}
	for i := 1; i < len(moofTFDTs); i++ {
		if moofTFDTs[i] <= moofTFDTs[i-1] {
			t.Errorf("restarted moof[%d] tfdt=%d <= prev=%d", i, moofTFDTs[i], moofTFDTs[i-1])
		}
	}
}

func extractFragmentTFDT(t *testing.T, frag []byte) uint64 {
	t.Helper()
	moof, err := fmp4.FindBox(frag, "moof")
	if err != nil {
		t.Fatalf("FindBox moof: %v", err)
	}
	traf, err := fmp4.FindBox(moof, "traf")
	if err != nil {
		t.Fatalf("FindBox traf: %v", err)
	}
	tfdt, err := fmp4.FindBox(traf, "tfdt")
	if err != nil {
		t.Fatalf("FindBox tfdt: %v", err)
	}
	if len(tfdt) < 12 {
		t.Fatalf("tfdt too short: %d", len(tfdt))
	}
	return binary.BigEndian.Uint64(tfdt[4:12])
}

func TestHubRelayWakesWatchOnlyMainAndSubAndTracksViewers(t *testing.T) {
	mainSrv, err := rtsp.NewTestServer(rtsp.TestServerOptions{
		FPS:        25,
		GOPSize:    5,
		StreamPath: "main",
	})
	if err != nil {
		t.Fatalf("NewTestServer main: %v", err)
	}
	defer func() { _ = mainSrv.Close() }()

	subSrv, err := rtsp.NewTestServer(rtsp.TestServerOptions{
		FPS:        25,
		GOPSize:    5,
		StreamPath: "sub",
	})
	if err != nil {
		t.Fatalf("NewTestServer sub: %v", err)
	}
	defer func() { _ = subSrv.Close() }()

	const relayKey = "owl_relay_key"
	hub, err := NewHub(nil, HubOptions{
		RecordingsDir:    t.TempDir(),
		RTSPRelayEnabled: true,
		RTSPListenAddr:   "127.0.0.1:0",
		WatchIdleTimeout: 120 * time.Millisecond,
		RTSPAuthenticator: func(_, pass, _ string) bool {
			return pass == relayKey
		},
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
		ID:            "cam-dual",
		Name:          "Dual WatchOnly",
		Slug:          "dual",
		Mode:          ModeWatchOnly,
		MainStreamURL: mainSrv.URL(),
		SubStreamURL:  subSrv.URL(),
		RTSPTransport: "tcp",
	})
	hub.SyncCamera(CameraSpec{
		ID:            "cam-single",
		Name:          "Single WatchOnly",
		Slug:          "single",
		Mode:          ModeWatchOnly,
		MainStreamURL: mainSrv.URL(),
		RTSPTransport: "tcp",
	})

	if st := hub.Stats("cam-dual"); st.State != "offline" || st.Viewers != 0 {
		t.Fatalf("initial cam-dual stats = %+v, want offline/0 viewers", st)
	}
	if st := hub.Stats("cam-single"); st.State != "offline" || st.Viewers != 0 {
		t.Fatalf("initial cam-single stats = %+v, want offline/0 viewers", st)
	}

	relayAddr := hub.RTSPRelayAddr()

	// 1. DESCRIBE + PLAY on dual/sub wakes the watch_only subStream on demand and keeps it alive
	// beyond WatchIdleTimeout while the relay viewer is connected.
	dialCtx, dialCancel := context.WithTimeout(ctx, 5*time.Second)
	defer dialCancel()
	subClient, err := rtsp.Dial(dialCtx, "rtsp://"+relayAddr+"/dual/sub?api_key="+relayKey, rtsp.ClientOptions{
		Transport: "tcp",
	})
	if err != nil {
		t.Fatalf("Dial dual/sub: %v", err)
	}

	runCtx, runCancel := context.WithCancel(dialCtx)
	pktCh := make(chan struct{}, 64)
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		_ = subClient.Run(runCtx, func(_ uint8, _ rtsp.RTPPacket) {
			select {
			case pktCh <- struct{}{}:
			default:
			}
		})
	}()

	// Wait past WatchIdleTimeout (120ms) while connected: stream must stay online with Viewers == 1.
	time.Sleep(240 * time.Millisecond)
	st := hub.Stats("cam-dual")
	if st.Viewers != 1 || st.State == "offline" {
		runCancel()
		_ = subClient.Close()
		<-runDone
		t.Fatalf("while relay PLAY is active: cam-dual stats = %+v, want online with Viewers=1", st)
	}
	if len(pktCh) == 0 {
		runCancel()
		_ = subClient.Close()
		<-runDone
		t.Fatalf("expected RTP packets during relay PLAY on dual/sub")
	}

	// Disconnect relay client -> Viewers drops to 0 and watch_only stream stops after WatchIdleTimeout.
	runCancel()
	_ = subClient.Close()
	<-runDone

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st = hub.Stats("cam-dual")
		if st.State == "offline" && st.Viewers == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st := hub.Stats("cam-dual"); st.State != "offline" || st.Viewers != 0 {
		t.Fatalf("cam-dual did not return to offline after relay disconnect: %+v", st)
	}

	// 2. DESCRIBE + PLAY on single/sub (no SubStreamURL) falls back to waking mainStream and serves RTP.
	singleClient, err := rtsp.Dial(dialCtx, "rtsp://"+relayKey+"@"+relayAddr+"/single/sub", rtsp.ClientOptions{
		Transport: "tcp",
	})
	if err != nil {
		t.Fatalf("Dial single/sub fallback: %v", err)
	}
	gotSingle := 0
	sRunCtx, sRunCancel := context.WithCancel(dialCtx)
	_ = singleClient.Run(sRunCtx, func(_ uint8, _ rtsp.RTPPacket) {
		gotSingle++
		if gotSingle >= 3 {
			if st := hub.Stats("cam-single"); st.Viewers != 1 {
				t.Errorf("cam-single Viewers during relay PLAY = %d, want 1", st.Viewers)
			}
			sRunCancel()
		}
	})
	_ = singleClient.Close()
	if gotSingle < 3 {
		t.Fatalf("expected >=3 RTP packets on single/sub fallback, got %d", gotSingle)
	}

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st = hub.Stats("cam-single")
		if st.State == "offline" && st.Viewers == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("cam-single did not return to offline after relay disconnect: %+v", hub.Stats("cam-single"))
}

func TestBFrameDTSAndVFRRecorderDurations(t *testing.T) {
	recDir := t.TempDir()
	cat := &memoryCatalog{}
	rec := newSegmentRecorder(recDir, "cam-bframe", 15*time.Minute, cat, nil)
	p := newStreamPipeline(streamConfig{
		cameraID: "cam-bframe",
		slug:     "cam-bframe",
		variant:  "main",
		mode:     ModeContinuous,
	}, nil, rec, func() (string, bool) {
		return TriggerContinuous, true
	}, nil)

	idrAVCC := append(binary.BigEndian.AppendUint32(nil, uint32(len(rtsp.SyntheticH264IDR))), rtsp.SyntheticH264IDR...)
	pAVCC := append(binary.BigEndian.AppendUint32(nil, uint32(len(rtsp.SyntheticH264PSlice))), rtsp.SyntheticH264PSlice...)

	// B-frame decode order (I0, P2, B1, P4 with VFR gap, B3):
	// PTS is non-monotonic (3000 -> 9000 -> 6000 -> 16500 -> 13500) while DTS is strictly monotonic.
	frames := []struct {
		pts    uint64
		dts    uint64
		offset int32
		key    bool
	}{
		{pts: 3000, dts: 0, offset: 3000, key: true},
		{pts: 9000, dts: 3000, offset: 6000, key: false},
		{pts: 6000, dts: 6000, offset: 0, key: false},
		{pts: 16500, dts: 10500, offset: 6000, key: false}, // VFR +4500 delta
		{pts: 13500, dts: 13500, offset: 0, key: false},    // +3000 delta
	}

	ctx := t.Context()
	p.beginSession()
	wantDTS := []uint64{0, 3000, 6000, 10500, 13500}
	var liveFrags [][]byte
	for i, f := range frames {
		data := pAVCC
		if f.key {
			data = idrAVCC
		}
		au := rtsp.AccessUnit{
			PTS90k:     f.pts,
			DTS90k:     f.dts,
			PTSOffset:  f.offset,
			DataAVCC:   data,
			IsKeyframe: f.key,
			Codec:      "h264",
			SPS:        rtsp.SyntheticH264SPS,
			PPS:        rtsp.SyntheticH264PPS,
			Width:      320,
			Height:     180,
		}
		initSeg, sample, meta, frags, _, ok := p.processAccessUnit(au)
		if !ok {
			t.Fatalf("frame %d processAccessUnit failed", i)
		}
		liveFrags = append(liveFrags, frags...)
		if sample.PTSOffset != f.offset {
			t.Errorf("sample[%d] PTSOffset = %d, want %d", i, sample.PTSOffset, f.offset)
		}
		if err := rec.WriteSample(ctx, sample, initSeg, meta, TriggerContinuous); err != nil {
			t.Fatalf("WriteSample[%d]: %v", i, err)
		}
	}
	if flushed := p.endSession(); len(flushed) > 0 {
		liveFrags = append(liveFrags, flushed)
	}
	if len(liveFrags) != len(wantDTS) {
		t.Fatalf("live fragment count = %d, want %d", len(liveFrags), len(wantDTS))
	}
	wantDurs := []uint32{3000, 3000, 4500, 3000}
	for i, frag := range liveFrags {
		gotTFDT, gotDur := extractFragmentTiming(t, frag)
		if gotTFDT != wantDTS[i] {
			t.Fatalf("live fragment[%d] tfdt = %d, want %d (must advance on monotonic DTS, not PTS)", i, gotTFDT, wantDTS[i])
		}
		if i < len(wantDurs) && gotDur != uint64(wantDurs[i]) {
			t.Fatalf("live fragment[%d] duration = %d, want %d (exact 1-frame lookahead duration)", i, gotDur, wantDurs[i])
		}
	}
	rec.Finalize()

	segs := cat.completedCopy()
	if len(segs) != 1 {
		t.Fatalf("expected 1 completed segment, got %d", len(segs))
	}
	raw, err := os.ReadFile(segs[0].Path)
	if err != nil {
		t.Fatalf("read recorded segment: %v", err)
	}
	boxes, err := fmp4.ParseBoxes(raw)
	if err != nil || len(boxes) < 4 {
		t.Fatalf("ParseBoxes: err=%v len=%d", err, len(boxes))
	}
	// Parse media fragments after ftyp+moov using mediacommon fmp4.Parts.
	fragStart := boxes[2].Offset
	var parts mfmp4.Parts
	if err := parts.Unmarshal(raw[fragStart:]); err != nil {
		t.Fatalf("mediacommon Parts.Unmarshal: %v", err)
	}
	if len(parts) != 1 || len(parts[0].Tracks) != 1 {
		t.Fatalf("unexpected parts layout: %+v", parts)
	}
	samples := parts[0].Tracks[0].Samples
	if len(samples) != len(frames) {
		t.Fatalf("recorded sample count = %d, want %d", len(samples), len(frames))
	}
	// Verify exact VFR sample durations (delta to next DTS) and preserved PTSOffsets.
	for i, wantDur := range wantDurs {
		if samples[i].Duration != wantDur {
			t.Errorf("recorded sample[%d] duration = %d, want %d", i, samples[i].Duration, wantDur)
		}
	}
	for i, f := range frames {
		if samples[i].PTSOffset != f.offset {
			t.Errorf("recorded sample[%d] PTSOffset = %d, want %d", i, samples[i].PTSOffset, f.offset)
		}
	}
}

func extractFragmentTiming(t *testing.T, frag []byte) (tfdt uint64, totalDur uint64) {
	t.Helper()
	var parts mfmp4.Parts
	if err := parts.Unmarshal(frag); err != nil {
		t.Fatalf("Parts.Unmarshal: %v", err)
	}
	if len(parts) != 1 || len(parts[0].Tracks) != 1 {
		t.Fatalf("expected single-part single-track fragment, got %+v", parts)
	}
	tr := parts[0].Tracks[0]
	for _, s := range tr.Samples {
		totalDur += uint64(s.Duration)
	}
	return tr.BaseTime, totalDur
}

func extractFragmentTrackAndTiming(t *testing.T, frag []byte) (trackID int, tfdt uint64, totalDur uint64) {
	t.Helper()
	var parts mfmp4.Parts
	if err := parts.Unmarshal(frag); err != nil {
		t.Fatalf("Parts.Unmarshal: %v", err)
	}
	if len(parts) != 1 || len(parts[0].Tracks) != 1 {
		t.Fatalf("expected single-part single-track fragment, got %+v", parts)
	}
	tr := parts[0].Tracks[0]
	for _, s := range tr.Samples {
		totalDur += uint64(s.Duration)
	}
	return tr.ID, tr.BaseTime, totalDur
}

func TestLiveAVSyncAndZeroGapFragments(t *testing.T) {
	const (
		sampleRate   = uint32(16000)
		aacFrameDur  = uint32(1024) // 64ms per AAC frame
		fps          = 20
		frameStep90k = uint64(fmp4.VideoTimescale / fps) // 4500 ticks = 50ms
		gopSize      = 40                                // 2.0s GOP
		totalFrames  = 400                               // 20.0s simulated Cam1 2K run (allows full ±64-sample slew convergence)
	)

	p := newStreamPipeline(streamConfig{
		cameraID:       "cam1-2k",
		slug:           "cam1-2k",
		variant:        "main",
		mode:           ModeContinuous,
		audioTranscode: AudioTranscodeAAC,
	}, nil, nil, nil, nil)

	idrAVCC := append(binary.BigEndian.AppendUint32(nil, uint32(len(rtsp.SyntheticH264IDR))), rtsp.SyntheticH264IDR...)
	pAVCC := append(binary.BigEndian.AppendUint32(nil, uint32(len(rtsp.SyntheticH264PSlice))), rtsp.SyntheticH264PSlice...)
	asc := rtsp.BuildAudioSpecificConfig(sampleRate, 1)

	p.beginSession()
	p.mu.Lock()
	p.setAudioTrackLocked(sampleRate, 1, asc)
	p.mu.Unlock()

	type fragRecord struct {
		trackID int
		tfdt    uint64
		dur     uint64
	}
	var (
		videoFrags []fragRecord
		audioFrags []fragRecord
		vSessPTS   uint64 = 900000
		aSessPTS   uint64 = 160000
		audioClock uint64 // simulated audio position in 90kHz ticks
	)

	for i := range totalFrames {
		// Reproduce Cam1's ~1s dt=1 tick burst (6 frames with dt=1) followed by a catchup jump,
		// plus an occasional backward RTCP SR jitter step.
		inSec := i % fps
		switch {
		case i == 0:
			// initial timestamp
		case inSec >= 10 && inSec <= 15:
			vSessPTS++ // dt = 1 tick burst!
		case inSec == 16:
			vSessPTS += 7*frameStep90k - 6 // +31494 tick catchup jump
		case i == 85:
			vSessPTS -= 9000 // 100ms backward RTCP SR step
		default:
			vSessPTS += frameStep90k
		}

		data := pAVCC
		if i%gopSize == 0 {
			data = idrAVCC
		}
		au := rtsp.AccessUnit{
			PTS90k:     vSessPTS,
			DTS90k:     vSessPTS,
			DataAVCC:   data,
			IsKeyframe: i%gopSize == 0,
			Codec:      "h264",
			SPS:        rtsp.SyntheticH264SPS,
			PPS:        rtsp.SyntheticH264PPS,
			Width:      2560,
			Height:     1440,
		}
		_, _, _, frags, _, ok := p.processAccessUnit(au)
		if !ok {
			t.Fatalf("video frame %d failed", i)
		}
		for _, f := range frags {
			tid, tfdt, dur := extractFragmentTrackAndTiming(t, f)
			if tid == 1 {
				videoFrags = append(videoFrags, fragRecord{trackID: tid, tfdt: tfdt, dur: dur})
			} else {
				audioFrags = append(audioFrags, fragRecord{trackID: tid, tfdt: tfdt, dur: dur})
			}
		}

		// Feed AAC audio frames matching real-time cadence, with frequent backward RTCP SR PTS
		// jitter that previously triggered +6.1s/min runaway audio drift!
		targetClock := uint64(i) * frameStep90k
		for audioClock <= targetClock {
			if (audioClock/5760)%5 == 3 && aSessPTS > 4096 {
				// Simulate backward PTS step on multi-ADTS PES boundary / RTCP SR.
				aSessPTS -= 2048
			} else {
				aSessPTS += uint64(aacFrameDur)
			}
			// Simulate a 0.8s audio silence dropout at t=6s (i == 120) to verify re-anchoring.
			if i >= 120 && i < 136 {
				audioClock += 5760
				continue
			}
			_, aFrag, ok := p.processAudioUnit(rtsp.AACAccessUnit{
				PTS:         aSessPTS,
				Duration:    aacFrameDur,
				Data:        rtsp.SyntheticAACFrame,
				SampleRate:  sampleRate,
				Channels:    1,
				AudioConfig: asc,
			})
			if !ok {
				t.Fatalf("audio frame at video %d failed", i)
			}
			if len(aFrag) > 0 {
				tid, tfdt, dur := extractFragmentTrackAndTiming(t, aFrag)
				audioFrags = append(audioFrags, fragRecord{trackID: tid, tfdt: tfdt, dur: dur})
			}
			audioClock += 5760 // 64ms in 90kHz ticks
		}
	}
	// Inspect the live GOP while this session is still available to viewers.
	p.mu.Lock()
	flushed := p.flushPendingLiveLocked()
	p.mu.Unlock()
	if len(flushed) > 0 {
		tid, tfdt, dur := extractFragmentTrackAndTiming(t, flushed)
		videoFrags = append(videoFrags, fragRecord{trackID: tid, tfdt: tfdt, dur: dur})
	}

	if len(videoFrags) != totalFrames {
		t.Fatalf("video fragment count = %d, want %d", len(videoFrags), totalFrames)
	}
	if len(audioFrags) < 20 {
		t.Fatalf("expected >= 20 audio fragments, got %d", len(audioFrags))
	}

	// 1. Assert 0-tick gap and 0-tick overlap on EVERY consecutive live video fragment,
	//    and no collapsed <10ms durations.
	for i := 1; i < len(videoFrags); i++ {
		prev := videoFrags[i-1]
		cur := videoFrags[i]
		if prev.dur < minVideoStep90k {
			t.Fatalf("video frag[%d] duration %d < minVideoStep90k (%d)", i-1, prev.dur, minVideoStep90k)
		}
		if prev.tfdt+prev.dur != cur.tfdt {
			t.Fatalf("video frag[%d]->[%d] gap/overlap: prev(%d+%d=%d) != cur(%d)",
				i-1, i, prev.tfdt, prev.dur, prev.tfdt+prev.dur, cur.tfdt)
		}
	}

	// 1b. Assert 0-sample gap and 0-sample overlap on EVERY consecutive live audio fragment
	//     (even across the 0.8s audio silence dropout — duration slewing must converge without
	//     jumping tfdt and splitting browser SourceBuffer.buffered into disjoint TimeRanges).
	for i := 1; i < len(audioFrags); i++ {
		prev := audioFrags[i-1]
		cur := audioFrags[i]
		if prev.tfdt+prev.dur != cur.tfdt {
			t.Fatalf("audio frag[%d]->[%d] gap/overlap: prev(%d+%d=%d) != cur(%d)",
				i-1, i, prev.tfdt, prev.dur, prev.tfdt+prev.dur, cur.tfdt)
		}
	}

	// 2. Assert Track 2 audio tfdt converges back inside the ±0.25s slew deadband (+1 frame margin).
	lastV := videoFrags[len(videoFrags)-1]
	lastA := audioFrags[len(audioFrags)-1]
	lastVSec := float64(lastV.tfdt) / float64(fmp4.VideoTimescale)
	lastASec := float64(lastA.tfdt) / float64(sampleRate)
	driftSec := lastASec - lastVSec
	if driftSec > 0.30 || driftSec < -0.30 {
		t.Fatalf("A/V drift out of bounds after %d frames: video=%.3fs audio=%.3fs drift=%+.3fs",
			totalFrames, lastVSec, lastASec, driftSec)
	}

	// 3. Assert latestGOP gives a new MSE subscriber overlapping Track 1 + Track 2 ranges immediately.
	p.mu.RLock()
	gopCopy := make([][]byte, len(p.latestGOP))
	copy(gopCopy, p.latestGOP)
	p.mu.RUnlock()
	if len(gopCopy) < 2 {
		t.Fatalf("expected >=2 fragments in latestGOP, got %d", len(gopCopy))
	}
	firstTID, vStart, vDur := extractFragmentTrackAndTiming(t, gopCopy[0])
	if firstTID != 1 {
		t.Fatalf("latestGOP[0] trackID = %d, want 1 (video keyframe)", firstTID)
	}
	vEnd := vStart + vDur
	var haveAudio bool
	var aStart90k, aEnd90k uint64
	for _, f := range gopCopy[1:] {
		tid, tfdt, dur := extractFragmentTrackAndTiming(t, f)
		switch tid {
		case 1:
			if tfdt+dur > vEnd {
				vEnd = tfdt + dur
			}
		case 2:
			s90 := convertScale(tfdt, fmp4.VideoTimescale, uint64(sampleRate))
			e90 := convertScale(tfdt+dur, fmp4.VideoTimescale, uint64(sampleRate))
			if !haveAudio || s90 < aStart90k {
				aStart90k = s90
			}
			if !haveAudio || e90 > aEnd90k {
				aEnd90k = e90
			}
			haveAudio = true
		}
	}
	if !haveAudio {
		t.Fatalf("latestGOP missing Track 2 audio fragments")
	}
	overlapStart := max(vStart, aStart90k)
	overlapEnd := min(vEnd, aEnd90k)
	if overlapStart >= overlapEnd {
		t.Fatalf("latestGOP video [%d,%d] and audio [%d,%d] do not overlap for new MSE subscribers",
			vStart, vEnd, aStart90k, aEnd90k)
	}
	if aStart90k > vStart {
		t.Fatalf("latestGOP Track 2 audio starts after video keyframe: aStart90k=%d > vStart=%d", aStart90k, vStart)
	}
}

func TestHubOnStateChangeHook(t *testing.T) {
	changes := make(chan string, 32)
	hub, err := NewHub(nil, HubOptions{
		RecordingsDir: t.TempDir(),
		OnStateChange: func(cameraID string) {
			select {
			case changes <- cameraID:
			default:
			}
		},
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
		ID:            "cam-hook",
		Name:          "Hook Cam",
		Slug:          "hook-cam",
		Mode:          ModeContinuous,
		MainStreamURL: "mock://synthetic?fps=25&gop=5",
	})

	if _, _, _, err := hub.StreamCodecInfo("cam-hook", "main"); err != nil {
		t.Fatalf("StreamCodecInfo: %v", err)
	}

	got := 0
	deadline := time.After(2 * time.Second)
	for got < 2 {
		select {
		case id := <-changes:
			if id == "cam-hook" {
				got++
			}
		case <-deadline:
			t.Fatalf("expected >=2 OnStateChange notifications for cam-hook, got %d", got)
		}
	}
}

func TestMidStreamSPSResolutionChangeFlushesPendingAndDisconnectsSubscribers(t *testing.T) {
	sps640 := []byte{
		0x67, 0x42, 0xC0, 0x1E, 0xD9, 0x00, 0xA0, 0x2F,
		0xF9, 0x70, 0x11, 0x00, 0x00, 0x03, 0x00, 0x01,
		0x00, 0x00, 0x03, 0x00, 0x32, 0x0F, 0x16, 0x2E, 0x48,
	}
	pps640 := []byte{0x68, 0xCB, 0x83, 0xCB, 0x20}
	if w, h, ok := rtsp.ParseH264SPS(sps640); !ok || w != 640 || h != 360 {
		t.Fatalf("ParseH264SPS(sps640) = %dx%d ok=%v, want 640x360", w, h, ok)
	}

	p := newStreamPipeline(streamConfig{
		cameraID: "cam-res-switch",
		slug:     "cam-res-switch",
		variant:  "main",
		mode:     ModeContinuous,
	}, nil, nil, nil, nil)

	makeAU := func(pts uint64, key bool, sps, pps []byte, w, h int) rtsp.AccessUnit {
		nalu := rtsp.SyntheticH264PSlice
		if key {
			nalu = rtsp.SyntheticH264IDR
		}
		avcc := binary.BigEndian.AppendUint32(nil, uint32(len(nalu)))
		avcc = append(avcc, nalu...)
		return rtsp.AccessUnit{
			PTS90k:     pts,
			DTS90k:     pts,
			DataAVCC:   avcc,
			IsKeyframe: key,
			Codec:      "h264",
			SPS:        sps,
			PPS:        pps,
			Width:      w,
			Height:     h,
		}
	}

	ctx := t.Context()
	p.beginSession()
	// Frame 0 (IDR 320x180) + Frame 1 (P-frame 320x180) -> emits Frame 0 into latestGOP and marks pipeline ready,
	// leaving Frame 1 buffered in p.pendingLiveVideo.
	p.handleAccessUnit(ctx, makeAU(0, true, rtsp.SyntheticH264SPS, rtsp.SyntheticH264PPS, 320, 180))
	p.handleAccessUnit(ctx, makeAU(3600, false, rtsp.SyntheticH264SPS, rtsp.SyntheticH264PPS, 320, 180))

	sub, oldInit, oldBurst := p.promotePendingToSubscriber()
	if len(oldInit) == 0 || len(oldBurst) != 1 {
		t.Fatalf("expected initial 320x180 initSeg + 1 burst fragment, got init=%d burst=%d", len(oldInit), len(oldBurst))
	}

	// Mid-stream resolution switch to 640x360 at Frame 2 (IDR 640x360).
	p.handleAccessUnit(ctx, makeAU(7200, true, sps640, pps640, 640, 360))

	// 1. Existing MSE subscriber must be disconnected (sub.done closed) so it reconnects for new moov.
	select {
	case <-sub.done:
	default:
		t.Fatalf("expected active MSE subscriber to be disconnected on mid-stream SPS/resolution change")
	}

	// 2. Final old-resolution P-frame (PTS 3600) must have been flushed to the old subscriber BEFORE disconnect.
	select {
	case flushedOld := <-sub.ch:
		tfdt, dur := extractFragmentTiming(t, flushedOld)
		if tfdt != 3600 || dur != 3600 {
			t.Errorf("flushed final old-resolution frame timing = (tfdt=%d, dur=%d), want (3600, 3600)", tfdt, dur)
		}
	default:
		t.Fatalf("expected final old-resolution pendingLiveVideo frame to be flushed to subscriber before disconnect")
	}

	// 3. New initSeg must reflect 640x360 and latestGOP must not retain stale 320x180 fragments.
	p.mu.RLock()
	newInit := bytes.Clone(p.initSeg)
	gopAfterSwitch := len(p.latestGOP)
	w, h := p.width, p.height
	p.mu.RUnlock()
	if w != 640 || h != 360 {
		t.Fatalf("pipeline dimensions = %dx%d, want 640x360", w, h)
	}
	if bytes.Equal(oldInit, newInit) {
		t.Fatalf("expected p.initSeg to be rebuilt with new 640x360 moov")
	}
	if gopAfterSwitch != 0 {
		t.Fatalf("expected latestGOP cleared on mid-stream init change, got %d stale fragments", gopAfterSwitch)
	}

	// 4. Next 640x360 frame flushes the 640x360 keyframe into latestGOP for reconnecting subscribers.
	p.handleAccessUnit(ctx, makeAU(10800, false, sps640, pps640, 640, 360))
	sub2, reInit, reBurst := p.promotePendingToSubscriber()
	defer p.removeSubscriber(sub2)
	if !bytes.Equal(reInit, newInit) || len(reBurst) != 1 {
		t.Fatalf("reconnected subscriber expected new 640x360 init + 1 keyframe fragment, got burst=%d", len(reBurst))
	}
	tfdt, _ := extractFragmentTiming(t, reBurst[0])
	if tfdt != 7200 {
		t.Errorf("reconnected subscriber keyframe tfdt = %d, want 7200", tfdt)
	}
}

type zombieVideoRTSPServer struct {
	server     *gortsplib.Server
	stream     *gortsplib.ServerStream
	videoMedia *description.Media
	audioMedia *description.Media
	addr       string
	stopCh     chan struct{}
	wg         sync.WaitGroup
}

func (s *zombieVideoRTSPServer) OnDescribe(_ *gortsplib.ServerHandlerOnDescribeCtx) (*base.Response, *gortsplib.ServerStream, error) {
	return &base.Response{StatusCode: base.StatusOK}, s.stream, nil
}

func (s *zombieVideoRTSPServer) OnSetup(_ *gortsplib.ServerHandlerOnSetupCtx) (*base.Response, *gortsplib.ServerStream, error) {
	return &base.Response{StatusCode: base.StatusOK}, s.stream, nil
}

func (s *zombieVideoRTSPServer) OnPlay(_ *gortsplib.ServerHandlerOnPlayCtx) (*base.Response, error) {
	return &base.Response{StatusCode: base.StatusOK}, nil
}

func TestZombieRTSPVideoFrameStarvationWatchdog(t *testing.T) {
	videoMedia := &description.Media{
		Type:    description.MediaTypeVideo,
		Control: "trackID=0",
		Formats: []format.Format{
			&format.H264{
				PayloadTyp:        96,
				PacketizationMode: 1,
				SPS:               rtsp.SyntheticH264SPS,
				PPS:               rtsp.SyntheticH264PPS,
			},
		},
	}
	audioMedia := &description.Media{
		Type:    description.MediaTypeAudio,
		Control: "trackID=1",
		Formats: []format.Format{
			&format.MPEG4Audio{
				PayloadTyp:     97,
				ProfileLevelID: 1,
				Config: &mpeg4audio.AudioSpecificConfig{
					Type:          mpeg4audio.ObjectTypeAACLC,
					SampleRate:    16000,
					ChannelConfig: 1,
				},
				SizeLength:       13,
				IndexLength:      3,
				IndexDeltaLength: 3,
			},
		},
	}

	zs := &zombieVideoRTSPServer{
		videoMedia: videoMedia,
		audioMedia: audioMedia,
		stopCh:     make(chan struct{}),
	}
	var boundAddr string
	srv := &gortsplib.Server{
		RTSPAddress:  "127.0.0.1:0",
		Handler:      zs,
		ReadTimeout:  5 * time.Second,
		WriteTimeout: 5 * time.Second,
		Listen: func(network, address string) (net.Listener, error) {
			ln, err := net.Listen(network, address)
			if err != nil {
				return nil, err
			}
			boundAddr = ln.Addr().String()
			return ln, nil
		},
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("zombie rtsp server start: %v", err)
	}
	desc := &description.Session{Title: "Zombie Cam", Medias: []*description.Media{videoMedia, audioMedia}}
	st := &gortsplib.ServerStream{Server: srv, Desc: desc}
	if err := st.Initialize(); err != nil {
		srv.Close()
		t.Fatalf("zombie stream init: %v", err)
	}
	zs.server = srv
	zs.stream = st
	zs.addr = boundAddr
	defer func() {
		close(zs.stopCh)
		zs.wg.Wait()
		st.Close()
		srv.Close()
	}()

	// Emit 2 initial video frames, then stall video forever while continuing to send AAC audio
	// every 20ms so gortsplib's TCP ReadTimeout never fires!
	var videoFramesSent atomic.Int32
	zs.wg.Go(func() {
		gen := rtsp.NewSyntheticGenerator(25, 5, false)
		aacPkt := rtsp.NewAACPacketizer(97, 0x0B1D9999)
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		var audioPTS uint64
		for {
			select {
			case <-zs.stopCh:
				return
			case <-ticker.C:
				if videoFramesSent.Load() < 2 {
					frame := gen.NextFrame()
					for _, rawPkt := range frame.RTPPackets {
						var pkt rtp.Packet
						if err := pkt.Unmarshal(rawPkt.Raw); err == nil {
							_ = st.WritePacketRTP(videoMedia, &pkt)
						}
					}
					videoFramesSent.Add(1)
				}
				rawAudio := aacPkt.Packetize(rtsp.SyntheticAACFrame, audioPTS)
				audioPTS += 1024
				var pkt rtp.Packet
				if err := pkt.Unmarshal(rawAudio.Raw); err == nil {
					_ = st.WritePacketRTP(audioMedia, &pkt)
				}
			}
		}
	})

	p := newStreamPipeline(streamConfig{
		cameraID:             "cam-zombie",
		slug:                 "cam-zombie",
		variant:              "main",
		streamURL:            "rtsp://" + zs.addr + "/stream1",
		transport:            "tcp",
		mode:                 ModeContinuous,
		frameWatchdogTimeout: 150 * time.Millisecond,
	}, nil, nil, nil, nil)

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()

	start := time.Now()
	err := p.runRTSPOnce(ctx)
	elapsed := time.Since(start)
	if !errors.Is(err, errVideoFrameStarvation) {
		t.Fatalf("runRTSPOnce err = %v, want %v", err, errVideoFrameStarvation)
	}
	if elapsed > 1500*time.Millisecond {
		t.Fatalf("watchdog took too long (%v), expected < 1.5s", elapsed)
	}
}
