// Package config loads and validates the Owl TOML configuration file.
package config

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/ghoti-cat/owl/internal/httputil"
)

// Environment variables recognized by the configuration loader.
const (
	EnvConfigPath             = "OWL_CONFIG"
	EnvBootstrapAdminPassword = "OWL_BOOTSTRAP_ADMIN_PASSWORD"
	EnvBootstrapAPIKey        = "OWL_BOOTSTRAP_API_KEY"
	EnvOAuth2ClientSecret     = "OWL_OAUTH2_CLIENT_SECRET"
)

// DefaultPath is the configuration file used when neither an explicit path nor
// OWL_CONFIG is provided.
const DefaultPath = "/etc/owl/owl.toml"

// Default storage, media, detector, backup, and auth constants.
const (
	defaultSegmentDurationMinutes   = 15
	defaultMinFreeBytes             = 1073741824 // 1 GiB
	defaultMinFreePercent           = 5.0
	defaultRetentionDays            = 14
	defaultEventSnapshotMinInterval = 5
	defaultLogRetentionDays         = 90
	defaultSnapshotCacheTTLMS       = 1000
	defaultReconnectMaxDelaySec     = 30
	defaultDetectorSampleFPS        = 2
	defaultDetectorMinConfidence    = 0.50
	defaultDetectorEventCooldown    = 15
	defaultBackupWorkerConcurrency  = 2
	defaultBackupPollIntervalSec    = 15
	defaultSessionTTLHours          = 168 // 7 days
)

// Config is the root Owl configuration.
type Config struct {
	Server   ServerConfig   `toml:"server"`
	Storage  StorageConfig  `toml:"storage"`
	Media    MediaConfig    `toml:"media"`
	Detector DetectorConfig `toml:"detector"`
	Backup   BackupConfig   `toml:"backup"`
	Auth     AuthConfig     `toml:"auth"`
}

// ServerConfig configures the HTTP API/UI listener and RTSP relay server.
type ServerConfig struct {
	ListenAddr       string `toml:"listen_addr"`
	PublicBaseURL    string `toml:"public_base_url"`
	RTSPRelayEnabled bool   `toml:"rtsp_relay_enabled"`
	RTSPListenAddr   string `toml:"rtsp_listen_addr"`
}

// StorageConfig configures the SQLite catalog, recording segments, snapshots,
// and retention quotas.
type StorageConfig struct {
	DatabasePath                string  `toml:"database_path"`
	RecordingsDir               string  `toml:"recordings_dir"`
	SnapshotsDir                string  `toml:"snapshots_dir"`
	SegmentDurationMinutes      int     `toml:"segment_duration_minutes"`
	MaxStorageBytes             int64   `toml:"max_storage_bytes"`
	MinFreeBytes                int64   `toml:"min_free_bytes"`
	MinFreePercent              float64 `toml:"min_free_percent"`
	DefaultRetentionDays        int     `toml:"default_retention_days"`
	EventSnapshotMinIntervalSec int     `toml:"event_snapshot_min_interval_sec"`
	LogRetentionDays            int     `toml:"log_retention_days"`
}

// SegmentDuration returns the configured recording segment rotation interval.
func (s StorageConfig) SegmentDuration() time.Duration {
	return time.Duration(s.SegmentDurationMinutes) * time.Minute
}

// LogRetention returns how long operation audit logs are retained before pruning.
func (s StorageConfig) LogRetention() time.Duration {
	return time.Duration(s.LogRetentionDays) * 24 * time.Hour
}

// MediaConfig configures media ingest, hardware-accelerated transcoding,
// snapshot caching, and reconnect behavior.
type MediaConfig struct {
	FFmpegBinary         string `toml:"ffmpeg_binary"`
	FFprobeBinary        string `toml:"ffprobe_binary"`
	HWAccel              string `toml:"hwaccel"`
	VAAPIDevice          string `toml:"vaapi_device"`
	SnapshotCacheTTLMS   int    `toml:"snapshot_cache_ttl_ms"`
	ReconnectMaxDelaySec int    `toml:"reconnect_max_delay_sec"`
}

