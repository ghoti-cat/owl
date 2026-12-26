package media

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/ghoti-cat/owl/internal/httputil"
	"github.com/ghoti-cat/owl/internal/media/rtsp"
)

type cameraRunner struct {
	mu               sync.Mutex
	spec             CameraSpec
	mainStream       *streamPipeline
	subStream        *streamPipeline
	eventRecordUntil time.Time
	eventTimer       *time.Timer
}

func (r *cameraRunner) shouldRecord() (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.spec.PrivacyActive {
		return "", false
	}
	switch r.spec.Mode {
	case ModeContinuous:
		return TriggerContinuous, true
	case ModeEvent:
		if time.Now().Before(r.eventRecordUntil) {
			return TriggerEvent, true
		}
		return "", false
	default:
		return "", false
	}
}

func (r *cameraRunner) stopAll() {
	r.mu.Lock()
	if r.eventTimer != nil {
		r.eventTimer.Stop()
		r.eventTimer = nil
	}
	r.eventRecordUntil = time.Time{}
	main := r.mainStream
	sub := r.subStream
	r.mainStream = nil
	r.subStream = nil
	r.mu.Unlock()

	if main != nil {
		main.stop()
	}
	if sub != nil {
		sub.stop()
	}
}

const (
	snapshotWakeTimeout = 5 * time.Second
	relayPrepareTimeout = 6 * time.Second
)

// Hub manages all camera ingest pipelines, live MSE streaming, 15-minute recording,
// RTSP relay fan-out, and cached/coalesced snapshot capture.
type Hub struct {
	catalog   Catalog
	opts      HubOptions
	logger    *slog.Logger
	relay     *rtsp.RelayServer
	snapshots *snapshotManager

	mu        sync.RWMutex
	rootCtx   context.Context
	cancel    context.CancelFunc
	started   bool
	closed    bool
	cameras   map[string]*cameraRunner
	closeOnce sync.Once

	hwOnce   sync.Once
	hwStatus HWAccelStatus
}

// NewHub creates a new media Hub with the given recording catalog and options.
func NewHub(catalog Catalog, opts HubOptions) (*Hub, error) {
	if opts.SegmentDuration <= 0 {
		opts.SegmentDuration = defaultSegmentDuration
	}
	if opts.SnapshotCacheTTL <= 0 {
		opts.SnapshotCacheTTL = defaultSnapshotTTL
	}
	if opts.ReconnectMaxDelay <= 0 {
		opts.ReconnectMaxDelay = 30 * time.Second
	}
	if opts.WatchIdleTimeout <= 0 {
		opts.WatchIdleTimeout = 15 * time.Second
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}

	h := &Hub{
		catalog:   catalog,
		opts:      opts,
		logger:    opts.Logger,
		snapshots: newSnapshotManager(opts.SnapshotCacheTTL, opts.FFmpegBinary, opts.HTTPClient),
		cameras:   make(map[string]*cameraRunner),
	}
	if opts.RTSPRelayEnabled {
		h.relay = rtsp.NewRelayServer(rtsp.RelayOptions{
			ListenAddr:         opts.RTSPListenAddr,
			Authenticator:      opts.RTSPAuthenticator,
			OnPrepare:          h.prepareRelayStream,
			OnSubscriberChange: h.onRelaySubscriberChange,
			Logger:             opts.Logger,
		})
	}

	return h, nil
}

// Start activates the media Hub, starting the RTSP relay server (if enabled) and any synced cameras.
func (h *Hub) Start(ctx context.Context) error {
	h.mu.Lock()
	if h.started {
		h.mu.Unlock()
		return nil
	}
	rootCtx, cancel := context.WithCancel(ctx)
	h.rootCtx = rootCtx
	h.cancel = cancel
	h.started = true
	h.closed = false

	runners := make([]*cameraRunner, 0, len(h.cameras))
	for _, r := range h.cameras {
		runners = append(runners, r)
	}
	h.mu.Unlock()

	if h.relay != nil {
		if err := h.relay.Start(rootCtx); err != nil {
			cancel()
			return err
		}
	}

	for _, r := range runners {
		h.startRunnerIfEager(rootCtx, r)
	}

	// Ensure rootCtx cancellation also triggers clean recording finalization.
	go func() {
		<-rootCtx.Done()
		_ = h.Close()
	}()
	return nil
}

