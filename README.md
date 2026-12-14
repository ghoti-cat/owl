<p align="center">
  <img src="frontend/public/favicon.svg" width="64" alt="Owl" />
</p>

<h1 align="center">Owl</h1>

<p align="center">
  A single-binary multi-camera NVR for Linux and macOS with an embedded bilingual (English / 简体中文) Web Console, crash-safe local recording, and built-in RTSP relay.
</p>

---

Owl turns a Linux server, mini PC, or Mac into a clean, self-hosted Network Video Recorder. Drop one binary or container onto your host, point it at your RTSP, ONVIF, or TP-Link Tapo cameras, and handle live viewing, 24-hour timeline playback, PTZ controls, disk retention, and offsite backups from your browser—without juggling fragile FFmpeg script chains or vendor cloud apps.

## Key Features

- **One Connection per Camera** — Many home and Wi-Fi cameras stutter or drop offline when multiple apps pull RTSP streams at the same time. Owl opens a single upstream connection per stream and shares it across the browser Live Wall, the disk recorder, JPEG snapshots, and the built-in `:8554` RTSP relay.
- **Recordings That Survive Power Cuts** — Video is written directly to 15-minute fragmented MP4 (`fMP4`) files. If the host loses power mid-recording, everything written up to that moment still plays normally instead of leaving a broken, unreadable `.mp4`. A normal stop or restart closes active clips immediately.
- **Direct Passthrough First, Transcoding Only When Needed** — Standard H.264 cameras record and stream as-is with almost zero CPU load. If a camera outputs `G.711` audio that browsers mute or `H.265` (`HEVC`) video that won't play everywhere, you can enable FFmpeg transcoding for just that camera, using GPU acceleration (`VAAPI`, `VideoToolbox`, `NVENC`, `QSV`) when available.
- **RTSP, ONVIF & TP-Link Tapo Controls** — Scan your LAN for ONVIF cameras, auto-fill stream URLs, pan/tilt/zoom right on the live video tile, jump to presets, or toggle Tapo Privacy Mode (physical lens mask), status LED, night vision, and camera reboots. Stream URLs and control protocols are configured independently, so custom RTSP paths never break device controls.
- **Live Wall & Synced Timeline Playback** — Watch 1 to 16 cameras at once (including `1+7` primary view and fullscreen monitor mode) with live host CPU/iGPU/RAM/Disk gauges, toggle between `MAIN` and low-bandwidth `SUB` streams, and scrub a 24-hour timeline in single (`1×1`) or synchronized 4-camera (`2×2`) playback from `0.5×` to `8×`.
- **Camera Alerts, Webhooks & Optional Local YOLO AI** — Pick up motion, person, pet, vehicle, and tamper events directly from ONVIF and Tapo cameras, push custom triggers in via HTTP webhooks, or turn on local motion-gated YOLO object detection for bounding-box event screenshots.
- **Hands-Free Disk Retention, Offsite Backup & Bilingual UI** — Reserve minimum free space across one or multiple drives so recordings never fill your OS disk, optionally ship finished 15-minute clips in the background to S3-compatible storage or an **Octopus** tape archive pool, and use the console in English or Simplified Chinese (Light, Dark, and System themes, plus mobile/desktop PWA install) with local users, optional OAuth2/OIDC SSO, and scoped `owl_` API keys.

## Prerequisites & Optional Tools

If you use Docker Compose, everything below is already bundled in the container image. For native Linux or macOS installs:

- **Core NVR (zero external dependencies)** — The `owl` binary embeds the SQLite catalog, Web Console, RTSP ingest and `:8554` relay, `fMP4` recorder, ONVIF/Tapo controllers, and S3/Octopus uploaders.
- **FFmpeg (`ffmpeg` + `ffprobe`, recommended)** — Needed if you want one-click stream format probing in the UI, per-camera audio/video transcoding (such as `G.711` -> `AAC` or `H.265` -> `H.264`), or fallback JPEG snapshots for RTSP-only cameras without a snapshot URL:

