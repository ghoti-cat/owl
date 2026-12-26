package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ghoti-cat/owl/internal/detector"
	"github.com/ghoti-cat/owl/internal/fsutil"
	"github.com/ghoti-cat/owl/internal/httputil"
	"github.com/ghoti-cat/owl/internal/media"
	"github.com/ghoti-cat/owl/internal/protocol/onvif"
	"github.com/ghoti-cat/owl/internal/protocol/tapo"
	"github.com/ghoti-cat/owl/internal/store"
)

const streamProbeTimeout = 3 * time.Second

type cameraDeviceInfoDTO struct {
	Manufacturer    string `json:"manufacturer"`
	Model           string `json:"model"`
	FirmwareVersion string `json:"firmware_version"`
	SerialNumber    string `json:"serial_number"`
}

type cameraRuntimeDTO struct {
	State            string  `json:"state"`
	VideoCodec       string  `json:"video_codec"`
	AudioCodec       string  `json:"audio_codec"`
	MimeCodec        string  `json:"mime_codec"`
	LastError        string  `json:"last_error"`
	Width            int     `json:"width"`
	Height           int     `json:"height"`
	FPS              int     `json:"fps"`
	Viewers          int     `json:"viewers"`
	BitrateBps       int64   `json:"bitrate_bps"`
	PrivacyActive    bool    `json:"privacy_active"`
	LastFrameAt      *string `json:"last_frame_at"`
	TranscodeActive  bool    `json:"transcode_active"`
	HWAccelBackend   string  `json:"hwaccel_backend,omitempty"`
	SourceVideoCodec string  `json:"source_video_codec,omitempty"`
	SourceAudioCodec string  `json:"source_audio_codec,omitempty"`
}

type cameraStreamInfoDTO struct {
	VideoCodec          string `json:"video_codec"`
	VideoProfile        string `json:"video_profile,omitempty"`
	Width               int    `json:"width"`
	Height              int    `json:"height"`
	FPS                 int    `json:"fps"`
	BitrateBps          int64  `json:"bitrate_bps"`
	AudioCodec          string `json:"audio_codec,omitempty"`
	AudioSampleRate     int    `json:"audio_sample_rate,omitempty"`
	AudioChannels       int    `json:"audio_channels,omitempty"`
	NeedsVideoTranscode bool   `json:"needs_video_transcode,omitempty"`
	NeedsAudioTranscode bool   `json:"needs_audio_transcode,omitempty"`
}

type cameraRelayURLsDTO struct {
	RTSPMain string `json:"rtsp_main,omitempty"`
	RTSPSub  string `json:"rtsp_sub,omitempty"`
	LiveMain string `json:"live_main,omitempty"`
	LiveSub  string `json:"live_sub,omitempty"`
	Snapshot string `json:"snapshot,omitempty"`
}

type cameraDTO struct {
	ID                       string                   `json:"id"`
	Name                     string                   `json:"name"`
	Slug                     string                   `json:"slug"`
	Protocol                 string                   `json:"protocol"`
	Mode                     string                   `json:"mode"`
	Host                     string                   `json:"host"`
	ONVIFPort                int                      `json:"onvif_port"`
	TapoPort                 int                      `json:"tapo_port"`
	MainStreamURL            string                   `json:"main_stream_url"`
	SubStreamURL             string                   `json:"sub_stream_url"`
	SnapshotURL              string                   `json:"snapshot_url"`
	RTSPTransport            string                   `json:"rtsp_transport"`
	Username                 string                   `json:"username"`
	HasPassword              bool                     `json:"has_password"`
	HasTapoPassword          bool                     `json:"has_tapo_password"`
	ONVIFProfileMain         string                   `json:"onvif_profile_main"`
	ONVIFProfileSub          string                   `json:"onvif_profile_sub"`
	RetentionDays            int                      `json:"retention_days"`
	StoragePath              string                   `json:"storage_path"`
	MaxStorageBytes          int64                    `json:"max_storage_bytes"`
	VideoTranscode           string                   `json:"video_transcode"`
	AudioTranscode           string                   `json:"audio_transcode"`
	TargetWidth              int                      `json:"target_width"`
	TargetHeight             int                      `json:"target_height"`
	TargetBitrateKbps        int                      `json:"target_bitrate_kbps"`
	NativeEventsEnabled      bool                     `json:"native_events_enabled"`
	AIDetectEnabled          bool                     `json:"ai_detect_enabled"`
	AIMinConfidence          float64                  `json:"ai_min_confidence"`
	AILabels                 []string                 `json:"ai_labels"`
	BackupEnabled            bool                     `json:"backup_enabled"`
	BackupMode               string                   `json:"backup_mode"`
	BackupTargetIDs          []string                 `json:"backup_target_ids"`
	EventSnapshotMode        string                   `json:"event_snapshot_mode"`
	EventSnapshotIntervalSec int                      `json:"event_snapshot_interval_sec"`
	StreamInfo               *cameraStreamInfoDTO     `json:"stream_info,omitempty"`
	Capabilities             store.CameraCapabilities `json:"capabilities"`
	DeviceInfo               cameraDeviceInfoDTO      `json:"device_info"`
	Runtime                  *cameraRuntimeDTO        `json:"runtime"`
	RelayURLs                *cameraRelayURLsDTO      `json:"relay_urls"`
	CreatedAt                time.Time                `json:"created_at"`
	UpdatedAt                time.Time                `json:"updated_at"`
}

type capabilitiesPatch struct {
	PTZ          *bool `json:"ptz"`
	Presets      *bool `json:"presets"`
	PrivacyMode  *bool `json:"privacy_mode"`
	LEDControl   *bool `json:"led_control"`
	NightVision  *bool `json:"night_vision"`
	Reboot       *bool `json:"reboot"`
	MotionEvents *bool `json:"motion_events"`
}

type deviceInfoPatch struct {
	Manufacturer    *string `json:"manufacturer"`
	Model           *string `json:"model"`
	FirmwareVersion *string `json:"firmware_version"`
	SerialNumber    *string `json:"serial_number"`
}

