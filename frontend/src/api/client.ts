import type {
  APIErrorBody,
  APIKey,
  AuthPrincipal,
  AuthProvidersResponse,
  BackupRetryResponse,
  BackupTarget,
  BackupTargetsListResponse,
  BackupTargetTestResponse,
  BackupTargetUpsertRequest,
  Camera,
  CameraEvent,
  CameraPreset,
  CameraProbeRequest,
  CameraProbeResult,
  CameraUpsertRequest,
  CreateAPIKeyRequest,
  CreateAPIKeyResponse,
  CreateUserRequest,
  DiscoveredOnvifDevice,
  EventsListResponse,
  LoginResponse,
  NightVisionMode,
  OperationLog,
  OverviewResponse,
  RecordingSegment,
  RecordingsListResponse,
  StoragePruneResponse,
  StreamTokenResponse,
  StreamVariant,
  SystemPolicySettings,
  UpdateUserRequest,
  UserAccount,
} from './types';

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;

  constructor(status: number, code: string, message: string) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
  }
}

let activeSessionToken = '';
let activeApiKey = '';

export function setClientSessionToken(token: string): void {
  activeSessionToken = token;
}

export function setClientApiKey(key: string): void {
  activeApiKey = key;
}

interface RequestOptions {
  method?: 'GET' | 'POST' | 'PATCH' | 'DELETE';
  body?: unknown;
  sessionToken?: string;
  apiKey?: string;
  signal?: AbortSignal;
}

function parseApiError(
  status: number,
  statusText: string,
  rawText: string,
  fallbackCode: string,
): ApiError {
  let code = fallbackCode;
  let message = statusText || `HTTP ${status}`;
  if (rawText) {
    try {
      const parsed = JSON.parse(rawText) as APIErrorBody;
      if (parsed.error?.code) {
        code = parsed.error.code;
      }
      if (parsed.error?.message) {
        message = parsed.error.message;
      }
    } catch {
      // Response body was not JSON
    }
  }
  return new ApiError(status, code, message);
}

function buildQuery(params: Record<string, string | number | boolean | undefined>): string {
  const query = new URLSearchParams();
  for (const [key, val] of Object.entries(params)) {
    if (val !== undefined && val !== '') {
      query.set(key, String(val));
    }
  }
  const qs = query.toString();
  return qs ? `?${qs}` : '';
}

function encodePath(segment: string): string {
  return encodeURIComponent(segment);
}

async function apiRequest<T>(path: string, options: RequestOptions = {}): Promise<T> {
  const { method = 'GET', body, sessionToken, apiKey, signal } = options;
  const headers: Record<string, string> = {};

  const effectiveApiKey = apiKey ?? activeApiKey;
  const effectiveSession = sessionToken ?? activeSessionToken;
  if (effectiveSession) {
    headers.Authorization = `Bearer ${effectiveSession}`;
  } else if (effectiveApiKey) {
    headers['X-API-Key'] = effectiveApiKey;
  }

  if (body !== undefined) {
    headers['Content-Type'] = 'application/json';
  }

  const response = await fetch(`/api/v1${path}`, {
    method,
    headers,
    credentials: 'same-origin',
    body: body !== undefined ? JSON.stringify(body) : undefined,
    signal,
  });

  if (!response.ok) {
    const rawText = await response.text().catch(() => '');
    throw parseApiError(response.status, response.statusText, rawText, 'http_error');
  }

  if (response.status === 204) {
    return undefined as T;
  }
  return (await response.json()) as T;
}

export function buildLiveSocketUrl(
  cameraId: string,
  variant: StreamVariant,
  token: string,
): string {
  const qs = buildQuery({ token: token || undefined });
  const scheme = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
  return `${scheme}//${window.location.host}/api/v1/cameras/${encodePath(cameraId)}/streams/${encodePath(variant)}/live.mp4${qs}`;
}

export function buildSnapshotUrl(
  cameraId: string,
  token: string,
  cacheBust?: number | string,
): string {
  const qs = buildQuery({
    token: token || undefined,
    t: cacheBust,
  });
  return `/api/v1/cameras/${encodePath(cameraId)}/snapshot.jpg${qs}`;
}

export function buildRecordingStreamUrl(
  recordingId: string,
  token: string,
  download = false,
): string {
  const qs = buildQuery({
    token: token || undefined,
    download: download ? 'true' : undefined,
  });
  return `/api/v1/recordings/${encodePath(recordingId)}/stream${qs}`;
}

