package api

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	lru "github.com/hashicorp/golang-lru/v2"

	"github.com/ghoti-cat/owl/internal/detector"
	"github.com/ghoti-cat/owl/internal/fsutil"
	"github.com/ghoti-cat/owl/internal/media"
	"github.com/ghoti-cat/owl/internal/protocol/onvif"
	"github.com/ghoti-cat/owl/internal/protocol/tapo"
	"github.com/ghoti-cat/owl/internal/retry"
	"github.com/ghoti-cat/owl/internal/store"
)

const (
	eventSourceYOLO              = "yolo"
	defaultTapoEventPollInterval = 8 * time.Second
	tapoClockSyncInterval        = 5 * time.Minute
	tapoDetectionLookback        = 120 * time.Second
	tapoDetectionLookahead       = 10 * time.Second
	tapoPollRequestTimeout       = 8 * time.Second
	maxSeenTapoDetections        = 512
	onvifEventMaxClockDrift      = 5 * time.Minute
)

type streamCodecsResponse struct {
	MimeCodec  string `json:"mime_codec"`
	VideoCodec string `json:"video_codec"`
	AudioCodec string `json:"audio_codec"`
}

func parseStreamVariant(raw string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "main", "sub":
		return v, nil
	default:
		return "", badRequest("invalid stream variant: expected main or sub")
	}
}

func (s *Server) handleStreamCodecs(w http.ResponseWriter, r *http.Request, _ authIdentity) error {
	variant, err := parseStreamVariant(r.PathValue("variant"))
	if err != nil {
		return err
	}
	cam, err := s.store.GetCamera(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if s.hub == nil {
		return media.ErrStreamUnavailable
	}
	mimeCodec, videoCodec, audioCodec, err := s.hub.StreamCodecInfo(cam.ID, variant)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, streamCodecsResponse{
		MimeCodec:  mimeCodec,
		VideoCodec: videoCodec,
		AudioCodec: audioCodec,
	})
	return nil
}

type liveStreamWriter struct {
	w       http.ResponseWriter
	started bool
}

func (lw *liveStreamWriter) Write(p []byte) (int, error) {
	if !lw.started {
		lw.started = true
		h := lw.w.Header()
		h.Set("Content-Type", "video/mp4")
		h.Set("Cache-Control", "no-store")
		h.Set("X-Accel-Buffering", "no")
		lw.w.WriteHeader(http.StatusOK)
	}
	return lw.w.Write(p)
}

