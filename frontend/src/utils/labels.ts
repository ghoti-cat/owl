import type { Camera, CameraMode, CameraProtocol, CameraRuntime, UserRole } from '../api/types';
import type { TranslationKey } from '../i18n/en';

type TranslateFn = (key: TranslationKey, vars?: Record<string, string | number>) => string;

const MODE_KEYS: Record<CameraMode, TranslationKey> = {
  disabled: 'cameraMode.disabled',
  watch_only: 'cameraMode.watch_only',
  continuous: 'cameraMode.continuous',
  event: 'cameraMode.event',
};

const PROTOCOL_KEYS: Record<CameraProtocol, TranslationKey> = {
  rtsp: 'protocol.rtsp',
  onvif: 'protocol.onvif',
  tapo: 'protocol.tapo',
};

const STATE_KEYS: Record<string, TranslationKey> = {
  recording: 'cameraState.recording',
  online: 'cameraState.online',
  streaming: 'cameraState.streaming',
  connecting: 'cameraState.connecting',
  reconnecting: 'cameraState.reconnecting',
  privacy: 'cameraState.privacy',
  idle: 'cameraState.idle',
  disabled: 'cameraState.disabled',
  offline: 'cameraState.offline',
  error: 'cameraState.error',
};

const ROLE_KEYS: Record<UserRole, TranslationKey> = {
  admin: 'auth.role.admin',
  viewer: 'auth.role.viewer',
  relay: 'auth.role.relay',
};

const EVENT_TYPE_KEYS: Record<string, TranslationKey> = {
  motion: 'events.type.motion',
  person: 'events.type.person',
  pet: 'events.type.pet',
  vehicle: 'events.type.vehicle',
  tamper: 'events.type.tamper',
  line_cross: 'events.type.line_cross',
  intrusion: 'events.type.intrusion',
  smart: 'events.type.smart',
  baby_cry: 'events.type.baby_cry',
  bark: 'events.type.bark',
  meow: 'events.type.meow',
  offline: 'events.type.offline',
  online: 'events.type.online',
  doorbell: 'events.type.doorbell',
  webhook: 'events.type.webhook',
  system: 'events.type.system',
};

const EVENT_SOURCE_KEYS: Record<string, TranslationKey> = {
  onvif: 'events.source.onvif',
  tapo: 'events.source.tapo',
  yolo: 'events.source.yolo',
  webhook: 'events.source.webhook',
  system: 'events.source.system',
};

const LOG_ACTION_KEYS: Record<string, TranslationKey> = {
  'auth.login': 'logAction.auth.login',
  'auth.oauth2_login': 'logAction.auth.oauth2_login',
  'auth.logout': 'logAction.auth.logout',
  'camera.create': 'logAction.camera.create',
  'camera.update': 'logAction.camera.update',
  'camera.delete': 'logAction.camera.delete',
  'camera.control': 'logAction.camera.control',
  'camera.control.ptz': 'logAction.camera.control.ptz',
  'camera.control.presets': 'logAction.camera.control.presets',
  'camera.control.privacy': 'logAction.camera.control.privacy',
  'camera.control.led': 'logAction.camera.control.led',
  'camera.control.night_vision': 'logAction.camera.control.night_vision',
  'camera.control.reboot': 'logAction.camera.control.reboot',
  'recording.delete': 'logAction.recording.delete',
  'event.create': 'logAction.event.create',
  'event.delete': 'logAction.event.delete',
  'storage.prune': 'logAction.storage.prune',
  'system.settings_update': 'logAction.system.settings_update',
  'user.create': 'logAction.user.create',
  'user.update': 'logAction.user.update',
  'user.delete': 'logAction.user.delete',
  'key.create': 'logAction.key.create',
  'key.delete': 'logAction.key.delete',
  'backup.target_create': 'logAction.backup.target_create',
  'backup.target_update': 'logAction.backup.target_update',
  'backup.target_delete': 'logAction.backup.target_delete',
  'backup.retry': 'logAction.backup.retry',
};

export const AI_QUICK_LABELS = ['person', 'cat', 'dog', 'car'] as const;

export function findCameraName(
  cameras: readonly { id: string; name: string }[],
  id: string,
  fallback?: string,
): string {
  if (fallback) return fallback;
  return cameras.find((c) => c.id === id)?.name ?? id;
}

export function hasCameraControlCapabilities(camera: Camera): boolean {
  const c = camera.capabilities;
  return Boolean(
    c.ptz || c.presets || c.privacy_mode || c.led_control || c.night_vision || c.reboot,
  );
}

export function formatCameraMode(t: TranslateFn, mode: CameraMode): string {
  return t(MODE_KEYS[mode] ?? 'cameraMode.disabled');
}

export function formatCameraProtocol(t: TranslateFn, protocol: CameraProtocol): string {
  return t(PROTOCOL_KEYS[protocol] ?? 'protocol.rtsp');
}

export function cameraStatus({ mode, runtime }: Camera): {
  key: string;
  color: 'default' | 'success' | 'warning' | 'error';
} {
  const key = runtime?.state?.trim().toLowerCase();
  if (mode === 'disabled' || key === 'disabled') return { key: 'disabled', color: 'default' };
  if (runtime?.privacy_active || key === 'privacy') return { key: 'privacy', color: 'warning' };
  if (key === 'online' || key === 'streaming') return { key: 'online', color: 'success' };
  if (key === 'recording') return { key, color: 'success' };
  if (key === 'connecting' || key === 'reconnecting') return { key, color: 'warning' };
  // On-demand streams stop when the last viewer leaves.
  if (key === 'offline' && mode === 'watch_only' && !runtime?.last_error && !runtime?.viewers) {
    return { key, color: 'default' };
  }
  if (key === 'offline' || key === 'error') return { key, color: 'error' };
  return { key: key || '—', color: 'default' };
}

export function formatCameraState(t: TranslateFn, state: string): string {
  const key = STATE_KEYS[state.toLowerCase()];
  return key ? t(key) : state;
}

export function formatRole(t: TranslateFn, role: UserRole): string {
  return t(ROLE_KEYS[role] ?? 'auth.role.viewer');
}

export function formatEventType(t: TranslateFn, type: string): string {
  const key = EVENT_TYPE_KEYS[type.toLowerCase()];
  return key ? t(key) : type;
}

export function formatEventSource(t: TranslateFn, source: string): string {
  const key = EVENT_SOURCE_KEYS[source.toLowerCase()];
  return key ? t(key) : source;
}

export function formatLogAction(t: TranslateFn, action: string): string {
  const key = LOG_ACTION_KEYS[action];
  return key ? t(key) : action;
}

const NON_HW_BACKENDS = new Set(['none', 'cpu', 'software', 'unavailable']);

export function formatTranscodeBadge(t: TranslateFn, runtime?: CameraRuntime): string | null {
  if (!runtime?.transcode_active) return null;
  const backend = runtime.hwaccel_backend?.trim();
  if (backend && !NON_HW_BACKENDS.has(backend.toLowerCase())) {
    return t('live.hwBadge', { backend: backend.toUpperCase() });
  }
  return t('live.transcodeBadge');
}
