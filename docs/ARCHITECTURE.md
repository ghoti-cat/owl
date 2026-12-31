# Owl Architecture & Specification

Owl is a single-binary, multi-camera local-storage Network Video Recorder (NVR) built with Go 1.27, SQLite (`modernc.org/sqlite` in WAL mode), and an embedded React 19 + TypeScript + Material UI v6 web console. Owl targets Linux and macOS hosts.

---

## 1. Design Philosophy & Trade-Offs vs. Shinobi

Owl adopts the operational capabilities that make Shinobi practical for home and small-site surveillance while intentionally dropping the architectural complexity that causes instability, CPU overhead, and file corruption.

### What Owl Keeps
- **Camera Operating Modes**: `disabled`, `watch_only` (on-demand pull when viewers connect), `continuous` (24/7 segmented recording), and `event` (event-triggered recording with hold window).
- **Main + Sub Dual-Stream Architecture**: Record full-resolution main streams while allowing the Live Wall and remote viewers to toggle smoothly between `main` and low-bandwidth `sub` variants.
- **Low-Latency Streaming & Relay**:
  - Each live tile receives binary fragmented MP4 (`fMP4`) over a same-origin WebSocket and feeds Media Source Extensions (MSE). This leaves the browser's HTTP/1.1 request pool available for API calls and SSE. The same URL accepts regular HTTP GETs for external players.
  - Built-in RTSP 1.0 relay server (`rtsp://<host>:8554/<slug>/<main|sub>`) fanning out upstream RTP packets to N downstream clients over a single camera connection.
  - If the camera reconnects with unchanged SDP, each downstream track keeps its SSRC and continues its sequence numbers and RTP clock across the outage. When Owl repairs and repacketizes a video frame, it adjusts subsequent sequence numbers by the change in packet count. Genuine upstream gaps remain visible.
  - Live and cached RTCP sender reports use the same mapping from each track’s RTP timestamps to wall time. The mapping corrects drift by at most 1 ms per second so variable packet arrival and encoder buffering do not cause abrupt clock changes. Replay expiry still uses actual arrival time.
  - A marked video packet closes its relay packet group even when it carries only metadata. A separately marked SEI following a complete picture with the same RTP timestamp can make FFmpeg reuse that timestamp for the next picture. The relay omits that group and closes its sequence range. Prefix SEI, in-band SEI, parameter sets and picture timing are preserved. For cameras that omit markers, the next timestamp change closes the previous group before the first fragment of the new picture enters the decoder. A non-final fragment cannot end a picture. If its tail never arrives, the decoder discards the incomplete group without resetting the recording clock or codec parameters. These rules follow packet structure regardless of camera model.
  - On the first authenticated PLAY, the relay queues the latest keyframe and subsequent RTP packets only for the joining viewer. RTP-Info and initial RTCP sender reports align the selected tracks with the cached start. Frame assembly and replay share a 2,048-packet limit so a fragmented keyframe that fits the cache can seed it. A video sequence gap, a source disconnect, or exceeding the limit of 4 seconds or 2,048 packets disables replay until a fresh keyframe arrives.
  - Coalesced, short-TTL cached JPEG snapshot relay (`GET /api/v1/cameras/:id/snapshot.jpg`).
- **Camera Control Protocols**: Pure-Go ONVIF Profile S/T (WS-Discovery, device/stream probing, PTZ continuous/relative move, presets, PullPoint motion events) and TP-Link Tapo local HTTPS encrypted control (`securePassthrough` + legacy fallback for motor control, presets, privacy mode, LED, night vision, and reboot).
- **Hybrid Pure-Go Ingest + Hardware-Accelerated FFmpeg Transcoding**:
  - When a camera uses `video_transcode = "copy"` and `audio_transcode = "copy"`, Owl uses a single pure-Go RTSP/RTP ingest connection per stream and fans out depacketized Access Units and raw RTP packets in memory to the fMP4 recorder, live MSE viewers, and RTSP relay clients.
  - When a camera requires compatibility transcoding (for example, HEVC -> H.264, resolution/bitrate capping, or G.711/PCM audio -> AAC/stripped), Owl runs a single hardware-accelerated FFmpeg transcoder pipeline (`auto` probing `vaapi`, `videotoolbox`, `nvenc`, `qsv`, with software `libx264` fallback) feeding the same fMP4 fan-out. `ffprobe` populates `CameraStreamInfo` codec/resolution/FPS metadata.
