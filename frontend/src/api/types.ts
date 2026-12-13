export type UserRole = 'admin' | 'viewer' | 'relay';

export type AuthProviderKind = 'local' | 'oauth2' | 'api_key';

export interface AuthPrincipal {
  kind: 'user' | 'api_key';
  id: string;
  username: string;
  display_name: string;
  role: UserRole;
  auth_provider: AuthProviderKind;
}

export interface AuthProvidersResponse {
  local_enabled: boolean;
  oauth2: {
    enabled: boolean;
    provider_name: string;
    login_url: string;
  };
}

export interface LoginResponse {
  token: string;
  expires_at: string;
  principal: AuthPrincipal;
}

export interface StreamTokenResponse {
  token: string;
  expires_at: string;
}

export interface APIErrorBody {
  error?: {
    code?: string;
    message?: string;
  };
}

export type BackupTargetType = 's3' | 'octopus';
export type BackupJobStatus = 'pending' | 'uploading' | 'succeeded' | 'failed';

export interface BackupQueueSummary {
  targets_total: number;
  targets_enabled: number;
  pending: number;
  uploading: number;
  succeeded: number;
  failed: number;
  uploaded_bytes: number;
}

export interface BackupTarget {
  id: string;
  name: string;
  type: BackupTargetType;
  enabled: boolean;
  endpoint: string;
  prefix: string;
  s3_region?: string;
  s3_bucket?: string;
  s3_access_key?: string;
  s3_use_path_style?: boolean;
  octopus_pool?: string;
  has_secret: boolean;
  uploaded_count: number;
  uploaded_bytes: number;
  created_at: string;
  updated_at: string;
}

export interface BackupTargetUpsertRequest {
  name: string;
  type: BackupTargetType;
  enabled: boolean;
  endpoint: string;
  prefix?: string;
  s3_region?: string;
  s3_bucket?: string;
  s3_access_key?: string;
  s3_secret_key?: string;
  s3_use_path_style?: boolean;
  octopus_pool?: string;
  octopus_api_key?: string;
}

export interface RecordingBackupJob {
  id: string;
  recording_id: string;
  camera_name?: string;
  target_id: string;
  target_name: string;
  target_type: BackupTargetType;
  remote_key: string;
  status: BackupJobStatus;
  attempts: number;
  size_bytes: number;
  last_error?: string;
  uploaded_at?: string | null;
  updated_at: string;
}

export interface BackupTargetsListResponse {
  targets: BackupTarget[];
  summary: BackupQueueSummary;
  recent_jobs: RecordingBackupJob[];
}

export interface BackupTargetTestResponse {
  ok: boolean;
  message: string;
}

export interface BackupRetryResponse {
  requeued: number;
}

export interface SystemDiskMetrics {
  path: string;
  label?: string;
  device_id?: string;
  used_bytes: number;
  free_bytes: number;
  total_bytes: number;
  usage_percent: number;
}

export interface SystemTelemetry {
  cpu: {
    usage_percent: number;
    cores: number;
    model?: string;
  };
  gpu: {
    available: boolean;
    usage_percent: number;
    render_percent?: number;
    video_percent?: number;
    name?: string;
    driver?: string;
    freq_mhz?: number;
    max_freq_mhz?: number;
  };
  memory: {
    used_bytes: number;
    available_bytes: number;
    total_bytes: number;
    usage_percent: number;
  };
  disk: SystemDiskMetrics;
  disks: SystemDiskMetrics[];
  sampled_at: string;
}

export interface SystemPolicySettings {
  min_free_bytes: number;
  min_free_percent: number;
  max_storage_bytes: number;
  default_retention_days: number;
  event_snapshot_min_interval_sec: number;
}