type cameraCreateRequest struct {
	Name                     string                  `json:"name"`
	Slug                     string                  `json:"slug"`
	Protocol                 string                  `json:"protocol"`
	Mode                     string                  `json:"mode"`
	Host                     string                  `json:"host"`
	ONVIFPort                int                     `json:"onvif_port"`
	TapoPort                 int                     `json:"tapo_port"`
	MainStreamURL            string                  `json:"main_stream_url"`
	SubStreamURL             string                  `json:"sub_stream_url"`
	SnapshotURL              string                  `json:"snapshot_url"`
	RTSPTransport            string                  `json:"rtsp_transport"`
	Username                 string                  `json:"username"`
	Password                 string                  `json:"password"`
	TapoPassword             string                  `json:"tapo_password"`
	ONVIFProfileMain         string                  `json:"onvif_profile_main"`
	ONVIFProfileSub          string                  `json:"onvif_profile_sub"`
	RetentionDays            int                     `json:"retention_days"`
	StoragePath              string                  `json:"storage_path"`
	MaxStorageBytes          int64                   `json:"max_storage_bytes"`
	VideoTranscode           string                  `json:"video_transcode"`
	AudioTranscode           string                  `json:"audio_transcode"`
	TargetWidth              int                     `json:"target_width"`
	TargetHeight             int                     `json:"target_height"`
	TargetBitrateKbps        int                     `json:"target_bitrate_kbps"`
	NativeEventsEnabled      *bool                   `json:"native_events_enabled"`
	AIDetectEnabled          bool                    `json:"ai_detect_enabled"`
	AIMinConfidence          float64                 `json:"ai_min_confidence"`
	AILabels                 []string                `json:"ai_labels"`
	BackupEnabled            *bool                   `json:"backup_enabled"`
	BackupMode               string                  `json:"backup_mode"`
	BackupTargetIDs          []string                `json:"backup_target_ids"`
	EventSnapshotMode        string                  `json:"event_snapshot_mode"`
	EventSnapshotIntervalSec int                     `json:"event_snapshot_interval_sec"`
	StreamInfo               *store.CameraStreamInfo `json:"stream_info"`
	Capabilities             *capabilitiesPatch      `json:"capabilities"`
	DeviceInfo               *deviceInfoPatch        `json:"device_info"`
}

type cameraUpdateRequest struct {
	Name                     *string                 `json:"name"`
	Slug                     *string                 `json:"slug"`
	Protocol                 *string                 `json:"protocol"`
	Mode                     *string                 `json:"mode"`
	Host                     *string                 `json:"host"`
	ONVIFPort                *int                    `json:"onvif_port"`
	TapoPort                 *int                    `json:"tapo_port"`
	MainStreamURL            *string                 `json:"main_stream_url"`
	SubStreamURL             *string                 `json:"sub_stream_url"`
	SnapshotURL              *string                 `json:"snapshot_url"`
	RTSPTransport            *string                 `json:"rtsp_transport"`
	Username                 *string                 `json:"username"`
	Password                 *string                 `json:"password"`
	TapoPassword             *string                 `json:"tapo_password"`
	ONVIFProfileMain         *string                 `json:"onvif_profile_main"`
	ONVIFProfileSub          *string                 `json:"onvif_profile_sub"`
	RetentionDays            *int                    `json:"retention_days"`
	StoragePath              *string                 `json:"storage_path"`
	MaxStorageBytes          *int64                  `json:"max_storage_bytes"`
	VideoTranscode           *string                 `json:"video_transcode"`
	AudioTranscode           *string                 `json:"audio_transcode"`
	TargetWidth              *int                    `json:"target_width"`
	TargetHeight             *int                    `json:"target_height"`
	TargetBitrateKbps        *int                    `json:"target_bitrate_kbps"`
	NativeEventsEnabled      *bool                   `json:"native_events_enabled"`
	AIDetectEnabled          *bool                   `json:"ai_detect_enabled"`
	AIMinConfidence          *float64                `json:"ai_min_confidence"`
	AILabels                 *[]string               `json:"ai_labels"`
	BackupEnabled            *bool                   `json:"backup_enabled"`
	BackupMode               *string                 `json:"backup_mode"`
	BackupTargetIDs          *[]string               `json:"backup_target_ids"`
	EventSnapshotMode        *string                 `json:"event_snapshot_mode"`
	EventSnapshotIntervalSec *int                    `json:"event_snapshot_interval_sec"`
	StreamInfo               *store.CameraStreamInfo `json:"stream_info"`
	Capabilities             *capabilitiesPatch      `json:"capabilities"`
	DeviceInfo               *deviceInfoPatch        `json:"device_info"`
}

type discoverRequest struct {
	TimeoutMS int `json:"timeout_ms"`
}