- **Dual-Path Smart Events & Optional AI Object Detection**:
  - **Native Camera Events**: Multi-topic ONVIF PullPoint subscriptions (`motion`, `person`, `smart`, `line_cross`, `intrusion`, `tamper`) with firmware-safe fallback to Tapo HTTPS `searchDetectionList` smart event polling, plus external authenticated webhook events (`POST /api/v1/cameras/:id/events`).
  - **Motion-Gated YOLO AI Detection**: Optional Frigate-style two-stage detector (`internal/detector` + `tools/owl-detector/owl_detector.py`) combining a pure-Go luminance-grid motion gate with a shared OpenVINO (Intel iGPU/CPU) or ONNX Runtime YOLO inference sidecar (or remote HTTP endpoint), producing bounding-box annotated event snapshots and structured `Event.Detections`.
- **Upload-Only Remote Backup (S3 & Octopus)**:
  - Finalized recording segments are automatically enqueued for asynchronous background upload to configured S3-compatible buckets (pure-Go AWS Signature Version 4 single-part `PUT` <= 64 MiB and multipart upload > 64 MiB) and/or Octopus tape archive pools (`POST /api/v1/pools/{pool}/files` with idempotent `409 Conflict` handling). Each camera can follow all enabled global targets (`backup_mode = "inherit"`), opt out (`"disabled"`), or route only to selected target IDs (`"custom"`). Events and event screenshots are excluded from remote backup.
- **Multi-Filesystem Rolling FIFO Retention & Runtime Policy**: Runtime-editable global storage & event screenshot policy (`system_settings`: `min_free_bytes`, `min_free_percent`, `max_storage_bytes`, `default_retention_days`, `event_snapshot_min_interval_sec`), per-camera overrides (`storage_path`, `max_storage_bytes`, `retention_days`, `event_snapshot_mode`/`event_snapshot_interval_sec`, `ai_min_confidence`/`ai_labels`), multi-disk FIFO eviction enforcing whichever of `min_free_bytes` and `min_free_percent` reserves more free space, and atomic cascaded deletion of associated events and event screenshots when recordings are evicted (plus orphan event age pruning).

### What Owl Drops (and Why)
- **No Uncontrolled Multi-FFmpeg Process Soup**: Passthrough cameras run purely in Go; transcoding is strictly opt-in per camera with hardware acceleration and bounded single-pipeline fan-out rather than spawning separate FFmpeg processes per viewer, recorder, and relay client.
- **No Corruptible Unfragmented MP4s**: Standard MP4 files write the `moov` atom at the end, corrupting the entire file on crash or power loss. Owl writes ISO BMFF **Fragmented MP4 (`fMP4`)** segments (`ftyp` + `moov` header followed by `moof` + `mdat` GOP fragments), rotated every 15 minutes on IDR keyframes. On graceful shutdown, Owl flushes, syncs, closes, and finalizes the active segment immediately. Startup recovery keeps complete fragments and removes torn tails only after a successful scan. An unavailable recording directory or a storage I/O error puts the segment in `recovery_pending` for retry on the next startup. These segments stay visible in the catalog and are excluded from playback, automatic event linking, and retention.
- **No Always-On Brute-Force CPU Inference**: AI object detection is opt-in per camera, gated by a lightweight pure-Go luminance grid (and camera hardware motion triggers), and offloaded to Intel iGPU via OpenVINO when `/dev/dri` is available.
- **No Multi-Tenant SaaS / Clustering Complexity**: Owl is a focused, single-node local NVR monolith with SQLite WAL storage and zero external broker or database dependencies.

---

## 2. Package Boundaries