export interface OverviewResponse {
  cameras: {
    total: number;
    online: number;
    recording: number;
    offline: number;
  };
  recordings: {
    segment_count: number;
    total_bytes: number;
    segment_duration_minutes: number;
  };
  events_24h: number;
  storage: {
    recordings_dir: string;
    used_bytes: number;
    max_bytes: number;
    disk_free_bytes: number;
    disk_total_bytes: number;
    default_retention_days: number;
  };
  rtsp_relay: {
    enabled: boolean;
    listen_addr: string;
  };
  hwaccel?: {
    ffmpeg_available: boolean;
    configured: string;
    selected_backend: string;
    device?: string;
    available_backends: string[];
    detail?: string;
  };
  detector?: {
    enabled: boolean;
    ready: boolean;
    backend: string;
    engine?: string;
    active_device?: string;
    device_name?: string;
    model_path?: string;
    last_error?: string;
  };
  backup?: BackupQueueSummary;
  telemetry?: SystemTelemetry;
  settings?: SystemPolicySettings;
}

export interface StoragePruneResponse {
  deleted_segments: number;
  reclaimed_bytes: number;
}

export type CameraProtocol = 'rtsp' | 'onvif' | 'tapo';
export type CameraMode = 'disabled' | 'watch_only' | 'continuous' | 'event';
export type RTSPTransport = 'tcp' | 'udp';
export type StreamVariant = 'main' | 'sub';
export type NightVisionMode = 'auto' | 'on' | 'off';
export type VideoTranscodeMode = 'copy' | 'h264';
export type AudioTranscodeMode = 'copy' | 'aac' | 'none';
export type BackupOverrideMode = 'inherit' | 'disabled' | 'custom';
export type SnapshotOverrideMode = 'inherit' | 'on' | 'off';

export interface CameraStreamInfo {
  video_codec: string;
  video_profile?: string;
  width: number;
  height: number;
  fps: number;
  bitrate_bps: number;
  audio_codec?: string;
  audio_sample_rate?: number;
  audio_channels?: number;
  needs_video_transcode?: boolean;
  needs_audio_transcode?: boolean;
}

export interface CameraCapabilities {
  ptz: boolean;
  presets: boolean;
  privacy_mode: boolean;
  led_control: boolean;
  night_vision: boolean;
  reboot: boolean;
  motion_events: boolean;
}

export interface CameraDeviceInfo {
  manufacturer: string;
  model: string;
  firmware_version: string;
  serial_number: string;
}

export interface CameraRuntime {
  state: string;
  video_codec: string;
  audio_codec: string;
  mime_codec: string;
  last_error: string;
  width: number;
  height: number;
  fps: number;
  viewers: number;
  bitrate_bps: number;
  privacy_active: boolean;
  last_frame_at?: string | null;
  transcode_active?: boolean;
  hwaccel_backend?: string;
  source_video_codec?: string;
  source_audio_codec?: string;
}

export interface CameraRelayURLs {
  rtsp_main?: string;
  rtsp_sub?: string;
  live_main?: string;
  live_sub?: string;
  snapshot?: string;
}

interface CameraPolicyFields {
  video_transcode?: VideoTranscodeMode;
  audio_transcode?: AudioTranscodeMode;
  target_width?: number;
  target_height?: number;
  target_bitrate_kbps?: number;
  native_events_enabled?: boolean;
  ai_detect_enabled?: boolean;
  backup_enabled?: boolean;
  storage_path?: string;
  max_storage_bytes?: number;
  backup_mode?: BackupOverrideMode;
  backup_target_ids?: string[];
  event_snapshot_mode?: SnapshotOverrideMode;
  event_snapshot_interval_sec?: number;
  ai_min_confidence?: number;
  ai_labels?: string[];
  stream_info?: CameraStreamInfo;
}

export interface Camera extends CameraPolicyFields {
  id: string;
  name: string;
  slug: string;
  protocol: CameraProtocol;
  mode: CameraMode;
  host: string;
  onvif_port: number;
  tapo_port: number;
  main_stream_url: string;
  sub_stream_url: string;
  snapshot_url: string;
  rtsp_transport: RTSPTransport;
  username: string;
  has_password?: boolean;
  has_tapo_password?: boolean;
  onvif_profile_main: string;
  onvif_profile_sub: string;
  retention_days: number;
  capabilities: CameraCapabilities;
  device_info: CameraDeviceInfo;
  runtime?: CameraRuntime;
  relay_urls?: CameraRelayURLs;
  created_at: string;
  updated_at: string;
}

