// Package media provides Owl's live stream hub, 15-minute fMP4 recorder,
// snapshot relay, and Unix disk space monitoring.
package media

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"
)

const (
	// ModeDisabled keeps a camera completely stopped.
	ModeDisabled = "disabled"
	// ModeWatchOnly starts camera ingest on demand when viewers connect.
	ModeWatchOnly = "watch_only"
	// ModeContinuous continuously ingests and records 15-minute segments.
	ModeContinuous = "continuous"
	// ModeEvent continuously ingests and records segments when triggered by events.
	ModeEvent = "event"

	// TriggerContinuous marks continuous schedule recording segments.
	TriggerContinuous = "continuous"
	// TriggerEvent marks event-triggered recording segments.
	TriggerEvent = "event"

	// VideoTranscodeCopy passes H.264/H.265 video through without re-encoding.
	VideoTranscodeCopy = "copy"
	// VideoTranscodeH264 transcodes video to H.264 via hardware acceleration or software fallback.
	VideoTranscodeH264 = "h264"

	// AudioTranscodeCopy passes compatible audio through without re-encoding.
	AudioTranscodeCopy = "copy"
	// AudioTranscodeAAC transcodes non-AAC audio (e.g. PCMA/PCMU) into AAC for fMP4/MSE playback.
	AudioTranscodeAAC = "aac"
	// AudioTranscodeNone strips audio from live MSE streams and recordings.
	AudioTranscodeNone = "none"

	// HWAccelAuto automatically selects the best working hardware encoder backend.
	HWAccelAuto = "auto"
	// HWAccelNone forces software encoding when transcoding is needed.
	HWAccelNone = "none"
	// HWAccelVAAPI uses full hardware VAAPI decode/scale/encode with CBR/VBR bitrate control.
	HWAccelVAAPI = "vaapi"
	// HWAccelVAAPIQP uses software decode + hwupload + h264_vaapi CQP (for FOSS Intel iHD).
	HWAccelVAAPIQP = "vaapi_qp"
	// HWAccelVideoToolbox uses Apple VideoToolbox hardware H.264 encoding on macOS.
	HWAccelVideoToolbox = "videotoolbox"
	// HWAccelNVENC uses NVIDIA NVENC hardware H.264 encoding.
	HWAccelNVENC = "nvenc"
	// HWAccelQSV uses Intel Quick Sync Video hardware H.264 encoding.
	HWAccelQSV = "qsv"
	// HWAccelSoftware uses CPU libx264 encoding.
	HWAccelSoftware = "software"
	// HWAccelUnavailable indicates FFmpeg or a working H.264 encoder is unavailable.
	HWAccelUnavailable = "unavailable"
)

var (
	// ErrCameraNotFound indicates the requested camera ID is not registered in the hub.
	ErrCameraNotFound = errors.New("media: camera not found")
	// ErrStreamUnavailable indicates no active stream or codec metadata is currently available.
	ErrStreamUnavailable = errors.New("media: stream unavailable")
	// ErrCameraPrivacy indicates streaming and snapshots are blocked by camera privacy mode.
	ErrCameraPrivacy = errors.New("media: camera is in privacy mode")
	// ErrCameraDisabled indicates the camera is disabled.
	ErrCameraDisabled = errors.New("media: camera is disabled")
)

// SegmentRecord describes one recorded fMP4 segment persisted to disk and cataloged by the store.
type SegmentRecord struct {
	ID         string
	CameraID   string
	Path       string
	Trigger    string
	VideoCodec string
	AudioCodec string
	Width      int
	Height     int
	StartedAt  time.Time
	EndedAt    time.Time
	DurationMS int64
	SizeBytes  int64
	SeekIndex  []byte
}

// RecordingPlaybackInfo describes the init segment and a decodable byte range
// [Offset, EndOffset) for the target, followed by sequential reads up to SizeBytes.
type RecordingPlaybackInfo struct {
	InitData   []byte
	EndOffset  int64
	Offset     int64
	DurationMS int64
	SizeBytes  int64
	MimeCodec  string
}