func (s *Server) handleLiveStream(w http.ResponseWriter, r *http.Request) error {
	variant, err := parseStreamVariant(r.PathValue("variant"))
	if err != nil {
		return err
	}
	cam, err := s.store.GetCamera(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if s.hub == nil {
		return media.ErrStreamUnavailable
	}

	// Cancel live stream when either the client disconnects OR the server shuts down.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stopWatch := context.AfterFunc(s.streamCtx, cancel)
	defer stopWatch()

	if websocket.IsWebSocketUpgrade(r) {
		if cam.Mode == store.ModeDisabled {
			return media.ErrCameraDisabled
		}
		if s.isPrivacyActive(cam.ID) {
			return media.ErrCameraPrivacy
		}
		if cam.MainStreamURL == "" && (variant != "sub" || cam.SubStreamURL == "") {
			return media.ErrStreamUnavailable
		}
		upgrader := websocket.Upgrader{HandshakeTimeout: 5 * time.Second}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err == nil {
			s.streamLiveWebSocket(ctx, conn, cam.ID, variant)
		}
		// Upgrade owns the HTTP response, including handshake errors.
		return nil
	}

	lw := &liveStreamWriter{w: w}
	rc := http.NewResponseController(w)
	flush := func() {
		if lw.started {
			_ = rc.Flush()
		}
	}

	if err := s.hub.StreamLiveFMP4(ctx, cam.ID, variant, lw, flush); err != nil {
		if lw.started {
			s.logger.Debug("live stream ended with error after start", "camera_id", cam.ID, "error", err)
			return nil
		}
		return err
	}
	return nil
}

func (s *Server) handleSnapshot(w http.ResponseWriter, r *http.Request) error {
	cam, err := s.store.GetCamera(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if s.hub == nil {
		return media.ErrStreamUnavailable
	}
	forceFresh := queryBool(r, "fresh")
	data, err := s.hub.CaptureSnapshot(r.Context(), cam.ID, forceFresh)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
	return nil
}

type recordEventParams struct {
	EventType       string
	Source          string
	Summary         string
	OccurredAt      time.Time
	Detections      []store.EventDetection
	SnapshotBytes   []byte
	CaptureSnapshot *bool
}

// recordCameraEvent triggers event recording and stores the event with a best-effort snapshot.
func (s *Server) recordCameraEvent(ctx context.Context, cam store.Camera, eventType, source, summary string, occurredAt time.Time) (store.Event, error) {
	return s.recordCameraEventWithParams(ctx, cam, recordEventParams{
		EventType:  eventType,
		Source:     source,
		Summary:    summary,
		OccurredAt: occurredAt,
	})
}

func (s *Server) recordCameraEventWithParams(ctx context.Context, cam store.Camera, p recordEventParams) (store.Event, error) {
	// Start waiting for the next keyframe before any snapshot I/O.
	if cam.Mode == store.ModeEvent && s.hub != nil {
		s.hub.TriggerEventRecording(cam.ID, store.EventRecordingHold)
	}

	eventID := uuid.NewString()
	var snapshotPath string
	canProduceSnapshot := len(p.SnapshotBytes) > 0 || (s.hub != nil && strings.TrimSpace(s.cfg.Storage.SnapshotsDir) != "")
	if canProduceSnapshot && s.tryAllowEventSnapshot(ctx, cam, p.CaptureSnapshot) {
		if len(p.SnapshotBytes) > 0 {
			snapshotPath = s.writeEventSnapshotFile(cam.ID, eventID, p.SnapshotBytes)
		} else {
			snapshotPath = s.captureEventSnapshot(ctx, cam.ID, eventID)
		}
	}

	ev, err := s.store.CreateEvent(ctx, store.Event{
		ID:           eventID,
		CameraID:     cam.ID,
		Type:         p.EventType,
		Source:       p.Source,
		Summary:      p.Summary,
		SnapshotPath: snapshotPath,
		Detections:   p.Detections,
		OccurredAt:   p.OccurredAt,
	})
	if err != nil {
		return store.Event{}, err
	}
	s.NotifyUpdate(TopicEvents, TopicOverview)
	return ev, nil
}

// HandleDetectionEvent records a YOLO object detection callback from
// detector.Service, writing the annotated JPEG snapshot, preserving raw COCO
// detections, triggering event-mode recording, and inserting the event row.
func (s *Server) HandleDetectionEvent(cameraID, primaryLabel, summary string, annotatedJPEG []byte, detections []detector.Detection) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(s.streamCtx), 10*time.Second)
	defer cancel()

	cam, err := s.store.GetCamera(ctx, cameraID)
	if err != nil {
		s.logger.Debug("skipping detector event for unknown camera", "camera_id", cameraID, "error", err)
		return
	}

	storeDets := make([]store.EventDetection, 0, len(detections))
	for _, d := range detections {
		storeDets = append(storeDets, store.EventDetection{
			Label:      d.Label,
			Confidence: d.Confidence,
			Box:        d.Box,
		})
	}

	eventType := mapCOCOLabelToEventType(primaryLabel)
	if strings.TrimSpace(summary) == "" {
		summary = detector.FormatSummary(detections)
	}
	if _, err := s.recordCameraEventWithParams(ctx, cam, recordEventParams{
		EventType:     eventType,
		Source:        eventSourceYOLO,
		Summary:       summary,
		OccurredAt:    time.Now().UTC(),
		Detections:    storeDets,
		SnapshotBytes: annotatedJPEG,
	}); err != nil {
		s.logger.Warn("record yolo detection event failed", "camera_id", cam.ID, "error", err)
	}
}

func mapCOCOLabelToEventType(label string) string {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "person":
		return "person"
	case "cat", "dog", "bird":
		return "pet"
	case "car", "truck", "bus", "motorcycle", "bicycle":
		return "vehicle"
	default:
		return "smart"
	}
}

func (s *Server) tryAllowEventSnapshot(ctx context.Context, cam store.Camera, requested *bool) bool {
	if requested != nil && !*requested {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(cam.EventSnapshotMode), store.SnapshotModeOff) {
		return false
	}
	minIntervalSec := cam.EventSnapshotIntervalSec
	if minIntervalSec <= 0 {
		settings, err := s.getEffectiveSettings(ctx)
		if err != nil {
			settings = s.defaultSystemSettings()
		}
		minIntervalSec = settings.EventSnapshotMinIntervalSec
	}

	now := time.Now()
	s.eventSnapMu.Lock()
	defer s.eventSnapMu.Unlock()
	if minIntervalSec > 0 {
		if last, ok := s.lastEventSnapshotAt.Get(cam.ID); ok && now.Sub(last) < time.Duration(minIntervalSec)*time.Second {
			return false
		}
	}
	s.lastEventSnapshotAt.Add(cam.ID, now)
	return true
}