type discoveredDeviceDTO struct {
	Endpoint string `json:"endpoint"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Name     string `json:"name"`
	Types    string `json:"types"`
	Scopes   string `json:"scopes"`
}

type cameraProbeRequest struct {
	CameraID      string `json:"camera_id"`
	Protocol      string `json:"protocol"`
	Host          string `json:"host"`
	ONVIFPort     int    `json:"onvif_port"`
	TapoPort      int    `json:"tapo_port"`
	Username      string `json:"username"`
	Password      string `json:"password"`
	TapoPassword  string `json:"tapo_password"`
	MainStreamURL string `json:"main_stream_url"`
	SubStreamURL  string `json:"sub_stream_url"`
}

type cameraProbeProfileDTO struct {
	Token         string `json:"token"`
	Name          string `json:"name"`
	VideoEncoding string `json:"video_encoding"`
	Width         int    `json:"width"`
	Height        int    `json:"height"`
	StreamURI     string `json:"stream_uri"`
	SnapshotURI   string `json:"snapshot_uri"`
}

type cameraProbeResult struct {
	Protocol         string                   `json:"protocol"`
	Host             string                   `json:"host"`
	MainStreamURL    string                   `json:"main_stream_url"`
	SubStreamURL     string                   `json:"sub_stream_url"`
	SnapshotURL      string                   `json:"snapshot_url"`
	ONVIFProfileMain string                   `json:"onvif_profile_main,omitempty"`
	ONVIFProfileSub  string                   `json:"onvif_profile_sub,omitempty"`
	Capabilities     store.CameraCapabilities `json:"capabilities"`
	DeviceInfo       cameraDeviceInfoDTO      `json:"device_info"`
	Profiles         []cameraProbeProfileDTO  `json:"profiles,omitempty"`
	MainStreamInfo   *media.StreamProbeInfo   `json:"main_stream_info,omitempty"`
	SubStreamInfo    *media.StreamProbeInfo   `json:"sub_stream_info,omitempty"`
	Warnings         []string                 `json:"warnings,omitempty"`
}

func (s *Server) handleListCameras(w http.ResponseWriter, r *http.Request, _ authIdentity) error {
	cams, err := s.store.ListCameras(r.Context())
	if err != nil {
		return err
	}
	out := make([]cameraDTO, 0, len(cams))
	for _, cam := range cams {
		out = append(out, s.toCameraDTO(cam, r))
	}
	writeJSON(w, http.StatusOK, map[string]any{"cameras": out})
	return nil
}

func (s *Server) handleGetCamera(w http.ResponseWriter, r *http.Request, _ authIdentity) error {
	cam, err := s.store.GetCamera(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, s.toCameraDTO(cam, r))
	return nil
}

func (s *Server) handleCreateCamera(w http.ResponseWriter, r *http.Request, id authIdentity) error {
	var req cameraCreateRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	in := buildCameraInput(req)
	cam, err := s.store.CreateCamera(r.Context(), in)
	if err != nil {
		return err
	}
	s.syncCameraRuntime(cam)
	s.NotifyUpdate(TopicCameras, TopicOverview)
	s.auditLog(r.Context(), id.principal, "camera.create", "camera", cam.ID, "succeeded", cam.Name)
	writeJSON(w, http.StatusCreated, s.toCameraDTO(cam, r))
	return nil
}

func extractURLCredentialsAndHost(rawURL string) (host, username, password string) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", "", ""
	}
	host = u.Hostname()
	if u.User != nil {
		username = u.User.Username()
		if p, ok := u.User.Password(); ok && p != "" && p != "xxxxx" {
			password = p
		}
	}
	return host, username, password
}

func buildCameraInput(req cameraCreateRequest) store.CameraInput {
	protocol := cmp.Or(strings.TrimSpace(req.Protocol), store.ProtocolRTSP)
	host, username, password := strings.TrimSpace(req.Host), strings.TrimSpace(req.Username), req.Password
	mainURL, subURL := strings.TrimSpace(req.MainStreamURL), strings.TrimSpace(req.SubStreamURL)
	onvifPort, tapoPort := req.ONVIFPort, req.TapoPort

	if protocol == store.ProtocolTapo || protocol == store.ProtocolONVIF {
		uHost, uUser, uPass := extractURLCredentialsAndHost(mainURL)
		host = cmp.Or(host, uHost)
		username = cmp.Or(username, uUser)
		password = cmp.Or(password, uPass)
		onvifPort, tapoPort, mainURL, subURL = resolveCreateProtocolDefaults(protocol, host, onvifPort, tapoPort, mainURL, subURL)
	}

	var caps store.CameraCapabilities
	mergeCapabilities(&caps, req.Capabilities)
	var devInfo store.CameraDeviceInfo
	mergeDeviceInfo(&devInfo, req.DeviceInfo)
	var streamInfo store.CameraStreamInfo
	if req.StreamInfo != nil {
		streamInfo = *req.StreamInfo
	}

	return store.CameraInput{
		Name:                     req.Name,
		Slug:                     req.Slug,
		Protocol:                 protocol,
		Mode:                     req.Mode,
		Host:                     host,
		ONVIFPort:                onvifPort,
		TapoPort:                 tapoPort,
		MainStreamURL:            mainURL,
		SubStreamURL:             subURL,
		SnapshotURL:              req.SnapshotURL,
		RTSPTransport:            req.RTSPTransport,
		Username:                 username,
		Password:                 password,
		TapoPassword:             req.TapoPassword,
		ONVIFProfileMain:         req.ONVIFProfileMain,
		ONVIFProfileSub:          req.ONVIFProfileSub,
		RetentionDays:            req.RetentionDays,
		StoragePath:              req.StoragePath,
		MaxStorageBytes:          req.MaxStorageBytes,
		VideoTranscode:           req.VideoTranscode,
		AudioTranscode:           req.AudioTranscode,
		TargetWidth:              req.TargetWidth,
		TargetHeight:             req.TargetHeight,
		TargetBitrateKbps:        req.TargetBitrateKbps,
		NativeEventsEnabled:      req.NativeEventsEnabled,
		AIDetectEnabled:          req.AIDetectEnabled,
		AIMinConfidence:          req.AIMinConfidence,
		AILabels:                 req.AILabels,
		BackupEnabled:            req.BackupEnabled,
		BackupMode:               req.BackupMode,
		BackupTargetIDs:          req.BackupTargetIDs,
		EventSnapshotMode:        req.EventSnapshotMode,
		EventSnapshotIntervalSec: req.EventSnapshotIntervalSec,
		Capabilities:             caps,
		DeviceInfo:               devInfo,
		StreamInfo:               streamInfo,
	}
}

func resolveCreateProtocolDefaults(protocol, host string, onvifPort, tapoPort int, mainURL, subURL string) (int, int, string, string) {
	switch protocol {
	case store.ProtocolTapo:
		onvifPort = cmp.Or(onvifPort, 2020)
		tapoPort = cmp.Or(tapoPort, 443)
		if mainURL == "" && host != "" {
			mainURL = "rtsp://" + net.JoinHostPort(host, "554") + "/stream1"
		}
		if subURL == "" && mainURL != "" {
			subURL = deriveTapoSubStreamURL(mainURL)
		}
	case store.ProtocolONVIF:
		onvifPort = cmp.Or(onvifPort, 80)
	}
	return onvifPort, tapoPort, mainURL, subURL
}

func deriveTapoSubStreamURL(mainURL string) string {
	u, err := url.Parse(strings.TrimSpace(mainURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	if !strings.HasSuffix(u.Path, "/stream1") {
		return ""
	}
	u.Path = strings.TrimSuffix(u.Path, "/stream1") + "/stream2"
	u.RawPath = ""
	return u.String()
}

func (s *Server) handleUpdateCamera(w http.ResponseWriter, r *http.Request, id authIdentity) error {
	existing, err := s.store.GetCamera(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	var req cameraUpdateRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}

	upd := buildCameraUpdate(existing, req)
	cam, err := s.store.UpdateCamera(r.Context(), existing.ID, upd)
	if err != nil {
		return err
	}
	s.invalidateTapoClient(cam.ID)
	s.syncCameraRuntime(cam)
	s.NotifyUpdate(TopicCameras, TopicOverview)
	s.auditLog(r.Context(), id.principal, "camera.update", "camera", cam.ID, "succeeded", cam.Name)
	writeJSON(w, http.StatusOK, s.toCameraDTO(cam, r))
	return nil
}

func buildCameraUpdate(existing store.Camera, req cameraUpdateRequest) store.CameraUpdate {
	upd := store.CameraUpdate{
		Name:                     req.Name,
		Slug:                     req.Slug,
		Protocol:                 req.Protocol,
		Mode:                     req.Mode,
		Host:                     req.Host,
		ONVIFPort:                req.ONVIFPort,
		TapoPort:                 req.TapoPort,
		RTSPTransport:            req.RTSPTransport,
		Username:                 req.Username,
		ONVIFProfileMain:         req.ONVIFProfileMain,
		ONVIFProfileSub:          req.ONVIFProfileSub,
		RetentionDays:            req.RetentionDays,
		StoragePath:              req.StoragePath,
		MaxStorageBytes:          req.MaxStorageBytes,
		VideoTranscode:           req.VideoTranscode,
		AudioTranscode:           req.AudioTranscode,
		TargetWidth:              req.TargetWidth,
		TargetHeight:             req.TargetHeight,
		TargetBitrateKbps:        req.TargetBitrateKbps,
		NativeEventsEnabled:      req.NativeEventsEnabled,
		AIDetectEnabled:          req.AIDetectEnabled,
		AIMinConfidence:          req.AIMinConfidence,
		AILabels:                 req.AILabels,
		BackupEnabled:            req.BackupEnabled,
		BackupMode:               req.BackupMode,
		BackupTargetIDs:          req.BackupTargetIDs,
		EventSnapshotMode:        req.EventSnapshotMode,
		EventSnapshotIntervalSec: req.EventSnapshotIntervalSec,
		StreamInfo:               req.StreamInfo,
	}
	if req.MainStreamURL != nil {
		v := httputil.PreserveMaskedURL(*req.MainStreamURL, existing.MainStreamURL)
		upd.MainStreamURL = &v
	}
	if req.SubStreamURL != nil {
		v := httputil.PreserveMaskedURL(*req.SubStreamURL, existing.SubStreamURL)
		upd.SubStreamURL = &v
	}
	if req.SnapshotURL != nil {
		v := httputil.PreserveMaskedURL(*req.SnapshotURL, existing.SnapshotURL)
		upd.SnapshotURL = &v
	}
	if req.Password != nil && *req.Password != "" {
		upd.Password = req.Password
	}
	if req.TapoPassword != nil && *req.TapoPassword != "" {
		upd.TapoPassword = req.TapoPassword
	}
	if req.Capabilities != nil {
		caps := existing.Capabilities
		mergeCapabilities(&caps, req.Capabilities)
		upd.Capabilities = &caps
	}
	if req.DeviceInfo != nil {
		info := existing.DeviceInfo
		mergeDeviceInfo(&info, req.DeviceInfo)
		upd.DeviceInfo = &info
	}
	applyProtocolUpdateDefaults(existing, req, &upd)
	return upd
}

func effectiveTrimmedField(existingVal string, ptr *string) string {
	if ptr != nil {
		return strings.TrimSpace(*ptr)
	}
	return existingVal
}

func applyProtocolUpdateDefaults(existing store.Camera, req cameraUpdateRequest, upd *store.CameraUpdate) {
	protocol := cmp.Or(effectiveTrimmedField("", req.Protocol), existing.Protocol)
	if protocol != store.ProtocolTapo && protocol != store.ProtocolONVIF {
		return
	}

	effHost := effectiveTrimmedField(existing.Host, upd.Host)
	effMain := effectiveTrimmedField(existing.MainStreamURL, upd.MainStreamURL)
	effSub := effectiveTrimmedField(existing.SubStreamURL, upd.SubStreamURL)

	uHost, uUser, uPass := extractURLCredentialsAndHost(effMain)
	if effHost == "" && uHost != "" {
		effHost = uHost
		upd.Host = &uHost
	}
	if existing.Username == "" && upd.Username == nil && uUser != "" {
		upd.Username = &uUser
	}
	if existing.Password == "" && upd.Password == nil && uPass != "" {
		upd.Password = &uPass
	}

	if protocol == store.ProtocolTapo {
		applyTapoUpdateDefaults(existing, req, upd, effHost, effMain, effSub)
	}
}

func applyTapoUpdateDefaults(
	existing store.Camera,
	req cameraUpdateRequest,
	upd *store.CameraUpdate,
	effHost, effMain, effSub string,
) {
	if existing.Protocol != store.ProtocolTapo && req.ONVIFPort == nil && (existing.ONVIFPort == 0 || existing.ONVIFPort == 80) {
		port := 2020
		upd.ONVIFPort = &port
	}
	if req.TapoPort == nil && existing.TapoPort == 0 {
		port := 443
		upd.TapoPort = &port
	}
	if effMain == "" && effHost != "" && upd.MainStreamURL == nil {
		derivedMain := "rtsp://" + net.JoinHostPort(effHost, "554") + "/stream1"
		upd.MainStreamURL = &derivedMain
		effMain = derivedMain
	}
	if effSub == "" && upd.SubStreamURL == nil && effMain != "" {
		if derivedSub := deriveTapoSubStreamURL(effMain); derivedSub != "" {
			upd.SubStreamURL = &derivedSub
		}
	}
}

func (s *Server) handleDeleteCamera(w http.ResponseWriter, r *http.Request, id authIdentity) error {
	cam, err := s.store.GetCamera(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	deleteRecordings := queryBool(r, "delete_recordings")

	s.motion.Stop(cam.ID)
	if s.detector != nil {
		s.detector.SyncCamera(cam.ID, false)
	}
	s.clearCameraControlState(cam.ID)
	s.clearEventSnapshotState(cam.ID)
	if s.hub != nil {
		s.hub.RemoveCamera(cam.ID)
	}

	if deleteRecordings {
		paths, pathErr := s.store.ListCameraRecordingPaths(r.Context(), cam.ID)
		if pathErr != nil {
			return pathErr
		}
		for _, p := range paths {
			safePath, pathCheckErr := fsutil.ResolveContainedPathAny(s.recordingRootsForPath(cam.StoragePath, p, cam.ID), p)
			if pathCheckErr != nil {
				s.logger.Warn("skipping recording file outside configured storage roots", "camera_id", cam.ID, "path", p, "error", pathCheckErr)
				continue
			}
			if rmErr := os.Remove(safePath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				s.logger.Warn("remove camera recording file failed", "camera_id", cam.ID, "path", safePath, "error", rmErr)
			}
		}
	}

	if err := s.store.DeleteCamera(r.Context(), cam.ID); err != nil {
		return err
	}
	if snapDir := strings.TrimSpace(s.cfg.Storage.SnapshotsDir); snapDir != "" {
		camSnapDir := filepath.Join(snapDir, cam.ID)
		if safeSnapDir, snapCheckErr := fsutil.ResolveContainedPath(snapDir, camSnapDir); snapCheckErr != nil {
			s.logger.Warn("skipping removal of camera snapshot dir outside snapshots dir", "camera_id", cam.ID, "path", camSnapDir, "error", snapCheckErr)
		} else if rmErr := os.RemoveAll(safeSnapDir); rmErr != nil {
			s.logger.Warn("remove camera snapshot dir failed", "camera_id", cam.ID, "path", safeSnapDir, "error", rmErr)
		}
	}
	s.NotifyUpdate(TopicCameras, TopicOverview)
	if deleteRecordings {
		s.NotifyUpdate(TopicRecordings, TopicStorage, TopicEvents)
	}
	s.auditLog(r.Context(), id.principal, "camera.delete", "camera", cam.ID, "succeeded", cam.Name)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleDiscoverCameras(w http.ResponseWriter, r *http.Request, _ authIdentity) error {
	var req discoverRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	timeout := 3 * time.Second
	if req.TimeoutMS > 0 {
		timeout = time.Duration(req.TimeoutMS) * time.Millisecond
		timeout = max(timeout, 500*time.Millisecond)
		timeout = min(timeout, 15*time.Second)
	}
	devices, err := s.discoverFn(r.Context(), timeout)
	if err != nil {
		return newError(http.StatusBadGateway, "discover_failed", "ONVIF discovery failed: "+err.Error())
	}
	out := make([]discoveredDeviceDTO, 0, len(devices))
	for _, d := range devices {
		out = append(out, discoveredDeviceDTO{
			Endpoint: d.Endpoint,
			Host:     d.Host,
			Port:     d.Port,
			Name:     d.Name,
			Types:    d.Types,
			Scopes:   d.Scopes,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": out})
	return nil
}

func (s *Server) handleProbeCamera(w http.ResponseWriter, r *http.Request, _ authIdentity) error {
	var req cameraProbeRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	req.CameraID = strings.TrimSpace(req.CameraID)
	req.Protocol = strings.TrimSpace(req.Protocol)
	req.Host = strings.TrimSpace(req.Host)
	req.MainStreamURL = strings.TrimSpace(req.MainStreamURL)
	req.SubStreamURL = strings.TrimSpace(req.SubStreamURL)
	if req.CameraID != "" {
		if err := s.applyStoredProbeCredentials(r.Context(), &req); err != nil {
			return err
		}
	}
	if req.Protocol == "" {
		req.Protocol = store.ProtocolONVIF
	}

	var (
		res cameraProbeResult
		err error
	)
	switch req.Protocol {
	case store.ProtocolONVIF:
		res, err = s.probeONVIF(r.Context(), req)
	case store.ProtocolTapo:
		res, err = s.probeTapo(r.Context(), req)
	case store.ProtocolRTSP:
		res, err = s.probeRTSP(r.Context(), req)
	default:
		return badRequest("unsupported camera protocol " + req.Protocol)
	}
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

func (s *Server) applyStoredProbeCredentials(ctx context.Context, req *cameraProbeRequest) error {
	existing, err := s.store.GetCamera(ctx, req.CameraID)
	if err != nil {
		return err
	}
	if req.MainStreamURL != "" {
		req.MainStreamURL = httputil.PreserveMaskedURL(req.MainStreamURL, existing.MainStreamURL)
	}
	if req.SubStreamURL != "" {
		req.SubStreamURL = httputil.PreserveMaskedURL(req.SubStreamURL, existing.SubStreamURL)
	}
	if probeHostMatchesCamera(req, existing) {
		if req.Password == "" && (req.Username == "" || req.Username == existing.Username) {
			if req.Username == "" {
				req.Username = existing.Username
			}
			req.Password = existing.Password
		}
		if req.TapoPassword == "" {
			req.TapoPassword = existing.TapoPassword
		}
	}
	return nil
}

func probeHostMatchesCamera(req *cameraProbeRequest, existing store.Camera) bool {
	reqHost := strings.TrimSpace(req.Host)
	if reqHost == "" && req.MainStreamURL != "" {
		if u, err := url.Parse(req.MainStreamURL); err == nil {
			reqHost = u.Hostname()
		}
	}
	exHost := strings.TrimSpace(existing.Host)
	if exHost == "" && existing.MainStreamURL != "" {
		if u, err := url.Parse(existing.MainStreamURL); err == nil {
			exHost = u.Hostname()
		}
	}
	return reqHost != "" && exHost != "" && strings.EqualFold(reqHost, exHost)
}

func (s *Server) probeONVIF(ctx context.Context, req cameraProbeRequest) (cameraProbeResult, error) {
	if req.Host == "" {
		return cameraProbeResult{}, badRequest("host is required for ONVIF probe")
	}
	port := req.ONVIFPort
	if port <= 0 {
		port = 80
	}
	client, err := onvif.NewClient(onvif.ClientConfig{
		Host:       req.Host,
		Port:       port,
		Username:   req.Username,
		Password:   req.Password,
		HTTPClient: s.onvifHTTPClient,
	})
	if err != nil {
		return cameraProbeResult{}, badRequest(err.Error())
	}
	pr, err := client.Probe(ctx)
	if err != nil {
		return cameraProbeResult{}, newError(http.StatusBadGateway, "probe_failed", "ONVIF probe failed: "+err.Error())
	}
	res := buildONVIFProbeResult(store.ProtocolONVIF, req.Host, pr)
	s.attachStreamProbeInfo(ctx, &res, pr.MainStreamURI, pr.SubStreamURI, req.Username, req.Password)
	return res, nil
}

func (s *Server) probeTapo(ctx context.Context, req cameraProbeRequest) (cameraProbeResult, error) {
	if req.Host == "" {
		return cameraProbeResult{}, badRequest("host is required for Tapo probe")
	}
	onvifPort := req.ONVIFPort
	if onvifPort <= 0 {
		onvifPort = 2020
	}
	tapoPort := req.TapoPort
	if tapoPort <= 0 {
		tapoPort = 443
	}

	res := cameraProbeResult{
		Protocol: store.ProtocolTapo,
		Host:     req.Host,
	}
	var rawMainURL, rawSubURL string

	// Step 1: Probe ONVIF on port 2020 for streams, profiles, PTZ, and motion events.
	oc, err := onvif.NewClient(onvif.ClientConfig{
		Host:       req.Host,
		Port:       onvifPort,
		Username:   req.Username,
		Password:   req.Password,
		HTTPClient: s.onvifHTTPClient,
	})
	if err == nil {
		if pr, probeErr := oc.Probe(ctx); probeErr == nil {
			res = buildONVIFProbeResult(store.ProtocolTapo, req.Host, pr)
			rawMainURL = pr.MainStreamURI
			rawSubURL = pr.SubStreamURI
		} else {
			res.Warnings = append(res.Warnings, "ONVIF probe failed ("+probeErr.Error()+"); using default Tapo RTSP stream paths")
			rawMainURL = "rtsp://" + net.JoinHostPort(req.Host, "554") + "/stream1"
			rawSubURL = "rtsp://" + net.JoinHostPort(req.Host, "554") + "/stream2"
			res.MainStreamURL = rawMainURL
			res.SubStreamURL = rawSubURL
		}
	}

	// Step 2: Probe Tapo local HTTPS (:443) for device info and native controls.
	tapoPass := req.TapoPassword
	if tapoPass == "" {
		tapoPass = req.Password
	}
	if tapoPass != "" {
		s.enrichTapoProbe(ctx, &res, req.Host, tapoPort, tapoPass)
	} else {
		res.Warnings = append(res.Warnings, "Tapo account password not provided; skipping local HTTPS control probe")
	}

	// Step 3: Probe stream format metadata (non-fatal if stream port is unreachable).
	s.attachStreamProbeInfo(ctx, &res, rawMainURL, rawSubURL, req.Username, req.Password)
	return res, nil
}

func (s *Server) enrichTapoProbe(ctx context.Context, res *cameraProbeResult, host string, tapoPort int, tapoPass string) {
	tc, err := tapo.NewClient(tapo.ClientConfig{
		Host:       host,
		Port:       tapoPort,
		Password:   tapoPass,
		HTTPClient: s.tapoHTTPClient,
	})
	if err != nil {
		res.Warnings = append(res.Warnings, "Tapo client init failed: "+err.Error())
		return
	}
	info, infoErr := tc.GetDeviceInfo(ctx)
	if infoErr != nil {
		switch {
		case errors.Is(infoErr, tapo.ErrThirdPartyDisabled):
			res.Warnings = append(res.Warnings, "Tapo local HTTPS control rejected (-40211): enable Third-Party Compatibility in the Tapo app")
		case errors.Is(infoErr, tapo.ErrAuthFailed):
			res.Warnings = append(res.Warnings, "Tapo local HTTPS authentication failed: verify your TP-Link account password")
		default:
			res.Warnings = append(res.Warnings, "Tapo local HTTPS probe failed: "+infoErr.Error())
		}
		return
	}
	if res.DeviceInfo.Manufacturer == "" {
		res.DeviceInfo.Manufacturer = "TP-Link"
	}
	if info.Model != "" {
		res.DeviceInfo.Model = info.Model
	}
	if info.FirmwareVersion != "" {
		res.DeviceInfo.FirmwareVersion = info.FirmwareVersion
	}
	if res.DeviceInfo.SerialNumber == "" {
		if info.DeviceID != "" {
			res.DeviceInfo.SerialNumber = info.DeviceID
		} else {
			res.DeviceInfo.SerialNumber = info.MAC
		}
	}
	res.Capabilities.PrivacyMode = true
	res.Capabilities.LEDControl = true
	res.Capabilities.NightVision = true
	res.Capabilities.Reboot = true

	if status, statusErr := tc.GetStatus(ctx); statusErr != nil {
		res.Warnings = append(res.Warnings, "Tapo status query returned warning: "+statusErr.Error())
	} else if status.PrivacyEnabled {
		res.Warnings = append(res.Warnings, "Tapo Privacy Mode is currently enabled on this camera")
	}

	if smartCaps, smartErr := tc.GetSmartDetectionCapabilities(ctx); smartErr == nil && hasTapoSmartEvents(smartCaps) {
		res.Capabilities.MotionEvents = true
	}
}

func hasTapoSmartEvents(c tapo.SmartDetectionCapabilities) bool {
	return c.Motion || c.Person || c.Pet || c.Vehicle || c.BabyCry || c.Bark || c.Meow || c.LineCross
}

func (s *Server) attachStreamProbeInfo(ctx context.Context, res *cameraProbeResult, mainURL, subURL, username, password string) {
	mainTrimmed := strings.TrimSpace(mainURL)
	subTrimmed := strings.TrimSpace(subURL)
	if mainTrimmed == "" && subTrimmed == "" {
		return
	}
	opts := media.ProbeOptions{
		Username:      username,
		Password:      password,
		Transport:     store.TransportTCP,
		FFprobeBinary: s.cfg.Media.FFprobeBinary,
	}

	var (
		mainInfo *media.StreamProbeInfo
		mainWarn string
		subInfo  *media.StreamProbeInfo
		subWarn  string
		wg       sync.WaitGroup
	)
	if mainTrimmed != "" {
		wg.Go(func() {
			probeCtx, cancel := context.WithTimeout(ctx, streamProbeTimeout)
			defer cancel()
			info, err := media.ProbeStream(probeCtx, mainTrimmed, opts)
			if err != nil {
				mainWarn = "Main stream format probe failed: " + err.Error()
				return
			}
			mainInfo = &info
		})
	}
	if subTrimmed != "" {
		wg.Go(func() {
			probeCtx, cancel := context.WithTimeout(ctx, streamProbeTimeout)
			defer cancel()
			info, err := media.ProbeStream(probeCtx, subTrimmed, opts)
			if err != nil {
				subWarn = "Sub stream format probe failed: " + err.Error()
				return
			}
			subInfo = &info
		})
	}
	wg.Wait()

	if mainInfo != nil {
		res.MainStreamInfo = mainInfo
	} else if mainWarn != "" {
		res.Warnings = append(res.Warnings, mainWarn)
	}
	if subInfo != nil {
		res.SubStreamInfo = subInfo
	} else if subWarn != "" {
		res.Warnings = append(res.Warnings, subWarn)
	}
}

func (s *Server) probeRTSP(ctx context.Context, req cameraProbeRequest) (cameraProbeResult, error) {
	if req.MainStreamURL == "" {
		return cameraProbeResult{}, badRequest("main_stream_url is required for RTSP probe")
	}
	host := req.Host
	if u, err := url.Parse(req.MainStreamURL); err == nil && host == "" {
		host = u.Hostname()
	}

	probeCtx, cancel := context.WithTimeout(ctx, streamProbeTimeout)
	defer cancel()
	opts := media.ProbeOptions{
		Username:      req.Username,
		Password:      req.Password,
		Transport:     store.TransportTCP,
		FFprobeBinary: s.cfg.Media.FFprobeBinary,
	}
	var (
		info    media.StreamProbeInfo
		mainErr error
		subInfo *media.StreamProbeInfo
		subWarn string
		wg      sync.WaitGroup
	)
	wg.Go(func() {
		info, mainErr = media.ProbeStream(probeCtx, req.MainStreamURL, opts)
		if mainErr != nil {
			cancel()
		}
	})
	if req.SubStreamURL != "" {
		wg.Go(func() {
			sInfo, sErr := media.ProbeStream(probeCtx, req.SubStreamURL, opts)
			if sErr != nil {
				subWarn = "Sub stream format probe failed: " + sErr.Error()
				return
			}
			subInfo = &sInfo
		})
	}
	wg.Wait()
	if mainErr != nil {
		return cameraProbeResult{}, newError(http.StatusBadGateway, "probe_failed", "RTSP probe failed: "+mainErr.Error())
	}

	maskedURL := store.MaskURLCredentials(req.MainStreamURL)
	maskedSubURL := store.MaskURLCredentials(req.SubStreamURL)
	if strings.HasPrefix(strings.ToLower(req.MainStreamURL), "mock://") {
		res := cameraProbeResult{
			Protocol:      store.ProtocolRTSP,
			Host:          host,
			MainStreamURL: maskedURL,
			SubStreamURL:  maskedSubURL,
			DeviceInfo:    cameraDeviceInfoDTO{Manufacturer: "Owl", Model: "Mock Camera"},
			Profiles: []cameraProbeProfileDTO{{
				Token:         "mock_main",
				Name:          "Mock H.264 Stream",
				VideoEncoding: info.VideoCodec,
				Width:         info.Width,
				Height:        info.Height,
				StreamURI:     maskedURL,
			}},
			MainStreamInfo: &info,
			SubStreamInfo:  subInfo,
		}
		if subWarn != "" {
			res.Warnings = append(res.Warnings, subWarn)
		}
		return res, nil
	}

	res := cameraProbeResult{
		Protocol:       store.ProtocolRTSP,
		Host:           host,
		MainStreamURL:  maskedURL,
		SubStreamURL:   maskedSubURL,
		MainStreamInfo: &info,
		SubStreamInfo:  subInfo,
	}
	if info.VideoCodec != "" {
		res.Profiles = append(res.Profiles, cameraProbeProfileDTO{
			Token:         "main",
			Name:          "Main",
			VideoEncoding: info.VideoCodec,
			Width:         info.Width,
			Height:        info.Height,
			StreamURI:     maskedURL,
		})
	}
	if subInfo != nil && subInfo.VideoCodec != "" {
		res.Profiles = append(res.Profiles, cameraProbeProfileDTO{
			Token:         "sub",
			Name:          "Sub",
			VideoEncoding: subInfo.VideoCodec,
			Width:         subInfo.Width,
			Height:        subInfo.Height,
			StreamURI:     maskedSubURL,
		})
	}
	if info.AudioCodec == "" {
		res.Warnings = append(res.Warnings, "RTSP stream has no audio track; recording video only")
	}
	if subWarn != "" {
		res.Warnings = append(res.Warnings, subWarn)
	}
	return res, nil
}

func buildONVIFProbeResult(protocol, host string, pr onvif.ProbeResult) cameraProbeResult {
	profiles := make([]cameraProbeProfileDTO, 0, len(pr.Profiles))
	var mainToken, subToken string
	for _, p := range pr.Profiles {
		if mainToken == "" && p.StreamURI == pr.MainStreamURI && p.StreamURI != "" {
			mainToken = p.Token
		} else if subToken == "" && p.StreamURI == pr.SubStreamURI && p.StreamURI != "" {
			subToken = p.Token
		}
		profiles = append(profiles, cameraProbeProfileDTO{
			Token:         p.Token,
			Name:          p.Name,
			VideoEncoding: p.VideoEncoding,
			Width:         p.Width,
			Height:        p.Height,
			StreamURI:     httputil.StripURLCredentials(p.StreamURI),
			SnapshotURI:   httputil.StripURLCredentials(p.SnapshotURI),
		})
	}
	if mainToken == "" && len(pr.Profiles) > 0 {
		mainToken = pr.Profiles[0].Token
	}
	if subToken == "" && len(pr.Profiles) > 1 {
		subToken = pr.Profiles[1].Token
	}

	return cameraProbeResult{
		Protocol:         protocol,
		Host:             host,
		MainStreamURL:    httputil.StripURLCredentials(pr.MainStreamURI),
		SubStreamURL:     httputil.StripURLCredentials(pr.SubStreamURI),
		SnapshotURL:      httputil.StripURLCredentials(pr.SnapshotURI),
		ONVIFProfileMain: mainToken,
		ONVIFProfileSub:  subToken,
		Capabilities: store.CameraCapabilities{
			PTZ:          pr.HasPTZ,
			Presets:      pr.HasPTZ,
			MotionEvents: pr.HasEvents,
		},
		DeviceInfo: cameraDeviceInfoDTO{
			Manufacturer:    pr.Manufacturer,
			Model:           pr.Model,
			FirmwareVersion: pr.FirmwareVersion,
			SerialNumber:    pr.SerialNumber,
		},
		Profiles: profiles,
	}
}

func (s *Server) toCameraDTO(cam store.Camera, r *http.Request) cameraDTO {
	redacted := cam.Redacted()
	aiLabels := redacted.AILabels
	if aiLabels == nil {
		aiLabels = []string{}
	}
	backupTargetIDs := redacted.BackupTargetIDs
	if backupTargetIDs == nil {
		backupTargetIDs = []string{}
	}
	dto := cameraDTO{
		ID:                       redacted.ID,
		Name:                     redacted.Name,
		Slug:                     redacted.Slug,
		Protocol:                 redacted.Protocol,
		Mode:                     redacted.Mode,
		Host:                     redacted.Host,
		ONVIFPort:                redacted.ONVIFPort,
		TapoPort:                 redacted.TapoPort,
		MainStreamURL:            redacted.MainStreamURL,
		SubStreamURL:             redacted.SubStreamURL,
		SnapshotURL:              redacted.SnapshotURL,
		RTSPTransport:            redacted.RTSPTransport,
		Username:                 redacted.Username,
		HasPassword:              cam.Password != "",
		HasTapoPassword:          cam.TapoPassword != "",
		ONVIFProfileMain:         redacted.ONVIFProfileMain,
		ONVIFProfileSub:          redacted.ONVIFProfileSub,
		RetentionDays:            redacted.RetentionDays,
		StoragePath:              redacted.StoragePath,
		MaxStorageBytes:          redacted.MaxStorageBytes,
		VideoTranscode:           redacted.VideoTranscode,
		AudioTranscode:           redacted.AudioTranscode,
		TargetWidth:              redacted.TargetWidth,
		TargetHeight:             redacted.TargetHeight,
		TargetBitrateKbps:        redacted.TargetBitrateKbps,
		NativeEventsEnabled:      redacted.NativeEventsEnabled,
		AIDetectEnabled:          redacted.AIDetectEnabled,
		AIMinConfidence:          redacted.AIMinConfidence,
		AILabels:                 aiLabels,
		BackupEnabled:            redacted.BackupEnabled,
		BackupMode:               redacted.BackupMode,
		BackupTargetIDs:          backupTargetIDs,
		EventSnapshotMode:        redacted.EventSnapshotMode,
		EventSnapshotIntervalSec: redacted.EventSnapshotIntervalSec,
		StreamInfo:               toCameraStreamInfoDTO(redacted.StreamInfo),
		Capabilities:             redacted.Capabilities,
		DeviceInfo: cameraDeviceInfoDTO{
			Manufacturer:    redacted.DeviceInfo.Manufacturer,
			Model:           redacted.DeviceInfo.Model,
			FirmwareVersion: redacted.DeviceInfo.FirmwareVersion,
			SerialNumber:    redacted.DeviceInfo.SerialNumber,
		},
		RelayURLs: s.buildRelayURLs(cam, r),
		CreatedAt: redacted.CreatedAt,
		UpdatedAt: redacted.UpdatedAt,
	}
	if s.hub != nil {
		st := s.hub.Stats(cam.ID)
		var lastFrame *string
		if st.LastFrameAt != nil {
			formatted := st.LastFrameAt.UTC().Format(time.RFC3339)
			lastFrame = &formatted
		}
		dto.Runtime = &cameraRuntimeDTO{
			State:            st.State,
			VideoCodec:       st.VideoCodec,
			AudioCodec:       st.AudioCodec,
			MimeCodec:        st.MimeCodec,
			LastError:        st.LastError,
			Width:            st.Width,
			Height:           st.Height,
			FPS:              st.FPS,
			Viewers:          st.Viewers,
			BitrateBps:       st.BitrateBps,
			PrivacyActive:    st.PrivacyActive,
			LastFrameAt:      lastFrame,
			TranscodeActive:  st.TranscodeActive,
			HWAccelBackend:   st.HWAccelBackend,
			SourceVideoCodec: st.SourceVideoCodec,
			SourceAudioCodec: st.SourceAudioCodec,
		}
	}
	return dto
}

func toCameraStreamInfoDTO(info store.CameraStreamInfo) *cameraStreamInfoDTO {
	if strings.TrimSpace(info.VideoCodec) == "" {
		return nil
	}
	vc := strings.ToUpper(strings.TrimSpace(info.VideoCodec))
	ac := strings.ToUpper(strings.TrimSpace(info.AudioCodec))
	return &cameraStreamInfoDTO{
		VideoCodec:          info.VideoCodec,
		VideoProfile:        info.VideoProfile,
		Width:               info.Width,
		Height:              info.Height,
		FPS:                 info.FPS,
		BitrateBps:          info.BitrateBps,
		AudioCodec:          info.AudioCodec,
		AudioSampleRate:     info.AudioSampleRate,
		AudioChannels:       info.AudioChannels,
		NeedsVideoTranscode: vc != "H264" && vc != "H265",
		NeedsAudioTranscode: ac != "" && ac != "AAC",
	}
}

func (s *Server) buildRelayURLs(cam store.Camera, r *http.Request) *cameraRelayURLsDTO {
	httpBase := s.publicHTTPBase(r)
	camRef := cmp.Or(cam.Slug, cam.ID)
	urls := &cameraRelayURLsDTO{
		LiveMain: fmt.Sprintf("%s/api/v1/cameras/%s/streams/main/live.mp4", httpBase, camRef),
		Snapshot: fmt.Sprintf("%s/api/v1/cameras/%s/snapshot.jpg", httpBase, camRef),
	}
	if cam.SubStreamURL != "" {
		urls.LiveSub = fmt.Sprintf("%s/api/v1/cameras/%s/streams/sub/live.mp4", httpBase, camRef)
	}
	if s.cfg.Server.RTSPRelayEnabled {
		host := s.publicHostname(r)
		port := s.rtspRelayPort()
		rtspHostPort := net.JoinHostPort(host, port)
		urls.RTSPMain = fmt.Sprintf("rtsp://api:<API_KEY>@%s/%s/main", rtspHostPort, camRef)
		if cam.SubStreamURL != "" {
			urls.RTSPSub = fmt.Sprintf("rtsp://api:<API_KEY>@%s/%s/sub", rtspHostPort, camRef)
		}
	}
	return urls
}

func (s *Server) publicHTTPBase(r *http.Request) string {
	if base := strings.TrimRight(strings.TrimSpace(s.cfg.Server.PublicBaseURL), "/"); base != "" {
		return base
	}
	if r != nil && strings.TrimSpace(r.Host) != "" {
		scheme := "http"
		if isHTTPS(r) {
			scheme = "https"
		}
		return scheme + "://" + r.Host
	}
	return ""
}

func (s *Server) publicHostname(r *http.Request) string {
	if base := strings.TrimSpace(s.cfg.Server.PublicBaseURL); base != "" {
		if u, err := url.Parse(base); err == nil && u.Hostname() != "" {
			return u.Hostname()
		}
	}
	if r != nil && strings.TrimSpace(r.Host) != "" {
		if h, _, err := net.SplitHostPort(r.Host); err == nil && h != "" {
			return h
		}
		return r.Host
	}
	return "localhost"
}

func (s *Server) rtspRelayPort() string {
	addr := ""
	if s.hub != nil {
		addr = s.hub.RTSPRelayAddr()
	}
	if addr == "" {
		addr = s.cfg.Server.RTSPListenAddr
	}
	if _, port, err := net.SplitHostPort(addr); err == nil && port != "" {
		return port
	}
	return "8554"
}

func (s *Server) cameraSpec(cam store.Camera) media.CameraSpec {
	return media.CameraSpec{
		ID:                cam.ID,
		Name:              cam.Name,
		Slug:              cam.Slug,
		Mode:              cam.Mode,
		MainStreamURL:     cam.MainStreamURL,
		SubStreamURL:      cam.SubStreamURL,
		SnapshotURL:       cam.SnapshotURL,
		RTSPTransport:     cam.RTSPTransport,
		Username:          cam.Username,
		Password:          cam.Password,
		PrivacyActive:     s.isPrivacyActive(cam.ID),
		StorageDir:        cam.StoragePath,
		VideoTranscode:    cam.VideoTranscode,
		AudioTranscode:    cam.AudioTranscode,
		TargetWidth:       cam.TargetWidth,
		TargetHeight:      cam.TargetHeight,
		TargetBitrateKbps: cam.TargetBitrateKbps,
	}
}

func (s *Server) syncCameraRuntime(cam store.Camera) {
	privacyActive := s.isPrivacyActive(cam.ID)
	if s.hub != nil {
		s.hub.SyncCamera(s.cameraSpec(cam))
	}
	if s.motion != nil {
		s.motion.Sync(cam, privacyActive)
	}
	if s.detector != nil {
		s.detector.SyncCameraConfig(cam.ID, detector.CameraConfig{
			Enabled:       cam.Mode != store.ModeDisabled && cam.AIDetectEnabled && !privacyActive,
			MinConfidence: cam.AIMinConfidence,
			Labels:        cam.AILabels,
		})
	}
}

func mergeCapabilities(dst *store.CameraCapabilities, patch *capabilitiesPatch) {
	if patch == nil {
		return
	}
	if patch.PTZ != nil {
		dst.PTZ = *patch.PTZ
	}
	if patch.Presets != nil {
		dst.Presets = *patch.Presets
	}
	if patch.PrivacyMode != nil {
		dst.PrivacyMode = *patch.PrivacyMode
	}
	if patch.LEDControl != nil {
		dst.LEDControl = *patch.LEDControl
	}
	if patch.NightVision != nil {
		dst.NightVision = *patch.NightVision
	}
	if patch.Reboot != nil {
		dst.Reboot = *patch.Reboot
	}
	if patch.MotionEvents != nil {
		dst.MotionEvents = *patch.MotionEvents
	}
}

func mergeDeviceInfo(dst *store.CameraDeviceInfo, patch *deviceInfoPatch) {
	if patch == nil {
		return
	}
	if patch.Manufacturer != nil {
		dst.Manufacturer = strings.TrimSpace(*patch.Manufacturer)
	}
	if patch.Model != nil {
		dst.Model = strings.TrimSpace(*patch.Model)
	}
	if patch.FirmwareVersion != nil {
		dst.FirmwareVersion = strings.TrimSpace(*patch.FirmwareVersion)
	}
	if patch.SerialNumber != nil {
		dst.SerialNumber = strings.TrimSpace(*patch.SerialNumber)
	}
}
