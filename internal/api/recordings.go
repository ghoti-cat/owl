package api

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ghoti-cat/owl/internal/detector"
	"github.com/ghoti-cat/owl/internal/fsutil"
	"github.com/ghoti-cat/owl/internal/media"
	"github.com/ghoti-cat/owl/internal/media/fmp4"
	"github.com/ghoti-cat/owl/internal/store"
	"github.com/ghoti-cat/owl/internal/telemetry"
)

type overviewCamerasDTO struct {
	Total     int `json:"total"`
	Online    int `json:"online"`
	Recording int `json:"recording"`
	Offline   int `json:"offline"`
}

type overviewRecordingsDTO struct {
	SegmentCount           int   `json:"segment_count"`
	TotalBytes             int64 `json:"total_bytes"`
	SegmentDurationMinutes int   `json:"segment_duration_minutes"`
}

type overviewStorageDTO struct {
	RecordingsDir        string `json:"recordings_dir"`
	UsedBytes            int64  `json:"used_bytes"`
	MaxBytes             int64  `json:"max_bytes"`
	DiskFreeBytes        int64  `json:"disk_free_bytes"`
	DiskTotalBytes       int64  `json:"disk_total_bytes"`
	DefaultRetentionDays int    `json:"default_retention_days"`
}

type overviewRTSPRelayDTO struct {
	Enabled    bool   `json:"enabled"`
	ListenAddr string `json:"listen_addr"`
}

type overviewResponse struct {
	Cameras    overviewCamerasDTO        `json:"cameras"`
	Recordings overviewRecordingsDTO     `json:"recordings"`
	Events24h  int                       `json:"events_24h"`
	Storage    overviewStorageDTO        `json:"storage"`
	RTSPRelay  overviewRTSPRelayDTO      `json:"rtsp_relay"`
	HWAccel    *media.HWAccelStatus      `json:"hwaccel,omitempty"`
	Detector   *detector.Status          `json:"detector,omitempty"`
	Backup     *store.BackupQueueSummary `json:"backup,omitempty"`
	Telemetry  *telemetry.Snapshot       `json:"telemetry,omitempty"`
	Settings   *store.SystemSettings     `json:"settings,omitempty"`
}

type storagePruneResponse struct {
	DeletedSegments int   `json:"deleted_segments"`
	ReclaimedBytes  int64 `json:"reclaimed_bytes"`
}

type recordingPlaybackDTO struct {
	InitBytes int64  `json:"init_bytes"`
	InitData  []byte `json:"init_data"`
	EndOffset int64  `json:"end_offset,omitempty"`
	Offset    int64  `json:"offset"`
	MimeCodec string `json:"mime_codec"`
}

type cachedRecordingInit struct {
	sizeBytes int64
	init      fmp4.RecordingInit
}

func (s *Server) getCachedRecordingInit(id string, sizeBytes int64) (fmp4.RecordingInit, bool) {
	if s.recordingInitCache == nil {
		return fmp4.RecordingInit{}, false
	}
	s.recordingInitMu.Lock()
	entry, ok := s.recordingInitCache.Get(id)
	s.recordingInitMu.Unlock()
	if !ok || entry.sizeBytes != sizeBytes {
		return fmp4.RecordingInit{}, false
	}
	return entry.init, true
}

func (s *Server) putCachedRecordingInit(id string, sizeBytes int64, init fmp4.RecordingInit) {
	if s.recordingInitCache == nil {
		return
	}
	s.recordingInitMu.Lock()
	s.recordingInitCache.Add(id, cachedRecordingInit{sizeBytes: sizeBytes, init: init})
	s.recordingInitMu.Unlock()
}

func (s *Server) forgetCachedRecordingInit(id string) {
	if s.recordingInitCache == nil {
		return
	}
	s.recordingInitMu.Lock()
	s.recordingInitCache.Remove(id)
	s.recordingInitMu.Unlock()
}

type eventDTO struct {
	ID          string                 `json:"id"`
	CameraID    string                 `json:"camera_id"`
	CameraName  string                 `json:"camera_name,omitempty"`
	Type        string                 `json:"type"`
	Source      string                 `json:"source"`
	Summary     string                 `json:"summary"`
	SnapshotURL string                 `json:"snapshot_url,omitempty"`
	HasSnapshot bool                   `json:"has_snapshot"`
	RecordingID string                 `json:"recording_id,omitempty"`
	Detections  []store.EventDetection `json:"detections"`
	OccurredAt  time.Time              `json:"occurred_at"`
}