// SnapshotCacheTTL returns how long fetched camera snapshots are cached in memory.
func (m MediaConfig) SnapshotCacheTTL() time.Duration {
	return time.Duration(m.SnapshotCacheTTLMS) * time.Millisecond
}

// ReconnectMaxDelay returns the maximum backoff between camera reconnect attempts.
func (m MediaConfig) ReconnectMaxDelay() time.Duration {
	return time.Duration(m.ReconnectMaxDelaySec) * time.Second
}

// DetectorConfig configures optional hardware-accelerated YOLO object detection.
type DetectorConfig struct {
	Enabled          bool     `toml:"enabled"`
	Backend          string   `toml:"backend"`
	PythonBinary     string   `toml:"python_binary"`
	ScriptPath       string   `toml:"script_path"`
	Endpoint         string   `toml:"endpoint"`
	ModelPath        string   `toml:"model_path"`
	CacheDir         string   `toml:"cache_dir"`
	Device           string   `toml:"device"`
	SampleFPS        int      `toml:"sample_fps"`
	MinConfidence    float64  `toml:"min_confidence"`
	MotionGated      bool     `toml:"motion_gated"`
	Labels           []string `toml:"labels"`
	EventCooldownSec int      `toml:"event_cooldown_sec"`
}

// EventCooldown returns the per-camera/label cooldown between AI detection events.
func (d DetectorConfig) EventCooldown() time.Duration {
	return time.Duration(d.EventCooldownSec) * time.Second
}

// BackupConfig configures background upload-only remote recording backup workers.
type BackupConfig struct {
	WorkerConcurrency int `toml:"worker_concurrency"`
	PollIntervalSec   int `toml:"poll_interval_sec"`
}

// PollInterval returns how often backup workers poll for due upload jobs.
func (b BackupConfig) PollInterval() time.Duration {
	return time.Duration(b.PollIntervalSec) * time.Second
}

// AuthConfig configures local bootstrap credentials, sessions, API keys, and OAuth2.
type AuthConfig struct {
	BootstrapAdminUsername string       `toml:"bootstrap_admin_username"`
	BootstrapAdminPassword string       `toml:"bootstrap_admin_password"`
	BootstrapAPIKey        string       `toml:"bootstrap_api_key"`
	SessionTTLHours        int          `toml:"session_ttl_hours"`
	OAuth2                 OAuth2Config `toml:"oauth2"`
}

// SessionTTL returns the lifetime of authenticated browser sessions.
func (a AuthConfig) SessionTTL() time.Duration {
	return time.Duration(a.SessionTTLHours) * time.Hour
}

// OAuth2Config configures optional OAuth2 / OIDC single sign-on alongside
// local username/password authentication.
type OAuth2Config struct {
	Enabled      bool     `toml:"enabled"`
	ProviderName string   `toml:"provider_name"`
	ClientID     string   `toml:"client_id"`
	ClientSecret string   `toml:"client_secret"`
	AuthURL      string   `toml:"auth_url"`
	TokenURL     string   `toml:"token_url"`
	UserInfoURL  string   `toml:"user_info_url"`
	RedirectURL  string   `toml:"redirect_url"`
	Scopes       []string `toml:"scopes"`
	DefaultRole  string   `toml:"default_role"`
	AdminEmails  []string `toml:"admin_emails"`
}