```bash
# Debian / Ubuntu (add intel-media-va-driver-non-free on Intel hosts for VAAPI GPU encoding)
sudo apt update && sudo apt install -y ffmpeg

# macOS (uses Apple VideoToolbox hardware acceleration automatically)
brew install ffmpeg
```

- **Python 3 + OpenVINO / ONNX Runtime (optional)** — Needed only if you turn on local YOLO AI object detection (`[detector] enabled = true`) outside Docker.

## Quick Start

### 1. Try Locally Without Cameras (Synthetic Mock Stream)

Build the single binary (embedding the React console) and start Owl with the local development config:

```bash
make build
./bin/owl -config ./configs/owl.dev.toml
```

Open `http://127.0.0.1:8081` and sign in with username `admin` and password `owl-dev-password` (or API key `owl_dev_admin_key`). To test everything without a physical camera, go to **Cameras -> Add Camera** and enter `mock://synthetic` as the **Main Stream URL**—live video, snapshots, recording, and RTSP relay all work out of the box.

### 2. Run the Native Binary on Linux or macOS

```bash
make build
sudo mkdir -p /etc/owl /var/lib/owl/recordings /var/lib/owl/snapshots
sudo cp configs/owl.example.toml /etc/owl/owl.toml
# Review /etc/owl/owl.toml (ports, storage paths, optional SSO)
./bin/owl -config /etc/owl/owl.toml
```

Owl looks for its config via `-config`, the `OWL_CONFIG` environment variable, `./owl.toml` (if present in the current directory), or `/etc/owl/owl.toml`.

### 3. Run with Docker Compose

```bash
sudo mkdir -p /etc/owl /var/lib/owl/recordings /var/lib/owl/snapshots
sudo cp configs/owl.example.toml /etc/owl/owl.toml
docker compose up -d --build
```

Two helpful options in [`docker-compose.yml`](docker-compose.yml) on Linux hosts:

- **LAN camera discovery (`network_mode: host`)**: Uncomment this if you want **Discover ONVIF** (`239.255.255.250:3702` multicast) to find cameras on your LAN from inside the container.
- **Intel / AMD GPU passthrough (`devices: ["/dev/dri:/dev/dri"]`)**: Uncomment this to give FFmpeg VAAPI transcoding and OpenVINO YOLO detection direct access to your iGPU.

### First Sign-In

On first startup, if no active local admin exists and `bootstrap_admin_password` / `OWL_BOOTSTRAP_ADMIN_PASSWORD` is empty, Owl creates the `admin` account with a random 20-character password and prints it **once** to stderr / container logs:

```text
level=WARN msg="generated bootstrap local admin password; store it now, it is shown only once" username=admin password=...
```

Open `http://<host>:8080`, sign in as `admin`, and change the password or create additional accounts under **System -> Users & Auth**.

## Adding & Configuring Cameras

### Choosing a Recording Mode

Each camera runs in one of four modes:

- **Continuous** — Records 24/7 in 15-minute `fMP4` segments while still tagging motion, AI, and webhook events on the timeline.
- **Event Only** — Stays idle on disk until a camera alert, YOLO detection, or webhook arrives, then records until activity settles.
- **Watch Only** — Connects to the camera on demand only when someone is watching the Live Wall or pulling from the RTSP relay; writes nothing to disk.
- **Disabled** — Closes upstream connections completely.

### ONVIF Cameras

On the **Cameras** page, click **Discover ONVIF** to scan your local subnet, or click **Add Camera**, set **Control Interface** to **ONVIF**, fill in the camera IP, ONVIF port, and credentials, and click **Probe & Auto-Fill**. Owl queries the camera for its `main` and `sub` RTSP stream URLs, JPEG snapshot endpoint, and PTZ support automatically.

### TP-Link Tapo Cameras (Two-Password Setup)

Tapo cameras split RTSP streaming and device controls across two separate passwords—both work locally over your LAN with no internet access required:

