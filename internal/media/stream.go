package media

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ghoti-cat/owl/internal/media/fmp4"
	"github.com/ghoti-cat/owl/internal/media/rtsp"
	"github.com/ghoti-cat/owl/internal/retry"
)

const (
	maxGOPBufferFragments            = 300
	liveSubscriberBuffer             = 256
	audioBatchSize                   = 1
	codecWaitTimeout                 = 5 * time.Second
	defaultVideoFrameWatchdogTimeout = 20 * time.Second
	minVideoStep90k                  = 900   // 10ms minimum step between video frames
	audioSlewEnter90k                = 22500 // 0.25s A/V drift threshold to begin gentle duration slewing
	audioSlewExit90k                 = 9000  // 0.10s A/V drift hysteresis threshold to stop slewing
	audioSlewStepSamples             = 64    // ±64 samples (±6.25% of 1024-sample AAC frame)
)

var errVideoFrameStarvation = errors.New("media: video frame starvation watchdog triggered")

type gopAudioFrag struct {
	data     []byte
	start90k uint64
	end90k   uint64
}

type liveSubscriber struct {
	ch              chan []byte
	done            chan struct{}
	mimeCodec       string
	waitForKeyframe bool
	overflowed      atomic.Bool
}

type telemetrySample struct {
	at    time.Time
	bytes int
}

type streamConfig struct {
	cameraID             string
	slug                 string
	variant              string // "main" or "sub"
	fallbackRelayVariant string // optional alias variant (e.g. "sub" when SubStreamURL is empty)
	streamURL            string
	transport            string
	username             string
	password             string
	mode                 string
	videoTranscode       string
	audioTranscode       string
	targetWidth          int
	targetHeight         int
	targetBitrateKbps    int
	reconnectMaxDelay    time.Duration
	watchIdleTimeout     time.Duration
	frameWatchdogTimeout time.Duration
	hwStatusFn           func() HWAccelStatus
	onStateChange        func(cameraID string)
}

type streamPipeline struct {
	cfg        streamConfig
	relay      *rtsp.RelayServer
	relayPaths []string
	recorder   *segmentRecorder
	logger     *slog.Logger

	recordCheck func() (trigger string, active bool)

	lastVideoFrameNano atomic.Int64

	lifecycleMu sync.Mutex

	mu                   sync.RWMutex
	running              bool
	retired              bool // Permanent after removal or replacement, unlike a watch-only idle stop.
	cancel               context.CancelFunc
	wg                   sync.WaitGroup
	idleTimer            *time.Timer
	state                string
	lastError            string
	videoCodec           string
	audioCodec           string
	mimeCodec            string
	width                int
	height               int
	transcodeActive      bool
	hwaccelBackend       string
	stickyHWBackend      string
	lastHWFailAt         time.Time
	hwRapidFailCount     int
	sourceVideoCodec     string
	sourceAudioCodec     string
	lastFrameAt          *time.Time
	statsWindow          []telemetrySample
	sps                  []byte
	pps                  []byte
	vps                  []byte
	audioEnabled         bool
	audioSampleRate      uint32
	audioChannels        uint16
	audioConfig          []byte
	initSeg              []byte
	initDirty            bool
	initHasAudio         bool
	latestKeyframe       []byte
	latestGOP            [][]byte
	readyCh              chan struct{}
	readyClosed          bool
	fragSeq              uint32
	hasDTS               bool
	dts90k               uint64
	hasSessionPTS        bool
	prevSessionPTS       uint64
	videoDebt90k         uint64
	lastDur90k           uint32
	pendingLiveVideo     *fmp4.VideoSample
	pendingKeyframeAudio []gopAudioFrag
	lastAudioFrag        gopAudioFrag
	hasAudioDTS          bool
	audioDTS             uint64
	hasAudioSessPTS      bool
	prevAudioSessPTS     uint64
	lastAudioDur         uint32
	audioSlewDir         int8
	pendingAudio         []fmp4.AudioSample
	pendingAudioBase     uint64
	subscribers          map[*liveSubscriber]struct{}
	activeViewers        int
	pendingViewers       int
	relayViewers         int
}

func newStreamPipeline(
	cfg streamConfig,
	relay *rtsp.RelayServer,
	recorder *segmentRecorder,
	recordCheck func() (string, bool),
	logger *slog.Logger,
) *streamPipeline {
	if cfg.reconnectMaxDelay <= 0 {
		cfg.reconnectMaxDelay = 30 * time.Second
	}
	if cfg.watchIdleTimeout <= 0 {
		cfg.watchIdleTimeout = 15 * time.Second
	}
	if cfg.frameWatchdogTimeout <= 0 {
		cfg.frameWatchdogTimeout = defaultVideoFrameWatchdogTimeout
	}
	if logger == nil {
		logger = slog.Default()
	}
	var paths []string
	if relay != nil {
		slug := strings.Trim(cfg.slug, "/")
		if slug == "" {
			slug = cfg.cameraID
		}
		paths = append(paths, slug+"/"+cfg.variant)
		if cfg.fallbackRelayVariant != "" {
			paths = append(paths, slug+"/"+cfg.fallbackRelayVariant)
		}
	}
	return &streamPipeline{
		relayPaths:   paths,
		cfg:          cfg,
		relay:        relay,
		recorder:     recorder,
		recordCheck:  recordCheck,
		logger:       logger,
		state:        "offline",
		readyCh:      make(chan struct{}),
		subscribers:  make(map[*liveSubscriber]struct{}),
		lastDur90k:   fmp4.VideoTimescale / 10,
		lastAudioDur: 1024,
	}
}

func (p *streamPipeline) hwStatus() HWAccelStatus {
	if p.cfg.hwStatusFn != nil {
		return p.cfg.hwStatusFn()
	}
	return probeHWAccel(context.Background(), "", HWAccelAuto, "")
}

func (p *streamPipeline) needsVideoTranscode() bool {
	return strings.EqualFold(p.cfg.videoTranscode, VideoTranscodeH264) ||
		p.cfg.targetWidth > 0 ||
		p.cfg.targetHeight > 0 ||
		p.cfg.targetBitrateKbps > 0
}

func (p *streamPipeline) publishRelayStream(sdp string) {
	for _, path := range p.relayPaths {
		p.relay.PublishStream(path, sdp)
	}
}

func (p *streamPipeline) unpublishRelayStream() {
	for _, path := range p.relayPaths {
		p.relay.UnpublishStream(path)
	}
}

func (p *streamPipeline) pushRelayVideo(packets []rtsp.RTPPacket, keyframe bool) {
	for _, path := range p.relayPaths {
		p.relay.PushVideo(path, packets, keyframe)
	}
}

func (p *streamPipeline) pushRelayAudio(rawRTP []byte) {
	for _, path := range p.relayPaths {
		p.relay.PushRTP(path, 2, rawRTP)
	}
}

func (p *streamPipeline) start(parentCtx context.Context) {
	p.lifecycleMu.Lock()
	defer p.lifecycleMu.Unlock()

	p.mu.Lock()
	if p.retired || p.running || p.cfg.streamURL == "" {
		p.mu.Unlock()
		return
	}
	if p.idleTimer != nil {
		p.idleTimer.Stop()
		p.idleTimer = nil
	}
	ctx, cancel := context.WithCancel(parentCtx)
	p.cancel = cancel
	p.running = true
	prevState := p.state
	p.state = "connecting"
	p.lastError = ""
	p.mu.Unlock()

	if prevState != "connecting" {
		p.notifyStateChange()
	}

	p.wg.Go(func() {
		p.runLoop(ctx)
	})
}

func (p *streamPipeline) notifyStateChange() {
	if p.cfg.onStateChange != nil {
		p.cfg.onStateChange(p.cfg.cameraID)
	}
}