// Default returns a configuration populated with default values.
func Default() Config {
	return Config{
		Server: ServerConfig{
			ListenAddr:       "0.0.0.0:8080",
			PublicBaseURL:    "",
			RTSPRelayEnabled: true,
			RTSPListenAddr:   "0.0.0.0:8554",
		},
		Storage: StorageConfig{
			DatabasePath:                "/var/lib/owl/owl.db",
			RecordingsDir:               "/var/lib/owl/recordings",
			SnapshotsDir:                "/var/lib/owl/snapshots",
			SegmentDurationMinutes:      defaultSegmentDurationMinutes,
			MaxStorageBytes:             0,
			MinFreeBytes:                defaultMinFreeBytes,
			MinFreePercent:              defaultMinFreePercent,
			DefaultRetentionDays:        defaultRetentionDays,
			EventSnapshotMinIntervalSec: defaultEventSnapshotMinInterval,
			LogRetentionDays:            defaultLogRetentionDays,
		},
		Media: MediaConfig{
			FFmpegBinary:         "ffmpeg",
			FFprobeBinary:        "ffprobe",
			HWAccel:              "auto",
			VAAPIDevice:          "/dev/dri/renderD128",
			SnapshotCacheTTLMS:   defaultSnapshotCacheTTLMS,
			ReconnectMaxDelaySec: defaultReconnectMaxDelaySec,
		},
		Detector: DetectorConfig{
			Enabled:          false,
			Backend:          "managed",
			PythonBinary:     "python3",
			ScriptPath:       "/usr/local/share/owl/owl_detector.py",
			Endpoint:         "",
			ModelPath:        "/var/lib/owl/models/yolov8n.onnx",
			CacheDir:         "/var/lib/owl/model-cache",
			Device:           "AUTO",
			SampleFPS:        defaultDetectorSampleFPS,
			MinConfidence:    defaultDetectorMinConfidence,
			MotionGated:      true,
			Labels:           []string{"person", "cat", "dog", "car", "truck", "bicycle", "motorcycle"},
			EventCooldownSec: defaultDetectorEventCooldown,
		},
		Backup: BackupConfig{
			WorkerConcurrency: defaultBackupWorkerConcurrency,
			PollIntervalSec:   defaultBackupPollIntervalSec,
		},
		Auth: AuthConfig{
			BootstrapAdminUsername: "admin",
			BootstrapAdminPassword: "",
			BootstrapAPIKey:        "",
			SessionTTLHours:        defaultSessionTTLHours,
			OAuth2: OAuth2Config{
				Enabled:     false,
				Scopes:      []string{"openid", "profile", "email"},
				DefaultRole: "viewer",
			},
		},
	}
}

// ResolvePath returns explicit when set, otherwise OWL_CONFIG, otherwise
// "owl.toml" when present as a regular file in the working directory,
// otherwise DefaultPath.
func ResolvePath(explicit string) string {
	if explicit != "" {
		return explicit
	}
	if env := os.Getenv(EnvConfigPath); env != "" {
		return env
	}
	if info, err := os.Stat("owl.toml"); err == nil && !info.IsDir() {
		return "owl.toml"
	}
	return DefaultPath
}

// Load reads, parses, and validates the configuration file at path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	cfg, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	return cfg, nil
}

// Parse decodes TOML data on top of the defaults, rejects unknown keys,
// applies environment overrides, and validates the result.
func Parse(data []byte) (*Config, error) {
	cfg := Default()
	md, err := toml.Decode(string(data), &cfg)
	if err != nil {
		return nil, fmt.Errorf("parse toml: %w", err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, len(undecoded))
		for i, k := range undecoded {
			keys[i] = k.String()
		}
		return nil, fmt.Errorf("parse toml: unknown configuration key(s): %s", strings.Join(keys, ", "))
	}
	if pw := os.Getenv(EnvBootstrapAdminPassword); pw != "" {
		cfg.Auth.BootstrapAdminPassword = pw
	}
	if key := os.Getenv(EnvBootstrapAPIKey); key != "" {
		cfg.Auth.BootstrapAPIKey = key
	}
	if secret := os.Getenv(EnvOAuth2ClientSecret); secret != "" {
		cfg.Auth.OAuth2.ClientSecret = secret
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// Validate reports every configuration problem found, joined into one error.
func (c *Config) Validate() error {
	var errs []error
	add := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf(format, args...))
	}

	if strings.TrimSpace(c.Server.ListenAddr) == "" {
		add("server.listen_addr is required")
	}
	if base := strings.TrimSpace(c.Server.PublicBaseURL); base != "" {
		if err := httputil.ValidateHTTPURL(base); err != nil {
			add("server.public_base_url: %v", err)
		}
	}
	if c.Server.RTSPRelayEnabled && strings.TrimSpace(c.Server.RTSPListenAddr) == "" {
		add("server.rtsp_listen_addr is required when server.rtsp_relay_enabled is true")
	}

	errs = append(errs, validateStorage(c.Storage)...)
	errs = append(errs, validateMedia(c.Media)...)
	errs = append(errs, validateDetector(c.Detector)...)
	errs = append(errs, validateBackup(c.Backup)...)

	if strings.TrimSpace(c.Auth.BootstrapAdminUsername) == "" {
		add("auth.bootstrap_admin_username is required")
	}
	if c.Auth.SessionTTLHours <= 0 {
		add("auth.session_ttl_hours must be positive")
	}
	errs = append(errs, validateOAuth2(c.Auth.OAuth2)...)

	return errors.Join(errs...)
}