1. **Camera Account Username & Password** — Created in the Tapo mobile app under *Camera Settings -> Advanced Settings -> Camera Account*. Owl uses these for the RTSP video streams (`rtsp://192.0.2.50:554/stream1` for High/Main, `rtsp://192.0.2.50:554/stream2` for Low/Sub).
2. **Tapo Account / Control Password** — Your TP-Link account password. When **Control Interface** is set to **Tapo**, Owl uses this over local HTTPS (`443`) for pan/tilt, presets, Privacy Mode (closing the physical lens), status LED, night vision, reboot, and smart detection events.

### Fixing Missing Audio or Unplayable Video in Browsers

After entering a stream URL, click **Probe Stream Format** in the camera dialog:

- **No sound (`pcm_mulaw` / `pcm_alaw` / `G.711`)**: Many IP cameras send G.711 audio, which browsers refuse to play inside MP4 streams. Leave **Video Mode** on **Keep Original (Passthrough)** and set **Audio Mode** to **Transcode to AAC (FFmpeg)**. Audio-only transcoding uses negligible CPU and leaves the original video untouched.
- **Black screen on older browsers (`hevc` / `H.265`)**: If a device or browser cannot decode H.265 natively, switch **Video Mode** to **Transcode to H.264 (FFmpeg)** (and optionally cap resolution or bitrate) for that camera.

## Optional: Local AI Object Detection (YOLO)

Instead of burning CPU decoding every frame 24/7, Owl runs a lightweight motion check in Go first and sends frames to a local YOLOv8/YOLO11 worker only when something in the scene actually moves. When a target object (`person`, `cat`, `dog`, `car`, etc.) is spotted, Owl logs an event and saves a snapshot with bounding boxes.

1. **Place a YOLOv8/YOLO11 ONNX model on disk** (or let the helper script fetch `yolov8n.onnx` once):

```bash
# If running natively outside Docker, install the Python worker dependencies first
# (on macOS or non-Intel hosts, you can pip install onnxruntime numpy Pillow instead)
python3 -m pip install -r tools/owl-detector/requirements.txt

# Download yolov8n.onnx to the default model_path
sudo mkdir -p /var/lib/owl/models /var/lib/owl/model-cache
sudo curl -fL https://huggingface.co/Kalray/yolov8/resolve/main/yolov8n.onnx \
  -o /var/lib/owl/models/yolov8n.onnx
```

2. **Enable the detector in `owl.toml`** under `[detector]` (`enabled = true`) and restart Owl. Check **System -> Storage -> YOLO AI Object Detector** to confirm it shows **Ready** (and whether it picked `GPU` or `CPU`).
3. **Turn it on per camera**: Edit a camera and enable **Local AI Object Detection (YOLO)**. You can also override the confidence threshold or restrict labels per camera (for example, `cat, person` on an indoor pet cam).

## Configuration Overview (`owl.toml`)

See [`configs/owl.example.toml`](configs/owl.example.toml) for a fully commented template. Owl validates configuration strictly on startup and rejects unknown keys so typos never go unnoticed.

