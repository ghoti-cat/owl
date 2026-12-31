package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/ghoti-cat/owl/internal/strutil"
	"github.com/google/uuid"
)

const cameraSelectCols = `id, name, slug, protocol, mode, host, onvif_port, tapo_port,
	main_stream_url, sub_stream_url, snapshot_url, rtsp_transport,
	username, password, tapo_password, onvif_profile_main, onvif_profile_sub,
	retention_days, storage_path, max_storage_bytes,
	video_transcode, audio_transcode, target_width, target_height,
	target_bitrate_kbps, native_events_enabled, ai_detect_enabled,
	ai_min_confidence, ai_labels_json, backup_enabled, backup_mode, backup_target_ids_json,
	event_snapshot_mode, event_snapshot_interval_sec,
	capabilities_json, device_info_json, stream_info_json, created_at, updated_at`

// Slugify converts a camera display name into a URL-safe lowercase slug.
func Slugify(name string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 && (r == '-' || r == '_' || unicode.IsSpace(r) || unicode.IsPunct(r)) {
			b.WriteByte('-')
			prevDash = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		return "camera"
	}
	return slug
}

func isValidProtocol(p string) bool {
	switch p {
	case ProtocolRTSP, ProtocolONVIF, ProtocolTapo:
		return true
	default:
		return false
	}
}

func isValidMode(m string) bool {
	switch m {
	case ModeDisabled, ModeWatchOnly, ModeContinuous, ModeEvent:
		return true
	default:
		return false
	}
}

func isValidTransport(t string) bool {
	return t == TransportTCP || t == TransportUDP
}

func isValidVideoTranscode(v string) bool {
	return v == VideoTranscodeCopy || v == VideoTranscodeH264
}

func isValidAudioTranscode(a string) bool {
	return a == AudioTranscodeCopy || a == AudioTranscodeAAC || a == AudioTranscodeNone
}

func isValidBackupMode(m string) bool {
	return m == BackupModeInherit || m == BackupModeDisabled || m == BackupModeCustom
}

func isValidSnapshotMode(m string) bool {
	return m == SnapshotModeInherit || m == SnapshotModeOn || m == SnapshotModeOff
}