// StoragePolicy holds the shared storage quota, retention, and event snapshot
// throttling policy fields validated across TOML config and runtime settings.
type StoragePolicy struct {
	MinFreeBytes                int64
	MinFreePercent              float64
	MaxStorageBytes             int64
	DefaultRetentionDays        int
	EventSnapshotMinIntervalSec int
}

// ValidateStoragePolicy validates storage retention, disk-headroom, and event
// snapshot interval bounds. When fieldPrefix is non-empty (e.g. "storage."),
// it is prepended to each field name in the returned errors.
func ValidateStoragePolicy(p StoragePolicy, fieldPrefix string) []error {
	var errs []error
	add := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf(format, args...))
	}
	if p.MaxStorageBytes < 0 {
		add("%smax_storage_bytes must be >= 0", fieldPrefix)
	}
	if p.MinFreeBytes < 0 {
		add("%smin_free_bytes must be >= 0", fieldPrefix)
	}
	if math.IsNaN(p.MinFreePercent) || math.IsInf(p.MinFreePercent, 0) || p.MinFreePercent < 0 || p.MinFreePercent > 95 {
		add("%smin_free_percent must be between 0 and 95, got %v", fieldPrefix, p.MinFreePercent)
	}
	if p.DefaultRetentionDays < 1 {
		add("%sdefault_retention_days must be positive", fieldPrefix)
	}
	if p.EventSnapshotMinIntervalSec < 0 {
		add("%sevent_snapshot_min_interval_sec must be >= 0", fieldPrefix)
	}
	return errs
}

func validateStorage(s StorageConfig) []error {
	var errs []error
	add := func(msg string) {
		errs = append(errs, errors.New(msg))
	}
	if strings.TrimSpace(s.DatabasePath) == "" {
		add("storage.database_path is required")
	}
	if strings.TrimSpace(s.RecordingsDir) == "" {
		add("storage.recordings_dir is required")
	}
	if strings.TrimSpace(s.SnapshotsDir) == "" {
		add("storage.snapshots_dir is required")
	}
	if s.SegmentDurationMinutes <= 0 {
		add("storage.segment_duration_minutes must be positive")
	}
	errs = append(errs, ValidateStoragePolicy(StoragePolicy{
		MinFreeBytes:                s.MinFreeBytes,
		MinFreePercent:              s.MinFreePercent,
		MaxStorageBytes:             s.MaxStorageBytes,
		DefaultRetentionDays:        s.DefaultRetentionDays,
		EventSnapshotMinIntervalSec: s.EventSnapshotMinIntervalSec,
	}, "storage.")...)
	if s.LogRetentionDays <= 0 {
		add("storage.log_retention_days must be positive")
	}
	return errs
}

func validateMedia(m MediaConfig) []error {
	var errs []error
	add := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf(format, args...))
	}
	switch m.HWAccel {
	case "auto", "none", "vaapi", "videotoolbox", "nvenc", "qsv":
	default:
		add("media.hwaccel must be one of auto, none, vaapi, videotoolbox, nvenc, qsv; got %q", m.HWAccel)
	}
	if m.HWAccel == "vaapi" && strings.TrimSpace(m.VAAPIDevice) == "" {
		add("media.vaapi_device is required when media.hwaccel is \"vaapi\"")
	}
	if m.SnapshotCacheTTLMS < 0 {
		add("media.snapshot_cache_ttl_ms must be >= 0")
	}
	if m.ReconnectMaxDelaySec <= 0 {
		add("media.reconnect_max_delay_sec must be positive")
	}
	return errs
}