```text
cmd/owl/                  Binary entrypoint, signal handling, graceful shutdown, service wiring
internal/
  config/                 TOML configuration loader, env overrides, strict validation
  auth/                   PBKDF2-SHA256 password hashing, HMAC stream tokens, golang.org/x/oauth2 PKCE manager
  store/                  SQLite WAL catalog (users, sessions, api_keys, cameras, recordings, events, backups, logs)
  backup/                 Upload-only S3 (minio-go/v7 streaming single/multipart) and Octopus background backup workers
  telemetry/              Host CPU/memory/multi-disk metrics (gopsutil/v4) + Linux DRM iGPU / nvidia-smi collector
  detector/               Pure-Go motion gate, managed/remote YOLO client, cooldown LRU, JPEG annotator (x/image/font)
  protocol/
    onvif/                Pure-Go ONVIF WS-Discovery, WS-Security + cached Digest SOAP client, PTZ, multi-topic PullPoint
    tapo/                 Pure-Go Tapo local encrypted HTTPS controller + searchDetectionList smart event poller
  media/
    fmp4/                 ISO BMFF fMP4 muxer adapter on bluenviron/mediacommon/v2 (H.264/AVC, H.265/HEVC, AAC)
    rtsp/                 RTSP client, RTP depacketizers, :8554 relay server, mock source on bluenviron/gortsplib/v5
    *.go                  Stream Hub, HW-accelerated FFmpeg transcoder/MPEG-TS reader/ffprobe, 15m recorder, singleflight snapshots
  api/                    net/http REST server (/api/v1), auth middleware, per-IP login rate limiting, embedded SPA serving
  cryptoutil/             Shared random, SHA-256/MD5 hex, and HMAC-SHA256 helpers
  fsutil/                 Storage root path containment and atomic temp-file writes
  httputil/               HTTP URL validation, credential masking/preservation/injection, body draining, cached Digest/Basic transport
  procutil/               Bounded thread-safe subprocess stderr tail buffer
  retry/                  Context-aware exponential backoff helper
  strutil/                Shared string coalescing and slice/set normalization helpers
tools/
  owl-detector/           Optional Python OpenVINO / ONNX Runtime YOLOv8 HTTP inference sidecar
web/                      go:embed wrapper for compiled frontend assets + API-only fallback HTML
frontend/                 React 19 + TypeScript + Vite 6 + Material UI v6 bilingual (en/zh) console
configs/                  Annotated example production and local development TOML configs
```

---

## 3. Configuration (`owl.toml`)

Configuration is loaded from `-config`, `OWL_CONFIG`, or `/etc/owl/owl.toml`. Unknown keys fail startup via `md.Undecoded()`.

| Section | Key | Default | Environment Override |
| --- | --- | --- | --- |
| `[server]` | `listen_addr` | `"0.0.0.0:8080"` | — |
| `[server]` | `public_base_url` | `""` | — |
| `[server]` | `rtsp_relay_enabled` | `true` | — |
| `[server]` | `rtsp_listen_addr` | `"0.0.0.0:8554"` | — |
| `[storage]` | `database_path` | `"/var/lib/owl/owl.db"` | — |
| `[storage]` | `recordings_dir` | `"/var/lib/owl/recordings"` | — |
| `[storage]` | `snapshots_dir` | `"/var/lib/owl/snapshots"` | — |
| `[storage]` | `segment_duration_minutes` | `15` | — |
| `[storage]` | `max_storage_bytes` | `0` | — |
| `[storage]` | `min_free_bytes` | `1073741824` | — |
| `[storage]` | `min_free_percent` | `5.0` | — |
| `[storage]` | `default_retention_days` | `14` | — |
| `[storage]` | `event_snapshot_min_interval_sec` | `5` | — |
| `[storage]` | `log_retention_days` | `90` | — |
| `[media]` | `ffmpeg_binary`, `ffprobe_binary` | `"ffmpeg"`, `"ffprobe"` | — |
| `[media]` | `hwaccel`, `vaapi_device` | `"auto"`, `"/dev/dri/renderD128"` | — |
| `[media]` | `snapshot_cache_ttl_ms` | `1000` | — |
| `[media]` | `reconnect_max_delay_sec` | `30` | — |
| `[detector]` | `enabled`, `backend`, `python_binary`, `script_path`, `endpoint` | `false`, `"managed"`, `"python3"`, `"/usr/local/share/owl/owl_detector.py"`, `""` | — |
| `[detector]` | `model_path`, `cache_dir`, `device`, `sample_fps`, `min_confidence`, `motion_gated`, `labels`, `event_cooldown_sec` | `"/var/lib/owl/models/yolov8n.onnx"`, `"/var/lib/owl/model-cache"`, `"AUTO"`, `2`, `0.50`, `true`, `["person","cat","dog","car","truck","bicycle","motorcycle"]`, `15` | — |
| `[backup]` | `worker_concurrency`, `poll_interval_sec` | `2`, `15` | — |
| `[auth]` | `bootstrap_admin_username` | `"admin"` | — |
| `[auth]` | `bootstrap_admin_password` | `""` | `OWL_BOOTSTRAP_ADMIN_PASSWORD` |
| `[auth]` | `bootstrap_api_key` | `""` | `OWL_BOOTSTRAP_API_KEY` |
| `[auth]` | `session_ttl_hours` | `168` | — |
| `[auth.oauth2]` | `enabled`, `provider_name`, `client_id`, `client_secret`, `auth_url`, `token_url`, `user_info_url`, `redirect_url`, `scopes`, `default_role`, `admin_emails` | `enabled = false`, `default_role = "viewer"` | `OWL_OAUTH2_CLIENT_SECRET` |