type createEventRequest struct {
	Type            string `json:"type"`
	Source          string `json:"source"`
	Summary         string `json:"summary"`
	CaptureSnapshot *bool  `json:"capture_snapshot"`
}

func (s *Server) defaultSystemSettings() store.SystemSettings {
	return store.SystemSettings{
		MinFreeBytes:                s.cfg.Storage.MinFreeBytes,
		MinFreePercent:              s.cfg.Storage.MinFreePercent,
		MaxStorageBytes:             s.cfg.Storage.MaxStorageBytes,
		DefaultRetentionDays:        s.cfg.Storage.DefaultRetentionDays,
		EventSnapshotMinIntervalSec: s.cfg.Storage.EventSnapshotMinIntervalSec,
	}
}

func (s *Server) getEffectiveSettings(ctx context.Context) (store.SystemSettings, error) {
	return s.store.GetSystemSettings(ctx, s.defaultSystemSettings())
}

func (s *Server) buildDiskTargets(ctx context.Context, cams []store.Camera) []telemetry.DiskTarget {
	targets := make([]telemetry.DiskTarget, 0, 1+len(cams))
	if dir := strings.TrimSpace(s.cfg.Storage.RecordingsDir); dir != "" {
		targets = append(targets, telemetry.DiskTarget{
			Path:  dir,
			Label: "Primary",
		})
	}
	for _, cam := range cams {
		if dir := strings.TrimSpace(cam.StoragePath); dir != "" {
			targets = append(targets, telemetry.DiskTarget{
				Path:  dir,
				Label: cam.Name,
			})
		}
	}
	if histRoots, err := s.store.ListRecordingStorageRoots(ctx); err == nil {
		for _, root := range histRoots {
			targets = append(targets, telemetry.DiskTarget{
				Path:  root,
				Label: filepath.Base(root),
			})
		}
	}
	return targets
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request, _ authIdentity) error {
	ctx := r.Context()
	cams, err := s.store.ListCameras(ctx)
	if err != nil {
		return err
	}

	camCounts := overviewCamerasDTO{Total: len(cams)}
	for _, cam := range cams {
		state := "offline"
		if s.hub != nil {
			state = s.hub.Stats(cam.ID).State
		}
		switch state {
		case "recording":
			camCounts.Recording++
			camCounts.Online++
		case "online":
			camCounts.Online++
		default:
			camCounts.Offline++
		}
	}

	recStats, err := s.store.RecordingSummary(ctx)
	if err != nil {
		return err
	}
	events24h, err := s.store.CountEventsSince(ctx, time.Now().UTC().Add(-24*time.Hour))
	if err != nil {
		return err
	}

	settings, err := s.getEffectiveSettings(ctx)
	if err != nil {
		return err
	}

	targets := s.buildDiskTargets(ctx, cams)
	var snap telemetry.Snapshot
	if s.telemetry != nil {
		snap = s.telemetry.Snapshot(targets)
	} else {
		disks := telemetry.DiskUsage(targets)
		snap = telemetry.Snapshot{
			Disks:     disks,
			SampledAt: time.Now().UTC(),
		}
		if len(disks) > 0 {
			snap.Disk = disks[0]
		}
	}
	diskFree := clampUint64ToInt64(snap.Disk.FreeBytes)
	diskTotal := clampUint64ToInt64(snap.Disk.TotalBytes)

	relayAddr := s.cfg.Server.RTSPListenAddr
	var hwStatus *media.HWAccelStatus
	if s.hub != nil {
		if actual := s.hub.RTSPRelayAddr(); actual != "" {
			relayAddr = actual
		}
		hw := s.hub.HWAccelStatus()
		hwStatus = &hw
	}
	var detStatus *detector.Status
	if s.detector != nil {
		ds := s.detector.Status()
		detStatus = &ds
	}
	backupSum, err := s.store.GetBackupSummary(ctx)
	if err != nil {
		return err
	}

	writeJSON(w, http.StatusOK, overviewResponse{
		Cameras: camCounts,
		Recordings: overviewRecordingsDTO{
			SegmentCount:           recStats.SegmentCount,
			TotalBytes:             recStats.TotalBytes,
			SegmentDurationMinutes: s.cfg.Storage.SegmentDurationMinutes,
		},
		Events24h: events24h,
		Storage: overviewStorageDTO{
			RecordingsDir:        s.cfg.Storage.RecordingsDir,
			UsedBytes:            recStats.TotalBytes,
			MaxBytes:             settings.MaxStorageBytes,
			DiskFreeBytes:        diskFree,
			DiskTotalBytes:       diskTotal,
			DefaultRetentionDays: settings.DefaultRetentionDays,
		},
		RTSPRelay: overviewRTSPRelayDTO{
			Enabled:    s.cfg.Server.RTSPRelayEnabled,
			ListenAddr: relayAddr,
		},
		HWAccel:   hwStatus,
		Detector:  detStatus,
		Backup:    &backupSum,
		Telemetry: &snap,
		Settings:  &settings,
	})
	return nil
}