func hasPathTraversal(raw string) bool {
	for seg := range strings.SplitSeq(strings.ReplaceAll(raw, `\`, "/"), "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func validateCameraFields(c *Camera) error {
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" {
		return fmt.Errorf("%w: camera name is required", ErrInvalid)
	}
	c.Protocol = strings.TrimSpace(c.Protocol)
	if c.Protocol == "" {
		c.Protocol = ProtocolRTSP
	}
	if !isValidProtocol(c.Protocol) {
		return fmt.Errorf("%w: protocol %q", ErrInvalid, c.Protocol)
	}
	c.Mode = strings.TrimSpace(c.Mode)
	if c.Mode == "" {
		c.Mode = ModeWatchOnly
	}
	if !isValidMode(c.Mode) {
		return fmt.Errorf("%w: mode %q", ErrInvalid, c.Mode)
	}
	c.RTSPTransport = strings.TrimSpace(c.RTSPTransport)
	if c.RTSPTransport == "" {
		c.RTSPTransport = TransportTCP
	}
	if !isValidTransport(c.RTSPTransport) {
		return fmt.Errorf("%w: rtsp_transport %q", ErrInvalid, c.RTSPTransport)
	}
	if err := validateCameraTranscodeAndPorts(c); err != nil {
		return err
	}
	if err := validateCameraOverrides(c); err != nil {
		return err
	}
	c.Host = strings.TrimSpace(c.Host)
	c.MainStreamURL = strings.TrimSpace(c.MainStreamURL)
	c.SubStreamURL = strings.TrimSpace(c.SubStreamURL)
	c.SnapshotURL = strings.TrimSpace(c.SnapshotURL)
	c.Username = strings.TrimSpace(c.Username)
	c.ONVIFProfileMain = strings.TrimSpace(c.ONVIFProfileMain)
	c.ONVIFProfileSub = strings.TrimSpace(c.ONVIFProfileSub)

	if c.Protocol == ProtocolONVIF && c.ONVIFPort == 0 {
		c.ONVIFPort = 80
	}
	if c.Protocol == ProtocolTapo {
		if c.ONVIFPort == 0 {
			c.ONVIFPort = 2020
		}
		if c.TapoPort == 0 {
			c.TapoPort = 443
		}
	}
	return nil
}

func validateCameraTranscodeAndPorts(c *Camera) error {
	c.VideoTranscode = strings.TrimSpace(c.VideoTranscode)
	if c.VideoTranscode == "" {
		c.VideoTranscode = VideoTranscodeCopy
	}
	if !isValidVideoTranscode(c.VideoTranscode) {
		return fmt.Errorf("%w: video_transcode %q", ErrInvalid, c.VideoTranscode)
	}
	c.AudioTranscode = strings.TrimSpace(c.AudioTranscode)
	if c.AudioTranscode == "" {
		c.AudioTranscode = AudioTranscodeCopy
	}
	if !isValidAudioTranscode(c.AudioTranscode) {
		return fmt.Errorf("%w: audio_transcode %q", ErrInvalid, c.AudioTranscode)
	}
	if c.TargetWidth < 0 || c.TargetHeight < 0 || c.TargetBitrateKbps < 0 {
		return fmt.Errorf("%w: transcode dimensions and bitrate must be >= 0", ErrInvalid)
	}
	if c.RetentionDays < 0 {
		return fmt.Errorf("%w: retention_days must be >= 0", ErrInvalid)
	}
	if c.ONVIFPort < 0 || c.ONVIFPort > 65535 {
		return fmt.Errorf("%w: onvif_port out of range", ErrInvalid)
	}
	if c.TapoPort < 0 || c.TapoPort > 65535 {
		return fmt.Errorf("%w: tapo_port out of range", ErrInvalid)
	}
	return nil
}

func validateCameraOverrides(c *Camera) error {
	c.StoragePath = strings.TrimSpace(c.StoragePath)
	if c.StoragePath != "" {
		if hasPathTraversal(c.StoragePath) {
			return fmt.Errorf("%w: storage_path cannot contain '..'", ErrInvalid)
		}
		if !filepath.IsAbs(c.StoragePath) {
			return fmt.Errorf("%w: storage_path must be an absolute path", ErrInvalid)
		}
		c.StoragePath = filepath.Clean(c.StoragePath)
	}
	if c.MaxStorageBytes < 0 {
		return fmt.Errorf("%w: max_storage_bytes must be >= 0", ErrInvalid)
	}

	c.BackupMode = strings.TrimSpace(strings.ToLower(c.BackupMode))
	if c.BackupMode == "" {
		if !c.BackupEnabled {
			c.BackupMode = BackupModeDisabled
		} else {
			c.BackupMode = BackupModeInherit
		}
	}
	if !isValidBackupMode(c.BackupMode) {
		return fmt.Errorf("%w: backup_mode %q", ErrInvalid, c.BackupMode)
	}
	c.BackupEnabled = c.BackupMode != BackupModeDisabled
	c.BackupTargetIDs = strutil.NormalizeSlice(c.BackupTargetIDs, false)

	c.EventSnapshotMode = strings.TrimSpace(strings.ToLower(c.EventSnapshotMode))
	if c.EventSnapshotMode == "" {
		c.EventSnapshotMode = SnapshotModeInherit
	}
	if !isValidSnapshotMode(c.EventSnapshotMode) {
		return fmt.Errorf("%w: event_snapshot_mode %q", ErrInvalid, c.EventSnapshotMode)
	}
	if c.EventSnapshotIntervalSec < 0 {
		return fmt.Errorf("%w: event_snapshot_interval_sec must be >= 0", ErrInvalid)
	}

	if math.IsNaN(c.AIMinConfidence) || math.IsInf(c.AIMinConfidence, 0) ||
		(c.AIMinConfidence != 0 && (c.AIMinConfidence < 0.05 || c.AIMinConfidence > 0.99)) {
		return fmt.Errorf("%w: ai_min_confidence must be 0 or between 0.05 and 0.99", ErrInvalid)
	}
	c.AILabels = strutil.NormalizeSlice(c.AILabels, true)
	return nil
}

func scanCamera(row interface{ Scan(...any) error }) (Camera, error) {
	var c Camera
	var nativeEvents, aiDetect, backupEnabled int
	var aiLabelsJSON, backupTargetIDsJSON, capsJSON, devJSON, streamJSON string
	var created, updated int64
	if err := row.Scan(
		&c.ID, &c.Name, &c.Slug, &c.Protocol, &c.Mode, &c.Host,
		&c.ONVIFPort, &c.TapoPort, &c.MainStreamURL, &c.SubStreamURL,
		&c.SnapshotURL, &c.RTSPTransport, &c.Username, &c.Password,
		&c.TapoPassword, &c.ONVIFProfileMain, &c.ONVIFProfileSub,
		&c.RetentionDays, &c.StoragePath, &c.MaxStorageBytes,
		&c.VideoTranscode, &c.AudioTranscode,
		&c.TargetWidth, &c.TargetHeight, &c.TargetBitrateKbps,
		&nativeEvents, &aiDetect, &c.AIMinConfidence, &aiLabelsJSON,
		&backupEnabled, &c.BackupMode, &backupTargetIDsJSON,
		&c.EventSnapshotMode, &c.EventSnapshotIntervalSec,
		&capsJSON, &devJSON, &streamJSON, &created, &updated,
	); err != nil {
		return Camera{}, err
	}
	c.NativeEventsEnabled = nativeEvents != 0
	c.AIDetectEnabled = aiDetect != 0
	c.BackupEnabled = backupEnabled != 0
	if c.BackupMode == "" {
		if c.BackupEnabled {
			c.BackupMode = BackupModeInherit
		} else {
			c.BackupMode = BackupModeDisabled
		}
	}
	if c.EventSnapshotMode == "" {
		c.EventSnapshotMode = SnapshotModeInherit
	}
	c.AILabels = unmarshalStringSlice(aiLabelsJSON)
	c.BackupTargetIDs = unmarshalStringSlice(backupTargetIDsJSON)
	if capsJSON != "" {
		_ = json.Unmarshal([]byte(capsJSON), &c.Capabilities)
	}
	if devJSON != "" {
		_ = json.Unmarshal([]byte(devJSON), &c.DeviceInfo)
	}
	if streamJSON != "" {
		_ = json.Unmarshal([]byte(streamJSON), &c.StreamInfo)
	}
	c.CreatedAt = fromNanos(created)
	c.UpdatedAt = fromNanos(updated)
	return c, nil
}

func unmarshalStringSlice(raw string) []string {
	if raw == "" || raw == "[]" {
		return []string{}
	}
	var parsed []string
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil || parsed == nil {
		return []string{}
	}
	return parsed
}

func nextUniqueCameraSlug(ctx context.Context, q querier, base, excludeID string) (string, error) {
	return nextUniqueName(base, func(candidate string) (bool, error) {
		var n int
		err := q.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM cameras WHERE slug = ? AND id != ?`, candidate, excludeID,
		).Scan(&n)
		if err != nil {
			return false, err
		}
		return n > 0, nil
	})
}