---

## 4. Authentication & Authorization Model

1. **Local Users (Always Enabled, Last-Admin Invariant)**:
   - Passwords are hashed using Go 1.27 stdlib `crypto/pbkdf2` (`PBKDF2-HMAC-SHA256`, 210,000 iterations, 16-byte random salt) and verified in constant time.
   - **Invariant**: At least one active (`disabled = 0`) user with `role = "admin"` and `auth_provider = "local"` MUST always exist. On startup, `EnsureBootstrapAdmin` provisions the initial admin (generating a one-time 20-character password if none is configured). `UpdateUser` and `DeleteUser` reject any change that would leave zero active local admins with `ErrLastAdmin` (`409 Conflict`).
   - Sessions use `owl_sess_` bearer tokens (and optional HttpOnly cookies) stored only as SHA-256 hashes in `user_sessions`.
   - `POST /api/v1/auth/login` enforces per-client-IP token-bucket rate limiting (`golang.org/x/time/rate` backed by an expirable LRU cache, default 5 req/s, burst 20, returning `429 Too Many Requests`).
2. **Optional OAuth2 / OIDC PKCE (`S256`)**:
   - Pure-Go Authorization Code + PKCE flow with bounded in-memory pending state (10-minute TTL, max 1,024 entries).
   - Resolves role against `admin_emails` (case-insensitive) or `default_role`. Supports both `UserInfoURL` and JWT `id_token` payload fallback.
3. **Scoped API Keys (`owl_` prefix)**:
   - Stored only as SHA-256 hashes in `api_keys` with roles `admin`, `viewer`, or `relay`.
   - Accepted via `X-API-Key`, `Authorization: Bearer owl_...`, HTTP Basic Auth (`api:owl_...`), media query parameters (`?token=owl_...` or `?api_key=owl_...`), and RTSP relay authentication. HTTP Basic Auth also accepts active local user `username:password` credentials for Home Assistant / Homebridge / VLC / FFmpeg clients.
4. **Short-Lived HMAC-SHA256 Stream Tokens**:
   - Issued by `POST /api/v1/auth/stream-token` and verified via `?token=...` on browser media elements (`<video>`, `<img>`, MSE live streams, and recording downloads) without exposing long-lived session tokens in URLs. Media endpoints also accept scoped `owl_` API keys via `?token=` for external integrations that do not send custom headers.

---

## 5. SQLite Schema (`internal/store`)

Opened with `modernc.org/sqlite` in WAL mode (`busy_timeout=5000`, `foreign_keys=1`, `synchronous=NORMAL`), serialized through `SetMaxOpenConns(1)` and detached bounded transactions (`withTx`).