func (p *streamPipeline) stop() {
	p.lifecycleMu.Lock()
	defer p.lifecycleMu.Unlock()
	p.stopLocked(false)
}

func (p *streamPipeline) stopIfIdle() {
	p.lifecycleMu.Lock()
	defer p.lifecycleMu.Unlock()
	p.stopLocked(true)
}

func (p *streamPipeline) stopLocked(onlyIfIdle bool) {
	p.mu.Lock()
	if p.retired || onlyIfIdle && (!p.running || p.activeViewers > 0 || p.pendingViewers > 0 || p.relayViewers > 0) {
		p.mu.Unlock()
		return
	}
	if p.idleTimer != nil {
		p.idleTimer.Stop()
		p.idleTimer = nil
	}
	if !onlyIfIdle {
		p.retired = true
		if !p.readyClosed {
			p.readyClosed = true
			close(p.readyCh)
		}
	}
	cancel := p.cancel
	p.cancel = nil
	p.running = false
	for sub := range p.subscribers {
		close(sub.done)
	}
	clear(p.subscribers)
	p.activeViewers = 0
	p.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	p.wg.Wait()

	p.unpublishRelayStream()
	if p.recorder != nil {
		p.recorder.Finalize()
	}

	p.mu.Lock()
	prevState := p.state
	p.state = "offline"
	p.transcodeActive = false
	p.hwaccelBackend = ""
	if onlyIfIdle {
		p.readyCh = make(chan struct{})
		p.readyClosed = false
	}
	p.initSeg = nil
	p.initDirty = false
	p.initHasAudio = false
	p.latestKeyframe = nil
	p.latestGOP = nil
	p.hasDTS = false
	p.dts90k = 0
	p.hasSessionPTS = false
	p.prevSessionPTS = 0
	p.videoDebt90k = 0
	p.pendingLiveVideo = nil
	p.pendingKeyframeAudio = nil
	p.lastAudioFrag = gopAudioFrag{}
	p.hasAudioDTS = false
	p.audioDTS = 0
	p.hasAudioSessPTS = false
	p.prevAudioSessPTS = 0
	p.audioSlewDir = 0
	p.pendingAudio = p.pendingAudio[:0]
	p.pendingAudioBase = 0
	p.fragSeq = 0
	p.mu.Unlock()

	if prevState != "offline" {
		p.notifyStateChange()
	}
}

func (p *streamPipeline) finalizeRecordingIfIdle() {
	if p.recorder == nil {
		return
	}
	if p.recordCheck != nil {
		if _, ok := p.recordCheck(); ok {
			return
		}
	}
	if p.recorder.Active() {
		p.recorder.Finalize()
		p.mu.Lock()
		changed := false
		if p.running && p.state == "recording" {
			p.state = "online"
			changed = true
		}
		p.mu.Unlock()
		if changed {
			p.notifyStateChange()
		}
	}
}

func (p *streamPipeline) waitReady(ctx context.Context, parentCtx context.Context, timeout time.Duration) error {
	p.start(parentCtx)

	p.mu.RLock()
	ready := p.readyClosed
	ch := p.readyCh
	p.mu.RUnlock()
	if !ready {
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(timeout):
			return ErrStreamUnavailable
		}
	}

	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.retired {
		return ErrStreamUnavailable
	}
	return nil
}

func (p *streamPipeline) codecInfo(parentCtx context.Context) (mimeCodec, videoCodec, audioCodec string, err error) {
	p.claimPendingViewer()
	defer p.releasePendingViewer()

	ctx, cancel := context.WithTimeout(parentCtx, codecWaitTimeout)
	defer cancel()

	if err := p.waitReady(ctx, parentCtx, codecWaitTimeout); err != nil {
		return "", "", "", err
	}

	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.retired {
		return "", "", "", ErrStreamUnavailable
	}
	return p.mimeCodec, p.videoCodec, p.audioCodec, nil
}

func (p *streamPipeline) streamLiveFMP4(ctx context.Context, parentCtx context.Context, w io.Writer, flush func()) error {
	p.claimPendingViewer()
	if err := p.waitReady(ctx, parentCtx, codecWaitTimeout); err != nil {
		p.releasePendingViewer()
		return err
	}

	sub, initSeg, burst := p.promotePendingToSubscriber()
	if sub == nil {
		return ErrStreamUnavailable
	}
	defer p.removeSubscriber(sub)

	// WebSocket clients need the codec string from the same generation as
	// the init segment. Plain HTTP writers still receive only MP4 bytes.
	if cw, ok := w.(interface{ WriteCodecs(string) error }); ok {
		if err := cw.WriteCodecs(sub.mimeCodec); err != nil {
			return err
		}
	}
	if len(initSeg) > 0 {
		if _, err := w.Write(initSeg); err != nil {
			return err
		}
	}
	for _, frag := range burst {
		if sub.overflowed.Load() {
			return nil
		}
		if _, err := w.Write(frag); err != nil {
			return err
		}
	}
	if flush != nil {
		flush()
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-sub.done:
			if sub.overflowed.Load() {
				return nil
			}
			return drainSubscriberFragments(sub, w, flush)
		case frag := <-sub.ch:
			if sub.overflowed.Load() {
				return nil
			}
			if _, err := w.Write(frag); err != nil {
				return err
			}
			if flush != nil {
				flush()
			}
		}
	}
}

func drainSubscriberFragments(sub *liveSubscriber, w io.Writer, flush func()) error {
	for {
		select {
		case frag := <-sub.ch:
			if _, err := w.Write(frag); err != nil {
				return err
			}
			if flush != nil {
				flush()
			}
		default:
			return nil
		}
	}
}

func (p *streamPipeline) claimPendingViewer() {
	p.mu.Lock()
	p.pendingViewers++
	if p.idleTimer != nil {
		p.idleTimer.Stop()
		p.idleTimer = nil
	}
	p.mu.Unlock()
}

func (p *streamPipeline) releasePendingViewer() {
	p.mu.Lock()
	if p.pendingViewers > 0 {
		p.pendingViewers--
	}
	p.mu.Unlock()
	p.scheduleIdleStopIfWatchOnly()
}

func (p *streamPipeline) promotePendingToSubscriber() (*liveSubscriber, []byte, [][]byte) {
	sub := &liveSubscriber{
		ch:   make(chan []byte, liveSubscriberBuffer),
		done: make(chan struct{}),
	}
	p.mu.Lock()
	if p.pendingViewers > 0 {
		p.pendingViewers--
	}
	if p.retired {
		p.mu.Unlock()
		return nil, nil, nil
	}
	if p.idleTimer != nil {
		p.idleTimer.Stop()
		p.idleTimer = nil
	}
	sub.mimeCodec = p.mimeCodec
	sub.waitForKeyframe = len(p.latestGOP) == 0
	p.subscribers[sub] = struct{}{}
	p.activeViewers = len(p.subscribers)
	initCopy := bytes.Clone(p.initSeg)
	burst := make([][]byte, len(p.latestGOP))
	copy(burst, p.latestGOP)
	p.mu.Unlock()
	return sub, initCopy, burst
}

func (p *streamPipeline) removeSubscriber(sub *liveSubscriber) {
	p.mu.Lock()
	if _, ok := p.subscribers[sub]; ok {
		delete(p.subscribers, sub)
		close(sub.done)
	}
	p.activeViewers = len(p.subscribers)
	p.mu.Unlock()
	p.scheduleIdleStopIfWatchOnly()
}