// Close immediately stops all camera pipelines, flushes and finalizes active recording segments,
// and closes the RTSP relay server.
func (h *Hub) Close() error {
	var closeErr error
	h.closeOnce.Do(func() {
		h.mu.Lock()
		h.closed = true
		cancel := h.cancel
		runners := make([]*cameraRunner, 0, len(h.cameras))
		for _, r := range h.cameras {
			runners = append(runners, r)
		}
		h.mu.Unlock()

		if cancel != nil {
			cancel()
		}

		var wg sync.WaitGroup
		for _, r := range runners {
			wg.Go(r.stopAll)
		}
		wg.Wait()

		if h.relay != nil {
			closeErr = h.relay.Close()
		}
	})
	return closeErr
}

// RTSPRelayAddr returns the bound RTSP relay address, or "" if the relay is disabled or not started.
func (h *Hub) RTSPRelayAddr() string {
	if h.relay == nil {
		return ""
	}
	return h.relay.Addr()
}

// HWAccelStatus lazily probes and returns the detected FFmpeg hardware acceleration status.
func (h *Hub) HWAccelStatus() HWAccelStatus {
	h.hwOnce.Do(func() {
		h.hwStatus = probeHWAccel(context.Background(), h.opts.FFmpegBinary, h.opts.HWAccel, h.opts.VAAPIDevice)
	})
	return h.hwStatus
}

// SyncCamera idempotently registers, updates, pauses (privacy/disabled), or restarts a camera.
func (h *Hub) SyncCamera(spec CameraSpec) {
	if spec.ID == "" {
		return
	}
	if spec.Mode == "" {
		spec.Mode = ModeDisabled
	}
	spec.StorageDir = strings.TrimSpace(spec.StorageDir)

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	existing, exists := h.cameras[spec.ID]
	rootCtx := h.rootCtx
	started := h.started

	if exists {
		existing.mu.Lock()
		prev := existing.spec
		existing.mu.Unlock()
		if prev == spec {
			h.mu.Unlock()
			return
		}
	}

	runner := &cameraRunner{spec: spec}
	h.buildPipelines(runner, spec)
	h.cameras[spec.ID] = runner
	h.mu.Unlock()

	h.snapshots.invalidate(spec.ID)
	if existing != nil {
		existing.stopAll()
	}
	if started && rootCtx != nil {
		h.startRunnerIfEager(rootCtx, runner)
	}
	h.notifyStateChange(spec.ID)
}

// RemoveCamera stops and unregisters a camera, finalizing any active recording segment.
func (h *Hub) RemoveCamera(cameraID string) {
	h.mu.Lock()
	runner, ok := h.cameras[cameraID]
	if ok {
		delete(h.cameras, cameraID)
	}
	h.mu.Unlock()

	h.snapshots.invalidate(cameraID)
	if runner != nil {
		runner.stopAll()
	}
	if ok {
		h.notifyStateChange(cameraID)
	}
}

func (h *Hub) notifyStateChange(cameraID string) {
	if h.opts.OnStateChange != nil {
		h.opts.OnStateChange(cameraID)
	}
}