export interface CameraUpsertRequest extends CameraPolicyFields {
  name: string;
  slug?: string;
  protocol: CameraProtocol;
  mode: CameraMode;
  host?: string;
  onvif_port?: number;
  tapo_port?: number;
  main_stream_url: string;
  sub_stream_url?: string;
  snapshot_url?: string;
  rtsp_transport?: RTSPTransport;
  username?: string;
  password?: string;
  tapo_password?: string;
  onvif_profile_main?: string;
  onvif_profile_sub?: string;
  retention_days?: number;
  capabilities?: Partial<CameraCapabilities>;
  device_info?: Partial<CameraDeviceInfo>;
}

export interface DiscoveredOnvifDevice {
  endpoint: string;
  host: string;
  port: number;
  name: string;
  types: string;
  scopes: string;
}

export interface CameraProbeRequest {
  camera_id?: string;
  protocol: CameraProtocol;
  host: string;
  onvif_port?: number;
  tapo_port?: number;
  username?: string;
  password?: string;
  tapo_password?: string;
  main_stream_url?: string;
  sub_stream_url?: string;
}

export interface CameraProbeProfile {
  token: string;
  name: string;
  video_encoding: string;
  width: number;
  height: number;
  stream_uri: string;
  snapshot_uri: string;
}

export interface CameraProbeResult {
  protocol: CameraProtocol;
  host: string;
  main_stream_url: string;
  sub_stream_url: string;
  snapshot_url: string;
  onvif_profile_main?: string;
  onvif_profile_sub?: string;
  capabilities: CameraCapabilities;
  device_info: CameraDeviceInfo;
  profiles?: CameraProbeProfile[];
  main_stream_info?: CameraStreamInfo;
  sub_stream_info?: CameraStreamInfo;
  warnings?: string[];
}

export interface StreamCodecsResponse {
  mime_codec: string;
  video_codec: string;
  audio_codec: string;
}

export interface CameraPreset {
  id: string;
  name: string;
}

export type RecordingStatus = 'recording' | 'completed' | 'corrupted';
export type RecordingTrigger = 'continuous' | 'event';

export interface RecordingSegment {
  id: string;
  camera_id: string;
  camera_name?: string;
  path: string;
  trigger: RecordingTrigger;
  status: RecordingStatus;
  video_codec: string;
  audio_codec: string;
  width: number;
  height: number;
  started_at: string;
  ended_at?: string | null;
  duration_ms: number;
  size_bytes: number;
  backed_up_count?: number;
  created_at: string;
}

export interface RecordingsListResponse {
  recordings: RecordingSegment[];
  total: number;
}

export interface EventDetection {
  label: string;
  confidence: number;
  box: [number, number, number, number];
}

export interface CameraEvent {
  id: string;
  camera_id: string;
  camera_name?: string;
  type: string;
  source: string;
  summary: string;
  snapshot_path?: string;
  snapshot_url?: string;
  has_snapshot?: boolean;
  recording_id?: string;
  detections?: EventDetection[];
  occurred_at: string;
}

export interface EventsListResponse {
  events: CameraEvent[];
  total: number;
}

export interface UserAccount {
  id: string;
  username: string;
  display_name: string;
  email?: string;
  role: UserRole;
  auth_provider: 'local' | 'oauth2';
  disabled: boolean;
  is_last_admin: boolean;
  last_login_at?: string | null;
  created_at: string;
  updated_at: string;
}

export interface CreateUserRequest {
  username: string;
  display_name?: string;
  email?: string;
  password: string;
  role: UserRole;
}

export interface UpdateUserRequest {
  display_name?: string;
  email?: string;
  role?: UserRole;
  disabled?: boolean;
  password?: string;
}

export interface APIKey {
  id: string;
  name: string;
  key_prefix: string;
  role: UserRole;
  last_used_at?: string | null;
  created_at: string;
}

export interface CreateAPIKeyRequest {
  name: string;
  role: UserRole;
}

export interface CreateAPIKeyResponse {
  key: APIKey;
  raw_key: string;
}

export interface OperationLog {
  id: number | string;
  actor_name: string;
  action: string;
  target_type: string;
  target_id: string;
  status: string;
  detail: string;
  created_at: string;
}