func (p *streamPipeline) scheduleIdleStopIfWatchOnly() {
	if p.cfg.mode != ModeWatchOnly {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.running || p.activeViewers > 0 || p.pendingViewers > 0 || p.relayViewers > 0 {
		return
	}
	if p.idleTimer != nil {
		p.idleTimer.Stop()
	}
	p.idleTimer = time.AfterFunc(p.cfg.watchIdleTimeout, p.stopIfIdle)
}

func (p *streamPipeline) adjustRelayViewers(delta int) {
	p.mu.Lock()
	p.relayViewers += delta
	if p.relayViewers < 0 {
		p.relayViewers = 0
	}
	if delta > 0 && p.idleTimer != nil {
		p.idleTimer.Stop()
		p.idleTimer = nil
	}
	p.mu.Unlock()
	if delta < 0 {
		p.scheduleIdleStopIfWatchOnly()
	}
}

func (p *streamPipeline) touchIdleTimer() {
	p.scheduleIdleStopIfWatchOnly()
}

func (p *streamPipeline) keyframeMP4() []byte {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if len(p.initSeg) == 0 || len(p.latestKeyframe) == 0 {
		return nil
	}
	out := make([]byte, 0, len(p.initSeg)+len(p.latestKeyframe))
	out = append(out, p.initSeg...)
	out = append(out, p.latestKeyframe...)
	return out
}

func (p *streamPipeline) stats() RuntimeStats {
	p.mu.RLock()
	defer p.mu.RUnlock()

	now := time.Now()
	cutoff := now.Add(-2 * time.Second)
	var frames int
	var totalBytes int64
	for _, s := range p.statsWindow {
		if s.at.After(cutoff) {
			frames++
			totalBytes += int64(s.bytes)
		}
	}
	fps := (frames + 1) / 2
	if frames == 0 {
		fps = 0
	}
	bitrate := totalBytes * 8 / 2

	var lastFrame *time.Time
	if p.lastFrameAt != nil {
		t := *p.lastFrameAt
		lastFrame = &t
	}
	return RuntimeStats{
		State:            p.state,
		VideoCodec:       p.videoCodec,
		AudioCodec:       p.audioCodec,
		MimeCodec:        p.mimeCodec,
		LastError:        p.lastError,
		Width:            p.width,
		Height:           p.height,
		FPS:              fps,
		Viewers:          p.activeViewers + p.relayViewers,
		BitrateBps:       bitrate,
		LastFrameAt:      lastFrame,
		TranscodeActive:  p.transcodeActive,
		HWAccelBackend:   p.hwaccelBackend,
		SourceVideoCodec: p.sourceVideoCodec,
		SourceAudioCodec: p.sourceAudioCodec,
	}
}

func (p *streamPipeline) runLoop(ctx context.Context) {
	defer func() {
		if p.recorder != nil {
			p.recorder.Finalize()
		}
	}()

	if isMockURL(p.cfg.streamURL) {
		p.runMockLoop(ctx)
		return
	}

	backoff := retry.Backoff{
		Initial: 500 * time.Millisecond,
		Max:     p.cfg.reconnectMaxDelay,
	}
	for {
		if ctx.Err() != nil {
			return
		}
		started := time.Now()
		err := p.runOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		// Live timestamps continue across reconnects, but a recording must not
		// span the outage. The next session opens a new segment on its first IDR.
		if p.recorder != nil {
			p.recorder.Finalize()
		}
		if time.Since(started) > 3*time.Second {
			backoff.Reset()
		}
		if err != nil {
			p.mu.Lock()
			prevState := p.state
			prevErr := p.lastError
			p.state = "reconnecting"
			p.lastError = err.Error()
			p.mu.Unlock()
			if prevState != "reconnecting" || prevErr != err.Error() {
				p.notifyStateChange()
			}
			p.logger.Debug("rtsp stream disconnected, reconnecting",
				"camera_id", p.cfg.cameraID, "variant", p.cfg.variant, "err", err)
		}
		if waitErr := backoff.Wait(ctx); waitErr != nil {
			return
		}
	}
}

func (p *streamPipeline) runOnce(ctx context.Context) error {
	audioMode := p.effectiveAudioMode()
	if !isRTSPURL(p.cfg.streamURL) {
		return p.runFFmpegOnce(ctx, false, audioMode)
	}
	if p.needsVideoTranscode() {
		return p.runRTSPVideoTranscodeOnce(ctx, audioMode)
	}
	if audioMode == AudioTranscodeAAC {
		return p.runRTSPWithAACPreference(ctx)
	}

	err := p.runRTSPOnce(ctx)
	if errors.Is(err, rtsp.ErrUnsupportedVideoCodec) {
		return p.runFFmpegOnce(ctx, false, audioMode)
	}
	return err
}

// startVideoFrameWatchdog monitors lastVideoFrameNano on a connected ingest/transcode session.
// If 0 video frames arrive for > frameWatchdogTimeout (default 20s), it cancels the session
// context to force full teardown and reconnect (defeating deadlocked camera DSPs and hung FFmpeg).
func (p *streamPipeline) startVideoFrameWatchdog(parentCtx context.Context, source string) (context.Context, func(), func() bool) {
	timeout := p.cfg.frameWatchdogTimeout
	if timeout <= 0 {
		timeout = defaultVideoFrameWatchdogTimeout
	}
	sessionCtx, cancel := context.WithCancel(parentCtx)
	p.lastVideoFrameNano.Store(time.Now().UnixNano())
	var triggered atomic.Bool

	tickInterval := min(max(timeout/4, 10*time.Millisecond), time.Second)
	done := make(chan struct{})
	var stopOnce sync.Once
	go func() {
		ticker := time.NewTicker(tickInterval)
		defer ticker.Stop()
		for {
			select {
			case <-sessionCtx.Done():
				return
			case <-done:
				return
			case <-ticker.C:
				last := p.lastVideoFrameNano.Load()
				elapsed := time.Since(time.Unix(0, last))
				if elapsed > timeout {
					triggered.Store(true)
					p.logger.Warn("video frame starvation watchdog triggered",
						"camera_id", p.cfg.cameraID,
						"variant", p.cfg.variant,
						"source", source,
						"idle", elapsed.Round(time.Millisecond),
						"timeout", timeout,
					)
					cancel()
					return
				}
			}
		}
	}()

	stop := func() {
		stopOnce.Do(func() {
			close(done)
			cancel()
		})
	}
	return sessionCtx, stop, triggered.Load
}

func (p *streamPipeline) runRTSPWithAACPreference(ctx context.Context) error {
	sdp, err := rtsp.Describe(ctx, p.cfg.streamURL, rtsp.ClientOptions{
		Transport:             p.cfg.transport,
		Username:              p.cfg.username,
		Password:              p.cfg.password,
		TLSInsecureSkipVerify: true,
	})
	if err != nil {
		return err
	}
	p.recordSourceCodecs(sdp)

	vt := sdp.AnyVideoTrack()
	if vt == nil {
		return errors.New("rtsp stream has no video track")
	}
	if vt.Codec != "h264" && vt.Codec != "h265" {
		return p.runFFmpegOnce(ctx, false, AudioTranscodeAAC)
	}
	at := sdp.AnyAudioTrack()
	if at != nil && at.Codec != "aac" && at.Codec != "pcma" && at.Codec != "pcmu" {
		// Exotic non-AAC/non-G.711 audio (e.g. Opus/MP2): fall back to single-process FFmpeg transcode.
		return p.runFFmpegOnce(ctx, true, AudioTranscodeAAC)
	}
	// Source has native AAC, G.711 (PCMA/PCMU), or no audio: keep video 100% on the pure-Go
	// gortsplib RTP fast path (using a lightweight audio-only PCM->AAC pipe for G.711).
	return p.runRTSPOnce(ctx)
}

func (p *streamPipeline) effectiveAudioMode() string {
	switch strings.ToLower(strings.TrimSpace(p.cfg.audioTranscode)) {
	case AudioTranscodeNone:
		return AudioTranscodeNone
	case AudioTranscodeAAC:
		return AudioTranscodeAAC
	default:
		return AudioTranscodeCopy
	}
}

func (p *streamPipeline) recordSourceCodecs(sdp *rtsp.SDP) {
	if sdp == nil {
		return
	}
	p.mu.Lock()
	if vt := sdp.AnyVideoTrack(); vt != nil {
		p.sourceVideoCodec = strings.ToUpper(fmp4.CanonicalCodec(vt.Codec))
	}
	if at := sdp.AnyAudioTrack(); at != nil {
		p.sourceAudioCodec = strings.ToUpper(fmp4.CanonicalCodec(at.Codec))
	} else {
		p.sourceAudioCodec = ""
	}
	p.mu.Unlock()
}

func (p *streamPipeline) beginSession() {
	p.mu.Lock()
	p.flushPendingLiveLocked()
	p.hasSessionPTS = false
	p.prevSessionPTS = 0
	p.videoDebt90k = 0
	p.hasAudioSessPTS = false
	p.prevAudioSessPTS = 0
	p.mu.Unlock()
}

func (p *streamPipeline) endSession() []byte {
	for _, path := range p.relayPaths {
		p.relay.SourceDisconnected(path)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	last := p.flushPendingLiveLocked()
	// Keep the timeline and subscribers, but never prime a new viewer
	// with frames from the previous camera connection.
	p.latestGOP = nil
	p.latestKeyframe = nil
	p.lastAudioFrag = gopAudioFrag{}
	return last
}

func (p *streamPipeline) flushPendingLiveLocked() []byte {
	videoFrag := p.flushPendingLiveVideoLocked()
	p.flushPendingAudioLocked()
	p.pendingKeyframeAudio = p.pendingKeyframeAudio[:0]
	return videoFrag
}

func (p *streamPipeline) flushPendingLiveVideoLocked() []byte {
	if p.pendingLiveVideo == nil || len(p.initSeg) == 0 {
		p.pendingLiveVideo = nil
		return nil
	}
	emitted := *p.pendingLiveVideo
	p.pendingLiveVideo = nil
	emitted.Duration90k = max(p.lastDur90k, minVideoStep90k)
	p.fragSeq++
	frag, err := fmp4.BuildVideoFragment(p.fragSeq, 1, emitted.PTS90k, []fmp4.VideoSample{emitted})
	if err != nil {
		return nil
	}
	p.publishLiveFragmentLocked(frag, emitted.IsKeyframe, emitted.PTS90k)
	return frag
}

func (p *streamPipeline) runMockLoop(ctx context.Context) {
	p.beginSession()
	defer p.endSession()
	p.mu.Lock()
	p.transcodeActive = false
	p.hwaccelBackend = ""
	p.sourceVideoCodec = "H264"
	p.sourceAudioCodec = ""
	p.clearAudioTrackLocked()
	p.mu.Unlock()

	fps, gop := parseMockParams(p.cfg.streamURL)
	gen := rtsp.NewSyntheticGenerator(fps, gop, false)
	p.publishRelayStream(gen.SDP())

	interval := max(time.Second/time.Duration(fps), 5*time.Millisecond)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	emit := func() {
		frame := gen.NextFrame()
		p.pushRelayVideo(frame.RTPPackets, frame.AccessUnit.IsKeyframe)
		p.handleAccessUnit(ctx, frame.AccessUnit)
	}

	emit()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			emit()
		}
	}
}