// Catalog persists recording segment lifecycle transitions (implemented by internal/store).
type Catalog interface {
	OnSegmentStarted(ctx context.Context, seg SegmentRecord) error
	OnSegmentCompleted(ctx context.Context, seg SegmentRecord) error
}

// CameraSpec is the desired runtime configuration for one camera managed by Hub.
type CameraSpec struct {
	ID                string
	Name              string
	Slug              string
	Mode              string // "disabled" | "watch_only" | "continuous" | "event"
	MainStreamURL     string
	SubStreamURL      string
	SnapshotURL       string
	RTSPTransport     string // "tcp" | "udp"
	Username          string
	Password          string
	PrivacyActive     bool
	StorageDir        string // optional per-camera override; empty falls back to HubOptions.RecordingsDir
	VideoTranscode    string // "" | "copy" | "h264"
	AudioTranscode    string // "" | "copy" | "aac" | "none"
	TargetWidth       int
	TargetHeight      int
	TargetBitrateKbps int
}

// RuntimeStats reports live stream health and encoding telemetry for one camera.
type RuntimeStats struct {
	State            string
	VideoCodec       string
	AudioCodec       string
	MimeCodec        string
	LastError        string
	Width            int
	Height           int
	FPS              int
	Viewers          int
	BitrateBps       int64
	PrivacyActive    bool
	LastFrameAt      *time.Time
	TranscodeActive  bool   `json:"transcode_active"`
	HWAccelBackend   string `json:"hwaccel_backend,omitempty"`
	SourceVideoCodec string `json:"source_video_codec,omitempty"`
	SourceAudioCodec string `json:"source_audio_codec,omitempty"`
}

// StreamProbeInfo summarizes the detected codecs, dimensions, frame rate, bitrate,
// and transcoding recommendations for a camera stream URL.
type StreamProbeInfo struct {
	VideoCodec          string `json:"video_codec"`
	VideoProfile        string `json:"video_profile,omitempty"`
	Width               int    `json:"width"`
	Height              int    `json:"height"`
	FPS                 int    `json:"fps"`
	BitrateBps          int64  `json:"bitrate_bps"`
	AudioCodec          string `json:"audio_codec,omitempty"`
	AudioSampleRate     int    `json:"audio_sample_rate,omitempty"`
	AudioChannels       int    `json:"audio_channels,omitempty"`
	NeedsVideoTranscode bool   `json:"needs_video_transcode"`
	NeedsAudioTranscode bool   `json:"needs_audio_transcode"`
}

// ProbeOptions configures ProbeStream authentication, transport, and ffprobe fallback.
type ProbeOptions struct {
	Username      string
	Password      string
	Transport     string
	FFprobeBinary string
}

// HWAccelStatus describes FFmpeg availability and the probed hardware acceleration backend.
type HWAccelStatus struct {
	FFmpegAvailable   bool     `json:"ffmpeg_available"`
	FFmpegPath        string   `json:"ffmpeg_path,omitempty"`
	Configured        string   `json:"configured"`
	SelectedBackend   string   `json:"selected_backend"` // "vaapi" | "vaapi_qp" | "videotoolbox" | "nvenc" | "qsv" | "software" | "unavailable"
	Device            string   `json:"device,omitempty"`
	AvailableBackends []string `json:"available_backends"`
	Detail            string   `json:"detail,omitempty"`
}

// HubOptions configures the media Hub.
type HubOptions struct {
	RecordingsDir        string
	SegmentDuration      time.Duration
	RTSPRelayEnabled     bool
	RTSPListenAddr       string
	RTSPAuthenticator    func(username, password, streamPath string) bool
	FFmpegBinary         string
	FFprobeBinary        string
	HWAccel              string // "auto" | "none" | "vaapi" | "videotoolbox" | "nvenc" | "qsv"
	VAAPIDevice          string // default "/dev/dri/renderD128"
	SnapshotCacheTTL     time.Duration
	ReconnectMaxDelay    time.Duration
	WatchIdleTimeout     time.Duration
	FrameWatchdogTimeout time.Duration
	HTTPClient           *http.Client
	OnStateChange        func(cameraID string)
	OnStoragePressure    func()
	Logger               *slog.Logger
}