| Section | Key | Default | Description |
| --- | --- | --- | --- |
| `[server]` | `listen_addr` | `"0.0.0.0:8080"` | HTTP bind address for both `/api/v1` and the Web Console. |
| `[server]` | `public_base_url` | `""` | Optional external URL used when building OAuth2 redirects and relay links. |
| `[server]` | `rtsp_relay_enabled` | `true` | Enables the built-in RTSP relay server (`rtsp://<host>:8554/<slug>/<main\|sub>`). |
| `[server]` | `rtsp_listen_addr` | `"0.0.0.0:8554"` | Bind address for the RTSP relay listener. |
| `[storage]` | `database_path` | `"/var/lib/owl/owl.db"` | Path to the SQLite catalog database (WAL mode). |
| `[storage]` | `recordings_dir` | `"/var/lib/owl/recordings"` | Default directory for 15-minute `fMP4` recording segments. |
| `[storage]` | `snapshots_dir` | `"/var/lib/owl/snapshots"` | Directory for saved event screenshot JPEGs. |
| `[storage]` | `segment_duration_minutes` | `15` | Recording segment rotation interval in minutes. |
| `[storage]` | `max_storage_bytes` | `0` | Optional global cap across recordings (`0` = unlimited). Editable live in the UI. |
| `[storage]` | `min_free_bytes` | `1073741824` | Minimum free space reserved on each disk (1 GiB default). Editable live in the UI. |
| `[storage]` | `min_free_percent` | `5.0` | Minimum free disk percentage reserved (`0`–`95`). Owl enforces whichever of bytes or percent reserves more free space. |
| `[storage]` | `default_retention_days` | `14` | Default days to keep recordings before pruning. Editable live in the UI. |
| `[storage]` | `event_snapshot_min_interval_sec` | `5` | Minimum seconds between automatic event screenshots per camera. Editable live in the UI. |
| `[storage]` | `log_retention_days` | `90` | Days to retain operation audit logs. |
| `[media]` | `ffmpeg_binary`, `ffprobe_binary` | `"ffmpeg"`, `"ffprobe"` | Paths or binary names for FFmpeg and FFprobe. |
| `[media]` | `hwaccel`, `vaapi_device` | `"auto"`, `"/dev/dri/renderD128"` | Hardware encoding backend (`"auto"`, `"none"`, `"vaapi"`, `"videotoolbox"`, `"nvenc"`, `"qsv"`) and Linux DRM render node. |
| `[media]` | `snapshot_cache_ttl_ms` | `1000` | In-memory snapshot cache duration in milliseconds so concurrent requests share one frame grab. |
| `[media]` | `reconnect_max_delay_sec` | `30` | Maximum backoff in seconds when reconnecting to an offline camera. |
| `[detector]` | `enabled`, `backend`, `device`, `model_path`, `sample_fps`, `min_confidence`, `labels` | `false`, `"managed"`, `"AUTO"`, `"/var/lib/owl/models/yolov8n.onnx"`, `2`, `0.50` | Optional local (`"managed"`) or `"remote"` HTTP YOLO object detector settings. |
| `[backup]` | `worker_concurrency`, `poll_interval_sec` | `2`, `15` | Background upload worker count and queue poll interval for S3 / Octopus remote backups. |
| `[auth]` | `bootstrap_admin_username`, `bootstrap_admin_password` | `"admin"`, `""` | Initial local admin login (`OWL_BOOTSTRAP_ADMIN_PASSWORD`). Auto-generated on first boot if empty. |
| `[auth]` | `bootstrap_api_key` | `""` | Optional initial admin `owl_` API key (`OWL_BOOTSTRAP_API_KEY`). |
| `[auth]` | `session_ttl_hours` | `168` | Browser login session lifetime in hours (7 days). |
| `[auth.oauth2]` | `enabled`, `provider_name`, `client_id`, `client_secret`, `auth_url`, `token_url`, `redirect_url`, `default_role`, `admin_emails` | `enabled = false`, `default_role = "viewer"` | Optional OAuth2 / OIDC single sign-on (`OWL_OAUTH2_CLIENT_SECRET`). Local login always remains active. |

## RTSP Relay, Webhooks & REST API Examples

Create scoped `owl_` API keys under **System -> API Keys** with the **Relay** (streams & snapshots + event webhooks), **Viewer** (read-only), or **Admin** role. Pass keys via `X-API-Key: $OWL_KEY` or `Authorization: Bearer $OWL_KEY` (`GET /api/v1/healthz` is public for health checks).

You can also click **Relay URLs** next to any camera in the Web Console to copy ready-made stream links and `curl` commands for that camera.

### Pull a Camera Feed via the Built-In RTSP Relay

Re-stream to VLC, `mpv`, `ffplay`, Home Assistant, or `go2rtc` without opening another connection to the physical camera:

