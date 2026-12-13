package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDefaultIsValid(t *testing.T) {
	cfg := Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default() should be valid, got: %v", err)
	}
	if cfg.Storage.SegmentDuration() != 15*time.Minute {
		t.Fatalf("unexpected SegmentDuration: %v", cfg.Storage.SegmentDuration())
	}
	if cfg.Storage.LogRetention() != 90*24*time.Hour {
		t.Fatalf("unexpected LogRetention: %v", cfg.Storage.LogRetention())
	}
	if cfg.Storage.MinFreePercent != 5.0 || cfg.Storage.EventSnapshotMinIntervalSec != 5 {
		t.Fatalf("unexpected Storage policy defaults: %+v", cfg.Storage)
	}
	if cfg.Media.SnapshotCacheTTL() != time.Second {
		t.Fatalf("unexpected SnapshotCacheTTL: %v", cfg.Media.SnapshotCacheTTL())
	}
	if cfg.Media.ReconnectMaxDelay() != 30*time.Second {
		t.Fatalf("unexpected ReconnectMaxDelay: %v", cfg.Media.ReconnectMaxDelay())
	}
	if cfg.Media.FFprobeBinary != "ffprobe" || cfg.Media.HWAccel != "auto" || cfg.Media.VAAPIDevice != "/dev/dri/renderD128" {
		t.Fatalf("unexpected Media defaults: %+v", cfg.Media)
	}
	if cfg.Detector.Enabled || cfg.Detector.Backend != "managed" || cfg.Detector.Device != "AUTO" || cfg.Detector.SampleFPS != 2 || cfg.Detector.EventCooldown() != 15*time.Second || len(cfg.Detector.Labels) != 7 {
		t.Fatalf("unexpected Detector defaults: %+v", cfg.Detector)
	}
	if cfg.Backup.WorkerConcurrency != 2 || cfg.Backup.PollInterval() != 15*time.Second {
		t.Fatalf("unexpected Backup defaults: %+v", cfg.Backup)
	}
	if cfg.Auth.SessionTTL() != 168*time.Hour {
		t.Fatalf("unexpected SessionTTL: %v", cfg.Auth.SessionTTL())
	}
}