func boolDefault(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}

type cameraJSONFields struct {
	aiLabels        string
	backupTargetIDs string
	caps            string
	device          string
	stream          string
}

func marshalCameraMetadata(c Camera) (cameraJSONFields, error) {
	aiLabels := c.AILabels
	if aiLabels == nil {
		aiLabels = []string{}
	}
	aiLabelsBytes, err := json.Marshal(aiLabels)
	if err != nil {
		return cameraJSONFields{}, fmt.Errorf("marshal camera ai_labels: %w", err)
	}
	backupTargetIDs := c.BackupTargetIDs
	if backupTargetIDs == nil {
		backupTargetIDs = []string{}
	}
	backupTargetsBytes, err := json.Marshal(backupTargetIDs)
	if err != nil {
		return cameraJSONFields{}, fmt.Errorf("marshal camera backup_target_ids: %w", err)
	}
	capsBytes, err := json.Marshal(c.Capabilities)
	if err != nil {
		return cameraJSONFields{}, fmt.Errorf("marshal camera capabilities: %w", err)
	}
	devBytes, err := json.Marshal(c.DeviceInfo)
	if err != nil {
		return cameraJSONFields{}, fmt.Errorf("marshal camera device_info: %w", err)
	}
	streamBytes, err := json.Marshal(c.StreamInfo)
	if err != nil {
		return cameraJSONFields{}, fmt.Errorf("marshal camera stream_info: %w", err)
	}
	return cameraJSONFields{
		aiLabels:        string(aiLabelsBytes),
		backupTargetIDs: string(backupTargetsBytes),
		caps:            string(capsBytes),
		device:          string(devBytes),
		stream:          string(streamBytes),
	}, nil
}