```bash
# Authenticate with an owl_ API key (Relay, Viewer, or Admin role) or local user credentials
mpv "rtsp://api:${OWL_KEY}@127.0.0.1:8554/front-door/main"
mpv "rtsp://api:${OWL_KEY}@127.0.0.1:8554/front-door/sub"
```

### Grab a Coalesced JPEG Snapshot

```bash
export OWL_URL="http://127.0.0.1:8080"
export OWL_KEY="owl_your_api_key"

curl -f -H "X-API-Key: $OWL_KEY" \
  "$OWL_URL/api/v1/cameras/front-door/snapshot.jpg" \
  -o front-door.jpg
```

### Trigger Event Recording from Home Assistant or a Webhook

Posting an event to a camera (by slug or ID) logs the alert, captures a snapshot, and—if the camera is in **Event Only** mode—immediately starts an event recording window:

```bash
curl -f -X POST "$OWL_URL/api/v1/cameras/front-door/events" \
  -H "X-API-Key: $OWL_KEY" \
  -H "Content-Type: application/json" \
  -d '{"type":"doorbell","summary":"Front doorbell pressed"}'
```

### Query Filtered Events (e.g. AI Person or Cat Detections)

```bash
curl -f -H "X-API-Key: $OWL_KEY" \
  "$OWL_URL/api/v1/events?camera_id=front-door&label=cat&has_snapshot=true&limit=10"
```

## Good to Know (Operational Tips)

- **Reverse Proxies & WebSocket Live Video** — Each tile on the Live Wall streams `fMP4` over a WebSocket on the same port as the Web UI (`/api/v1/cameras/.../live.mp4`, using `wss://` automatically over HTTPS) so watching 9 or 16 cameras doesn't exhaust browser HTTP/1.1 connection limits. Regular HTTP `GET` requests to the same `live.mp4` URL still work for external players. When putting Nginx, Caddy, or Traefik in front of Owl, forward WebSocket `Upgrade`/`Connection` headers on `/api/`, preserve the original `Host` header (including any non-standard port), and avoid short proxy read timeouts on `/api/` so live feeds and `/api/v1/updates` (SSE) stay connected.
- **Multi-Disk Storage & Live Policy Tuning** — Storage thresholds in `owl.toml` only seed initial defaults on first boot; after that, you can adjust minimum free GiB/%, global max cap, retention days, and screenshot cooldowns live under **System -> Storage**. Need more room for high-bitrate 4K cameras? Point a camera's **Custom Storage Directory** at a second mounted hard drive—Owl monitors free space and prunes old clips (along with their linked events and snapshots) independently on each disk.
- **Upload-Only Remote Backup (S3 & Octopus)** — Add an S3-compatible bucket (AWS S3, MinIO, Cloudflare R2, Backblaze B2) or an **Octopus** tape pool under **System -> Remote Backup**. As soon as a 15-minute recording segment finishes, Owl queues it for background upload with automatic retries. Backups are strictly upload-only: when Owl prunes old clips locally to reclaim disk space, your remote S3 or tape archives remain untouched. Events and event screenshots stay local and are not uploaded.
- **Lockout-Proof Admin & Break-Glass Login** — Even when OAuth2 / OIDC single sign-on is enabled, local username/password sign-in always stays active so an IdP outage never locks you out of your cameras. Owl also blocks deleting, disabling, or demoting the last active local administrator.
- **Clean Restarts** — Pressing `Ctrl+C` or sending `SIGTERM` drains HTTP connections, flushes and finalizes every in-progress recording segment on disk (queuing newly closed segments for remote backup), and shuts down cleanly without losing recent footage.

## Development

Requires **Go 1.27+** and **Node.js 24+** (see `.nvmrc`).

```bash
make build    # Build frontend bundle into web/dist and compile bin/owl
make format   # Format Go (go fix + gofmt -s) and frontend (prettier)
make check    # Run all Go & frontend linters, deadcode, duplication, and unit tests
```

For package architecture, `fMP4` recovery internals, SQLite tables, authentication invariants, and the full REST route table, see [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md).
