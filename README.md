<p align="center">
  <img src="frontend/public/favicon.svg" width="64" alt="Owl" />
</p>

<h1 align="center">Owl</h1>

<p align="center">
  A single-binary, multi-camera local-storage Network Video Recorder (NVR) in Go 1.27 + SQLite + React/MUI with low-latency MSE live view, RTSP relay, crash-safe fMP4 recording, and ONVIF/Tapo camera control.
</p>

---

Owl is a self-hosted NVR designed for Linux and macOS. It replaces fragile multi-FFmpeg process pipelines and corruptible MP4 files with a single pure-Go ingest connection per camera, crash-safe 15-minute fragmented MP4 (`fMP4`) segments, built-in RTSP and snapshot relays, and an embedded bilingual (English / 简体中文) Web Console.

## Key Features

- **Hybrid Pure-Go Ingest + Hardware-Accelerated Transcoding** — Connects once per camera stream over RTSP (TCP interleaved or UDP) in pure Go for zero-overhead `copy` passthrough, or delegates per-camera transcoding (e.g. HEVC -> H.264, scaling, G.711 -> AAC) to hardware-accelerated FFmpeg (`vaapi`, `videotoolbox`, `nvenc`, `qsv`, or software fallback) feeding the live WebSocket fMP4/MSE wall, built-in RTSP relay (`:8554`), and segment recorder.
- **Crash-Safe 15-Minute fMP4 Recording** — Records directly to ISO BMFF Fragmented MP4 segments rotated cleanly on IDR keyframes. Graceful shutdown immediately flushes and finalizes active segments; startup recovery inspects interrupted segments automatically.
- **Camera Modes & Dual Streams** — Configure each camera as `disabled`, `watch_only`, `continuous`, or `event` with `main` + `sub` stream switching, `ffprobe` stream inspection, and on-demand wakeups.
- **ONVIF, Tapo Smart Events & Motion-Gated YOLO AI Detection** — Discover cameras via ONVIF WS-Discovery, control PTZ/presets and Tapo privacy/LED/IR/reboot, subscribe to multi-topic ONVIF PullPoint & Tapo smart events (`motion`, `person`, `pet`, `vehicle`, `tamper`), and optionally enable Frigate-style motion-gated YOLO object detection (OpenVINO iGPU/CPU or ONNX Runtime) with bounding-box annotated snapshots.
- **Upload-Only Remote Backup (S3 & Octopus)** — Automatically stream finalized 15-minute recording segments in the background to S3-compatible object storage (pure-Go AWS SigV4 single-part and multipart upload) and/or Octopus tape archive pools with crash recovery, exponential retry backoff, and per-camera target routing (`inherit`, `disabled`, or `custom` target list). Events and screenshots are excluded from remote backup.
- **Multi-Disk Rolling Storage & Runtime Policy** — Runtime-editable global policy (`min_free_bytes`, `min_free_percent`, `max_storage_bytes`, `default_retention_days`, `event_snapshot_min_interval_sec`) plus per-camera overrides (`storage_path`, `max_storage_bytes`, `retention_days`, event screenshot policy, and AI confidence/label filters). FIFO eviction automatically cascades deletion to associated events and event screenshots.
- **Defense-in-Depth Authentication** — Always-available local username/password login (PBKDF2-SHA256) with strict last-active-admin protection, optional OAuth2/OIDC PKCE (`S256`) single sign-on, scoped `owl_` API keys (`admin`, `viewer`, `relay`), and short-lived HMAC-SHA256 stream tokens.
- **Bilingual Embedded Web Console** — Live multi-camera wall with classic NVR grid layouts (`Auto`, `1`, `4`, `8 (1+7)`, `9`, `16`), real-time CPU/iGPU/RAM/Disk resource gauges, in-tile PTZ overlay, `1×1` and `2×2` synchronized multi-camera timeline playback (`0.5×`–`8×`), camera discovery/probing/overrides, filterable events & screenshots, and system administration in Light/Dark/System themes and English/Simplified Chinese.

## Quick Start

### 1. Local Development

Requires **Go 1.27+** and **Node.js 24+** (see `.nvmrc`).

```bash
make build
./bin/owl -config ./configs/owl.dev.toml
```

Open `http://127.0.0.1:8081` and sign in with username `admin` and password `owl-dev-password` (or API key `owl_dev_admin_key`). You can add a camera with stream URL `mock://synthetic` to test live MSE playback, snapshots, RTSP relay, and recording with no physical camera hardware.

The live wall opens one WebSocket per visible stream on the same port as the web console. When using a reverse proxy, forward WebSocket upgrades on `/api/` and preserve the original `Host` header including any port. HTTPS pages use `wss://` automatically. Existing `live.mp4` links still work over HTTP.

### 2. Native Linux / macOS Deployment

```bash
make build
sudo mkdir -p /etc/owl /var/lib/owl/recordings /var/lib/owl/snapshots
sudo cp configs/owl.example.toml /etc/owl/owl.toml
./bin/owl -config /etc/owl/owl.toml
```

You can also specify the configuration file via `OWL_CONFIG` (default: `/etc/owl/owl.toml`).

### 3. Docker Compose