func (p *streamPipeline) runRTSPOnce(ctx context.Context) error {
	p.beginSession()
	defer p.endSession()
	p.mu.Lock()
	prevState := p.state
	p.state = "connecting"
	p.transcodeActive = false
	p.hwaccelBackend = ""
	p.mu.Unlock()
	if prevState != "connecting" {
		p.notifyStateChange()
	}

	client, err := rtsp.Dial(ctx, p.cfg.streamURL, rtsp.ClientOptions{
		Transport:             p.cfg.transport,
		Username:              p.cfg.username,
		Password:              p.cfg.password,
		TLSInsecureSkipVerify: true,
	})
	if err != nil {
		return err
	}
	defer func() { _ = client.Close() }()

	sdp := client.SDP()
	p.recordSourceCodecs(sdp)
	vt := sdp.VideoTrack()
	if vt == nil {
		return rtsp.ErrUnsupportedVideoCodec
	}

	videoCh := client.VideoChannel()
	audioCh, hasAudio := client.AudioChannel()
	aacDep, audioTx, relayAudio := p.setupRTSPAudio(ctx, client, sdp, hasAudio)
	if audioTx != nil {
		defer audioTx.Close()
	}
	nativeAAC := aacDep != nil

	videoSession := newRTSPVideoSession(p, sdp.SessionName, vt, relayAudio)
	p.publishRelayStream(buildNormalizedRelaySDP(sdp.SessionName, &videoSession.relayVideoTrack, relayAudio))

	sessionCtx, stopWatchdog, watchdogTriggered := p.startVideoFrameWatchdog(ctx, "rtsp")
	defer stopWatchdog()

	runErr := client.Run(sessionCtx, func(ch uint8, pkt rtsp.RTPPacket) {
		if nativeAAC && ch == audioCh {
			p.pushRelayAudio(pkt.Raw)
			for _, audioAU := range aacDep.Push(pkt) {
				p.handleAudioUnit(ctx, audioAU)
			}
			return
		}
		if ch != videoCh {
			return
		}
		videoSession.onPacket(ctx, pkt)
	})
	if watchdogTriggered() && ctx.Err() == nil {
		return errVideoFrameStarvation
	}
	return runErr
}

type rtspVideoSession struct {
	p               *streamPipeline
	sessionName     string
	relayVideoTrack rtsp.MediaTrack
	relayAudio      *rtsp.MediaTrack
	relayVPS        []byte
	relaySPS        []byte
	relayPPS        []byte
	h264Dep         *rtsp.H264Depacketizer
	h265Dep         *rtsp.H265Depacketizer
	h264RelayPkt    *rtsp.H264Packetizer
	h265RelayPkt    *rtsp.H265Packetizer
	pending         []rtsp.RTPPacket
	seqOffset       uint16
	lastPictureTS   uint32
	hasPicture      bool
	partial         bool
}

func newRTSPVideoSession(p *streamPipeline, sessionName string, vt, relayAudio *rtsp.MediaTrack) *rtspVideoSession {
	s := &rtspVideoSession{
		p:               p,
		sessionName:     sessionName,
		relayVideoTrack: *vt,
		relayAudio:      relayAudio,
		relayVPS:        bytes.Clone(vt.VPS),
		relaySPS:        bytes.Clone(vt.SPS),
		relayPPS:        bytes.Clone(vt.PPS),
	}
	if vt.Codec == fmp4.CodecH265 {
		s.h265Dep = rtsp.NewH265Depacketizer(vt.VPS, vt.SPS, vt.PPS)
	} else {
		s.h264Dep = rtsp.NewH264Depacketizer(vt.SPS, vt.PPS)
	}
	return s
}

func (s *rtspVideoSession) maybeRepublishSDP(vps, sps, pps []byte) {
	changed := false
	if len(vps) > 0 && !bytes.Equal(s.relayVPS, vps) {
		s.relayVPS = bytes.Clone(vps)
		changed = true
	}
	if len(sps) > 0 && !bytes.Equal(s.relaySPS, sps) {
		s.relaySPS = bytes.Clone(sps)
		changed = true
	}
	if len(pps) > 0 && !bytes.Equal(s.relayPPS, pps) {
		s.relayPPS = bytes.Clone(pps)
		changed = true
	}
	if !changed {
		return
	}
	s.relayVideoTrack.VPS = s.relayVPS
	s.relayVideoTrack.SPS = s.relaySPS
	s.relayVideoTrack.PPS = s.relayPPS
	s.p.publishRelayStream(buildNormalizedRelaySDP(s.sessionName, &s.relayVideoTrack, s.relayAudio))
}