func validateDetector(d DetectorConfig) []error {
	var errs []error
	add := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf(format, args...))
	}
	switch d.Backend {
	case "managed", "remote":
	default:
		add("detector.backend must be \"managed\" or \"remote\", got %q", d.Backend)
	}
	switch d.Device {
	case "AUTO", "GPU", "CPU":
	default:
		add("detector.device must be \"AUTO\", \"GPU\", or \"CPU\", got %q", d.Device)
	}
	if d.SampleFPS < 1 || d.SampleFPS > 15 {
		add("detector.sample_fps must be between 1 and 15, got %d", d.SampleFPS)
	}
	if d.MinConfidence < 0.05 || d.MinConfidence > 0.99 {
		add("detector.min_confidence must be between 0.05 and 0.99, got %v", d.MinConfidence)
	}
	if d.EventCooldownSec < 1 {
		add("detector.event_cooldown_sec must be >= 1")
	}
	if ep := strings.TrimSpace(d.Endpoint); ep != "" {
		if err := validateDetectorEndpoint(ep); err != nil {
			add("detector.endpoint: %v", err)
		}
	}
	if d.Enabled {
		if d.Backend == "remote" && strings.TrimSpace(d.Endpoint) == "" {
			add("detector.endpoint is required when detector.backend is \"remote\"")
		}
		if d.Backend == "managed" {
			if strings.TrimSpace(d.PythonBinary) == "" {
				add("detector.python_binary is required when detector.backend is \"managed\"")
			}
			if strings.TrimSpace(d.ScriptPath) == "" {
				add("detector.script_path is required when detector.backend is \"managed\"")
			}
		}
	}
	return errs
}

func validateBackup(b BackupConfig) []error {
	var errs []error
	if b.WorkerConcurrency < 1 || b.WorkerConcurrency > 16 {
		errs = append(errs, fmt.Errorf("backup.worker_concurrency must be between 1 and 16, got %d", b.WorkerConcurrency))
	}
	if b.PollIntervalSec < 1 {
		errs = append(errs, fmt.Errorf("backup.poll_interval_sec must be >= 1"))
	}
	return errs
}

func validateOAuth2(o OAuth2Config) []error {
	if !o.Enabled {
		return nil
	}
	var errs []error
	add := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf(format, args...))
	}
	if strings.TrimSpace(o.ClientID) == "" {
		add("auth.oauth2.client_id is required when oauth2 is enabled")
	}
	if strings.TrimSpace(o.AuthURL) == "" {
		add("auth.oauth2.auth_url is required when oauth2 is enabled")
	} else if err := httputil.ValidateHTTPURL(o.AuthURL); err != nil {
		add("auth.oauth2.auth_url: %v", err)
	}
	if strings.TrimSpace(o.TokenURL) == "" {
		add("auth.oauth2.token_url is required when oauth2 is enabled")
	} else if err := httputil.ValidateHTTPURL(o.TokenURL); err != nil {
		add("auth.oauth2.token_url: %v", err)
	}
	if strings.TrimSpace(o.UserInfoURL) != "" {
		if err := httputil.ValidateHTTPURL(o.UserInfoURL); err != nil {
			add("auth.oauth2.user_info_url: %v", err)
		}
	}
	if strings.TrimSpace(o.RedirectURL) == "" {
		add("auth.oauth2.redirect_url is required when oauth2 is enabled")
	} else if err := httputil.ValidateHTTPURL(o.RedirectURL); err != nil {
		add("auth.oauth2.redirect_url: %v", err)
	}
	switch o.DefaultRole {
	case "viewer", "admin":
	default:
		add("auth.oauth2.default_role must be \"viewer\" or \"admin\", got %q", o.DefaultRole)
	}
	return errs
}

func validateDetectorEndpoint(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	switch u.Scheme {
	case "http", "https":
		if u.Host == "" {
			return fmt.Errorf("must be a valid http, https, or unix URL")
		}
		return nil
	case "unix":
		if strings.TrimSpace(u.Path) == "" {
			return fmt.Errorf("unix endpoint must include a socket path")
		}
		return nil
	default:
		return fmt.Errorf("must be a valid http, https, or unix URL")
	}
}