- `users`: local & OAuth2 accounts (`id`, unique case-insensitive `username`, `display_name`, `email`, `role`, `auth_provider`, partial-unique `oauth_subject`, `password_hash`, `disabled`, `last_login_at`, timestamps).
- `user_sessions`: hashed session tokens (`id`, `user_id` cascade, unique `token_hash`, `expires_at`, `last_seen_at`, `created_at`).
- `api_keys`: hashed `owl_` API keys (`id`, unique case-insensitive `name`, `key_prefix`, unique `key_hash`, `role`, `last_used_at`, `created_at`).
- `cameras`: camera inventory (`id`, `name`, unique URL-safe `slug`, `protocol`, `mode`, `host`, `onvif_port`, `tapo_port`, `main_stream_url`, `sub_stream_url`, `snapshot_url`, `rtsp_transport`, `username`, `password`, `tapo_password`, `onvif_profile_main`, `onvif_profile_sub`, `retention_days`, per-camera overrides `storage_path`/`max_storage_bytes`/`backup_mode`/`backup_target_ids_json`/`event_snapshot_mode`/`event_snapshot_interval_sec`/`ai_min_confidence`/`ai_labels_json`, transcode settings `video_transcode`/`audio_transcode`/`target_width`/`target_height`/`target_bitrate_kbps`, feature toggles `native_events_enabled`/`ai_detect_enabled`/`backup_enabled`, JSON `capabilities_json`/`device_info_json`/`stream_info_json`, timestamps). Passwords are excluded from JSON and URL credentials are masked via `MaskURLCredentials`. Idempotent `ensureColumn` migrations upgrade older catalogs automatically.
- `recordings`: fMP4 segment catalog (`id`, `camera_id` cascade, unique `path`, `trigger`, `status` [`recording`|`recovery_pending`|`completed`|`corrupted`], `video_codec`, `audio_codec`, `width`, `height`, `started_at`, `ended_at`, `duration_ms`, `size_bytes`, `created_at`, plus computed `backed_up_count` from succeeded `recording_backups`). Evicting a recording cascades deletion to associated events and returns their snapshot paths for disk cleanup.
- `recording_playback`: an optional seek index keyed by `recording_id` with cascading deletion. Finalization and startup crash recovery store the MP4 initialization segment, MIME codecs and delta-encoded keyframe times and file offsets in one blob, in the same transaction as the completed recording. Lists never load this data.
- `events`: camera events (`id`, `camera_id` cascade, `type`, `source`, `summary`, `snapshot_path`, `recording_id`, JSON `detections_json`, `occurred_at`). Supports filtering by `label` (matching `type` or `detections_json` labels) and `has_snapshot`.
- `backup_targets`: upload-only remote backup destinations (`id`, unique case-insensitive `name`, `type` [`s3`|`octopus`], `enabled`, `endpoint`, `prefix`, S3 bucket/region/access/secret/path-style fields, Octopus pool/API key fields, cumulative `uploaded_count`/`uploaded_bytes`, timestamps). Raw secrets are excluded from JSON (`json:"-"`) and summarized via `has_secret`.
- `recording_backups`: per-segment remote backup upload queue (`id`, `recording_id` cascade, `target_id` cascade, unique `(recording_id, target_id)`, `remote_key`, `status` [`pending`|`uploading`|`succeeded`|`failed`], `attempts`, `size_bytes`, `last_error`, `next_attempt_at`, `uploaded_at`, timestamps).
- `system_settings`: runtime-editable global policy key/value store (`key`, `value`, `updated_at`), seeded from `[storage]` TOML defaults via `INSERT OR IGNORE` (`min_free_bytes`, `min_free_percent`, `max_storage_bytes`, `default_retention_days`, `event_snapshot_min_interval_sec`).
- `operation_logs`: audit trail (`id`, `actor_id`, `actor_name`, `action`, `target_type`, `target_id`, `status`, `detail`, `created_at`).

---

## 6. REST API Surface (`/api/v1`)