export function buildEventSnapshotUrl(eventId: string, token: string): string {
  const qs = buildQuery({ token: token || undefined });
  return `/api/v1/events/${encodePath(eventId)}/snapshot.jpg${qs}`;
}

export const api = {
  getAuthProviders: (signal?: AbortSignal) =>
    apiRequest<AuthProvidersResponse>('/auth/providers', { signal }),
  login: (username: string, password: string) =>
    apiRequest<LoginResponse>('/auth/login', {
      method: 'POST',
      body: { username, password },
    }),
  logout: () => apiRequest<void>('/auth/logout', { method: 'POST' }),
  getAuthMe: (override?: { sessionToken?: string; apiKey?: string }) =>
    apiRequest<AuthPrincipal>('/auth/me', override),
  createStreamToken: () =>
    apiRequest<StreamTokenResponse>('/auth/stream-token', { method: 'POST' }),

  getOverview: (signal?: AbortSignal) => apiRequest<OverviewResponse>('/overview', { signal }),
  getSystemSettings: (signal?: AbortSignal) =>
    apiRequest<SystemPolicySettings>('/system/settings', { signal }),
  updateSystemSettings: (payload: Partial<SystemPolicySettings>) =>
    apiRequest<SystemPolicySettings>('/system/settings', { method: 'PATCH', body: payload }),
  pruneStorage: () => apiRequest<StoragePruneResponse>('/system/storage/prune', { method: 'POST' }),

  listCameras: (signal?: AbortSignal) =>
    apiRequest<{ cameras: Camera[] }>('/cameras', { signal }).then((res) => res.cameras),
  createCamera: (payload: CameraUpsertRequest) =>
    apiRequest<Camera>('/cameras', { method: 'POST', body: payload }),
  updateCamera: (cameraId: string, payload: Partial<CameraUpsertRequest>) =>
    apiRequest<Camera>(`/cameras/${encodePath(cameraId)}`, { method: 'PATCH', body: payload }),
  deleteCamera: (cameraId: string, deleteRecordings = false) =>
    apiRequest<void>(
      `/cameras/${encodePath(cameraId)}${buildQuery({ delete_recordings: deleteRecordings ? 'true' : undefined })}`,
      { method: 'DELETE' },
    ),
  discoverCameras: (timeoutMs = 3000) =>
    apiRequest<{ devices: DiscoveredOnvifDevice[] }>('/cameras/discover', {
      method: 'POST',
      body: { timeout_ms: timeoutMs },
    }).then((res) => res.devices),
  probeCamera: (payload: CameraProbeRequest) =>
    apiRequest<CameraProbeResult>('/cameras/probe', { method: 'POST', body: payload }),

  cameraPTZ: (
    cameraId: string,
    payload: { action: 'move' | 'stop' | 'calibrate'; pan?: number; tilt?: number; zoom?: number },
  ) =>
    apiRequest<void>(`/cameras/${encodePath(cameraId)}/control/ptz`, {
      method: 'POST',
      body: payload,
    }),
  listCameraPresets: (cameraId: string, signal?: AbortSignal) =>
    apiRequest<{ presets: CameraPreset[] }>(`/cameras/${encodePath(cameraId)}/control/presets`, {
      signal,
    }).then((res) => res.presets),
  cameraPresetAction: (
    cameraId: string,
    payload: { action: 'goto' | 'set'; preset_id?: string; name?: string },
  ) =>
    apiRequest<void>(`/cameras/${encodePath(cameraId)}/control/presets`, {
      method: 'POST',
      body: payload,
    }),
  setCameraPrivacy: (cameraId: string, enabled: boolean) =>
    apiRequest<void>(`/cameras/${encodePath(cameraId)}/control/privacy`, {
      method: 'POST',
      body: { enabled },
    }),
  setCameraLed: (cameraId: string, enabled: boolean) =>
    apiRequest<void>(`/cameras/${encodePath(cameraId)}/control/led`, {
      method: 'POST',
      body: { enabled },
    }),
  setCameraNightVision: (cameraId: string, mode: NightVisionMode) =>
    apiRequest<void>(`/cameras/${encodePath(cameraId)}/control/night-vision`, {
      method: 'POST',
      body: { mode },
    }),
  rebootCamera: (cameraId: string) =>
    apiRequest<void>(`/cameras/${encodePath(cameraId)}/control/reboot`, {
      method: 'POST',
      body: {},
    }),

  listRecordings: (
    params: {
      camera_id?: string;
      from?: string;
      to?: string;
      status?: string;
      limit?: number;
      offset?: number;
    } = {},
    signal?: AbortSignal,
  ) =>
    apiRequest<RecordingsListResponse>(
      `/recordings${buildQuery({
        camera_id: params.camera_id,
        from: params.from,
        to: params.to,
        status: params.status,
        limit: params.limit,
        offset: params.offset,
      })}`,
      { signal },
    ),
  getRecording: (id: string, atMs?: number, signal?: AbortSignal) =>
    apiRequest<
      RecordingSegment & {
        playback?: {
          init_bytes: number;
          init_data?: string;
          offset: number;
          end_offset?: number;
          mime_codec: string;
        };
      }
    >(`/recordings/${encodePath(id)}${buildQuery({ at_ms: atMs })}`, { signal }),
  deleteRecording: (recordingId: string) =>
    apiRequest<void>(`/recordings/${encodePath(recordingId)}`, { method: 'DELETE' }),

  listEvents: (
    params: {
      camera_id?: string;
      type?: string;
      label?: string;
      has_snapshot?: boolean;
      from?: string;
      to?: string;
      limit?: number;
      offset?: number;
    } = {},
    signal?: AbortSignal,
  ) =>
    apiRequest<EventsListResponse>(
      `/events${buildQuery({
        camera_id: params.camera_id,
        type: params.type,
        label: params.label,
        has_snapshot: params.has_snapshot,
        from: params.from,
        to: params.to,
        limit: params.limit,
        offset: params.offset,
      })}`,
      { signal },
    ),
  triggerCameraEvent: (
    cameraId: string,
    payload: { type: string; source?: string; summary?: string; capture_snapshot?: boolean },
  ) =>
    apiRequest<CameraEvent>(`/cameras/${encodePath(cameraId)}/events`, {
      method: 'POST',
      body: payload,
    }),
  deleteEvent: (eventId: string) =>
    apiRequest<void>(`/events/${encodePath(eventId)}`, { method: 'DELETE' }),

  listUsers: (signal?: AbortSignal) =>
    apiRequest<{ users: UserAccount[] }>('/users', { signal }).then((res) => res.users),
  createUser: (payload: CreateUserRequest) =>
    apiRequest<UserAccount>('/users', { method: 'POST', body: payload }),
  updateUser: (userId: string, payload: UpdateUserRequest) =>
    apiRequest<UserAccount>(`/users/${encodePath(userId)}`, { method: 'PATCH', body: payload }),
  deleteUser: (userId: string) =>
    apiRequest<void>(`/users/${encodePath(userId)}`, { method: 'DELETE' }),

  listApiKeys: (signal?: AbortSignal) =>
    apiRequest<{ keys: APIKey[] }>('/keys', { signal }).then((res) => res.keys),
  createApiKey: (payload: CreateAPIKeyRequest) =>
    apiRequest<CreateAPIKeyResponse>('/keys', { method: 'POST', body: payload }),
  deleteApiKey: (keyId: string) =>
    apiRequest<void>(`/keys/${encodePath(keyId)}`, { method: 'DELETE' }),

  listLogs: (
    params: { action?: string; status?: string; q?: string; limit?: number } = {},
    signal?: AbortSignal,
  ) =>
    apiRequest<{ logs: OperationLog[] }>(
      `/logs${buildQuery({
        action: params.action,
        status: params.status,
        q: params.q,
        limit: params.limit,
      })}`,
      { signal },
    ).then((res) => res.logs),

  listBackupTargets: (signal?: AbortSignal) =>
    apiRequest<BackupTargetsListResponse>('/backup/targets', { signal }),
  createBackupTarget: (payload: BackupTargetUpsertRequest) =>
    apiRequest<BackupTarget>('/backup/targets', { method: 'POST', body: payload }),
  updateBackupTarget: (targetId: string, payload: Partial<BackupTargetUpsertRequest>) =>
    apiRequest<BackupTarget>(`/backup/targets/${encodePath(targetId)}`, {
      method: 'PATCH',
      body: payload,
    }),
  deleteBackupTarget: (targetId: string) =>
    apiRequest<void>(`/backup/targets/${encodePath(targetId)}`, { method: 'DELETE' }),
  testBackupTarget: (targetId: string) =>
    apiRequest<BackupTargetTestResponse>(`/backup/targets/${encodePath(targetId)}/test`, {
      method: 'POST',
      body: {},
    }),
  retryBackupJobs: (targetId?: string) =>
    apiRequest<BackupRetryResponse>('/backup/retry', {
      method: 'POST',
      body: targetId ? { target_id: targetId } : {},
    }),
};