func (s *rtspVideoSession) packetizeSanitized(au rtsp.AccessUnit, ts uint32) {
	nalus := ensureRelayKeyframeParams(au)
	if len(nalus) == 0 {
		return
	}
	var pkts []rtsp.RTPPacket
	if au.Codec == fmp4.CodecH265 {
		if s.h265RelayPkt == nil {
			s.h265RelayPkt = rtsp.NewH265Packetizer(s.relayVideoTrack.PayloadType, 0x0B1D2002, 1200)
		}
		pkts = s.h265RelayPkt.Packetize(nalus, uint64(ts))
	} else {
		if s.h264RelayPkt == nil {
			s.h264RelayPkt = rtsp.NewH264Packetizer(s.relayVideoTrack.PayloadType, 0x0B1D2001, 1200)
		}
		pkts = s.h264RelayPkt.Packetize(nalus, uint64(ts))
	}
	if len(pkts) == 0 {
		return
	}
	// Replace exactly this source packet range. A repaired frame may take a
	// different number of packets, so shift subsequent raw packets as well.
	start := s.pending[0].SequenceNumber + s.seqOffset
	for i := range pkts {
		pkts[i].SetSequenceNumber(start + uint16(i))
	}
	s.seqOffset += uint16(len(pkts) - len(s.pending))
	s.p.pushRelayVideo(pkts, au.IsKeyframe)
}

func (s *rtspVideoSession) forwardPending(keyframe bool) {
	if s.seqOffset != 0 {
		for i := range s.pending {
			s.pending[i].SetSequenceNumber(s.pending[i].SequenceNumber + s.seqOffset)
		}
	}
	s.p.pushRelayVideo(s.pending, keyframe)
}

func (s *rtspVideoSession) onPacket(ctx context.Context, pkt rtsp.RTPPacket) {
	// Keep one unmarked packet until the next header tells us whether it
	// ends the frame. Depacketization and relay must agree on the boundary
	// even when the next timestamp starts with an unfinished FU.
	if n := len(s.pending); n > 0 {
		if prev := &s.pending[n-1]; prev.Timestamp != pkt.Timestamp {
			prev.SetMarker(true)
		}
		s.consumePending(ctx)
	}
	// An early marker cannot end a fragmented NALU. A timestamp change
	// will still close the group if the final fragment never arrives.
	if pkt.Marker && pkt.FragmentContinues(s.h265Dep != nil) {
		pkt.SetMarker(false)
	}
	s.pending = append(s.pending, pkt)
	if pkt.Marker {
		s.consumePending(ctx)
	}
}

func (s *rtspVideoSession) consumePending(ctx context.Context) {
	pkt := s.pending[len(s.pending)-1]
	var aus []rtsp.AccessUnit
	var metadata rtsp.VideoMetadata
	if s.h265Dep != nil {
		aus, metadata = s.h265Dep.PushForRelay(pkt)
		s.maybeRepublishSDP(s.h265Dep.VPS(), s.h265Dep.SPS(), s.h265Dep.PPS())
	} else {
		aus, metadata = s.h264Dep.PushForRelay(pkt)
	}

	// Keep every frame that can fit the replay cache intact. A large IDR
	// can span hundreds of fragments before the decoder can identify it.
	if !pkt.Marker && len(s.pending) < rtsp.MaxRelayGOPPackets {
		return
	}
	// FFmpeg assigns a separately marked trailing SEI's timestamp to
	// the next picture. Omit only that group and close its sequence range.
	// A prefix SEI following separately marked parameter sets must survive.
	if metadata == rtsp.SuppressedSEI && s.hasPicture && pkt.Timestamp == s.lastPictureTS && !s.partial {
		s.seqOffset -= uint16(len(s.pending))
	} else if len(aus) == 0 && (!pkt.Marker || metadata != rtsp.NoVideoMetadata) {
		s.forwardPending(false)
	}
	for _, au := range aus {
		s.hasPicture, s.lastPictureTS = true, pkt.Timestamp
		s.maybeRepublishSDP(au.VPS, au.SPS, au.PPS)
		// Once a large frame's prefix has been sent, only forward its tail.
		if au.Sanitized && !s.partial {
			s.packetizeSanitized(au, pkt.Timestamp)
		} else {
			s.forwardPending(au.IsKeyframe && !s.partial)
		}
		s.p.handleAccessUnit(ctx, au)
	}

	clear(s.pending)
	s.pending = s.pending[:0]
	s.partial = !pkt.Marker
}

func ensureRelayKeyframeParams(au rtsp.AccessUnit) [][]byte {
	if !au.IsKeyframe {
		return au.RelayNALUs
	}
	var prefix [][]byte
	if au.Codec == fmp4.CodecH265 {
		if len(au.VPS) > 0 && !containsNALU(au.RelayNALUs, au.VPS) {
			prefix = append(prefix, au.VPS)
		}
		if len(au.SPS) > 0 && !containsNALU(au.RelayNALUs, au.SPS) {
			prefix = append(prefix, au.SPS)
		}
		if len(au.PPS) > 0 && !containsNALU(au.RelayNALUs, au.PPS) {
			prefix = append(prefix, au.PPS)
		}
	} else {
		if len(au.SPS) > 0 && !containsNALU(au.RelayNALUs, au.SPS) {
			prefix = append(prefix, au.SPS)
		}
		if len(au.PPS) > 0 && !containsNALU(au.RelayNALUs, au.PPS) {
			prefix = append(prefix, au.PPS)
		}
	}
	if len(prefix) == 0 {
		return au.RelayNALUs
	}
	out := make([][]byte, 0, len(prefix)+len(au.RelayNALUs))
	out = append(out, prefix...)
	out = append(out, au.RelayNALUs...)
	return out
}

func containsNALU(nalus [][]byte, target []byte) bool {
	for _, n := range nalus {
		if bytes.Equal(n, target) {
			return true
		}
	}
	return false
}

func (p *streamPipeline) setupRTSPAudio(
	ctx context.Context,
	client *rtsp.Client,
	sdp *rtsp.SDP,
	hasAudio bool,
) (aacDep *rtsp.AACDepacketizer, audioTx *pcmAACTranscoder, relayAudio *rtsp.MediaTrack) {
	audioMode := p.effectiveAudioMode()
	if audioMode != AudioTranscodeNone && hasAudio {
		if at := sdp.AudioTrack(); at != nil {
			dep := rtsp.NewAACDepacketizer(at.ClockRate, at.Channels, at.AudioConfig, at.FMTP)
			p.mu.Lock()
			p.setAudioTrackLocked(dep.SampleRate(), dep.Channels(), dep.AudioConfig())
			p.mu.Unlock()
			return dep, nil, at
		}
	}
	if audioMode == AudioTranscodeAAC {
		if tx, track := p.setupG711AudioTranscoder(ctx, client); tx != nil {
			return nil, tx, track
		}
	}
	p.mu.Lock()
	p.clearAudioTrackLocked()
	p.mu.Unlock()
	return nil, nil, nil
}