// CreateCamera registers a new camera, deriving a unique URL-safe slug from
// Name when Slug is omitted.
func (s *Store) CreateCamera(ctx context.Context, in CameraInput) (Camera, error) {
	cam := Camera{
		ID:                       uuid.NewString(),
		Name:                     in.Name,
		Slug:                     strings.TrimSpace(in.Slug),
		Protocol:                 in.Protocol,
		Mode:                     in.Mode,
		Host:                     in.Host,
		ONVIFPort:                in.ONVIFPort,
		TapoPort:                 in.TapoPort,
		MainStreamURL:            in.MainStreamURL,
		SubStreamURL:             in.SubStreamURL,
		SnapshotURL:              in.SnapshotURL,
		RTSPTransport:            in.RTSPTransport,
		Username:                 in.Username,
		Password:                 in.Password,
		TapoPassword:             in.TapoPassword,
		ONVIFProfileMain:         in.ONVIFProfileMain,
		ONVIFProfileSub:          in.ONVIFProfileSub,
		RetentionDays:            in.RetentionDays,
		StoragePath:              in.StoragePath,
		MaxStorageBytes:          in.MaxStorageBytes,
		VideoTranscode:           in.VideoTranscode,
		AudioTranscode:           in.AudioTranscode,
		TargetWidth:              in.TargetWidth,
		TargetHeight:             in.TargetHeight,
		TargetBitrateKbps:        in.TargetBitrateKbps,
		NativeEventsEnabled:      boolDefault(in.NativeEventsEnabled, true),
		AIDetectEnabled:          in.AIDetectEnabled,
		AIMinConfidence:          in.AIMinConfidence,
		AILabels:                 in.AILabels,
		BackupEnabled:            boolDefault(in.BackupEnabled, true),
		BackupMode:               in.BackupMode,
		BackupTargetIDs:          in.BackupTargetIDs,
		EventSnapshotMode:        in.EventSnapshotMode,
		EventSnapshotIntervalSec: in.EventSnapshotIntervalSec,
		Capabilities:             in.Capabilities,
		DeviceInfo:               in.DeviceInfo,
		StreamInfo:               in.StreamInfo,
	}
	if err := validateCameraFields(&cam); err != nil {
		return Camera{}, err
	}
	meta, err := marshalCameraMetadata(cam)
	if err != nil {
		return Camera{}, err
	}

	var created Camera
	err = s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if cam.Slug != "" {
			cam.Slug = Slugify(cam.Slug)
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM cameras WHERE slug = ?`, cam.Slug).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				return fmt.Errorf("%w: camera slug %q already exists", ErrConflict, cam.Slug)
			}
		} else {
			slug, err := nextUniqueCameraSlug(ctx, tx, Slugify(cam.Name), "")
			if err != nil {
				return err
			}
			cam.Slug = slug
		}

		now := toNanos(s.now())
		_, err := tx.ExecContext(ctx,
			`INSERT INTO cameras (
				id, name, slug, protocol, mode, host, onvif_port, tapo_port,
				main_stream_url, sub_stream_url, snapshot_url, rtsp_transport,
				username, password, tapo_password, onvif_profile_main, onvif_profile_sub,
				retention_days, storage_path, max_storage_bytes,
				video_transcode, audio_transcode, target_width, target_height,
				target_bitrate_kbps, native_events_enabled, ai_detect_enabled,
				ai_min_confidence, ai_labels_json, backup_enabled, backup_mode, backup_target_ids_json,
				event_snapshot_mode, event_snapshot_interval_sec,
				capabilities_json, device_info_json, stream_info_json, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			cam.ID, cam.Name, cam.Slug, cam.Protocol, cam.Mode, cam.Host,
			cam.ONVIFPort, cam.TapoPort, cam.MainStreamURL, cam.SubStreamURL,
			cam.SnapshotURL, cam.RTSPTransport, cam.Username, cam.Password,
			cam.TapoPassword, cam.ONVIFProfileMain, cam.ONVIFProfileSub,
			cam.RetentionDays, cam.StoragePath, cam.MaxStorageBytes,
			cam.VideoTranscode, cam.AudioTranscode,
			cam.TargetWidth, cam.TargetHeight, cam.TargetBitrateKbps,
			boolInt(cam.NativeEventsEnabled), boolInt(cam.AIDetectEnabled),
			cam.AIMinConfidence, meta.aiLabels, boolInt(cam.BackupEnabled), cam.BackupMode, meta.backupTargetIDs,
			cam.EventSnapshotMode, cam.EventSnapshotIntervalSec,
			meta.caps, meta.device, meta.stream, now, now,
		)
		if err != nil {
			return fmt.Errorf("insert camera: %w", err)
		}
		created, err = getCamera(ctx, tx, cam.ID)
		return err
	})
	return created, err
}

