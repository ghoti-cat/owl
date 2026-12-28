package store

import (
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/ghoti-cat/owl/internal/httputil"
)

// Sentinel errors returned (wrapped) by Store methods.
var (
	ErrNotFound     = errors.New("not found")
	ErrConflict     = errors.New("conflict")
	ErrInvalid      = errors.New("invalid argument")
	ErrLastAdmin    = errors.New("cannot remove or disable the last active local admin")
	ErrUnauthorized = errors.New("unauthorized")
)

// User and API key roles.
const (
	RoleAdmin  = "admin"
	RoleViewer = "viewer"
	RoleRelay  = "relay"
)

// User authentication providers.
const (
	ProviderLocal  = "local"
	ProviderOAuth2 = "oauth2"
)

// Camera protocols.
const (
	ProtocolRTSP  = "rtsp"
	ProtocolONVIF = "onvif"
	ProtocolTapo  = "tapo"
)

// Camera operating modes.
const (
	ModeDisabled   = "disabled"
	ModeWatchOnly  = "watch_only"
	ModeContinuous = "continuous"
	ModeEvent      = "event"
)

// RTSP transport modes.
const (
	TransportTCP = "tcp"
	TransportUDP = "udp"
)

// Camera video and audio transcode modes.
const (
	VideoTranscodeCopy = "copy"
	VideoTranscodeH264 = "h264"

	AudioTranscodeCopy = "copy"
	AudioTranscodeAAC  = "aac"
	AudioTranscodeNone = "none"
)

// Recording triggers.
const (
	TriggerContinuous = "continuous"
	TriggerEvent      = "event"
)

// EventRecordingHold is the recording window opened or extended by each event.
const EventRecordingHold = 2 * time.Minute

// Recording lifecycle statuses.
const (
	RecordingActive          = "recording"
	RecordingRecoveryPending = "recovery_pending"
	RecordingCompleted       = "completed"
	RecordingCorrupted       = "corrupted"
)

// Event sources.
const (
	EventSourceONVIF   = "onvif"
	EventSourceTapo    = "tapo"
	EventSourceAI      = "yolo"
	EventSourceWebhook = "webhook"
	EventSourceSystem  = "system"
)

// Remote backup target types and job statuses.
const (
	BackupTypeS3      = "s3"
	BackupTypeOctopus = "octopus"

	BackupStatusPending   = "pending"
	BackupStatusUploading = "uploading"
	BackupStatusSucceeded = "succeeded"
	BackupStatusFailed    = "failed"
)

// Per-camera remote backup override modes.
const (
	BackupModeInherit  = "inherit"
	BackupModeDisabled = "disabled"
	BackupModeCustom   = "custom"
)

// Per-camera automatic event screenshot override modes.
const (
	SnapshotModeInherit = "inherit"
	SnapshotModeOn      = "on"
	SnapshotModeOff     = "off"
)