func (p *streamPipeline) setupG711AudioTranscoder(ctx context.Context, client *rtsp.Client) (*pcmAACTranscoder, *rtsp.MediaTrack) {
	_, g711Rate, g711Ch, hasG711 := client.G711Audio()
	if !hasG711 {
		return nil, nil
	}
	hw := p.hwStatus()
	if !hw.FFmpegAvailable || hw.FFmpegPath == "" {
		return nil, nil
	}
	asc := rtsp.BuildAudioSpecificConfig(aacTranscodeSampleRate, aacTranscodeChannels)
	aacRelayPkt := rtsp.NewAACPacketizer(97, 0x0B1D1003)
	audioTx, err := startPCMAACTranscoder(ctx, hw.FFmpegPath, g711Rate, g711Ch, func(au rtsp.AACAccessUnit) {
		if pkt := aacRelayPkt.Packetize(au.Data, au.PTS); len(pkt.Raw) > 0 {
			p.pushRelayAudio(pkt.Raw)
		}
		p.handleAudioUnit(ctx, au)
	}, p.logger)
	if err != nil {
		p.logger.Warn("failed to start audio-only G.711->AAC transcoder, continuing video-only",
			"camera_id", p.cfg.cameraID, "variant", p.cfg.variant, "err", err)
		return nil, nil
	}
	p.mu.Lock()
	p.transcodeActive = true
	p.hwaccelBackend = HWAccelSoftware
	p.setAudioTrackLocked(aacTranscodeSampleRate, aacTranscodeChannels, asc)
	p.mu.Unlock()
	client.OnG711Audio = func(_ uint64, mulaw bool, _ uint32, _ uint16, payload []byte) {
		audioTx.PushG711(payload, mulaw)
	}
	return audioTx, &rtsp.MediaTrack{
		Type:        "audio",
		Codec:       fmp4.CodecAAC,
		PayloadType: 97,
		ClockRate:   aacTranscodeSampleRate,
		Channels:    aacTranscodeChannels,
		AudioConfig: asc,
	}
}

func buildNormalizedRelaySDP(sessionName string, vt, at *rtsp.MediaTrack) string {
	videoCopy := *vt
	videoCopy.ControlURL = "trackID=0"
	tracks := []rtsp.MediaTrack{videoCopy}
	if at != nil {
		audioCopy := *at
		audioCopy.ControlURL = "trackID=1"
		tracks = append(tracks, audioCopy)
	}
	return rtsp.BuildSDP(sessionName, tracks)
}

func (p *streamPipeline) handleAccessUnit(ctx context.Context, au rtsp.AccessUnit) {
	if len(au.DataAVCC) == 0 {
		return
	}
	p.lastVideoFrameNano.Store(time.Now().UnixNano())

	initSeg, sample, meta, _, metaChanged, ok := p.processAccessUnit(au)
	if !ok {
		return
	}

	// Record if eligible (main stream in continuous or active event window).
	nextState := "online"
	if p.recorder != nil && p.recordCheck != nil {
		if trigger, shouldRec := p.recordCheck(); shouldRec {
			if err := p.recorder.WriteSample(ctx, sample, initSeg, meta, trigger); err != nil {
				p.logger.Warn("recorder WriteSample failed", "camera_id", p.cfg.cameraID, "err", err)
			}
			if p.recorder.Active() {
				nextState = "recording"
			}
		} else if p.recorder.Active() {
			p.recorder.Finalize()
		}
	}

	p.mu.Lock()
	stateChanged := p.state != nextState
	p.state = nextState
	p.mu.Unlock()
	if stateChanged || metaChanged {
		p.notifyStateChange()
	}
}

func (p *streamPipeline) handleAudioUnit(_ context.Context, au rtsp.AACAccessUnit) {
	if len(au.Data) == 0 || p.effectiveAudioMode() == AudioTranscodeNone {
		return
	}

	sample, _, ok := p.processAudioUnit(au)
	if !ok {
		return
	}
	if p.recorder != nil && p.recordCheck != nil {
		if _, shouldRec := p.recordCheck(); shouldRec {
			if err := p.recorder.WriteAudioSample(sample); err != nil {
				p.logger.Warn("recorder WriteAudioSample failed", "camera_id", p.cfg.cameraID, "err", err)
			}
		}
	}
}

func (p *streamPipeline) processAccessUnit(au rtsp.AccessUnit) (
	initSeg []byte, sample fmp4.VideoSample, meta streamMeta, liveFrags [][]byte, metaChanged bool, ok bool,
) {
	p.mu.Lock()
	defer p.mu.Unlock()

	willRebuild := p.willRebuildInitSegmentLocked(au)
	hasSPS := len(p.sps) > 0 || len(au.SPS) > 0
	hasPPS := len(p.pps) > 0 || len(au.PPS) > 0
	if !hasSPS || !hasPPS {
		p.updateTrackParamsLocked(au)
		return nil, fmp4.VideoSample{}, streamMeta{}, nil, false, false
	}

	decodeTS := au.DTS90k
	if decodeTS == 0 && au.PTS90k > 0 && au.PTSOffset == 0 {
		decodeTS = au.PTS90k
	}
	dts90k := p.advanceDTSLocked(decodeTS)

	// Flush p.pendingLiveVideo (the final old-resolution / old-config frame) BEFORE
	// ensureInitSegmentLocked overwrites p.initSeg and disconnects active MSE subscribers.
	if willRebuild && len(p.initSeg) > 0 {
		p.emitPendingLiveVideoLocked(dts90k)
		p.flushPendingAudioLocked()
	}

	initOK, initChanged := p.ensureInitSegmentLocked(au)
	if !initOK {
		return nil, fmp4.VideoSample{}, streamMeta{}, nil, false, false
	}
	metaChanged = initChanged

	// 1-frame live lookahead: emit the previously buffered live video sample now that
	// the next frame's exact DTS is known, yielding 0-tick gaps and 0-tick overlaps.
	if p.pendingLiveVideo != nil {
		if fragBytes, becameReady := p.emitPendingLiveVideoLocked(dts90k); len(fragBytes) > 0 {
			if becameReady {
				metaChanged = true
			}
			liveFrags = append(liveFrags, fragBytes)
		}
	}

	// Before buffering a new keyframe, flush any trailing audio from the previous GOP so
	// the new GOP's audio starts right at the keyframe timestamp.
	if au.IsKeyframe && len(p.pendingAudio) > 0 {
		if prevAudio := p.flushPendingAudioLocked(); len(prevAudio) > 0 {
			liveFrags = append(liveFrags, prevAudio)
		}
	}

	sample = fmp4.VideoSample{
		PTS90k:      dts90k,
		PTSOffset:   au.PTSOffset,
		Duration90k: max(p.lastDur90k, minVideoStep90k),
		DataAVCC:    au.DataAVCC,
		IsKeyframe:  au.IsKeyframe,
	}
	pendingCopy := sample
	p.pendingLiveVideo = &pendingCopy

	p.recordTelemetryLocked(len(au.DataAVCC))

	meta = streamMeta{
		videoCodec: p.videoCodec,
		audioCodec: p.audioCodec,
		mimeCodec:  p.mimeCodec,
		width:      p.width,
		height:     p.height,
	}
	return bytes.Clone(p.initSeg), sample, meta, liveFrags, metaChanged, true
}

func (p *streamPipeline) emitPendingLiveVideoLocked(nextDTS90k uint64) (fragBytes []byte, becameReady bool) {
	if p.pendingLiveVideo == nil || len(p.initSeg) == 0 {
		p.pendingLiveVideo = nil
		return nil, false
	}
	emitted := *p.pendingLiveVideo
	p.pendingLiveVideo = nil
	if nextDTS90k > emitted.PTS90k {
		if diff := nextDTS90k - emitted.PTS90k; diff <= math.MaxUint32 {
			emitted.Duration90k = uint32(diff)
		}
	}
	if emitted.Duration90k == 0 {
		emitted.Duration90k = max(p.lastDur90k, minVideoStep90k)
	}
	p.fragSeq++
	fragBytes, err := fmp4.BuildVideoFragment(p.fragSeq, 1, emitted.PTS90k, []fmp4.VideoSample{emitted})
	if err != nil {
		return nil, false
	}
	becameReady = p.publishLiveFragmentLocked(fragBytes, emitted.IsKeyframe, emitted.PTS90k)
	return fragBytes, becameReady
}

func (p *streamPipeline) willRebuildInitSegmentLocked(au rtsp.AccessUnit) bool {
	if p.initDirty || len(p.initSeg) == 0 {
		return true
	}
	if len(au.SPS) > 0 && !bytes.Equal(p.sps, au.SPS) {
		return true
	}
	if len(au.PPS) > 0 && !bytes.Equal(p.pps, au.PPS) {
		return true
	}
	if len(au.VPS) > 0 && !bytes.Equal(p.vps, au.VPS) {
		return true
	}
	return p.videoCodec != "" && p.videoCodec != au.Codec
}