// PruneStorage enforces age retention, per-camera & global max_storage_bytes,
// and multi-disk free-space thresholds (min_free_bytes / min_free_percent) by
// deleting eligible finalized recording segments, cascading deletion of their
// associated events and event screenshots, and cleaning expired orphan events.
func (s *Server) PruneStorage(ctx context.Context) (deletedSegments int, reclaimedBytes int64, err error) {
	settings, err := s.getEffectiveSettings(ctx)
	if err != nil {
		return 0, 0, err
	}
	cams, err := s.store.ListCameras(ctx)
	if err != nil {
		return 0, 0, err
	}

	camStoragePaths := make(map[string]string, len(cams))
	roots := make([]string, 0, 1+len(cams))
	if dir := strings.TrimSpace(s.cfg.Storage.RecordingsDir); dir != "" {
		roots = append(roots, dir)
	}
	for _, cam := range cams {
		if dir := strings.TrimSpace(cam.StoragePath); dir != "" {
			camStoragePaths[cam.ID] = dir
			roots = append(roots, dir)
		}
	}
	histRoots, err := s.store.ListRecordingStorageRoots(ctx)
	if err != nil {
		return 0, 0, err
	}
	roots = append(roots, histRoots...)

	pressures := buildDiskPressures(roots, settings)
	now := time.Now().UTC()

	candidates, err := s.store.SelectRecordingsForRetentionPlan(ctx, store.RetentionPlanInput{
		Now:                  now,
		DefaultRetentionDays: settings.DefaultRetentionDays,
		GlobalMaxBytes:       settings.MaxStorageBytes,
		GlobalRecordingsDir:  s.cfg.Storage.RecordingsDir,
		DiskPressures:        pressures,
	})
	if err != nil {
		return 0, 0, err
	}

	for _, rec := range candidates {
		safePath, pathErr := fsutil.ResolveContainedPathAny(s.recordingRootsForPath(camStoragePaths[rec.CameraID], rec.Path, rec.CameraID), rec.Path)
		if pathErr != nil {
			s.logger.Warn("skipping recording file outside configured storage roots during prune", "recording_id", rec.ID, "path", rec.Path, "error", pathErr)
			continue
		}
		if rmErr := os.Remove(safePath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			s.logger.Warn("prune recording file failed", "recording_id", rec.ID, "path", safePath, "error", rmErr)
			continue
		}
		removed, snapshotPaths, _, delErr := s.store.EvictRecordingWithEvents(ctx, rec.ID)
		if delErr != nil {
			if errors.Is(delErr, store.ErrNotFound) {
				continue
			}
			return deletedSegments, reclaimedBytes, delErr
		}
		s.forgetCachedRecordingInit(rec.ID)
		s.removeContainedSnapshots(snapshotPaths)
		deletedSegments++
		reclaimedBytes += removed.SizeBytes
	}

	orphanSnaps, orphanDeleted, orphanErr := s.store.PruneExpiredOrphanEvents(ctx, now, settings.DefaultRetentionDays)
	if orphanErr != nil {
		return deletedSegments, reclaimedBytes, orphanErr
	}
	s.removeContainedSnapshots(orphanSnaps)

	if deletedSegments > 0 || orphanDeleted > 0 {
		s.NotifyUpdate(TopicRecordings, TopicStorage, TopicOverview, TopicEvents)
	}
	return deletedSegments, reclaimedBytes, nil
}