func (s *Server) clearEventSnapshotState(cameraID string) {
	s.eventSnapMu.Lock()
	s.lastEventSnapshotAt.Remove(cameraID)
	s.eventSnapMu.Unlock()
}

func (s *Server) captureEventSnapshot(ctx context.Context, cameraID, eventID string) string {
	if s.hub == nil || strings.TrimSpace(s.cfg.Storage.SnapshotsDir) == "" {
		return ""
	}
	snapCtx, cancel := context.WithTimeout(ctx, eventSnapshotTimeout)
	defer cancel()
	data, err := s.hub.CaptureSnapshot(snapCtx, cameraID, true)
	if err != nil || len(data) == 0 {
		return ""
	}
	return s.writeEventSnapshotFile(cameraID, eventID, data)
}

func (s *Server) writeEventSnapshotFile(cameraID, eventID string, data []byte) string {
	if len(data) == 0 || strings.TrimSpace(s.cfg.Storage.SnapshotsDir) == "" {
		return ""
	}
	dir := filepath.Join(s.cfg.Storage.SnapshotsDir, cameraID)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		s.logger.Warn("create event snapshot dir failed", "camera_id", cameraID, "error", err)
		return ""
	}
	path := filepath.Join(dir, eventID+".jpg")
	if err := fsutil.WriteFileAtomic(path, data, 0o640); err != nil {
		s.logger.Warn("write event snapshot failed", "camera_id", cameraID, "path", path, "error", err)
		return ""
	}
	return path
}

type motionWatcher struct {
	key    string
	cam    atomic.Pointer[store.Camera]
	cancel context.CancelFunc
	done   chan struct{}
}

// motionManager runs background ONVIF PullPoint smart-event subscriptions and
// Tapo HTTPS searchDetectionList pollers for active cameras.
type motionManager struct {
	server *Server

	mu       sync.Mutex
	closed   bool
	watchers map[string]*motionWatcher
}

func newMotionManager(s *Server) *motionManager {
	return &motionManager{
		server:   s,
		watchers: make(map[string]*motionWatcher),
	}
}

func motionConfigKey(cam store.Camera) string {
	return strings.Join([]string{
		cam.Protocol,
		cam.Mode,
		cam.Host,
		strconv.Itoa(cam.ONVIFPort),
		strconv.Itoa(cam.TapoPort),
		cam.Username,
		cam.Password,
		cam.TapoPassword,
		strconv.FormatBool(cam.Capabilities.MotionEvents),
		strconv.FormatBool(cam.NativeEventsEnabled),
	}, "\x00")
}

func shouldWatchMotion(cam store.Camera, privacyActive bool) bool {
	if privacyActive || cam.Mode == store.ModeDisabled || !cam.NativeEventsEnabled {
		return false
	}
	if strings.TrimSpace(cam.Host) == "" {
		return false
	}
	switch cam.Protocol {
	case store.ProtocolONVIF:
		return cam.Capabilities.MotionEvents
	case store.ProtocolTapo:
		return cam.Capabilities.MotionEvents || cam.TapoPassword != ""
	default:
		return false
	}
}

func (m *motionManager) Sync(cam store.Camera, privacyActive bool) {
	if !shouldWatchMotion(cam, privacyActive) {
		m.Stop(cam.ID)
		return
	}
	key := motionConfigKey(cam)

	for {
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return
		}
		if cur, ok := m.watchers[cam.ID]; ok {
			if cur.key == key {
				camCopy := cam
				cur.cam.Store(&camCopy)
				m.mu.Unlock()
				return
			}
			cur.cancel()
			delete(m.watchers, cam.ID)
			m.mu.Unlock()
			<-cur.done
			continue
		}
		ctx, cancel := context.WithCancel(m.server.streamCtx)
		camCopy := cam
		w := &motionWatcher{
			key:    key,
			cancel: cancel,
			done:   make(chan struct{}),
		}
		w.cam.Store(&camCopy)
		m.watchers[cam.ID] = w
		m.mu.Unlock()

		go m.runWatcher(ctx, w)
		return
	}
}

func (m *motionManager) Stop(cameraID string) {
	m.mu.Lock()
	w, ok := m.watchers[cameraID]
	if ok {
		delete(m.watchers, cameraID)
	}
	m.mu.Unlock()
	if ok {
		w.cancel()
		<-w.done
	}
}