func getCamera(ctx context.Context, q querier, idOrSlug string) (Camera, error) {
	c, err := scanCamera(q.QueryRowContext(ctx,
		`SELECT `+cameraSelectCols+` FROM cameras WHERE id = ? OR slug = ?`, idOrSlug, idOrSlug,
	))
	if err != nil {
		return Camera{}, notFound(err, "camera "+idOrSlug)
	}
	return c, nil
}

// GetCamera looks up a camera by its UUID or unique slug.
func (s *Store) GetCamera(ctx context.Context, idOrSlug string) (Camera, error) {
	return getCamera(ctx, s.db, strings.TrimSpace(idOrSlug))
}

// ListCameras returns all cameras ordered by creation time.
func (s *Store) ListCameras(ctx context.Context) ([]Camera, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+cameraSelectCols+` FROM cameras ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer closeQuietly(rows)

	cams := []Camera{}
	for rows.Next() {
		c, err := scanCamera(rows)
		if err != nil {
			return nil, err
		}
		cams = append(cams, c)
	}
	return cams, rows.Err()
}

func applyCameraUpdate(cam *Camera, upd CameraUpdate) {
	applyPtr(&cam.Name, upd.Name)
	applyPtr(&cam.Slug, upd.Slug)
	applyPtr(&cam.Protocol, upd.Protocol)
	applyPtr(&cam.Mode, upd.Mode)
	applyPtr(&cam.Host, upd.Host)
	applyPtr(&cam.ONVIFPort, upd.ONVIFPort)
	applyPtr(&cam.TapoPort, upd.TapoPort)
	applyPtr(&cam.MainStreamURL, upd.MainStreamURL)
	applyPtr(&cam.SubStreamURL, upd.SubStreamURL)
	applyPtr(&cam.SnapshotURL, upd.SnapshotURL)
	applyPtr(&cam.RTSPTransport, upd.RTSPTransport)
	applyPtr(&cam.Username, upd.Username)
	applyPtr(&cam.Password, upd.Password)
	applyPtr(&cam.TapoPassword, upd.TapoPassword)
	applyPtr(&cam.ONVIFProfileMain, upd.ONVIFProfileMain)
	applyPtr(&cam.ONVIFProfileSub, upd.ONVIFProfileSub)
	applyPtr(&cam.RetentionDays, upd.RetentionDays)
	applyPtr(&cam.StoragePath, upd.StoragePath)
	applyPtr(&cam.MaxStorageBytes, upd.MaxStorageBytes)
	applyPtr(&cam.VideoTranscode, upd.VideoTranscode)
	applyPtr(&cam.AudioTranscode, upd.AudioTranscode)
	applyPtr(&cam.TargetWidth, upd.TargetWidth)
	applyPtr(&cam.TargetHeight, upd.TargetHeight)
	applyPtr(&cam.TargetBitrateKbps, upd.TargetBitrateKbps)
	applyPtr(&cam.NativeEventsEnabled, upd.NativeEventsEnabled)
	applyPtr(&cam.AIDetectEnabled, upd.AIDetectEnabled)
	applyPtr(&cam.AIMinConfidence, upd.AIMinConfidence)
	applyPtr(&cam.AILabels, upd.AILabels)
	applyCameraBackupUpdate(cam, upd)
	applyPtr(&cam.BackupTargetIDs, upd.BackupTargetIDs)
	applyPtr(&cam.EventSnapshotMode, upd.EventSnapshotMode)
	applyPtr(&cam.EventSnapshotIntervalSec, upd.EventSnapshotIntervalSec)
	applyPtr(&cam.Capabilities, upd.Capabilities)
	applyPtr(&cam.DeviceInfo, upd.DeviceInfo)
	applyPtr(&cam.StreamInfo, upd.StreamInfo)
}

func applyCameraBackupUpdate(cam *Camera, upd CameraUpdate) {
	if upd.BackupMode != nil {
		cam.BackupMode = strings.TrimSpace(*upd.BackupMode)
		if cam.BackupMode == "" {
			if upd.BackupEnabled != nil && !*upd.BackupEnabled {
				cam.BackupMode = BackupModeDisabled
			} else {
				cam.BackupMode = BackupModeInherit
			}
		}
		cam.BackupEnabled = cam.BackupMode != BackupModeDisabled
		return
	}
	if upd.BackupEnabled != nil {
		cam.BackupEnabled = *upd.BackupEnabled
		if !cam.BackupEnabled {
			cam.BackupMode = BackupModeDisabled
		} else if cam.BackupMode == "" || cam.BackupMode == BackupModeDisabled {
			cam.BackupMode = BackupModeInherit
		}
	}
}

// UpdateCamera applies partial updates to the camera matching idOrSlug.
func (s *Store) UpdateCamera(ctx context.Context, idOrSlug string, upd CameraUpdate) (Camera, error) {
	var updated Camera
	err := s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		cam, err := getCamera(ctx, tx, strings.TrimSpace(idOrSlug))
		if err != nil {
			return err
		}
		applyCameraUpdate(&cam, upd)
		if err := validateCameraFields(&cam); err != nil {
			return err
		}
		if upd.Slug != nil {
			cam.Slug = Slugify(cam.Slug)
			var n int
			if err := tx.QueryRowContext(ctx,
				`SELECT COUNT(*) FROM cameras WHERE slug = ? AND id != ?`, cam.Slug, cam.ID,
			).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				return fmt.Errorf("%w: camera slug %q already exists", ErrConflict, cam.Slug)
			}
		}
		meta, err := marshalCameraMetadata(cam)
		if err != nil {
			return err
		}

		_, err = tx.ExecContext(ctx,
			`UPDATE cameras SET
				name = ?, slug = ?, protocol = ?, mode = ?, host = ?, onvif_port = ?, tapo_port = ?,
				main_stream_url = ?, sub_stream_url = ?, snapshot_url = ?, rtsp_transport = ?,
				username = ?, password = ?, tapo_password = ?, onvif_profile_main = ?, onvif_profile_sub = ?,
				retention_days = ?, storage_path = ?, max_storage_bytes = ?,
				video_transcode = ?, audio_transcode = ?, target_width = ?, target_height = ?,
				target_bitrate_kbps = ?, native_events_enabled = ?, ai_detect_enabled = ?,
				ai_min_confidence = ?, ai_labels_json = ?, backup_enabled = ?, backup_mode = ?, backup_target_ids_json = ?,
				event_snapshot_mode = ?, event_snapshot_interval_sec = ?,
				capabilities_json = ?, device_info_json = ?, stream_info_json = ?, updated_at = ?
			WHERE id = ?`,
			cam.Name, cam.Slug, cam.Protocol, cam.Mode, cam.Host, cam.ONVIFPort, cam.TapoPort,
			cam.MainStreamURL, cam.SubStreamURL, cam.SnapshotURL, cam.RTSPTransport,
			cam.Username, cam.Password, cam.TapoPassword, cam.ONVIFProfileMain, cam.ONVIFProfileSub,
			cam.RetentionDays, cam.StoragePath, cam.MaxStorageBytes,
			cam.VideoTranscode, cam.AudioTranscode, cam.TargetWidth, cam.TargetHeight,
			cam.TargetBitrateKbps, boolInt(cam.NativeEventsEnabled), boolInt(cam.AIDetectEnabled),
			cam.AIMinConfidence, meta.aiLabels, boolInt(cam.BackupEnabled), cam.BackupMode, meta.backupTargetIDs,
			cam.EventSnapshotMode, cam.EventSnapshotIntervalSec,
			meta.caps, meta.device, meta.stream, toNanos(s.now()), cam.ID,
		)
		if err != nil {
			return fmt.Errorf("update camera: %w", err)
		}
		updated, err = getCamera(ctx, tx, cam.ID)
		return err
	})
	return updated, err
}

// DeleteCamera removes a camera and cascades deletion to its recordings and events.
func (s *Store) DeleteCamera(ctx context.Context, idOrSlug string) error {
	err := s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		cam, err := getCamera(ctx, tx, strings.TrimSpace(idOrSlug))
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM cameras WHERE id = ?`, cam.ID)
		return err
	})
	if err == nil {
		s.invalidateStorageRoots()
	}
	return err
}