// TriggerEventRecording activates or extends event-triggered recording for an "event"-mode camera.
func (h *Hub) TriggerEventRecording(cameraID string, holdDuration time.Duration) {
	if holdDuration <= 0 {
		holdDuration = 30 * time.Second
	}
	h.mu.RLock()
	runner := h.cameras[cameraID]
	rootCtx := h.rootCtx
	started := h.started
	h.mu.RUnlock()
	if runner == nil {
		return
	}

	runner.mu.Lock()
	if runner.spec.Mode != ModeEvent || runner.spec.PrivacyActive {
		runner.mu.Unlock()
		return
	}
	until := time.Now().Add(holdDuration)
	if until.After(runner.eventRecordUntil) {
		runner.eventRecordUntil = until
	}
	if runner.eventTimer != nil {
		runner.eventTimer.Stop()
	}
	mainStream := runner.mainStream
	wait := time.Until(runner.eventRecordUntil)
	runner.eventTimer = time.AfterFunc(wait, func() {
		if mainStream != nil {
			mainStream.finalizeRecordingIfIdle()
		}
	})
	runner.mu.Unlock()

	if started && rootCtx != nil && mainStream != nil {
		mainStream.start(rootCtx)
	}
}

// RecordingProgress returns the flushed video duration and total bytes written
// only while the requested recording is the camera's active segment.
func (h *Hub) RecordingProgress(cameraID, recordingID string) (durationMS, sizeBytes int64, ok bool) {
	info, ok := h.RecordingPlayback(cameraID, recordingID, 0)
	return info.DurationMS, info.SizeBytes, ok
}

// RecordingPlayback locates a decodable start at or before atMS in the active
// segment. A zero duration means no video fragment has been flushed yet.
func (h *Hub) RecordingPlayback(cameraID, recordingID string, atMS int64) (RecordingPlaybackInfo, bool) {
	main, _, err := h.resolveStream(cameraID, "main")
	if err != nil || main.recorder == nil {
		return RecordingPlaybackInfo{}, false
	}
	return main.recorder.playback(recordingID, atMS)
}

// Stats returns live runtime telemetry for the given camera ID.
func (h *Hub) Stats(cameraID string) RuntimeStats {
	h.mu.RLock()
	runner := h.cameras[cameraID]
	h.mu.RUnlock()
	if runner == nil {
		return RuntimeStats{State: "offline"}
	}

	runner.mu.Lock()
	spec := runner.spec
	main := runner.mainStream
	sub := runner.subStream
	runner.mu.Unlock()

	if spec.PrivacyActive {
		return RuntimeStats{
			State:         "privacy",
			PrivacyActive: true,
		}
	}
	if spec.Mode == ModeDisabled {
		return RuntimeStats{State: "disabled"}
	}
	if main == nil {
		if sub != nil {
			return sub.stats()
		}
		return RuntimeStats{State: "offline"}
	}
	st := main.stats()
	if sub != nil {
		subSt := sub.stats()
		if (st.State == "offline" || st.State == "idle") && subSt.State != "offline" && subSt.State != "idle" {
			subSt.Viewers += st.Viewers
			return subSt
		}
		st.Viewers += subSt.Viewers
	}
	return st
}

// StreamCodecInfo returns the RFC 6381 MIME codec and video/audio codec names for a camera stream.
// Falls back from "sub" to "main" when SubStreamURL is empty and wakes on-demand watch_only streams.
func (h *Hub) StreamCodecInfo(cameraID, variant string) (mimeCodec, videoCodec, audioCodec string, err error) {
	p, rootCtx, err := h.resolveStream(cameraID, variant)
	if err != nil {
		return "", "", "", err
	}
	return p.codecInfo(rootCtx)
}

// StreamLiveFMP4 writes an fMP4 init segment, the latest GOP burst, and live fragments to w.
func (h *Hub) StreamLiveFMP4(ctx context.Context, cameraID, variant string, w io.Writer, flush func()) error {
	p, rootCtx, err := h.resolveStream(cameraID, variant)
	if err != nil {
		return err
	}
	return p.streamLiveFMP4(ctx, rootCtx, w, flush)
}