func TestResolvePath(t *testing.T) {
	t.Chdir(t.TempDir())

	t.Setenv(EnvConfigPath, "/custom/env.toml")
	if got := ResolvePath("/explicit.toml"); got != "/explicit.toml" {
		t.Fatalf("explicit path should win, got %q", got)
	}
	if got := ResolvePath(""); got != "/custom/env.toml" {
		t.Fatalf("env path should win when explicit empty, got %q", got)
	}
	t.Setenv(EnvConfigPath, "")
	if got := ResolvePath(""); got != DefaultPath {
		t.Fatalf("expected DefaultPath %q when owl.toml absent, got %q", DefaultPath, got)
	}

	if err := os.Mkdir("owl.toml", 0o750); err != nil {
		t.Fatal(err)
	}
	if got := ResolvePath(""); got != DefaultPath {
		t.Fatalf("expected DefaultPath %q when owl.toml is a directory, got %q", DefaultPath, got)
	}
	if err := os.Remove("owl.toml"); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile("owl.toml", []byte("[server]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ResolvePath(""); got != "owl.toml" {
		t.Fatalf("expected \"owl.toml\" when ./owl.toml exists, got %q", got)
	}
	t.Setenv(EnvConfigPath, "/custom/env.toml")
	if got := ResolvePath(""); got != "/custom/env.toml" {
		t.Fatalf("env path should win over ./owl.toml, got %q", got)
	}
}

func TestParseAndEnvOverrides(t *testing.T) {
	t.Setenv(EnvBootstrapAdminPassword, "env-admin-pass-123")
	t.Setenv(EnvBootstrapAPIKey, "owl_env_bootstrap_key")
	t.Setenv(EnvOAuth2ClientSecret, "env-oauth-secret")

	raw := `
[server]
listen_addr = "127.0.0.1:9080"
public_base_url = "https://nvr.example.invalid"
rtsp_relay_enabled = true
rtsp_listen_addr = "127.0.0.1:9554"

[storage]
database_path = "./data/owl.db"
recordings_dir = "./data/recordings"
snapshots_dir = "./data/snapshots"
segment_duration_minutes = 10
max_storage_bytes = 10737418240
min_free_bytes = 536870912
min_free_percent = 12.5
default_retention_days = 7
event_snapshot_min_interval_sec = 10
log_retention_days = 30

[media]
ffmpeg_binary = "/usr/bin/ffmpeg"
ffprobe_binary = "/usr/bin/ffprobe"
hwaccel = "vaapi"
vaapi_device = "/dev/dri/renderD128"
snapshot_cache_ttl_ms = 500
reconnect_max_delay_sec = 15

[detector]
enabled = true
backend = "remote"
endpoint = "http://127.0.0.1:9000"
device = "GPU"
sample_fps = 5
min_confidence = 0.65
motion_gated = false
labels = ["person", "car"]
event_cooldown_sec = 20

[backup]
worker_concurrency = 4
poll_interval_sec = 30

[auth]
bootstrap_admin_username = "rootadmin"
bootstrap_admin_password = "file-password"
bootstrap_api_key = "owl_file_key"
session_ttl_hours = 24

[auth.oauth2]
enabled = true
provider_name = "Authelia"
client_id = "owl-client"
client_secret = "file-secret"
auth_url = "https://auth.example.invalid/authorize"
token_url = "https://auth.example.invalid/token"
user_info_url = "https://auth.example.invalid/userinfo"
redirect_url = "https://nvr.example.invalid/api/v1/auth/oauth2/callback"
scopes = ["openid", "email"]
default_role = "viewer"
admin_emails = ["admin@example.invalid"]
`
	cfg, err := Parse([]byte(raw))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if cfg.Server.ListenAddr != "127.0.0.1:9080" {
		t.Fatalf("unexpected listen_addr: %q", cfg.Server.ListenAddr)
	}
	if cfg.Storage.MinFreePercent != 12.5 || cfg.Storage.EventSnapshotMinIntervalSec != 10 {
		t.Fatalf("unexpected storage policy config: %+v", cfg.Storage)
	}
	if cfg.Auth.BootstrapAdminPassword != "env-admin-pass-123" {
		t.Fatalf("env override for admin password failed: %q", cfg.Auth.BootstrapAdminPassword)
	}
	if cfg.Auth.BootstrapAPIKey != "owl_env_bootstrap_key" {
		t.Fatalf("env override for bootstrap api key failed: %q", cfg.Auth.BootstrapAPIKey)
	}
	if cfg.Auth.OAuth2.ClientSecret != "env-oauth-secret" {
		t.Fatalf("env override for oauth2 client secret failed: %q", cfg.Auth.OAuth2.ClientSecret)
	}
	if cfg.Media.FFprobeBinary != "/usr/bin/ffprobe" || cfg.Media.HWAccel != "vaapi" {
		t.Fatalf("unexpected media config: %+v", cfg.Media)
	}
	if !cfg.Detector.Enabled || cfg.Detector.Backend != "remote" || cfg.Detector.SampleFPS != 5 || cfg.Detector.MotionGated {
		t.Fatalf("unexpected detector config: %+v", cfg.Detector)
	}
	if cfg.Backup.WorkerConcurrency != 4 || cfg.Backup.PollIntervalSec != 30 {
		t.Fatalf("unexpected backup config: %+v", cfg.Backup)
	}
}

func TestParseErrors(t *testing.T) {
	tests := []struct {
		name    string
		toml    string
		wantSub string
	}{
		{
			name:    "unknown key rejected",
			toml:    "[server]\nlisten_addr = \"0.0.0.0:8080\"\nunknown_flag = true\n",
			wantSub: "unknown configuration key(s): server.unknown_flag",
		},
		{
			name:    "invalid toml syntax",
			toml:    "[server\nlisten_addr = 123",
			wantSub: "parse toml",
		},
		{
			name:    "empty required server and storage fields",
			toml:    "[server]\nlisten_addr = \"\"\nrtsp_listen_addr = \"\"\npublic_base_url = \"ftp://bad\"\n[storage]\ndatabase_path = \"\"\nrecordings_dir = \"\"\nsnapshots_dir = \"\"\nsegment_duration_minutes = 0\nmax_storage_bytes = -1\nmin_free_bytes = -5\ndefault_retention_days = 0\nlog_retention_days = 0\n[media]\nsnapshot_cache_ttl_ms = -1\nreconnect_max_delay_sec = 0\n[auth]\nbootstrap_admin_username = \"\"\nsession_ttl_hours = 0\n",
			wantSub: "server.listen_addr is required",
		},
		{
			name:    "oauth2 missing required fields",
			toml:    "[auth.oauth2]\nenabled = true\ndefault_role = \"superhero\"\nuser_info_url = \"not-a-url\"\n",
			wantSub: "auth.oauth2.client_id is required",
		},
		{
			name:    "oauth2 invalid URLs",
			toml:    "[auth.oauth2]\nenabled = true\nclient_id = \"cid\"\nauth_url = \"ftp://bad\"\ntoken_url = \"http://\"\nredirect_url = \"/relative\"\n",
			wantSub: "auth.oauth2.auth_url",
		},
		{
			name:    "media invalid hwaccel",
			toml:    "[media]\nhwaccel = \"cuda\"\n",
			wantSub: "media.hwaccel must be one of",
		},
		{
			name:    "media vaapi missing device",
			toml:    "[media]\nhwaccel = \"vaapi\"\nvaapi_device = \"\"\n",
			wantSub: "media.vaapi_device is required",
		},
		{
			name:    "detector invalid backend and bounds",
			toml:    "[detector]\nbackend = \"local\"\ndevice = \"TPU\"\nsample_fps = 20\nmin_confidence = 0.01\nevent_cooldown_sec = 0\n",
			wantSub: "detector.backend",
		},
		{
			name:    "detector remote enabled missing endpoint",
			toml:    "[detector]\nenabled = true\nbackend = \"remote\"\nendpoint = \"\"\n",
			wantSub: "detector.endpoint is required",
		},
		{
			name:    "detector remote invalid unix endpoint without path",
			toml:    "[detector]\nenabled = true\nbackend = \"remote\"\nendpoint = \"unix://\"\n",
			wantSub: "unix endpoint must include a socket path",
		},
		{
			name:    "detector remote invalid scheme",
			toml:    "[detector]\nenabled = true\nbackend = \"remote\"\nendpoint = \"ftp://127.0.0.1:9000\"\n",
			wantSub: "detector.endpoint: must be a valid http, https, or unix URL",
		},
		{
			name:    "detector managed enabled missing script",
			toml:    "[detector]\nenabled = true\nbackend = \"managed\"\npython_binary = \"\"\nscript_path = \"\"\n",
			wantSub: "detector.python_binary is required",
		},
		{
			name:    "backup invalid concurrency and poll interval",
			toml:    "[backup]\nworker_concurrency = 32\npoll_interval_sec = 0\n",
			wantSub: "backup.worker_concurrency",
		},
		{
			name:    "storage min_free_percent negative",
			toml:    "[storage]\nmin_free_percent = -0.5\n",
			wantSub: "storage.min_free_percent must be between 0 and 95",
		},
		{
			name:    "storage min_free_percent above 95",
			toml:    "[storage]\nmin_free_percent = 95.1\n",
			wantSub: "storage.min_free_percent must be between 0 and 95",
		},
		{
			name:    "storage event_snapshot_min_interval_sec negative",
			toml:    "[storage]\nevent_snapshot_min_interval_sec = -1\n",
			wantSub: "storage.event_snapshot_min_interval_sec must be >= 0",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.toml))
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantSub)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.wantSub)
			}
		})
	}
}

func TestLoadFromFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "owl.toml")
	content := "[server]\nlisten_addr = \"127.0.0.1:8088\"\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Server.ListenAddr != "127.0.0.1:8088" {
		t.Fatalf("unexpected listen_addr: %q", cfg.Server.ListenAddr)
	}
	if _, err := Load(filepath.Join(dir, "missing.toml")); err == nil {
		t.Fatal("expected error loading missing file")
	}
}

func TestDetectorUnixSocketEndpointValid(t *testing.T) {
	raw := `
[detector]
enabled = true
backend = "remote"
endpoint = "unix:///run/owl/detector.sock"
`
	cfg, err := Parse([]byte(raw))
	if err != nil {
		t.Fatalf("Parse unix detector endpoint failed: %v", err)
	}
	if cfg.Detector.Endpoint != "unix:///run/owl/detector.sock" {
		t.Fatalf("unexpected detector endpoint: %q", cfg.Detector.Endpoint)
	}
}

func TestExampleAndDevConfigsLoad(t *testing.T) {
	for _, rel := range []string{"../../configs/owl.example.toml", "../../configs/owl.dev.toml"} {
		t.Run(rel, func(t *testing.T) {
			cfg, err := Load(rel)
			if err != nil {
				t.Fatalf("Load(%q) failed: %v", rel, err)
			}
			if cfg.Storage.SegmentDurationMinutes != 15 {
				t.Fatalf("expected 15-minute segments in %s, got %d", rel, cfg.Storage.SegmentDurationMinutes)
			}
			if cfg.Storage.MinFreePercent != 5.0 || cfg.Storage.EventSnapshotMinIntervalSec != 5 {
				t.Fatalf("unexpected storage defaults in %s: %+v", rel, cfg.Storage)
			}
		})
	}
}