func (p *streamPipeline) processAudioUnit(au rtsp.AACAccessUnit) (sample fmp4.AudioSample, frag []byte, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.setAudioTrackLocked(au.SampleRate, au.Channels, au.AudioConfig)
	if !p.hasDTS || len(p.initSeg) == 0 || !p.initHasAudio {
		// Wait until the first video frame establishes the timeline and dual-track init segment.
		return fmp4.AudioSample{}, nil, false
	}

	baseDur := au.Duration
	if baseDur == 0 {
		baseDur = 1024
	}
	dts, dur := p.advanceAudioDTSLocked(au.PTS, baseDur)
	sample = fmp4.AudioSample{
		PTS:      dts,
		Duration: dur,
		Data:     au.Data,
	}
	if len(p.pendingAudio) == 0 {
		p.pendingAudioBase = dts
	}
	p.pendingAudio = append(p.pendingAudio, sample)
	if len(p.pendingAudio) >= audioBatchSize {
		frag = p.flushPendingAudioLocked()
	}
	return sample, frag, true
}

func (p *streamPipeline) flushPendingAudioLocked() []byte {
	if len(p.pendingAudio) == 0 {
		return nil
	}
	baseDTS := p.pendingAudioBase
	var totalDur uint64
	for _, s := range p.pendingAudio {
		totalDur += uint64(s.Duration)
	}
	p.fragSeq++
	frag, err := fmp4.BuildAudioFragment(p.fragSeq, 2, baseDTS, p.pendingAudio)
	p.pendingAudio = p.pendingAudio[:0]
	if err != nil {
		return nil
	}
	sampleRate := uint64(p.audioSampleRate)
	if sampleRate == 0 {
		sampleRate = 48000
	}
	item := gopAudioFrag{
		data:     frag,
		start90k: convertScale(baseDTS, fmp4.VideoTimescale, sampleRate),
		end90k:   convertScale(baseDTS+totalDur, fmp4.VideoTimescale, sampleRate),
	}
	if p.pendingLiveVideo != nil && p.pendingLiveVideo.IsKeyframe {
		if len(p.pendingKeyframeAudio) < maxGOPBufferFragments {
			p.pendingKeyframeAudio = append(p.pendingKeyframeAudio, item)
		} else {
			p.pendingKeyframeAudio[maxGOPBufferFragments-1] = item
		}
	} else {
		p.lastAudioFrag = item
	}
	// A viewer joining before the pending IDR is emitted still needs this audio
	// in the current GOP. Existing viewers receive it only once, here.
	p.publishLiveFragmentLocked(frag, false, 0)
	return frag
}

func (p *streamPipeline) setAudioTrackLocked(sampleRate uint32, channels uint16, config []byte) {
	if sampleRate == 0 {
		sampleRate = 48000
	}
	if channels == 0 {
		channels = 1
	}
	if len(config) == 0 {
		config = rtsp.BuildAudioSpecificConfig(sampleRate, channels)
	}
	changed := !p.audioEnabled || p.audioSampleRate != sampleRate || p.audioChannels != channels || !bytes.Equal(p.audioConfig, config)
	p.audioEnabled = true
	p.audioSampleRate = sampleRate
	p.audioChannels = channels
	p.audioConfig = bytes.Clone(config)
	p.audioCodec = "AAC"
	if changed {
		p.initDirty = true
	}
}

func (p *streamPipeline) clearAudioTrackLocked() {
	if p.audioEnabled {
		p.initDirty = true
	}
	p.audioEnabled = false
	p.audioSampleRate = 0
	p.audioChannels = 0
	p.audioConfig = nil
	p.audioCodec = ""
	p.pendingAudio = p.pendingAudio[:0]
	p.pendingKeyframeAudio = p.pendingKeyframeAudio[:0]
	p.lastAudioFrag = gopAudioFrag{}
	p.audioSlewDir = 0
}

func (p *streamPipeline) updateTrackParamsLocked(au rtsp.AccessUnit) (changed bool) {
	if len(au.SPS) > 0 && !bytes.Equal(p.sps, au.SPS) {
		p.sps = bytes.Clone(au.SPS)
		p.initDirty = true
		changed = true
	}
	if len(au.PPS) > 0 && !bytes.Equal(p.pps, au.PPS) {
		p.pps = bytes.Clone(au.PPS)
		p.initDirty = true
		changed = true
	}
	if len(au.VPS) > 0 && !bytes.Equal(p.vps, au.VPS) {
		p.vps = bytes.Clone(au.VPS)
		p.initDirty = true
		changed = true
	}
	if au.Width > 0 && p.width != au.Width {
		p.width = au.Width
		changed = true
	}
	if au.Height > 0 && p.height != au.Height {
		p.height = au.Height
		changed = true
	}
	if p.videoCodec != au.Codec {
		p.videoCodec = au.Codec
		p.initDirty = true
		changed = true
	}
	wantAudioCodec := ""
	if p.audioEnabled {
		wantAudioCodec = "AAC"
	}
	if p.audioCodec != wantAudioCodec {
		p.audioCodec = wantAudioCodec
		changed = true
	}
	return changed
}

func (p *streamPipeline) ensureInitSegmentLocked(au rtsp.AccessUnit) (ok bool, changed bool) {
	changed = p.updateTrackParamsLocked(au)

	if len(p.sps) == 0 || len(p.pps) == 0 {
		return false, false
	}
	if len(p.initSeg) > 0 && !p.initDirty {
		return true, changed
	}

	tracks := []fmp4.TrackConfig{
		{
			TrackID:   1,
			Codec:     au.Codec,
			Timescale: fmp4.VideoTimescale,
			Width:     uint16(p.width),
			Height:    uint16(p.height),
			SPS:       p.sps,
			PPS:       p.pps,
			VPS:       p.vps,
		},
	}
	if p.audioEnabled {
		tracks = append(tracks, fmp4.TrackConfig{
			TrackID:     2,
			Codec:       fmp4.CodecAAC,
			Timescale:   p.audioSampleRate,
			SampleRate:  p.audioSampleRate,
			Channels:    p.audioChannels,
			AudioConfig: p.audioConfig,
		})
	}
	built, err := fmp4.BuildInitSegment(tracks)
	if err != nil {
		p.lastError = err.Error()
		return false, false
	}
	if p.readyClosed && !bytes.Equal(p.initSeg, built) {
		// Codec, SPS/PPS/VPS, resolution, or track layout changed mid-stream:
		// disconnect active MSE subscribers so they reconnect cleanly with the new moov.
		for sub := range p.subscribers {
			close(sub.done)
		}
		clear(p.subscribers)
		p.activeViewers = 0
		p.pendingLiveVideo = nil
		p.latestKeyframe = nil
		p.latestGOP = nil
		p.pendingKeyframeAudio = p.pendingKeyframeAudio[:0]
		p.lastAudioFrag = gopAudioFrag{}
	}
	p.initSeg = built
	p.initDirty = false
	p.initHasAudio = p.audioEnabled
	p.mimeCodec = fmp4.CombinedMimeCodec(tracks)
	return true, true
}

func convertScale(val, num, den uint64) uint64 {
	if den == 0 {
		return 0
	}
	return (val/den)*num + ((val%den)*num)/den
}