// CaptureSnapshot returns a coalesced, TTL-cached JPEG snapshot for a camera.
func (h *Hub) CaptureSnapshot(ctx context.Context, cameraID string, forceFresh bool) ([]byte, error) {
	h.mu.RLock()
	runner := h.cameras[cameraID]
	rootCtx := h.rootCtx
	started := h.started
	h.mu.RUnlock()
	if runner == nil {
		return nil, ErrCameraNotFound
	}

	runner.mu.Lock()
	spec := runner.spec
	main := runner.mainStream
	runner.mu.Unlock()

	if spec.PrivacyActive {
		return nil, ErrCameraPrivacy
	}

	if !forceFresh {
		if cached, ok := h.snapshots.getCached(spec.ID); ok {
			return cached, nil
		}
	}

	var keyframeFn func() []byte
	if main != nil {
		if !httputil.IsHTTPURL(spec.SnapshotURL) && !isMockURL(spec.MainStreamURL) && started && rootCtx != nil {
			if len(main.keyframeMP4()) == 0 {
				main.claimPendingViewer()
				waitCtx, cancel := context.WithTimeout(ctx, snapshotWakeTimeout)
				err := main.waitReady(waitCtx, rootCtx, snapshotWakeTimeout)
				cancel()
				main.releasePendingViewer()
				if err != nil && ctx.Err() != nil {
					return nil, ctx.Err()
				}
			} else {
				main.touchIdleTimer()
			}
		}
		keyframeFn = main.keyframeMP4
	}
	return h.snapshots.capture(ctx, spec, forceFresh, keyframeFn)
}

func (h *Hub) prepareRelayStream(ctx context.Context, streamPath string) error {
	p, rootCtx, err := h.resolveRelayPipeline(streamPath)
	if err != nil {
		return err
	}
	p.claimPendingViewer()
	defer p.releasePendingViewer()

	waitCtx, cancel := context.WithTimeout(ctx, relayPrepareTimeout)
	defer cancel()
	return p.waitReady(waitCtx, rootCtx, relayPrepareTimeout)
}

func (h *Hub) onRelaySubscriberChange(streamPath string, delta int) {
	p, _, err := h.resolveRelayPipeline(streamPath)
	if err != nil || p == nil {
		return
	}
	p.adjustRelayViewers(delta)
}

func (h *Hub) resolveRelayPipeline(streamPath string) (*streamPipeline, context.Context, error) {
	key, variant, ok := splitRelayPath(streamPath)
	if !ok {
		return nil, nil, ErrCameraNotFound
	}

	h.mu.RLock()
	rootCtx := h.rootCtx
	runners := make([]*cameraRunner, 0, len(h.cameras))
	for _, r := range h.cameras {
		runners = append(runners, r)
	}
	h.mu.RUnlock()

	if rootCtx == nil {
		rootCtx = context.Background()
	}

	for _, r := range runners {
		r.mu.Lock()
		spec := r.spec
		main := r.mainStream
		sub := r.subStream
		r.mu.Unlock()

		slug := strings.Trim(spec.Slug, "/")
		if slug == "" {
			slug = spec.ID
		}
		if slug != key && spec.ID != key {
			continue
		}
		if spec.PrivacyActive {
			return nil, nil, ErrCameraPrivacy
		}
		if spec.Mode == ModeDisabled {
			return nil, nil, ErrCameraDisabled
		}
		if variant == "sub" && sub != nil {
			return sub, rootCtx, nil
		}
		if main == nil {
			return nil, nil, ErrStreamUnavailable
		}
		return main, rootCtx, nil
	}
	return nil, nil, ErrCameraNotFound
}

func splitRelayPath(streamPath string) (key, variant string, ok bool) {
	cleaned := strings.Trim(strings.TrimSpace(streamPath), "/")
	idx := strings.LastIndexByte(cleaned, '/')
	if idx <= 0 || idx >= len(cleaned)-1 {
		return "", "", false
	}
	key = cleaned[:idx]
	variant = strings.ToLower(cleaned[idx+1:])
	if variant != "main" && variant != "sub" {
		return "", "", false
	}
	return key, variant, true
}