func (s *Server) handlePruneStorage(w http.ResponseWriter, r *http.Request, id authIdentity) error {
	deleted, reclaimed, err := s.PruneStorage(r.Context())
	if err != nil {
		return err
	}
	detail := fmt.Sprintf("deleted=%d reclaimed_bytes=%d", deleted, reclaimed)
	s.auditLog(r.Context(), id.principal, "storage.prune", "storage", s.cfg.Storage.RecordingsDir, "succeeded", detail)
	writeJSON(w, http.StatusOK, storagePruneResponse{
		DeletedSegments: deleted,
		ReclaimedBytes:  reclaimed,
	})
	return nil
}

func (s *Server) applyRecordingProgress(rec *store.Recording) {
	if rec.Status != store.RecordingActive || s.hub == nil {
		return
	}
	if durationMS, sizeBytes, ok := s.hub.RecordingProgress(rec.CameraID, rec.ID); ok {
		rec.DurationMS = durationMS
		rec.SizeBytes = sizeBytes
	}
}

func (s *Server) handleListRecordings(w http.ResponseWriter, r *http.Request, _ authIdentity) error {
	from, err := queryTime(r, "from")
	if err != nil {
		return err
	}
	to, err := queryTime(r, "to")
	if err != nil {
		return err
	}
	limit, err := queryInt(r, "limit")
	if err != nil {
		return err
	}
	offset, err := queryInt(r, "offset")
	if err != nil {
		return err
	}

	q := r.URL.Query()
	recs, total, err := s.store.ListRecordings(r.Context(), store.RecordingFilter{
		CameraID: s.resolveCameraFilter(r.Context(), q.Get("camera_id")),
		Status:   q.Get("status"),
		Trigger:  q.Get("trigger"),
		From:     from,
		To:       to,
		Limit:    limit,
		Offset:   offset,
	})
	if err != nil {
		return err
	}
	for i := range recs {
		s.applyRecordingProgress(&recs[i])
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"recordings": recs,
		"total":      total,
	})
	return nil
}