func (m *motionManager) Close() {
	m.mu.Lock()
	m.closed = true
	watchers := make([]*motionWatcher, 0, len(m.watchers))
	for id, w := range m.watchers {
		watchers = append(watchers, w)
		delete(m.watchers, id)
	}
	m.mu.Unlock()

	for _, w := range watchers {
		w.cancel()
	}
	for _, w := range watchers {
		<-w.done
	}
}

func (m *motionManager) runWatcher(ctx context.Context, w *motionWatcher) {
	defer close(w.done)

	initCam := *w.cam.Load()
	wantONVIF := initCam.Capabilities.MotionEvents && (initCam.Protocol == store.ProtocolONVIF || initCam.Protocol == store.ProtocolTapo)
	wantTapo := initCam.Protocol == store.ProtocolTapo && initCam.TapoPassword != ""

	var onvifHealthy atomic.Bool
	onvifHealthy.Store(wantONVIF)

	var wg sync.WaitGroup
	if wantONVIF {
		wg.Go(func() {
			m.runONVIFWatcher(ctx, w, &onvifHealthy)
		})
	}
	if wantTapo {
		wg.Go(func() {
			m.runTapoEventPoller(ctx, w, &onvifHealthy)
		})
	}
	wg.Wait()
}

func (m *motionManager) runONVIFWatcher(ctx context.Context, w *motionWatcher, onvifHealthy *atomic.Bool) {
	initCam := *w.cam.Load()
	client, err := m.server.newONVIFClient(initCam)
	if err != nil {
		onvifHealthy.Store(false)
		return
	}

	backoff := retry.Backoff{
		Initial: 5 * time.Second,
		Max:     60 * time.Second,
	}
	for {
		if ctx.Err() != nil {
			return
		}
		started := time.Now()
		err := client.SubscribeMotion(ctx, func(ev onvif.MotionEvent) {
			onvifHealthy.Store(true)
			if !ev.Active {
				return
			}
			latestCam := *w.cam.Load()
			if m.server.detector != nil {
				m.server.detector.NotifyCameraMotion(latestCam.ID)
			}
			eventType := normalizeONVIFEventKind(ev.Kind)
			summary := formatONVIFEventSummary(ev, eventType)
			occurredAt := sanitizeONVIFEventTime(ev.OccurredAt, time.Now().UTC())
			evCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if _, recErr := m.server.recordCameraEvent(evCtx, latestCam, eventType, store.EventSourceONVIF, summary, occurredAt); recErr != nil {
				m.server.logger.Warn("record onvif smart event failed", "camera_id", latestCam.ID, "type", eventType, "error", recErr)
			}
		})
		if ctx.Err() != nil {
			return
		}
		onvifHealthy.Store(false)
		if errors.Is(err, onvif.ErrPullPointBroken) {
			m.server.logger.Info("onvif pullpoint broken on camera; stopping onvif pullpoint subscription", "camera_id", initCam.ID)
			return
		}
		if err != nil {
			m.server.logger.Debug("onvif motion subscription stopped", "camera_id", initCam.ID, "error", err)
		}
		if time.Since(started) > 30*time.Second {
			backoff.Reset()
		}
		if backoff.Wait(ctx) != nil {
			return
		}
	}
}

func sanitizeONVIFEventTime(occurredAt, now time.Time) time.Time {
	nowUTC := now.UTC()
	if occurredAt.IsZero() {
		return nowUTC
	}
	drift := nowUTC.Sub(occurredAt.UTC())
	if drift < 0 {
		drift = -drift
	}
	if drift > onvifEventMaxClockDrift {
		return nowUTC
	}
	return occurredAt.UTC()
}

func normalizeONVIFEventKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "person", "smart", "line_cross", "intrusion", "tamper", "motion":
		return strings.ToLower(strings.TrimSpace(kind))
	default:
		return "motion"
	}
}

func formatONVIFEventSummary(ev onvif.MotionEvent, eventType string) string {
	label := "Motion"
	switch eventType {
	case "person":
		label = "Person"
	case "smart":
		label = "Smart event"
	case "line_cross":
		label = "Line crossing"
	case "intrusion":
		label = "Intrusion"
	case "tamper":
		label = "Tamper"
	}
	if ev.Rule != "" {
		return label + " detected (" + ev.Rule + ")"
	}
	if ev.Topic != "" {
		return label + " detected (" + ev.Topic + ")"
	}
	return label + " detected"
}