```bash
sudo mkdir -p /etc/owl /var/lib/owl/recordings /var/lib/owl/snapshots
sudo cp configs/owl.example.toml /etc/owl/owl.toml
docker compose up -d --build
```

Uncomment `network_mode: host` in [`docker-compose.yml`](docker-compose.yml) on Linux if you want LAN ONVIF WS-Discovery multicast (`239.255.255.250:3702`) from inside the container, and uncomment `devices: ["/dev/dri:/dev/dri"]` to expose Intel/AMD GPU render nodes for hardware VAAPI FFmpeg transcoding and OpenVINO iGPU YOLO detection (the `ubuntu:24.04` runtime image bundles `ffmpeg`, `intel-media-va-driver-non-free`, `intel-opencl-icd`, and `python3`).

### First Boot Credentials

If no active local admin exists on startup and `bootstrap_admin_password` / `OWL_BOOTSTRAP_ADMIN_PASSWORD` is empty, Owl generates a random 20-character password for `bootstrap_admin_username` (default `admin`) and prints it **once** to stderr / container logs.

## Configuration Overview (`owl.toml`)

See [`configs/owl.example.toml`](configs/owl.example.toml) for a fully annotated example. Unknown TOML keys are rejected on startup.

| Section | Key | Default | Description |
| --- | --- | --- | --- |
| `[server]` | `listen_addr` | `"0.0.0.0:8080"` | HTTP bind address for `/api/v1` and the Web Console. |
| `[server]` | `public_base_url` | `""` | Optional external URL used for OAuth2 redirects and relay links. |
| `[server]` | `rtsp_relay_enabled` | `true` | Enables the built-in RTSP relay server. |
| `[server]` | `rtsp_listen_addr` | `"0.0.0.0:8554"` | RTSP relay listener address. |
| `[storage]` | `database_path` | `"/var/lib/owl/owl.db"` | SQLite catalog database path (WAL mode). |
| `[storage]` | `recordings_dir` | `"/var/lib/owl/recordings"` | Root directory for 15-minute fMP4 segments. |
| `[storage]` | `snapshots_dir` | `"/var/lib/owl/snapshots"` | Directory for event snapshots. |
| `[storage]` | `segment_duration_minutes` | `15` | Segment rotation interval in minutes. |
| `[storage]` | `max_storage_bytes` | `0` | Optional hard cap across recordings (`0` = unlimited; runtime-editable). |
| `[storage]` | `min_free_bytes` | `1073741824` | Minimum free disk reserve in bytes (1 GiB default; runtime-editable). |
| `[storage]` | `min_free_percent` | `5.0` | Minimum free disk reserve percentage (`0`–`95`, runtime-editable; stricter of bytes/percent applies). |
| `[storage]` | `default_retention_days` | `14` | Default retention age in days (runtime-editable). |
| `[storage]` | `event_snapshot_min_interval_sec` | `5` | Minimum interval in seconds between automatic event screenshots per camera (runtime-editable). |
| `[storage]` | `log_retention_days` | `90` | Audit log retention age in days. |
| `[media]` | `ffmpeg_binary`, `ffprobe_binary` | `"ffmpeg"`, `"ffprobe"` | Binaries for optional per-camera transcoding, stream probing, and snapshot fallback. |
| `[media]` | `hwaccel`, `vaapi_device` | `"auto"`, `"/dev/dri/renderD128"` | FFmpeg hardware acceleration backend (`auto`/`none`/`vaapi`/`videotoolbox`/`nvenc`/`qsv`) and Linux DRM node. |
| `[media]` | `snapshot_cache_ttl_ms` | `1000` | In-memory snapshot cache TTL in milliseconds. |
| `[media]` | `reconnect_max_delay_sec` | `30` | Maximum camera reconnect backoff in seconds. |
| `[detector]` | `enabled`, `backend`, `device`, `sample_fps`, `min_confidence`, ... | `false`, `"managed"`, `"AUTO"`, `2`, `0.50` | Optional motion-gated YOLO AI object detection sidecar or remote HTTP endpoint. |
| `[backup]` | `worker_concurrency`, `poll_interval_sec` | `2`, `15` | Background worker concurrency and queue poll interval for S3/Octopus remote backups. |
| `[auth]` | `bootstrap_admin_username` | `"admin"` | Initial local admin username. |
| `[auth]` | `bootstrap_admin_password` | `""` | Initial local admin password (`OWL_BOOTSTRAP_ADMIN_PASSWORD`). |
| `[auth]` | `bootstrap_api_key` | `""` | Optional initial admin API key (`OWL_BOOTSTRAP_API_KEY`). |
| `[auth]` | `session_ttl_hours` | `168` | Session lifetime in hours (7 days). |
| `[auth.oauth2]` | `enabled`, `client_id`, `auth_url`, `token_url`, `redirect_url`, ... | `enabled = false` | Optional OAuth2/OIDC PKCE (`S256`) login (`OWL_OAUTH2_CLIENT_SECRET`). |

## Development Commands

```bash
make build    # Build frontend bundle into web/dist and compile bin/owl
make format   # Format Go (go fix + gofmt -s) and frontend (prettier)
make check    # Run all Go & frontend linters, deadcode, duplication, and tests
```

For full package layout, SQLite schema, authentication invariants, and REST API documentation, see [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md).