| Method & Path | Access | Description |
| --- | --- | --- |
| `GET /api/v1/healthz` | Public | Liveness probe |
| `GET /api/v1/auth/providers` | Public | Auth capabilities (local always enabled + OAuth2 metadata) |
| `POST /api/v1/auth/login` | Public | Local username/password login returning session token + principal |
| `GET /api/v1/auth/oauth2/start` (alias `/login`) | Public | Redirects to OAuth2 provider with PKCE `S256` challenge |
| `GET /api/v1/auth/oauth2/callback` | Public | Completes OAuth2 PKCE exchange, upserts user, sets session |
| `POST /api/v1/auth/logout` | Authenticated | Revokes current session |
| `GET /api/v1/auth/me` | Authenticated | Current user or API key principal |
| `POST /api/v1/auth/stream-token` | Authenticated | Issues short-lived HMAC query token for media endpoints |
| `GET /api/v1/overview` | Viewer+ | Fleet counts, recording totals, 24h events, disk/quota usage, RTSP relay status |
| `GET /api/v1/updates` | Viewer+/Token | Server-Sent Events (`text/event-stream`) real-time invalidation stream emitting `{"topic","ts"}` (`ready`, `cameras`, `overview`, `events`, `recordings`, `storage`, `backups`, `settings`, `users`, `keys`, `logs`) with 15s keepalive |
| `GET /api/v1/system/settings` | Admin | Fetches effective runtime storage & event screenshot policy |
| `PATCH /api/v1/system/settings` | Admin | Updates runtime storage & event screenshot policy (`min_free_bytes`, `min_free_percent`, `max_storage_bytes`, `default_retention_days`, `event_snapshot_min_interval_sec`) |
| `POST /api/v1/system/storage/prune` | Admin | Runs multi-disk retention/quota FIFO cleanup and cascaded event/snapshot eviction immediately |
| `GET /api/v1/cameras` | Viewer+/Relay | Lists cameras (redacted URLs, live runtime telemetry) |
| `GET /api/v1/cameras/:id` | Viewer+/Relay | Fetches one camera by ID or slug (redacted URLs, live telemetry) |
| `POST /api/v1/cameras` | Admin | Creates a camera and syncs the media hub |
| `PATCH /api/v1/cameras/:id` | Admin | Updates camera config/mode and reconciles pipeline |
| `DELETE /api/v1/cameras/:id` | Admin | Deletes camera (optional `?delete_recordings=true`) |
| `POST /api/v1/cameras/discover` | Admin | Runs LAN ONVIF WS-Discovery probe |
| `POST /api/v1/cameras/probe` | Admin | Probes ONVIF/Tapo device info, profiles, stream & snapshot URIs |
| `GET /api/v1/cameras/:id/streams/:variant/codecs` | Viewer+/Relay | Returns RFC 6381 MIME codec string and video/audio codecs |
| `GET /api/v1/cameras/:id/streams/:variant/live.mp4` | Viewer+/Relay/Token | WebSocket upgrade sends the RFC 6381 codec list as one text message, then the fMP4 initialization segment and media fragments as binary messages. Regular GET streams chunked MP4 |
| `GET /api/v1/cameras/:id/snapshot.jpg` | Viewer+/Relay/Token | Returns cached or freshly fetched camera JPEG snapshot |
| `POST /api/v1/cameras/:id/control/ptz` | Admin | PTZ move, stop, or motor calibration (ONVIF / Tapo) |
| `GET / POST /api/v1/cameras/:id/control/presets` | Viewer+ / Admin | List, goto, or save PTZ presets |
| `POST /api/v1/cameras/:id/control/{privacy,led,night-vision,reboot}` | Admin | Tapo device controls (privacy pauses stream cleanly) |
| `GET /api/v1/recordings` | Viewer+ | Paginated recording search by camera, status and overlap with the half-open interval `[from, to)` |
| `GET /api/v1/recordings/:id` | Viewer+ | Fetches segment metadata. Optional `at_ms` requests playback metadata for active or completed recordings, including the base64 MP4 header, codecs, byte offset and (when indexed) exclusive end of the first read |
| `GET /api/v1/recordings/:id/stream` | Viewer+/Token | `http.ServeContent` Range-capable MP4 playback or attachment download. Pending recovery returns HTTP 409 |
| `DELETE /api/v1/recordings/:id` | Admin | Deletes a finalized segment and its linked events. Active recordings and those awaiting recovery return HTTP 409 |
| `GET /api/v1/events` | Viewer+ | Paginated event search (`camera_id`, `type`, `source`, `label`, `has_snapshot`, `from`, `to`) |
| `POST /api/v1/cameras/:id/events` | Admin/Relay | Opens the event recording window before capturing the snapshot. The first keyframe can populate `recording_id` after the event response |
| `GET /api/v1/events/:id/snapshot.jpg` | Viewer+/Token | Serves event snapshot JPEG |
| `DELETE /api/v1/events/:id` | Admin | Deletes event and associated snapshot file |
| `GET/POST/PATCH/DELETE /api/v1/users` | Admin | Local & OAuth2 user management with last-admin protection |
| `GET/POST/DELETE /api/v1/keys` | Admin | `owl_` API key lifecycle management |
| `GET /api/v1/logs` | Admin | Searchable operation audit logs |
| `GET /api/v1/backup/targets` | Admin | Lists remote backup targets (redacted), queue summary, and recent upload jobs |
| `POST /api/v1/backup/targets` | Admin | Creates an S3 or Octopus upload-only remote backup target |
| `PATCH /api/v1/backup/targets/:id` | Admin | Updates backup target config (preserving stored secret when omitted/empty) |
| `DELETE /api/v1/backup/targets/:id` | Admin | Deletes a backup target and its queued upload jobs |
| `POST /api/v1/backup/targets/:id/test` | Admin | Verifies remote target connectivity and credentials (`{ok, message}`) |
| `POST /api/v1/backup/retry` | Admin | Requeues failed backup jobs (optionally filtered by `target_id`) |

### Recording playback

The timeline previews a drag locally and seeks once on release. With Media Source Extensions the player reuses buffered footage or requests `?at_ms=` for the selected segment. The server returns the closest preceding keyframe and includes one earlier GOP for AAC preroll. The player can start with a single contiguous Range read at that offset and then read ahead sequentially. Active recordings only expose flushed fragments.

For older files without an index, Owl caches the parsed header per segment and probes a bounded number of windows around the estimated position. These probes verify fragment timestamps and sync flags without scanning the file or modifying it. If a suitable fragment cannot be located or the browser cannot use MSE for the codec, the player uses native MP4 playback. Downloads use the original file.