// User represents a local or OAuth2-authenticated Owl user account.
type User struct {
	ID           string     `json:"id"`
	Username     string     `json:"username"`
	DisplayName  string     `json:"display_name"`
	Email        string     `json:"email"`
	Role         string     `json:"role"`
	AuthProvider string     `json:"auth_provider"`
	OAuthSubject string     `json:"oauth_subject,omitempty"`
	PasswordHash string     `json:"-"`
	Disabled     bool       `json:"disabled"`
	IsLastAdmin  bool       `json:"is_last_admin"`
	LastLoginAt  *time.Time `json:"last_login_at"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// CreateUserInput holds fields for CreateUser.
type CreateUserInput struct {
	Username     string
	DisplayName  string
	Email        string
	Role         string
	AuthProvider string
	OAuthSubject string
	PasswordHash string
	Disabled     bool
}

// UpdateUserInput holds optional fields for UpdateUser; nil fields are unchanged.
type UpdateUserInput struct {
	DisplayName  *string
	Email        *string
	Role         *string
	PasswordHash *string
	Disabled     *bool
}

// UserSession represents an authenticated browser or bearer session.
type UserSession struct {
	ID         string     `json:"id"`
	UserID     string     `json:"user_id"`
	ExpiresAt  time.Time  `json:"expires_at"`
	LastSeenAt *time.Time `json:"last_seen_at"`
	CreatedAt  time.Time  `json:"created_at"`
}

// APIKey is a programmatic API credential; the raw secret is never stored.
type APIKey struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	KeyPrefix  string     `json:"key_prefix"`
	Role       string     `json:"role"`
	LastUsedAt *time.Time `json:"last_used_at"`
	CreatedAt  time.Time  `json:"created_at"`
}

// CameraCapabilities describes the remote control features supported by a camera.
type CameraCapabilities struct {
	PTZ          bool `json:"ptz"`
	Presets      bool `json:"presets"`
	PrivacyMode  bool `json:"privacy_mode"`
	LEDControl   bool `json:"led_control"`
	NightVision  bool `json:"night_vision"`
	Reboot       bool `json:"reboot"`
	MotionEvents bool `json:"motion_events"`
}

// CameraDeviceInfo holds hardware and firmware metadata discovered from a camera.
type CameraDeviceInfo struct {
	Manufacturer    string `json:"manufacturer,omitempty"`
	Model           string `json:"model,omitempty"`
	FirmwareVersion string `json:"firmware_version,omitempty"`
	SerialNumber    string `json:"serial_number,omitempty"`
}

// CameraStreamInfo holds codec and resolution metadata probed from the camera stream.
type CameraStreamInfo struct {
	VideoCodec      string `json:"video_codec,omitempty"`
	VideoProfile    string `json:"video_profile,omitempty"`
	Width           int    `json:"width,omitempty"`
	Height          int    `json:"height,omitempty"`
	FPS             int    `json:"fps,omitempty"`
	BitrateBps      int64  `json:"bitrate_bps,omitempty"`
	AudioCodec      string `json:"audio_codec,omitempty"`
	AudioSampleRate int    `json:"audio_sample_rate,omitempty"`
	AudioChannels   int    `json:"audio_channels,omitempty"`
}

// Camera is a configured surveillance camera in the Owl catalog.
type Camera struct {
	ID                       string             `json:"id"`
	Name                     string             `json:"name"`
	Slug                     string             `json:"slug"`
	Protocol                 string             `json:"protocol"`
	Mode                     string             `json:"mode"`
	Host                     string             `json:"host"`
	ONVIFPort                int                `json:"onvif_port"`
	TapoPort                 int                `json:"tapo_port"`
	MainStreamURL            string             `json:"main_stream_url"`
	SubStreamURL             string             `json:"sub_stream_url"`
	SnapshotURL              string             `json:"snapshot_url"`
	RTSPTransport            string             `json:"rtsp_transport"`
	Username                 string             `json:"username"`
	Password                 string             `json:"-"`
	TapoPassword             string             `json:"-"`
	ONVIFProfileMain         string             `json:"onvif_profile_main"`
	ONVIFProfileSub          string             `json:"onvif_profile_sub"`
	RetentionDays            int                `json:"retention_days"`
	StoragePath              string             `json:"storage_path"`
	MaxStorageBytes          int64              `json:"max_storage_bytes"`
	VideoTranscode           string             `json:"video_transcode"`
	AudioTranscode           string             `json:"audio_transcode"`
	TargetWidth              int                `json:"target_width"`
	TargetHeight             int                `json:"target_height"`
	TargetBitrateKbps        int                `json:"target_bitrate_kbps"`
	NativeEventsEnabled      bool               `json:"native_events_enabled"`
	AIDetectEnabled          bool               `json:"ai_detect_enabled"`
	AIMinConfidence          float64            `json:"ai_min_confidence"`
	AILabels                 []string           `json:"ai_labels"`
	BackupEnabled            bool               `json:"backup_enabled"`
	BackupMode               string             `json:"backup_mode"`
	BackupTargetIDs          []string           `json:"backup_target_ids"`
	EventSnapshotMode        string             `json:"event_snapshot_mode"`
	EventSnapshotIntervalSec int                `json:"event_snapshot_interval_sec"`
	Capabilities             CameraCapabilities `json:"capabilities"`
	DeviceInfo               CameraDeviceInfo   `json:"device_info"`
	StreamInfo               CameraStreamInfo   `json:"stream_info"`
	CreatedAt                time.Time          `json:"created_at"`
	UpdatedAt                time.Time          `json:"updated_at"`
}

// EffectiveStorageDir returns the camera's custom storage_path when configured,
// otherwise falling back to globalRecordingsDir.
func (c Camera) EffectiveStorageDir(globalRecordingsDir string) string {
	if dir := strings.TrimSpace(c.StoragePath); dir != "" {
		return filepath.Clean(dir)
	}
	if dir := strings.TrimSpace(globalRecordingsDir); dir != "" {
		return filepath.Clean(dir)
	}
	return ""
}

// Redacted returns a copy of c with embedded URL passwords masked and raw
// credential fields cleared for safe API serialization.
func (c Camera) Redacted() Camera {
	c.MainStreamURL = MaskURLCredentials(c.MainStreamURL)
	c.SubStreamURL = MaskURLCredentials(c.SubStreamURL)
	c.SnapshotURL = MaskURLCredentials(c.SnapshotURL)
	c.Password = ""
	c.TapoPassword = ""
	return c
}

// MaskURLCredentials masks any password embedded in rawURL so RTSP/HTTP
// credentials are never leaked in API responses or logs.
func MaskURLCredentials(rawURL string) string {
	return httputil.MaskURLCredentials(rawURL)
}

// CameraInput holds fields for CreateCamera.
type CameraInput struct {
	Name                     string
	Slug                     string
	Protocol                 string
	Mode                     string
	Host                     string
	ONVIFPort                int
	TapoPort                 int
	MainStreamURL            string
	SubStreamURL             string
	SnapshotURL              string
	RTSPTransport            string
	Username                 string
	Password                 string
	TapoPassword             string
	ONVIFProfileMain         string
	ONVIFProfileSub          string
	RetentionDays            int
	StoragePath              string
	MaxStorageBytes          int64
	VideoTranscode           string
	AudioTranscode           string
	TargetWidth              int
	TargetHeight             int
	TargetBitrateKbps        int
	NativeEventsEnabled      *bool
	AIDetectEnabled          bool
	AIMinConfidence          float64
	AILabels                 []string
	BackupEnabled            *bool
	BackupMode               string
	BackupTargetIDs          []string
	EventSnapshotMode        string
	EventSnapshotIntervalSec int
	Capabilities             CameraCapabilities
	DeviceInfo               CameraDeviceInfo
	StreamInfo               CameraStreamInfo
}

// CameraUpdate holds optional fields for UpdateCamera; nil fields are unchanged.
type CameraUpdate struct {
	Name                     *string
	Slug                     *string
	Protocol                 *string
	Mode                     *string
	Host                     *string
	ONVIFPort                *int
	TapoPort                 *int
	MainStreamURL            *string
	SubStreamURL             *string
	SnapshotURL              *string
	RTSPTransport            *string
	Username                 *string
	Password                 *string
	TapoPassword             *string
	ONVIFProfileMain         *string
	ONVIFProfileSub          *string
	RetentionDays            *int
	StoragePath              *string
	MaxStorageBytes          *int64
	VideoTranscode           *string
	AudioTranscode           *string
	TargetWidth              *int
	TargetHeight             *int
	TargetBitrateKbps        *int
	NativeEventsEnabled      *bool
	AIDetectEnabled          *bool
	AIMinConfidence          *float64
	AILabels                 *[]string
	BackupEnabled            *bool
	BackupMode               *string
	BackupTargetIDs          *[]string
	EventSnapshotMode        *string
	EventSnapshotIntervalSec *int
	Capabilities             *CameraCapabilities
	DeviceInfo               *CameraDeviceInfo
	StreamInfo               *CameraStreamInfo
}

// Recording represents one recorded fMP4 segment on local disk.
type Recording struct {
	ID            string     `json:"id"`
	CameraID      string     `json:"camera_id"`
	CameraName    string     `json:"camera_name"`
	Path          string     `json:"path"`
	Trigger       string     `json:"trigger"`
	Status        string     `json:"status"`
	VideoCodec    string     `json:"video_codec"`
	AudioCodec    string     `json:"audio_codec"`
	Width         int        `json:"width"`
	Height        int        `json:"height"`
	StartedAt     time.Time  `json:"started_at"`
	EndedAt       *time.Time `json:"ended_at"`
	DurationMS    int64      `json:"duration_ms"`
	SizeBytes     int64      `json:"size_bytes"`
	BackedUpCount int        `json:"backed_up_count"`
	CreatedAt     time.Time  `json:"created_at"`
}

// RecordingFilter selects recordings for ListRecordings.
type RecordingFilter struct {
	CameraID string
	Status   string
	Trigger  string
	From     *time.Time
	To       *time.Time
	Limit    int
	Offset   int
}

// RecordingStats summarizes total stored segments and bytes.
type RecordingStats struct {
	SegmentCount int   `json:"segment_count"`
	TotalBytes   int64 `json:"total_bytes"`
}

// EventDetection describes one structured AI object detection bounding box.
type EventDetection struct {
	Label      string     `json:"label"`
	Confidence float64    `json:"confidence"`
	Box        [4]float64 `json:"box"`
}

// Event represents a camera motion, Tapo, AI, webhook, or system event.
type Event struct {
	ID           string           `json:"id"`
	CameraID     string           `json:"camera_id"`
	CameraName   string           `json:"camera_name"`
	Type         string           `json:"type"`
	Source       string           `json:"source"`
	Summary      string           `json:"summary"`
	SnapshotPath string           `json:"snapshot_path"`
	RecordingID  string           `json:"recording_id"`
	Detections   []EventDetection `json:"detections"`
	OccurredAt   time.Time        `json:"occurred_at"`
}

// EventFilter selects events for ListEvents.
type EventFilter struct {
	CameraID    string
	Type        string
	Source      string
	Label       string
	HasSnapshot *bool
	From        *time.Time
	To          *time.Time
	Limit       int
	Offset      int
}

// OperationLog records an audited user or system action.
type OperationLog struct {
	ID         int64     `json:"id"`
	ActorID    string    `json:"actor_id"`
	ActorName  string    `json:"actor_name"`
	Action     string    `json:"action"`
	TargetType string    `json:"target_type"`
	TargetID   string    `json:"target_id"`
	Status     string    `json:"status"`
	Detail     string    `json:"detail"`
	CreatedAt  time.Time `json:"created_at"`
}

// LogFilter selects operation logs for ListLogs.
type LogFilter struct {
	Action string
	Status string
	Query  string
	Limit  int
}

// BackupTarget configures an upload-only remote backup destination (S3 or Octopus).
type BackupTarget struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Type           string    `json:"type"`
	Enabled        bool      `json:"enabled"`
	Endpoint       string    `json:"endpoint"`
	Prefix         string    `json:"prefix"`
	S3Region       string    `json:"s3_region"`
	S3Bucket       string    `json:"s3_bucket"`
	S3AccessKey    string    `json:"s3_access_key"`
	S3SecretKey    string    `json:"-"`
	S3UsePathStyle bool      `json:"s3_use_path_style"`
	OctopusPool    string    `json:"octopus_pool"`
	OctopusAPIKey  string    `json:"-"`
	HasSecret      bool      `json:"has_secret"`
	UploadedCount  int64     `json:"uploaded_count"`
	UploadedBytes  int64     `json:"uploaded_bytes"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// Redacted returns a copy of t with raw secret credentials cleared.
func (t BackupTarget) Redacted() BackupTarget {
	t.HasSecret = t.S3SecretKey != "" || t.OctopusAPIKey != "" || t.HasSecret
	t.S3SecretKey = ""
	t.OctopusAPIKey = ""
	return t
}

// BackupTargetInput holds fields for CreateBackupTarget.
type BackupTargetInput struct {
	Name           string
	Type           string
	Enabled        *bool
	Endpoint       string
	Prefix         string
	S3Region       string
	S3Bucket       string
	S3AccessKey    string
	S3SecretKey    string
	S3UsePathStyle bool
	OctopusPool    string
	OctopusAPIKey  string
}

// BackupTargetUpdate holds optional fields for UpdateBackupTarget; nil fields are unchanged.
type BackupTargetUpdate struct {
	Name           *string
	Enabled        *bool
	Endpoint       *string
	Prefix         *string
	S3Region       *string
	S3Bucket       *string
	S3AccessKey    *string
	S3SecretKey    *string
	S3UsePathStyle *bool
	OctopusPool    *string
	OctopusAPIKey  *string
}

// RecordingBackup tracks one remote backup upload job for a recording segment.
type RecordingBackup struct {
	ID            string     `json:"id"`
	RecordingID   string     `json:"recording_id"`
	CameraName    string     `json:"camera_name"`
	TargetID      string     `json:"target_id"`
	TargetName    string     `json:"target_name"`
	TargetType    string     `json:"target_type"`
	LocalPath     string     `json:"local_path"`
	RemoteKey     string     `json:"remote_key"`
	Status        string     `json:"status"`
	Attempts      int        `json:"attempts"`
	SizeBytes     int64      `json:"size_bytes"`
	LastError     string     `json:"last_error"`
	NextAttemptAt *time.Time `json:"next_attempt_at"`
	UploadedAt    *time.Time `json:"uploaded_at"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// ClaimedBackupJob pairs a claimed RecordingBackup row with its full BackupTarget credentials.
type ClaimedBackupJob struct {
	Job    RecordingBackup
	Target BackupTarget
}

// BackupJobFilter selects backup upload jobs for ListBackupJobs.
type BackupJobFilter struct {
	TargetID    string
	RecordingID string
	Status      string
	Limit       int
	Offset      int
}

// BackupQueueSummary aggregates target counts, job statuses, and uploaded bytes.
type BackupQueueSummary struct {
	TargetsTotal   int   `json:"targets_total"`
	TargetsEnabled int   `json:"targets_enabled"`
	Pending        int   `json:"pending"`
	Uploading      int   `json:"uploading"`
	Succeeded      int   `json:"succeeded"`
	Failed         int   `json:"failed"`
	UploadedBytes  int64 `json:"uploaded_bytes"`
}