type tapoDetKey struct {
	startUnix  int64
	alarmType  int
	eventsMask int
}

func (m *motionManager) runTapoEventPoller(ctx context.Context, w *motionWatcher, onvifHealthy *atomic.Bool) {
	initCam := *w.cam.Load()
	tc, err := m.server.getTapoClient(initCam)
	if err != nil {
		return
	}

	startupCutoff := time.Now().UTC().Truncate(time.Second)
	seen, err := lru.New[tapoDetKey, struct{}](maxSeenTapoDetections)
	if err != nil {
		return
	}
	var clockOffset time.Duration
	var lastClockSync time.Time

	pollOnce := func() {
		pollCtx, cancel := context.WithTimeout(ctx, tapoPollRequestTimeout)
		defer cancel()

		if lastClockSync.IsZero() || time.Since(lastClockSync) >= tapoClockSyncInterval {
			if camTime, clockErr := tc.GetClockTime(pollCtx); clockErr == nil {
				clockOffset = camTime.Sub(time.Now().UTC())
				lastClockSync = time.Now()
			} else if ctx.Err() == nil {
				m.server.logger.Debug("tapo clock sync skipped", "camera_id", initCam.ID, "error", clockErr)
			}
		}

		camNow := time.Now().UTC().Add(clockOffset)
		startUnix := camNow.Add(-tapoDetectionLookback).Unix()
		endUnix := camNow.Add(tapoDetectionLookahead).Unix()
		records, pollErr := tc.SearchDetectionList(pollCtx, startUnix, endUnix)
		if pollErr != nil {
			if ctx.Err() == nil {
				m.server.logger.Debug("tapo searchDetectionList skipped", "camera_id", initCam.ID, "error", pollErr)
			}
			return
		}
		m.dispatchTapoDetections(ctx, w, records, clockOffset, startupCutoff, seen, onvifHealthy)
	}

	pollOnce()

	ticker := time.NewTicker(m.server.tapoEventPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pollOnce()
		}
	}
}

func isONVIFCoveredKind(kind string) bool {
	switch kind {
	case "motion", "person", "tamper", "line_cross", "intrusion":
		return true
	default:
		return false
	}
}

func (m *motionManager) dispatchTapoDetections(
	ctx context.Context,
	w *motionWatcher,
	records []tapo.DetectionRecord,
	clockOffset time.Duration,
	startupCutoff time.Time,
	seen *lru.Cache[tapoDetKey, struct{}],
	onvifHealthy *atomic.Bool,
) {
	if len(records) == 0 {
		return
	}
	ordered := slices.Clone(records)
	slices.SortStableFunc(ordered, func(a, b tapo.DetectionRecord) int {
		return cmp.Compare(a.StartTime.Unix(), b.StartTime.Unix())
	})

	for _, rec := range ordered {
		if ctx.Err() != nil {
			return
		}
		recLocal := rec.StartTime.Add(-clockOffset).UTC()
		if recLocal.Before(startupCutoff) {
			continue
		}
		eventType := strings.TrimSpace(rec.PrimaryKind)
		if eventType == "" {
			eventType = "motion"
		}
		// While ONVIF PullPoint is healthy on this camera, suppress generic
		// event kinds already delivered by ONVIF and only emit Tapo-exclusive
		// AI classifications (pet, vehicle, baby_cry, bark, meow).
		if onvifHealthy != nil && onvifHealthy.Load() && isONVIFCoveredKind(eventType) {
			continue
		}
		key := tapoDetKey{
			startUnix:  rec.StartTime.Unix(),
			alarmType:  rec.AlarmType,
			eventsMask: rec.EventsMask,
		}
		if existed, _ := seen.ContainsOrAdd(key, struct{}{}); existed {
			continue
		}
		latestCam := *w.cam.Load()
		if m.server.detector != nil {
			m.server.detector.NotifyCameraMotion(latestCam.ID)
		}
		summary := formatTapoEventSummary(eventType, rec.Labels)
		evCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		if _, err := m.server.recordCameraEvent(evCtx, latestCam, eventType, store.EventSourceTapo, summary, recLocal); err != nil {
			m.server.logger.Warn("record tapo smart event failed", "camera_id", latestCam.ID, "type", eventType, "error", err)
		}
		cancel()
	}
}

func formatTapoEventSummary(primaryKind string, labels []string) string {
	if len(labels) == 0 {
		return "Tapo AI: " + primaryKind
	}
	return "Tapo AI: " + strings.Join(labels, ", ")
}