func (h *Hub) resolveStream(cameraID, variant string) (*streamPipeline, context.Context, error) {
	h.mu.RLock()
	runner := h.cameras[cameraID]
	rootCtx := h.rootCtx
	h.mu.RUnlock()

	if runner == nil {
		return nil, nil, ErrCameraNotFound
	}
	if rootCtx == nil {
		rootCtx = context.Background()
	}

	runner.mu.Lock()
	spec := runner.spec
	main := runner.mainStream
	sub := runner.subStream
	runner.mu.Unlock()

	if spec.PrivacyActive {
		return nil, nil, ErrCameraPrivacy
	}
	if spec.Mode == ModeDisabled {
		return nil, nil, ErrCameraDisabled
	}

	if strings.EqualFold(variant, "sub") && sub != nil {
		return sub, rootCtx, nil
	}
	if main == nil {
		return nil, nil, ErrStreamUnavailable
	}
	return main, rootCtx, nil
}

func (h *Hub) buildPipelines(runner *cameraRunner, spec CameraSpec) {
	if spec.PrivacyActive || spec.Mode == ModeDisabled {
		return
	}
	if spec.MainStreamURL != "" {
		recDir := strings.TrimSpace(spec.StorageDir)
		if recDir == "" {
			recDir = h.opts.RecordingsDir
		}
		rec := newSegmentRecorder(recDir, spec.ID, h.opts.SegmentDuration, h.catalog, h.logger)
		rec.onStoragePressure = h.opts.OnStoragePressure
		if h.opts.OnStateChange != nil {
			camID := spec.ID
			rec.onChange = func() {
				h.notifyStateChange(camID)
			}
		}
		fallbackVariant := ""
		if spec.SubStreamURL == "" {
			fallbackVariant = "sub"
		}
		runner.mainStream = newStreamPipeline(streamConfig{
			cameraID:             spec.ID,
			slug:                 spec.Slug,
			variant:              "main",
			fallbackRelayVariant: fallbackVariant,
			streamURL:            spec.MainStreamURL,
			transport:            spec.RTSPTransport,
			username:             spec.Username,
			password:             spec.Password,
			mode:                 spec.Mode,
			videoTranscode:       spec.VideoTranscode,
			audioTranscode:       spec.AudioTranscode,
			targetWidth:          spec.TargetWidth,
			targetHeight:         spec.TargetHeight,
			targetBitrateKbps:    spec.TargetBitrateKbps,
			reconnectMaxDelay:    h.opts.ReconnectMaxDelay,
			watchIdleTimeout:     h.opts.WatchIdleTimeout,
			frameWatchdogTimeout: h.opts.FrameWatchdogTimeout,
			hwStatusFn:           h.HWAccelStatus,
			onStateChange:        h.opts.OnStateChange,
		}, h.relay, rec, runner.shouldRecord, h.logger)
	}
	if spec.SubStreamURL != "" {
		runner.subStream = newStreamPipeline(streamConfig{
			cameraID:             spec.ID,
			slug:                 spec.Slug,
			variant:              "sub",
			streamURL:            spec.SubStreamURL,
			transport:            spec.RTSPTransport,
			username:             spec.Username,
			password:             spec.Password,
			mode:                 spec.Mode,
			videoTranscode:       spec.VideoTranscode,
			audioTranscode:       spec.AudioTranscode,
			reconnectMaxDelay:    h.opts.ReconnectMaxDelay,
			watchIdleTimeout:     h.opts.WatchIdleTimeout,
			frameWatchdogTimeout: h.opts.FrameWatchdogTimeout,
			hwStatusFn:           h.HWAccelStatus,
			onStateChange:        h.opts.OnStateChange,
		}, h.relay, nil, nil, h.logger)
	}
}

func (h *Hub) startRunnerIfEager(rootCtx context.Context, runner *cameraRunner) {
	runner.mu.Lock()
	spec := runner.spec
	main := runner.mainStream
	sub := runner.subStream
	runner.mu.Unlock()

	if spec.PrivacyActive {
		return
	}
	if spec.Mode == ModeContinuous || spec.Mode == ModeEvent {
		if main != nil {
			main.start(rootCtx)
		}
		if sub != nil {
			sub.start(rootCtx)
		}
	}
}