func (s *Server) handleGetRecording(w http.ResponseWriter, r *http.Request, _ authIdentity) error {
	rec, err := s.store.GetRecording(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	query := r.URL.Query()
	if !query.Has("at_ms") {
		s.applyRecordingProgress(&rec)
		writeJSON(w, http.StatusOK, rec)
		return nil
	}
	atMS, err := strconv.ParseInt(query.Get("at_ms"), 10, 64)
	if err != nil || atMS < 0 || len(query["at_ms"]) != 1 {
		return badRequest("at_ms must be a non-negative integer")
	}

	var playback *recordingPlaybackDTO
	if info, ok := s.recordingPlayback(r.Context(), rec, atMS); ok {
		// Return the byte range and its bounds from the same recorder snapshot.
		rec.DurationMS, rec.SizeBytes = info.DurationMS, info.SizeBytes
		playback = &recordingPlaybackDTO{
			InitBytes: int64(len(info.InitData)), InitData: info.InitData,
			Offset: info.Offset, EndOffset: info.EndOffset, MimeCodec: info.MimeCodec,
		}
	}
	writeJSON(w, http.StatusOK, struct {
		store.Recording
		Playback *recordingPlaybackDTO `json:"playback,omitempty"`
	}{rec, playback})
	return nil
}

func (s *Server) recordingPlayback(ctx context.Context, rec store.Recording, atMS int64) (media.RecordingPlaybackInfo, bool) {
	if rec.Status == store.RecordingActive && s.hub != nil {
		return s.hub.RecordingPlayback(rec.CameraID, rec.ID, atMS)
	}
	if rec.Status != store.RecordingCompleted || rec.SizeBytes <= 0 || rec.DurationMS <= 0 {
		return media.RecordingPlaybackInfo{}, false
	}

	index, err := s.store.RecordingSeekIndex(ctx, rec.ID)
	if err != nil {
		return media.RecordingPlaybackInfo{}, false
	}
	if info, ok := media.PlaybackFromIndex(index, atMS, rec.DurationMS, rec.SizeBytes, rec.AudioCodec != ""); ok {
		return info, true
	}

	// Older and recovered recordings have no catalog index. Probe only near
	// the requested time, using the same path checks as the stream endpoint.
	path, err := s.resolveRecordingPath(ctx, rec)
	if err != nil {
		return media.RecordingPlaybackInfo{}, false
	}
	f, err := os.Open(path)
	if err != nil {
		return media.RecordingPlaybackInfo{}, false
	}
	defer func() { _ = f.Close() }()
	stat, err := f.Stat()
	if err != nil || !stat.Mode().IsRegular() || stat.Size() != rec.SizeBytes {
		return media.RecordingPlaybackInfo{}, false
	}
	var (
		res fmp4.SeekResult
		ok  bool
	)
	if cached, hit := s.getCachedRecordingInit(rec.ID, rec.SizeBytes); hit {
		res, ok = fmp4.SeekRecordingWithInit(ctx, f, rec.SizeBytes, rec.DurationMS, atMS, cached)
	} else {
		res, ok = fmp4.SeekRecording(ctx, f, rec.SizeBytes, rec.DurationMS, atMS)
		if ok {
			s.putCachedRecordingInit(rec.ID, rec.SizeBytes, res.Init)
		}
	}
	return media.RecordingPlaybackInfo{
		InitData: res.Init.Data, MimeCodec: res.Init.MimeCodec, Offset: res.Offset, EndOffset: res.EndOffset,
		DurationMS: rec.DurationMS, SizeBytes: rec.SizeBytes,
	}, ok
}

func (s *Server) handleStreamRecording(w http.ResponseWriter, r *http.Request) error {
	rec, err := s.store.GetRecording(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if rec.Status == store.RecordingRecoveryPending {
		return fmt.Errorf("%w: recording recovery is pending", store.ErrConflict)
	}
	safePath, err := s.resolveRecordingPath(r.Context(), rec)
	if err != nil {
		return forbidden("recording path is outside configured storage directories")
	}
	f, err := os.Open(safePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return notFound("recording file not found on disk")
		}
		return err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return err
	}
	name := filepath.Base(safePath)
	w.Header().Set("Content-Type", "video/mp4")
	if queryBool(r, "download") {
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	}
	http.ServeContent(w, r, name, info.ModTime(), f)
	return nil
}

func (s *Server) handleDeleteRecording(w http.ResponseWriter, r *http.Request, id authIdentity) error {
	ctx := r.Context()
	removed, snapshotPaths, _, err := s.store.EvictRecordingWithEvents(ctx, r.PathValue("id"))
	if err != nil {
		return err
	}
	safePath, pathErr := s.resolveRecordingPath(ctx, removed)
	if pathErr != nil {
		s.logger.Warn("skipping removal of recording outside configured storage roots", "recording_id", removed.ID, "path", removed.Path, "error", pathErr)
	} else if rmErr := os.Remove(safePath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
		s.logger.Warn("remove recording file failed", "recording_id", removed.ID, "path", safePath, "error", rmErr)
	}
	s.forgetCachedRecordingInit(removed.ID)
	s.removeContainedSnapshots(snapshotPaths)
	s.NotifyUpdate(TopicRecordings, TopicStorage, TopicOverview, TopicEvents)
	s.auditLog(ctx, id.principal, "recording.delete", "recording", removed.ID, "succeeded", filepath.Base(removed.Path))
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleListEvents(w http.ResponseWriter, r *http.Request, _ authIdentity) error {
	from, err := queryTime(r, "from")
	if err != nil {
		return err
	}
	to, err := queryTime(r, "to")
	if err != nil {
		return err
	}
	limit, err := queryInt(r, "limit")
	if err != nil {
		return err
	}
	offset, err := queryInt(r, "offset")
	if err != nil {
		return err
	}

	q := r.URL.Query()
	var hasSnapshot *bool
	if q.Has("has_snapshot") {
		rawHasSnap := strings.TrimSpace(q.Get("has_snapshot"))
		if rawHasSnap != "" {
			b, parseErr := strconv.ParseBool(rawHasSnap)
			if parseErr != nil {
				return badRequest("invalid boolean query parameter has_snapshot")
			}
			hasSnapshot = &b
		}
	}

	events, total, err := s.store.ListEvents(r.Context(), store.EventFilter{
		CameraID:    s.resolveCameraFilter(r.Context(), q.Get("camera_id")),
		Type:        q.Get("type"),
		Source:      q.Get("source"),
		Label:       q.Get("label"),
		HasSnapshot: hasSnapshot,
		From:        from,
		To:          to,
		Limit:       limit,
		Offset:      offset,
	})
	if err != nil {
		return err
	}
	out := make([]eventDTO, 0, len(events))
	for _, ev := range events {
		out = append(out, toEventDTO(ev))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"events": out,
		"total":  total,
	})
	return nil
}

func (s *Server) handleCreateCameraEvent(w http.ResponseWriter, r *http.Request, id authIdentity) error {
	cam, err := s.store.GetCamera(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	var req createEventRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	req.Type = strings.TrimSpace(req.Type)
	if req.Type == "" {
		return badRequest("event type is required")
	}
	source := strings.TrimSpace(req.Source)
	if source == "" {
		source = store.EventSourceWebhook
	}

	ev, err := s.recordCameraEventWithParams(r.Context(), cam, recordEventParams{
		EventType:       req.Type,
		Source:          source,
		Summary:         req.Summary,
		OccurredAt:      time.Now().UTC(),
		CaptureSnapshot: req.CaptureSnapshot,
	})
	if err != nil {
		return err
	}
	s.auditLog(r.Context(), id.principal, "event.create", "camera", cam.ID, "succeeded", ev.Type)
	writeJSON(w, http.StatusCreated, toEventDTO(ev))
	return nil
}

func (s *Server) handleEventSnapshot(w http.ResponseWriter, r *http.Request) error {
	ev, err := s.store.GetEvent(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if ev.SnapshotPath == "" {
		return notFound("event has no snapshot")
	}
	safePath, err := fsutil.ResolveContainedPath(s.cfg.Storage.SnapshotsDir, ev.SnapshotPath)
	if err != nil {
		return forbidden("event snapshot path is outside configured snapshots directory")
	}
	f, err := os.Open(safePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return notFound("event snapshot file not found")
		}
		return err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return notFound("event snapshot file not found")
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeContent(w, r, filepath.Base(safePath), info.ModTime(), f)
	return nil
}

func (s *Server) handleDeleteEvent(w http.ResponseWriter, r *http.Request, id authIdentity) error {
	ev, err := s.store.DeleteEvent(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if ev.SnapshotPath != "" {
		safePath, pathErr := fsutil.ResolveContainedPath(s.cfg.Storage.SnapshotsDir, ev.SnapshotPath)
		if pathErr != nil {
			s.logger.Warn("skipping removal of event snapshot outside snapshots dir", "event_id", ev.ID, "path", ev.SnapshotPath, "error", pathErr)
		} else if rmErr := os.Remove(safePath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			s.logger.Warn("remove event snapshot failed", "event_id", ev.ID, "path", safePath, "error", rmErr)
		}
	}
	s.NotifyUpdate(TopicEvents, TopicOverview)
	s.auditLog(r.Context(), id.principal, "event.delete", "event", ev.ID, "succeeded", ev.Type)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func toEventDTO(ev store.Event) eventDTO {
	dets := ev.Detections
	if dets == nil {
		dets = []store.EventDetection{}
	}
	var snapshotURL string
	if ev.SnapshotPath != "" {
		snapshotURL = "/api/v1/events/" + ev.ID + "/snapshot.jpg"
	}
	return eventDTO{
		ID:          ev.ID,
		CameraID:    ev.CameraID,
		CameraName:  ev.CameraName,
		Type:        ev.Type,
		Source:      ev.Source,
		Summary:     ev.Summary,
		SnapshotURL: snapshotURL,
		HasSnapshot: ev.SnapshotPath != "",
		RecordingID: ev.RecordingID,
		Detections:  dets,
		OccurredAt:  ev.OccurredAt,
	}
}

func (s *Server) resolveCameraFilter(ctx context.Context, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if cam, err := s.store.GetCamera(ctx, trimmed); err == nil {
		return cam.ID
	}
	lower := strings.ToLower(trimmed)
	if lower != trimmed {
		if cam, err := s.store.GetCamera(ctx, lower); err == nil {
			return cam.ID
		}
	}
	return trimmed
}

func (s *Server) recordingRootsForPath(camStoragePath, recPath, cameraID string) []string {
	roots := make([]string, 0, 3)
	if dir := strings.TrimSpace(s.cfg.Storage.RecordingsDir); dir != "" {
		roots = append(roots, dir)
	}
	if dir := strings.TrimSpace(camStoragePath); dir != "" {
		roots = append(roots, dir)
	}
	if histRoot, ok := store.RecordingStorageRoot(recPath, cameraID); ok {
		roots = append(roots, histRoot)
	}
	return roots
}

func (s *Server) resolveRecordingPath(ctx context.Context, rec store.Recording) (string, error) {
	if dir := strings.TrimSpace(s.cfg.Storage.RecordingsDir); dir != "" {
		if safe, err := fsutil.ResolveContainedPath(dir, rec.Path); err == nil {
			return safe, nil
		}
	}
	var camStoragePath string
	if rec.CameraID != "" {
		if cam, err := s.store.GetCamera(ctx, rec.CameraID); err == nil {
			camStoragePath = cam.StoragePath
		}
	}
	return fsutil.ResolveContainedPathAny(s.recordingRootsForPath(camStoragePath, rec.Path, rec.CameraID), rec.Path)
}

func (s *Server) removeContainedSnapshots(paths []string) {
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		safeSnap, pathErr := fsutil.ResolveContainedPath(s.cfg.Storage.SnapshotsDir, p)
		if pathErr != nil {
			s.logger.Warn("skipping removal of event snapshot outside snapshots dir", "path", p, "error", pathErr)
			continue
		}
		if rmErr := os.Remove(safeSnap); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			s.logger.Warn("remove event snapshot failed", "path", safeSnap, "error", rmErr)
		}
	}
}

func defaultDiskUsage(path string) (telemetry.DiskMetrics, bool) {
	disks := telemetry.DiskUsage([]telemetry.DiskTarget{{Path: path}})
	if len(disks) == 0 || disks[0].TotalBytes == 0 {
		return telemetry.DiskMetrics{}, false
	}
	return disks[0], true
}

func buildDiskPressures(roots []string, settings store.SystemSettings) []store.DiskPressure {
	return buildDiskPressuresWithUsage(roots, settings, defaultDiskUsage)
}

func buildDiskPressuresWithUsage(
	roots []string,
	settings store.SystemSettings,
	usageFn func(string) (telemetry.DiskMetrics, bool),
) []store.DiskPressure {
	pressures := make([]store.DiskPressure, 0, len(roots))
	needsSpace := false
	seenRoot := make(map[string]struct{}, len(roots))

	for _, raw := range roots {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		clean = filepath.Clean(clean)
		if _, dup := seenRoot[clean]; dup {
			continue
		}
		seenRoot[clean] = struct{}{}

		// Keep healthy and unmeasured roots as boundaries. A nested mount
		// must not inherit its parent's pressure. The planner shares the
		// budget across all roots with the same device ID.
		dp := store.DiskPressure{RootDir: clean}
		if d, ok := usageFn(clean); ok && d.TotalBytes > 0 {
			dp.DeviceID = d.DeviceID
			dp.BytesToFree = computeBytesToFree(d, settings.MinFreeBytes, settings.MinFreePercent)
			needsSpace = needsSpace || dp.BytesToFree > 0
		}
		pressures = append(pressures, dp)
	}
	if !needsSpace {
		return nil
	}
	return pressures
}

func computeBytesToFree(disk telemetry.DiskMetrics, minFreeBytes int64, minFreePercent float64) int64 {
	if disk.TotalBytes == 0 {
		return 0
	}
	var reqBytes uint64
	if minFreeBytes > 0 {
		reqBytes = uint64(minFreeBytes)
	}
	var reqPct uint64
	if minFreePercent > 0 {
		reqPct = uint64(math.Ceil(float64(disk.TotalBytes) * minFreePercent / 100.0))
	}
	requiredFree := max(reqBytes, reqPct)
	if requiredFree == 0 || disk.FreeBytes >= requiredFree {
		return 0
	}
	return clampUint64ToInt64(requiredFree - disk.FreeBytes)
}

func clampUint64ToInt64(v uint64) int64 {
	if v > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(v)
}