func (p *streamPipeline) advanceAudioDTSLocked(sessionPTS uint64, baseDur uint32) (uint64, uint32) {
	if baseDur == 0 {
		baseDur = 1024
	}
	sampleRate := uint64(p.audioSampleRate)
	if sampleRate == 0 {
		sampleRate = 48000
	}
	videoInAudioUnits := convertScale(p.dts90k, sampleRate, fmp4.VideoTimescale)

	if !p.hasAudioDTS {
		p.hasAudioDTS = true
		p.audioDTS = videoInAudioUnits
		p.hasAudioSessPTS = true
		p.prevAudioSessPTS = sessionPTS
		p.lastAudioDur = baseDur
		p.audioSlewDir = 0
		return p.audioDTS, baseDur
	}

	// Strictly contiguous Track 2 tfdt: NEVER jump audioDTS forward/backward over a gap,
	// because any gap splits a muxed browser SourceBuffer into disjoint TimeRanges.
	step := uint64(p.lastAudioDur)
	if step == 0 {
		step = uint64(baseDur)
	}
	p.audioDTS += step
	if !p.hasAudioSessPTS {
		p.hasAudioSessPTS = true
		p.prevAudioSessPTS = sessionPTS
	} else if sessionPTS > p.prevAudioSessPTS {
		p.prevAudioSessPTS = sessionPTS
	}

	// Gently slew sample duration by ±64 samples (±6.25% of a 1024-sample AAC frame)
	// whenever Track 2 drifts >0.25s from Track 1, until delta returns within 0.10s.
	audioTime90k := convertScale(p.audioDTS, fmp4.VideoTimescale, sampleRate)
	delta90k := int64(audioTime90k) - int64(p.dts90k)
	switch {
	case delta90k > audioSlewEnter90k:
		p.audioSlewDir = -1
	case delta90k < -audioSlewEnter90k:
		p.audioSlewDir = 1
	case p.audioSlewDir < 0 && delta90k <= audioSlewExit90k:
		p.audioSlewDir = 0
	case p.audioSlewDir > 0 && delta90k >= -audioSlewExit90k:
		p.audioSlewDir = 0
	}

	dur := baseDur
	slew := min(uint32(audioSlewStepSamples), baseDur/8)
	switch p.audioSlewDir {
	case -1:
		if dur > slew {
			dur -= slew
		}
	case 1:
		dur += slew
	}
	p.lastAudioDur = dur
	return p.audioDTS, dur
}

func (p *streamPipeline) advanceDTSLocked(sessionPTS uint64) uint64 {
	if !p.hasDTS {
		p.hasDTS = true
		p.dts90k = 0
		p.hasSessionPTS = true
		p.prevSessionPTS = sessionPTS
		p.videoDebt90k = 0
		return 0
	}
	if !p.hasSessionPTS {
		// New ingest session after reconnect: advance monotonically without regressing.
		p.dts90k += uint64(max(p.lastDur90k, minVideoStep90k))
		p.hasSessionPTS = true
		p.prevSessionPTS = sessionPTS
		p.videoDebt90k = 0
		return p.dts90k
	}
	if sessionPTS > p.prevSessionPTS {
		rawDelta := sessionPTS - p.prevSessionPTS
		p.prevSessionPTS = sessionPTS

		var delta uint64
		switch {
		case rawDelta < minVideoStep90k:
			// Enforce 10ms minimum step during dt=1 tick bursts while recording the borrowed
			// ticks so the following catchup jump pays them back with zero wall-clock drift.
			delta = minVideoStep90k
			p.videoDebt90k += minVideoStep90k - rawDelta
		case rawDelta > 5*fmp4.VideoTimescale:
			delta = uint64(max(p.lastDur90k, minVideoStep90k))
			p.videoDebt90k = 0
		default:
			hadDebt := p.videoDebt90k > 0
			delta = rawDelta
			if hadDebt {
				surplus := delta - minVideoStep90k
				pay := min(p.videoDebt90k, surplus)
				delta -= pay
				p.videoDebt90k -= pay
			}
			if !hadDebt && delta >= minVideoStep90k && delta <= fmp4.VideoTimescale {
				p.lastDur90k = uint32(delta)
			}
		}
		p.dts90k += delta
		return p.dts90k
	}
	// sessionPTS <= prevSessionPTS: advance by last valid frame duration and NEVER move
	// prevSessionPTS backward (keep it as a monotonic high-water mark).
	p.dts90k += uint64(max(p.lastDur90k, minVideoStep90k))
	return p.dts90k
}

// Update the burst and publish under the same lock as subscriber promotion.
// A joining viewer gets each fragment from either the burst or its queue.
func (p *streamPipeline) publishLiveFragmentLocked(frag []byte, isKeyframe bool, start90k uint64) (becameReady bool) {
	if isKeyframe {
		p.latestKeyframe = frag
		p.latestGOP = append(p.latestGOP[:0], frag)
		// Retain the most recent pre-keyframe audio fragment covering/near keyframe.PTS90k
		// when pendingKeyframeAudio does not already start at or before the IDR timestamp.
		needLastAudio := len(p.lastAudioFrag.data) > 0 &&
			p.lastAudioFrag.end90k+fmp4.VideoTimescale >= start90k &&
			(len(p.pendingKeyframeAudio) == 0 || p.pendingKeyframeAudio[0].start90k > start90k)
		if needLastAudio {
			p.latestGOP = append(p.latestGOP, p.lastAudioFrag.data)
		}
		for _, aFrag := range p.pendingKeyframeAudio {
			p.latestGOP = append(p.latestGOP, aFrag.data)
		}
		if len(p.pendingKeyframeAudio) > 0 {
			p.lastAudioFrag = p.pendingKeyframeAudio[len(p.pendingKeyframeAudio)-1]
		}
		p.pendingKeyframeAudio = p.pendingKeyframeAudio[:0]
	} else if len(p.latestGOP) > 0 {
		p.latestGOP = append(p.latestGOP, frag)
	}
	// A partial GOP cannot seed a decoder. Keep the IDR for snapshots and
	// continue publishing to viewers that already received the entire GOP.
	if len(p.latestGOP) > maxGOPBufferFragments {
		p.latestGOP = nil
	}
	p.broadcastFragmentLocked(frag)
	if !p.readyClosed && len(p.initSeg) > 0 && len(p.latestGOP) > 0 {
		p.readyClosed = true
		close(p.readyCh)
		return true
	}
	return false
}

func (p *streamPipeline) recordTelemetryLocked(byteLen int) {
	now := time.Now().UTC()
	p.lastFrameAt = &now
	p.lastError = ""
	p.statsWindow = append(p.statsWindow, telemetrySample{at: now, bytes: byteLen})
	pruneBefore := now.Add(-3 * time.Second)
	keepIdx := 0
	for keepIdx < len(p.statsWindow) && p.statsWindow[keepIdx].at.Before(pruneBefore) {
		keepIdx++
	}
	if keepIdx > 0 {
		p.statsWindow = append(p.statsWindow[:0], p.statsWindow[keepIdx:]...)
	}
}

func (p *streamPipeline) broadcastFragmentLocked(frag []byte) {
	for sub := range p.subscribers {
		frags := [][]byte{frag}
		if sub.waitForKeyframe {
			frags = p.latestGOP
			sub.waitForKeyframe = len(frags) == 0
		}
		// The publisher is serialized by p.mu. Consumers can only free space.
		if len(frags) > cap(sub.ch)-len(sub.ch) {
			// Reconnect from a complete GOP instead of silently dropping fragments.
			sub.overflowed.Store(true)
			close(sub.done)
			delete(p.subscribers, sub)
			p.activeViewers = len(p.subscribers)
			continue
		}
		for _, f := range frags {
			sub.ch <- f
		}
	}
}

func parseMockParams(rawURL string) (fps, gop int) {
	fps, gop = 10, 10
	u, err := url.Parse(rawURL)
	if err != nil {
		return fps, gop
	}
	q := u.Query()
	if v, err := strconv.Atoi(q.Get("fps")); err == nil && v >= 1 && v <= 60 {
		fps = v
	}
	if v, err := strconv.Atoi(q.Get("gop")); err == nil && v >= 1 && v <= 120 {
		gop = v
	}
	return fps, gop
}
