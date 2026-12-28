import { useCallback, useEffect, useState, type FormEvent } from 'react';
import { alpha } from '@mui/material/styles';
import Alert from '@mui/material/Alert';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import ButtonBase from '@mui/material/ButtonBase';
import Chip from '@mui/material/Chip';
import Collapse from '@mui/material/Collapse';
import Divider from '@mui/material/Divider';
import FormControl from '@mui/material/FormControl';
import InputLabel from '@mui/material/InputLabel';
import MenuItem from '@mui/material/MenuItem';
import Select from '@mui/material/Select';
import Stack from '@mui/material/Stack';
import Switch from '@mui/material/Switch';
import Tab from '@mui/material/Tab';
import Tabs from '@mui/material/Tabs';
import TextField from '@mui/material/TextField';
import Typography from '@mui/material/Typography';
import CheckCircleOutlineIcon from '@mui/icons-material/CheckCircleOutline';
import ControlCameraIcon from '@mui/icons-material/ControlCamera';
import ExpandLessIcon from '@mui/icons-material/ExpandLess';
import ExpandMoreIcon from '@mui/icons-material/ExpandMore';
import SettingsEthernetIcon from '@mui/icons-material/SettingsEthernet';
import TravelExploreIcon from '@mui/icons-material/TravelExplore';
import TuneOutlinedIcon from '@mui/icons-material/TuneOutlined';
import VideocamOutlinedIcon from '@mui/icons-material/VideocamOutlined';
import { api } from '../../api/client';
import type {
  AudioTranscodeMode,
  BackupOverrideMode,
  BackupTarget,
  Camera,
  CameraCapabilities,
  CameraDeviceInfo,
  CameraMode,
  CameraProbeResult,
  CameraProtocol,
  CameraStreamInfo,
  CameraUpsertRequest,
  DiscoveredOnvifDevice,
  RTSPTransport,
  SnapshotOverrideMode,
  VideoTranscodeMode,
} from '../../api/types';
import { FormDialog } from '../../components/common/FormDialog';
import { SecretTextField } from '../../components/common/SecretTextField';
import { useI18n } from '../../i18n/context';
import type { TranslationKey } from '../../i18n/en';
import { bytesToGibString, errorMessage, gibStringToBytes } from '../../utils/format';
import { formatCameraMode, hasCameraControlCapabilities } from '../../utils/labels';
import { useQuery } from '../../utils/usePollingQuery';
import {
  AiDetectionFiltersBox,
  BackupPolicyBox,
  CameraOverridesFields,
} from './CameraOverridesFields';
import { DetectedStreamInfoBanner, TranscodingFieldsSection } from './StreamProcessingFields';

const CAMERA_MODES: CameraMode[] = ['continuous', 'event', 'watch_only', 'disabled'];

// Camera updates merge capability flags, so an empty object would keep the previous controls.
const NO_CAPABILITIES: CameraCapabilities = {
  ptz: false,
  presets: false,
  privacy_mode: false,
  led_control: false,
  night_vision: false,
  reboot: false,
  motion_events: false,
};

const CAPABILITY_BADGE_KEYS: { field: keyof CameraCapabilities; labelKey: TranslationKey }[] = [
  { field: 'ptz', labelKey: 'cameraForm.cap.ptz' },
  { field: 'presets', labelKey: 'cameraForm.cap.presets' },
  { field: 'privacy_mode', labelKey: 'cameraForm.cap.privacy' },
  { field: 'led_control', labelKey: 'cameraForm.cap.led' },
  { field: 'night_vision', labelKey: 'cameraForm.cap.nightVision' },
  { field: 'reboot', labelKey: 'cameraForm.cap.reboot' },
  { field: 'motion_events', labelKey: 'cameraForm.cap.motion' },
];

interface CameraFormDialogProps {
  open: boolean;
  camera: Camera | null;
  prefillDevice?: DiscoveredOnvifDevice | null;
  onClose: () => void;
  onSaved: (camera: Camera) => void;
}

interface FormState {
  protocol: CameraProtocol;
  name: string;
  slug: string;
  host: string;
  onvifPort: string;
  tapoPort: string;
  username: string;
  password: string;
  tapoPassword: string;
  mainStreamUrl: string;
  subStreamUrl: string;
  snapshotUrl: string;
  rtspTransport: RTSPTransport;
  mode: CameraMode;
  retentionDays: string;
  videoTranscode: VideoTranscodeMode;
  audioTranscode: AudioTranscodeMode;
  targetWidth: number;
  targetHeight: number;
  targetBitrateKbps: string;
  nativeEventsEnabled: boolean;
  aiDetectEnabled: boolean;
  backupEnabled: boolean;
  storagePath: string;
  maxStorageGib: string;
  backupMode: BackupOverrideMode;
  backupTargetIds: string[];
  eventSnapshotMode: SnapshotOverrideMode;
  eventSnapshotIntervalSec: string;
  aiMinConfidence: string;
  aiLabels: string[];
  streamInfo?: CameraStreamInfo;
  subStreamInfo?: CameraStreamInfo;
  onvifProfileMain: string;
  onvifProfileSub: string;
  capabilities?: Partial<CameraCapabilities>;
  deviceInfo?: Partial<CameraDeviceInfo>;
}

type FieldUpdater = <K extends keyof FormState>(field: K, value: FormState[K]) => void;

const BASE_DEFAULTS: FormState = {
  protocol: 'rtsp',
  name: '',
  slug: '',
  host: '',
  onvifPort: '80',
  tapoPort: '443',
  username: '',
  password: '',
  tapoPassword: '',
  mainStreamUrl: '',
  subStreamUrl: '',
  snapshotUrl: '',
  rtspTransport: 'tcp',
  mode: 'continuous',
  retentionDays: '0',
  videoTranscode: 'copy',
  audioTranscode: 'copy',
  targetWidth: 0,
  targetHeight: 0,
  targetBitrateKbps: '0',
  nativeEventsEnabled: true,
  aiDetectEnabled: false,
  backupEnabled: true,
  storagePath: '',
  maxStorageGib: '0',
  backupMode: 'inherit',
  backupTargetIds: [],
  eventSnapshotMode: 'inherit',
  eventSnapshotIntervalSec: '0',
  aiMinConfidence: '0',
  aiLabels: [],
  onvifProfileMain: '',
  onvifProfileSub: '',
};

function formStateFromCamera(camera: Camera): FormState {
  const resolvedBackupMode: BackupOverrideMode =
    camera.backup_mode ?? (camera.backup_enabled === false ? 'disabled' : 'inherit');
  const defaultOnvifPort = camera.protocol === 'tapo' ? 2020 : 80;
  return {
    protocol: camera.protocol,
    name: camera.name,
    slug: camera.slug,
    host: camera.host,
    onvifPort: String(camera.onvif_port || defaultOnvifPort),
    tapoPort: String(camera.tapo_port || 443),
    username: camera.username,
    password: '',
    tapoPassword: '',
    mainStreamUrl: '',
    subStreamUrl: '',
    snapshotUrl: camera.snapshot_url,
    rtspTransport: camera.rtsp_transport || 'tcp',
    mode: camera.mode,
    retentionDays: String(camera.retention_days ?? 0),
    videoTranscode: camera.video_transcode ?? 'copy',
    audioTranscode: camera.audio_transcode ?? 'copy',
    targetWidth: camera.target_width ?? 0,
    targetHeight: camera.target_height ?? 0,
    targetBitrateKbps: String(camera.target_bitrate_kbps ?? 0),
    nativeEventsEnabled: camera.native_events_enabled ?? true,
    aiDetectEnabled: camera.ai_detect_enabled ?? false,
    backupEnabled: resolvedBackupMode !== 'disabled',
    storagePath: camera.storage_path ?? '',
    maxStorageGib: bytesToGibString(camera.max_storage_bytes),
    backupMode: resolvedBackupMode,
    backupTargetIds: camera.backup_target_ids ?? [],
    eventSnapshotMode: camera.event_snapshot_mode ?? 'inherit',
    eventSnapshotIntervalSec: String(camera.event_snapshot_interval_sec ?? 0),
    aiMinConfidence: String(camera.ai_min_confidence ?? 0),
    aiLabels: camera.ai_labels ?? [],
    streamInfo: camera.stream_info,
    onvifProfileMain: camera.onvif_profile_main || '',
    onvifProfileSub: camera.onvif_profile_sub || '',
    capabilities: camera.capabilities,
    deviceInfo: camera.device_info,
  };
}

function initialFormState(
  camera: Camera | null,
  prefillDevice?: DiscoveredOnvifDevice | null,
): FormState {
  if (camera) return formStateFromCamera(camera);
  if (prefillDevice) {
    const isTapoPort = prefillDevice.port === 2020;
    return {
      ...BASE_DEFAULTS,
      protocol: isTapoPort ? 'tapo' : 'onvif',
      name: prefillDevice.name || prefillDevice.host,
      host: prefillDevice.host,
      onvifPort: String(prefillDevice.port || 80),
    };
  }
  return BASE_DEFAULTS;
}

function countCustomAdvancedFields(form: FormState, isEdit: boolean): number {
  const customStreamOverride =
    form.protocol !== 'rtsp' &&
    Boolean(form.mainStreamUrl.trim() || form.subStreamUrl.trim() || form.snapshotUrl.trim());
  const flags = [
    form.videoTranscode !== 'copy',
    form.audioTranscode !== 'copy',
    form.rtspTransport !== 'tcp',
    Boolean(form.storagePath.trim()),
    (Number.parseFloat(form.maxStorageGib) || 0) > 0,
    form.eventSnapshotMode !== 'inherit',
    (Number.parseInt(form.eventSnapshotIntervalSec, 10) || 0) > 0,
    !isEdit && Boolean(form.slug.trim()),
    form.protocol === 'tapo' && Boolean(form.onvifPort && form.onvifPort !== '2020'),
    form.protocol === 'tapo' && Boolean(form.tapoPort && form.tapoPort !== '443'),
    customStreamOverride,
  ];
  return flags.filter(Boolean).length;
}

function shouldAutoOpenAdvanced(camera: Camera | null): boolean {
  if (!camera) return false;
  const nonDefaultTapoPort =
    camera.protocol === 'tapo' &&
    Boolean(
      (camera.onvif_port && camera.onvif_port !== 2020) ||
      (camera.tapo_port && camera.tapo_port !== 443),
    );
  return (
    (camera.video_transcode ?? 'copy') !== 'copy' ||
    (camera.audio_transcode ?? 'copy') !== 'copy' ||
    Boolean(camera.storage_path?.trim()) ||
    (camera.max_storage_bytes ?? 0) > 0 ||
    (camera.event_snapshot_mode ?? 'inherit') !== 'inherit' ||
    (camera.rtsp_transport ?? 'tcp') !== 'tcp' ||
    nonDefaultTapoPort
  );
}

function probeSignature(form: FormState): string {
  return [
    form.protocol,
    form.host.trim(),
    form.onvifPort.trim(),
    form.tapoPort.trim(),
    form.username.trim(),
    form.password,
    form.tapoPassword,
    form.mainStreamUrl.trim(),
    form.subStreamUrl.trim(),
  ].join('|');
}

function initialProbedSignature(camera: Camera | null, initial: FormState): string | null {
  if (!camera) return null;
  const alreadyProbed =
    hasCameraControlCapabilities(camera) ||
    Boolean(camera.device_info?.model) ||
    Boolean(camera.stream_info?.video_codec);
  return alreadyProbed ? probeSignature(initial) : null;
}

function optionalString(raw: string, isEdit: boolean): string | undefined {
  const trimmed = raw.trim();
  if (trimmed) return trimmed;
  return isEdit ? '' : undefined;
}

function stripUrlUserinfo(raw: string): string {
  const schemeEnd = raw.indexOf('://');
  if (schemeEnd < 0) return raw;
  const rest = raw.slice(schemeEnd + 3);
  const authorityEnd = rest.search(/[/?#]/);
  const authority = authorityEnd < 0 ? rest : rest.slice(0, authorityEnd);
  const at = authority.lastIndexOf('@');
  return at < 0 ? raw : raw.slice(0, schemeEnd + 3) + rest.slice(at + 1);
}

function parseRtspAuthority(raw: string) {
  const empty = {
    host: '',
    username: '',
    password: '',
    isDefaultTapoMain: false,
    isDefaultTapoSub: false,
  };
  const trimmed = raw.trim();
  if (!trimmed) return empty;
  try {
    const parsed = new URL(trimmed);
    const username = decodeURIComponent(parsed.username || '');
    const rawPass = decodeURIComponent(parsed.password || '');
    const port = parsed.port || '554';
    return {
      host: parsed.hostname || '',
      username,
      password: rawPass === 'xxxxx' ? '' : rawPass,
      isDefaultTapoMain: port === '554' && parsed.pathname === '/stream1' && !parsed.search,
      isDefaultTapoSub: port === '554' && parsed.pathname === '/stream2' && !parsed.search,
    };
  } catch {
    return empty;
  }
}

function transitionFormProtocol(
  prev: FormState,
  next: CameraProtocol,
  camera: Camera | null,
): FormState {
  let nextOnvifPort = prev.onvifPort;
  if (next === 'tapo') {
    nextOnvifPort = '2020';
  } else if (prev.onvifPort === '2020') {
    nextOnvifPort = '80';
  }
  const saved = camera?.protocol === next ? camera : null;
  const parsedMain = parseRtspAuthority(prev.mainStreamUrl || camera?.main_stream_url || '');
  const parsedSub = parseRtspAuthority(prev.subStreamUrl);
  const inheritFromUrl = next !== 'rtsp';

  return {
    ...prev,
    protocol: next,
    host: prev.host.trim() || (inheritFromUrl ? parsedMain.host : '') || prev.host,
    username: prev.username.trim() || (inheritFromUrl ? parsedMain.username : '') || prev.username,
    password: prev.password || (inheritFromUrl ? parsedMain.password : '') || prev.password,
    mainStreamUrl: next === 'tapo' && parsedMain.isDefaultTapoMain ? '' : prev.mainStreamUrl,
    subStreamUrl: next === 'tapo' && parsedSub.isDefaultTapoSub ? '' : prev.subStreamUrl,
    onvifPort: saved?.onvif_port ? String(saved.onvif_port) : nextOnvifPort,
    onvifProfileMain: saved?.onvif_profile_main ?? '',
    onvifProfileSub: saved?.onvif_profile_sub ?? '',
    capabilities: saved?.capabilities ?? NO_CAPABILITIES,
  };
}

function streamPlaceholder(savedUrl?: string, fallback?: string) {
  if (savedUrl) {
    return {
      placeholder: stripUrlUserinfo(savedUrl),
      slotProps: { inputLabel: { shrink: true } },
    };
  }
  return fallback ? { placeholder: fallback } : {};
}

function mergeProbedUrl(currentUrl: string, probedUrl: string, savedUrl?: string): string {
  const discovered = probedUrl?.trim();
  if (!discovered) return currentUrl;

  // Rediscovering the same stream must not replace saved or manually entered credentials.
  const address = stripUrlUserinfo(discovered);
  const existing = currentUrl.trim() || savedUrl;
  return existing && stripUrlUserinfo(existing) === address ? currentUrl : address;
}

function applyProbeResultToForm(
  prev: FormState,
  result: CameraProbeResult,
  camera: Camera | null,
): FormState {
  const urls =
    prev.protocol === 'rtsp'
      ? {}
      : {
          mainStreamUrl: mergeProbedUrl(
            prev.mainStreamUrl,
            result.main_stream_url,
            camera?.main_stream_url,
          ),
          subStreamUrl: mergeProbedUrl(
            prev.subStreamUrl,
            result.sub_stream_url,
            camera?.sub_stream_url,
          ),
          snapshotUrl: mergeProbedUrl(prev.snapshotUrl, result.snapshot_url),
        };
  return {
    ...prev,
    ...urls,
    onvifProfileMain: result.onvif_profile_main || prev.onvifProfileMain,
    onvifProfileSub: result.onvif_profile_sub || prev.onvifProfileSub,
    capabilities: result.capabilities,
    deviceInfo: result.device_info,
    streamInfo: result.main_stream_info ?? prev.streamInfo,
    subStreamInfo: result.sub_stream_info ?? prev.subStreamInfo,
    name: prev.name || result.device_info.model || prev.host,
  };
}

function controlConnection(form: FormState) {
  if (form.protocol === 'rtsp') return {};
  const onvif_port = Number.parseInt(form.onvifPort, 10) || undefined;
  if (form.protocol === 'onvif') return { onvif_port };
  return {
    onvif_port,
    tapo_port: Number.parseInt(form.tapoPort, 10) || undefined,
    tapo_password: form.tapoPassword || undefined,
  };
}

function buildPayload(
  form: FormState,
  isEdit: boolean,
): Omit<CameraUpsertRequest, 'main_stream_url'> {
  const isVideoTranscode = form.videoTranscode === 'h264';
  const parsedConfidence = Number.parseFloat(form.aiMinConfidence);
  const aiMinConfidence =
    Number.isFinite(parsedConfidence) && parsedConfidence > 0
      ? Math.min(0.99, Math.max(0.05, parsedConfidence))
      : 0;
  return {
    name: form.name.trim(),
    slug: form.slug.trim() || undefined,
    protocol: form.protocol,
    mode: form.mode,
    host: form.protocol === 'rtsp' ? undefined : optionalString(form.host, isEdit),
    ...controlConnection(form),
    sub_stream_url: form.subStreamUrl.trim() || undefined,
    snapshot_url: optionalString(form.snapshotUrl, isEdit),
    rtsp_transport: form.rtspTransport,
    username: optionalString(form.username, isEdit),
    password: form.password || undefined,
    onvif_profile_main: optionalString(form.onvifProfileMain, isEdit),
    onvif_profile_sub: optionalString(form.onvifProfileSub, isEdit),
    retention_days: Math.max(0, Number.parseInt(form.retentionDays, 10) || 0),
    video_transcode: form.videoTranscode,
    audio_transcode: form.audioTranscode,
    target_width: isVideoTranscode ? form.targetWidth : 0,
    target_height: isVideoTranscode ? form.targetHeight : 0,
    target_bitrate_kbps: isVideoTranscode
      ? Math.max(0, Number.parseInt(form.targetBitrateKbps, 10) || 0)
      : 0,
    native_events_enabled: form.nativeEventsEnabled,
    ai_detect_enabled: form.aiDetectEnabled,
    backup_enabled: form.backupMode !== 'disabled',
    storage_path: optionalString(form.storagePath, isEdit),
    max_storage_bytes: gibStringToBytes(form.maxStorageGib),
    backup_mode: form.backupMode,
    backup_target_ids: form.backupMode === 'custom' ? form.backupTargetIds : [],
    event_snapshot_mode: form.eventSnapshotMode,
    event_snapshot_interval_sec: Math.max(
      0,
      Number.parseInt(form.eventSnapshotIntervalSec, 10) || 0,
    ),
    ai_min_confidence: form.aiDetectEnabled ? aiMinConfidence : 0,
    ai_labels: form.aiDetectEnabled ? form.aiLabels : [],
    stream_info: form.streamInfo,
    capabilities: form.capabilities,
    device_info: form.deviceInfo,
  };
}

function ProtocolTabsSection({
  protocol,
  disabled,
  onChange,
}: {
  protocol: CameraProtocol;
  disabled: boolean;
  onChange: (next: CameraProtocol) => void;
}) {
  const { t } = useI18n();

  return (
    <Stack spacing={1.25}>
      <Box
        sx={(theme) => ({
          p: 0.5,
          borderRadius: 2.5,
          bgcolor: alpha(theme.palette.text.primary, 0.05),
          border: 1,
          borderColor: 'divider',
        })}
      >
        <Tabs
          value={protocol}
          variant="fullWidth"
          onChange={(_, next: CameraProtocol) => onChange(next)}
          sx={(theme) => ({
            minHeight: 40,
            '& .MuiTabs-indicator': { display: 'none' },
            '& .MuiTab-root': {
              minHeight: 38,
              py: 0.75,
              px: { xs: 0.75, sm: 1.5 },
              borderRadius: 2,
              fontSize: { xs: '0.78rem', sm: '0.875rem' },
              flexDirection: { xs: 'column', sm: 'row' },
              gap: { xs: 0.25, sm: 0 },
              whiteSpace: 'nowrap',
              transition: 'background-color 150ms ease, color 150ms ease',
              '& .MuiTab-iconWrapper': {
                mr: { xs: 0, sm: 0.625 },
                mb: 0,
              },
              '&.Mui-selected': {
                bgcolor: 'background.paper',
                color: 'primary.main',
                boxShadow:
                  theme.palette.mode === 'dark'
                    ? '0 2px 8px rgba(0, 0, 0, 0.35)'
                    : '0 1px 4px rgba(9, 30, 26, 0.08)',
              },
            },
          })}
        >
          <Tab
            value="rtsp"
            disabled={disabled}
            icon={<VideocamOutlinedIcon fontSize="small" />}
            iconPosition="start"
            label={t('cameraForm.tab.rtsp')}
          />
          <Tab
            value="onvif"
            disabled={disabled}
            icon={<SettingsEthernetIcon fontSize="small" />}
            iconPosition="start"
            label={t('cameraForm.tab.onvif')}
          />
          <Tab
            value="tapo"
            disabled={disabled}
            icon={<ControlCameraIcon fontSize="small" />}
            iconPosition="start"
            label={t('cameraForm.tab.tapo')}
          />
        </Tabs>
      </Box>

      <Typography
        variant="caption"
        color="text.secondary"
        sx={{ px: 0.5, lineHeight: 1.5, display: 'block' }}
      >
        {t(`cameraForm.tabDesc.${protocol}`)}
      </Typography>
    </Stack>
  );
}

function DeviceProbeActionBar({
  probing,
  canProbe,
  detectedLabel,
  capabilities,
  onProbe,
}: {
  probing: boolean;
  canProbe: boolean;
  detectedLabel: string;
  capabilities?: Partial<CameraCapabilities>;
  onProbe: () => void;
}) {
  const { t } = useI18n();
  const activeCaps = CAPABILITY_BADGE_KEYS.filter(({ field }) => Boolean(capabilities?.[field]));

  return (
    <Stack direction="row" spacing={1.25} alignItems="center" flexWrap="wrap" useFlexGap>
      <Button
        variant="outlined"
        size="small"
        startIcon={<TravelExploreIcon />}
        loading={probing}
        loadingPosition="start"
        disabled={!canProbe}
        onClick={onProbe}
      >
        {t('cameraForm.probeButton')}
      </Button>
      {detectedLabel && (
        <Chip
          size="small"
          color="success"
          variant="outlined"
          icon={<CheckCircleOutlineIcon fontSize="small" />}
          label={t('cameraForm.deviceDetected', { info: detectedLabel })}
        />
      )}
      {activeCaps.map(({ field, labelKey }) => (
        <Chip key={field} size="small" variant="outlined" color="primary" label={t(labelKey)} />
      ))}
    </Stack>
  );
}

function ConnectionSettingsSection({
  form,
  camera,
  isEdit,
  probing,
  canProbe,
  effectiveMainUrl,
  detectedLabel,
  updateField,
  onProbe,
}: {
  form: FormState;
  camera: Camera | null;
  isEdit: boolean;
  probing: boolean;
  canProbe: boolean;
  effectiveMainUrl?: string;
  detectedLabel: string;
  updateField: FieldUpdater;
  onProbe: () => void;
}) {
  const { t } = useI18n();
  const isRtsp = form.protocol === 'rtsp';
  const isTapo = form.protocol === 'tapo';

  const streamBanner = (
    <DetectedStreamInfoBanner
      streamInfo={form.streamInfo}
      subStreamInfo={form.subStreamInfo}
      videoTranscode={form.videoTranscode}
      audioTranscode={form.audioTranscode}
      onEnableAudioAac={() => updateField('audioTranscode', 'aac')}
      onEnableVideoH264={() => updateField('videoTranscode', 'h264')}
    />
  );

  return (
    <Stack spacing={2} sx={{ p: 2, border: 1, borderColor: 'divider', borderRadius: 2 }}>
      <Typography variant="subtitle2">{t('cameraForm.connectionTitle')}</Typography>

      {isRtsp ? (
        <>
          <Stack
            direction={{ xs: 'column', sm: 'row' }}
            spacing={1.5}
            alignItems={{ sm: 'flex-start' }}
          >
            <TextField
              size="small"
              label={t('cameraForm.mainStreamLabel')}
              {...streamPlaceholder(camera?.main_stream_url, t('cameraForm.mainStreamPlaceholder'))}
              value={form.mainStreamUrl}
              onChange={(e) => updateField('mainStreamUrl', e.target.value)}
              required={!camera?.main_stream_url}
              fullWidth
            />
            <Button
              variant="outlined"
              size="small"
              startIcon={<TravelExploreIcon />}
              loading={probing}
              loadingPosition="start"
              disabled={!canProbe}
              onClick={onProbe}
              sx={{ flexShrink: 0, minHeight: 40, px: 1.75 }}
            >
              {t('cameraForm.probeStreamButton')}
            </Button>
          </Stack>

          {streamBanner}

          <TextField
            size="small"
            label={t('cameraForm.subStreamLabel')}
            {...streamPlaceholder(camera?.sub_stream_url)}
            helperText={
              isEdit ? t('cameraForm.streamUrlKeepHelper') : t('cameraForm.subStreamHelper')
            }
            value={form.subStreamUrl}
            onChange={(e) => updateField('subStreamUrl', e.target.value)}
            fullWidth
          />

          <TextField
            size="small"
            label={t('cameraForm.snapshotUrlLabel')}
            value={form.snapshotUrl}
            onChange={(e) => updateField('snapshotUrl', e.target.value)}
            fullWidth
          />
        </>
      ) : (
        <>
          <Box
            sx={{
              display: 'grid',
              gap: 2,
              gridTemplateColumns: isTapo ? '1fr' : { xs: '1fr', sm: '2fr 1fr' },
            }}
          >
            <TextField
              size="small"
              label={isTapo ? t('cameraForm.tapoIpLabel') : t('cameraForm.hostLabel')}
              placeholder={t('cameraForm.hostPlaceholder')}
              value={form.host}
              onChange={(e) => updateField('host', e.target.value)}
              required={!effectiveMainUrl}
              fullWidth
            />
            {!isTapo && (
              <TextField
                size="small"
                type="number"
                label={t('cameraForm.onvifPortLabel')}
                value={form.onvifPort}
                onChange={(e) => updateField('onvifPort', e.target.value)}
                fullWidth
              />
            )}
          </Box>

          <Box>
            <Box
              sx={{
                display: 'grid',
                gap: 2,
                gridTemplateColumns: { xs: '1fr', sm: 'repeat(2, minmax(0, 1fr))' },
              }}
            >
              <TextField
                size="small"
                label={t('cameraForm.usernameLabel')}
                value={form.username}
                onChange={(e) => updateField('username', e.target.value)}
                fullWidth
              />
              <SecretTextField
                size="small"
                label={t('cameraForm.passwordLabel')}
                keepExisting={isEdit && Boolean(camera?.has_password)}
                keepExistingHelper={t('cameraForm.passwordKeepHelper')}
                value={form.password}
                onChange={(e) => updateField('password', e.target.value)}
                fullWidth
              />
            </Box>
            {isTapo && (
              <Typography
                variant="caption"
                color="text.secondary"
                display="block"
                sx={{ mt: 0.75, px: 0.25 }}
              >
                {t('cameraForm.tapoLocalAccountHelper')}
              </Typography>
            )}
          </Box>

          {isTapo && (
            <SecretTextField
              size="small"
              label={t('cameraForm.tapoPasswordLabel')}
              keepExisting={isEdit && Boolean(camera?.has_tapo_password)}
              keepExistingHelper={t('cameraForm.passwordKeepHelper')}
              helperText={t('cameraForm.tapoPasswordHelper')}
              value={form.tapoPassword}
              onChange={(e) => updateField('tapoPassword', e.target.value)}
              fullWidth
            />
          )}

          <DeviceProbeActionBar
            probing={probing}
            canProbe={canProbe}
            detectedLabel={detectedLabel}
            capabilities={form.capabilities}
            onProbe={onProbe}
          />

          {streamBanner}
        </>
      )}
    </Stack>
  );
}

function FeatureSwitchRow({
  label,
  description,
  checked,
  onChange,
}: {
  label: string;
  description: string;
  checked: boolean;
  onChange: (checked: boolean) => void;
}) {
  return (
    <Box
      component="label"
      sx={{
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'space-between',
        gap: 2,
        py: 0.75,
        cursor: 'pointer',
      }}
    >
      <Box sx={{ minWidth: 0 }}>
        <Typography variant="body2" fontWeight={600}>
          {label}
        </Typography>
        <Typography variant="caption" color="text.secondary" display="block">
          {description}
        </Typography>
      </Box>
      <Switch
        size="small"
        checked={checked}
        onChange={(_, next) => onChange(next)}
        slotProps={{ input: { 'aria-label': label } }}
      />
    </Box>
  );
}

function RecordingFeaturesSection({
  form,
  backupTargets,
  updateField,
  onToggleBackupEnabled,
  onBackupModeChange,
  onToggleBackupTarget,
}: {
  form: FormState;
  backupTargets: BackupTarget[];
  updateField: FieldUpdater;
  onToggleBackupEnabled: (enabled: boolean) => void;
  onBackupModeChange: (mode: BackupOverrideMode) => void;
  onToggleBackupTarget: (targetId: string) => void;
}) {
  const { t } = useI18n();
  const showBackupPolicy =
    form.backupEnabled && (backupTargets.length > 0 || form.backupMode === 'custom');

  return (
    <Stack spacing={2} sx={{ p: 2, border: 1, borderColor: 'divider', borderRadius: 2 }}>
      <Typography variant="subtitle2">{t('cameraForm.recordingSectionTitle')}</Typography>

      <Box
        sx={{
          display: 'grid',
          gap: 2,
          gridTemplateColumns: { xs: '1fr', sm: 'repeat(2, minmax(0, 1fr))' },
          alignItems: 'start',
        }}
      >
        <FormControl size="small" fullWidth>
          <InputLabel id="cam-mode-label">{t('cameraForm.modeLabel')}</InputLabel>
          <Select
            labelId="cam-mode-label"
            label={t('cameraForm.modeLabel')}
            value={form.mode}
            onChange={(e) => updateField('mode', e.target.value as CameraMode)}
          >
            {CAMERA_MODES.map((m) => (
              <MenuItem key={m} value={m}>
                {formatCameraMode(t, m)}
              </MenuItem>
            ))}
          </Select>
        </FormControl>

        <TextField
          size="small"
          type="number"
          label={t('cameraForm.retentionLabel')}
          helperText={t('cameraForm.retentionHelper')}
          value={form.retentionDays}
          onChange={(e) => updateField('retentionDays', e.target.value)}
          slotProps={{ htmlInput: { min: 0 } }}
          fullWidth
        />
      </Box>

      <Divider />

      <Stack spacing={1} divider={<Divider flexItem sx={{ opacity: 0.6 }} />}>
        {form.protocol !== 'rtsp' && (
          <FeatureSwitchRow
            label={t('cameraForm.nativeEventsLabel')}
            description={t('cameraForm.nativeEventsDesc')}
            checked={form.nativeEventsEnabled}
            onChange={(enabled) => updateField('nativeEventsEnabled', enabled)}
          />
        )}

        <Stack spacing={1.25}>
          <FeatureSwitchRow
            label={t('cameraForm.aiDetectLabel')}
            description={t('cameraForm.aiDetectDesc')}
            checked={form.aiDetectEnabled}
            onChange={(enabled) => updateField('aiDetectEnabled', enabled)}
          />
          {form.aiDetectEnabled && (
            <AiDetectionFiltersBox
              aiMinConfidence={form.aiMinConfidence}
              aiLabels={form.aiLabels}
              onAiMinConfidenceChange={(val) => updateField('aiMinConfidence', val)}
              onAiLabelsChange={(val) => updateField('aiLabels', val)}
            />
          )}
        </Stack>

        <Stack spacing={1.25}>
          <FeatureSwitchRow
            label={t('cameraForm.backupEnabledLabel')}
            description={t('cameraForm.backupEnabledDesc')}
            checked={form.backupEnabled}
            onChange={onToggleBackupEnabled}
          />
          {showBackupPolicy && (
            <BackupPolicyBox
              backupMode={form.backupMode}
              backupTargetIds={form.backupTargetIds}
              backupTargets={backupTargets}
              onBackupModeChange={onBackupModeChange}
              onToggleBackupTarget={onToggleBackupTarget}
            />
          )}
        </Stack>
      </Stack>
    </Stack>
  );
}

function AdvancedSettingsDisclosure({
  open,
  form,
  camera,
  isEdit,
  customCount,
  onToggle,
  updateField,
  onTargetWidthChange,
}: {
  open: boolean;
  form: FormState;
  camera: Camera | null;
  isEdit: boolean;
  customCount: number;
  onToggle: () => void;
  updateField: FieldUpdater;
  onTargetWidthChange: (width: number) => void;
}) {
  const { t } = useI18n();
  const showStreamOverrides = form.protocol !== 'rtsp';

  return (
    <Box sx={{ border: 1, borderColor: 'divider', borderRadius: 2, overflow: 'hidden' }}>
      <ButtonBase
        data-testid="camera-advanced-toggle"
        aria-expanded={open}
        onClick={onToggle}
        sx={{
          width: '100%',
          px: 2,
          py: 1.5,
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          textAlign: 'left',
          '&:hover': { bgcolor: 'action.hover' },
        }}
      >
        <Stack direction="row" spacing={1.25} alignItems="center" sx={{ minWidth: 0 }}>
          <TuneOutlinedIcon fontSize="small" color="action" />
          <Box sx={{ minWidth: 0 }}>
            <Stack direction="row" spacing={1} alignItems="center" flexWrap="wrap" useFlexGap>
              <Typography variant="subtitle2">{t('cameraForm.advancedTitle')}</Typography>
              {customCount > 0 && (
                <Chip
                  size="small"
                  color="primary"
                  variant="outlined"
                  label={t('cameraForm.advancedActiveCount', { count: customCount })}
                />
              )}
            </Stack>
            <Typography variant="caption" color="text.secondary" display="block">
              {t('cameraForm.advancedSubtitle')}
            </Typography>
          </Box>
        </Stack>
        {open ? (
          <ExpandLessIcon fontSize="small" color="action" />
        ) : (
          <ExpandMoreIcon fontSize="small" color="action" />
        )}
      </ButtonBase>

      <Collapse in={open} unmountOnExit>
        <Divider />
        <Stack spacing={2.5} sx={{ p: 2 }}>
          <Stack spacing={1.75}>
            <Typography variant="caption" color="text.secondary" fontWeight={700}>
              {t('cameraForm.connectionOverridesTitle')}
            </Typography>

            {form.protocol === 'tapo' && (
              <Box
                sx={{
                  display: 'grid',
                  gap: 2,
                  gridTemplateColumns: { xs: '1fr', sm: 'repeat(2, minmax(0, 1fr))' },
                }}
              >
                <TextField
                  size="small"
                  type="number"
                  label={t('cameraForm.onvifPortLabel')}
                  value={form.onvifPort}
                  onChange={(e) => updateField('onvifPort', e.target.value)}
                  fullWidth
                />
                <TextField
                  size="small"
                  type="number"
                  label={t('cameraForm.tapoPortLabel')}
                  value={form.tapoPort}
                  onChange={(e) => updateField('tapoPort', e.target.value)}
                  fullWidth
                />
              </Box>
            )}

            {showStreamOverrides && (
              <>
                <Typography variant="caption" color="text.secondary">
                  {t('cameraForm.customStreamsHint')}
                </Typography>
                <TextField
                  size="small"
                  label={t('cameraForm.mainStreamLabel')}
                  {...streamPlaceholder(camera?.main_stream_url)}
                  value={form.mainStreamUrl}
                  onChange={(e) => updateField('mainStreamUrl', e.target.value)}
                  fullWidth
                />
                <TextField
                  size="small"
                  label={t('cameraForm.subStreamLabel')}
                  {...streamPlaceholder(camera?.sub_stream_url)}
                  helperText={isEdit ? t('cameraForm.streamUrlKeepHelper') : undefined}
                  value={form.subStreamUrl}
                  onChange={(e) => updateField('subStreamUrl', e.target.value)}
                  fullWidth
                />
                <TextField
                  size="small"
                  label={t('cameraForm.snapshotUrlLabel')}
                  value={form.snapshotUrl}
                  onChange={(e) => updateField('snapshotUrl', e.target.value)}
                  fullWidth
                />
              </>
            )}

            <Box
              sx={{
                display: 'grid',
                gap: 2,
                gridTemplateColumns: { xs: '1fr', sm: '1.5fr 1fr' },
                alignItems: 'start',
              }}
            >
              <TextField
                size="small"
                label={t('cameraForm.slugLabel')}
                helperText={t('cameraForm.slugHelper')}
                value={form.slug}
                onChange={(e) => updateField('slug', e.target.value)}
                fullWidth
              />
              <FormControl size="small" fullWidth>
                <InputLabel id="cam-transport-label">{t('cameraForm.transportLabel')}</InputLabel>
                <Select
                  labelId="cam-transport-label"
                  label={t('cameraForm.transportLabel')}
                  value={form.rtspTransport}
                  onChange={(e) => updateField('rtspTransport', e.target.value as RTSPTransport)}
                >
                  <MenuItem value="tcp">{t('cameraForm.transport.tcp')}</MenuItem>
                  <MenuItem value="udp">{t('cameraForm.transport.udp')}</MenuItem>
                </Select>
              </FormControl>
            </Box>
          </Stack>

          <Divider />

          <TranscodingFieldsSection
            videoTranscode={form.videoTranscode}
            audioTranscode={form.audioTranscode}
            targetWidth={form.targetWidth}
            targetBitrateKbps={form.targetBitrateKbps}
            onVideoTranscodeChange={(mode) => updateField('videoTranscode', mode)}
            onAudioTranscodeChange={(mode) => updateField('audioTranscode', mode)}
            onTargetWidthChange={onTargetWidthChange}
            onTargetBitrateChange={(kbps) => updateField('targetBitrateKbps', kbps)}
          />

          <Divider />

          <CameraOverridesFields
            storagePath={form.storagePath}
            maxStorageGib={form.maxStorageGib}
            eventSnapshotMode={form.eventSnapshotMode}
            eventSnapshotIntervalSec={form.eventSnapshotIntervalSec}
            onStoragePathChange={(val) => updateField('storagePath', val)}
            onMaxStorageGibChange={(val) => updateField('maxStorageGib', val)}
            onEventSnapshotModeChange={(mode) => updateField('eventSnapshotMode', mode)}
            onEventSnapshotIntervalChange={(val) => updateField('eventSnapshotIntervalSec', val)}
          />
        </Stack>
      </Collapse>
    </Box>
  );
}

export function CameraFormDialog({
  open,
  camera,
  prefillDevice,
  onClose,
  onSaved,
}: CameraFormDialogProps) {
  const { t } = useI18n();
  const isEdit = Boolean(camera);
  const [form, setForm] = useState<FormState>(() => initialFormState(camera, prefillDevice));
  const [advancedOpen, setAdvancedOpen] = useState<boolean>(() => shouldAutoOpenAdvanced(camera));
  const [probedSig, setProbedSig] = useState<string | null>(() =>
    initialProbedSignature(camera, initialFormState(camera, prefillDevice)),
  );
  const [probing, setProbing] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [autoProbingOnSave, setAutoProbingOnSave] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [probeInfo, setProbeInfo] = useState<string | null>(null);
  const [probeWarnings, setProbeWarnings] = useState<string[]>([]);

  const fetchTargets = useCallback(
    async (signal: AbortSignal): Promise<BackupTarget[]> => {
      if (!open) return [];
      try {
        const res = await api.listBackupTargets(signal);
        return res.targets ?? [];
      } catch {
        return [];
      }
    },
    [open],
  );
  const { data: fetchedTargets } = useQuery(fetchTargets);
  const backupTargets = fetchedTargets ?? [];

  const cameraId = camera?.id ?? null;

  useEffect(() => {
    if (!open) return;
    const initial = initialFormState(camera, prefillDevice);
    setForm(initial);
    setAdvancedOpen(shouldAutoOpenAdvanced(camera));
    setProbedSig(initialProbedSignature(camera, initial));
    setError(null);
    setProbeInfo(null);
    setProbeWarnings([]);
    // Re-initialize only when the dialog opens, switches camera ID, or receives a new discovered device.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, cameraId, prefillDevice]);

  const updateField: FieldUpdater = (field, value) => {
    setForm((prev) => ({ ...prev, [field]: value }));
  };

  const handleProtocolChange = (next: CameraProtocol) => {
    setError(null);
    setProbeInfo(null);
    setProbeWarnings([]);
    setProbedSig(null);
    setForm((prev) => transitionFormProtocol(prev, next, camera));
  };

  const showDeviceFields = form.protocol !== 'rtsp';
  const effectiveMainUrl = form.mainStreamUrl.trim() || camera?.main_stream_url;
  const canSubmit = Boolean(
    form.name.trim() &&
    (showDeviceFields ? form.host.trim() || effectiveMainUrl : effectiveMainUrl),
  );
  const canProbe = Boolean(showDeviceFields ? form.host.trim() : effectiveMainUrl);

  const runProbeRequest = (state: FormState): Promise<CameraProbeResult> =>
    api.probeCamera({
      camera_id: camera?.id,
      protocol: state.protocol,
      host: state.protocol !== 'rtsp' ? state.host.trim() : '',
      ...controlConnection(state),
      username: state.username.trim() || undefined,
      password: state.password || undefined,
      main_stream_url: state.mainStreamUrl.trim() || camera?.main_stream_url || undefined,
      sub_stream_url: state.subStreamUrl.trim() || camera?.sub_stream_url || undefined,
    });

  const handleProbe = async () => {
    if (!canProbe) return;
    setProbing(true);
    setError(null);
    setProbeInfo(null);
    setProbeWarnings([]);
    try {
      const result = await runProbeRequest(form);
      const nextForm = applyProbeResultToForm(form, result, camera);
      setForm(nextForm);
      setProbedSig(probeSignature(nextForm));
      setProbeWarnings(result.warnings ?? []);
      const modelLabel = [result.device_info.manufacturer, result.device_info.model]
        .filter(Boolean)
        .join(' ');
      setProbeInfo(
        modelLabel
          ? t('cameraForm.probeSuccess', { model: modelLabel })
          : t('cameraForm.probeSuccessGeneric'),
      );
    } catch (err: unknown) {
      setError(errorMessage(err));
    } finally {
      setProbing(false);
    }
  };

  const maybeAutoProbeBeforeSave = async (): Promise<FormState | null> => {
    const needsAutoProbe =
      showDeviceFields && Boolean(form.host.trim()) && probedSig !== probeSignature(form);
    if (!needsAutoProbe) return form;

    setAutoProbingOnSave(true);
    try {
      const probeRes = await runProbeRequest(form);
      const merged = applyProbeResultToForm(form, probeRes, camera);
      setForm(merged);
      setProbedSig(probeSignature(merged));
      return merged;
    } catch (probeErr: unknown) {
      const hasFallbackStream = form.protocol === 'tapo' || Boolean(effectiveMainUrl);
      if (hasFallbackStream) return form;
      setError(errorMessage(probeErr));
      return null;
    } finally {
      setAutoProbingOnSave(false);
    }
  };

  const handleSubmit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (!canSubmit) return;
    setSubmitting(true);
    setError(null);
    try {
      const stateToSave = await maybeAutoProbeBeforeSave();
      if (!stateToSave) return;

      const payload = buildPayload(stateToSave, isEdit);
      const finalMainUrl = stateToSave.mainStreamUrl.trim();
      const saved = camera
        ? await api.updateCamera(camera.id, {
            ...payload,
            main_stream_url: finalMainUrl || undefined,
          })
        : await api.createCamera({ ...payload, main_stream_url: finalMainUrl });
      onSaved(saved);
      onClose();
    } catch (err: unknown) {
      setError(errorMessage(err));
    } finally {
      setAutoProbingOnSave(false);
      setSubmitting(false);
    }
  };

  const detectedLabel = [form.deviceInfo?.manufacturer, form.deviceInfo?.model]
    .filter(Boolean)
    .join(' ');
  const baseSubmitLabel = isEdit ? t('common.save') : t('cameraForm.createSubmit');
  const submitButtonLabel = autoProbingOnSave ? t('cameraForm.probingOnSave') : baseSubmitLabel;

  return (
    <FormDialog
      open={open}
      title={isEdit ? t('cameraForm.editTitle') : t('cameraForm.createTitle')}
      subtitle={isEdit ? t('cameraForm.editSubtitle') : t('cameraForm.createSubtitle')}
      maxWidth="md"
      submitting={submitting}
      submitLabel={submitButtonLabel}
      submitDisabled={!canSubmit}
      error={error}
      onClearError={() => setError(null)}
      onClose={onClose}
      onSubmit={(e) => void handleSubmit(e)}
    >
      <ProtocolTabsSection
        protocol={form.protocol}
        disabled={probing || submitting}
        onChange={handleProtocolChange}
      />

      {probeInfo && <Alert severity="success">{probeInfo}</Alert>}
      {probeWarnings.length > 0 && (
        <Alert severity="warning">
          <Stack spacing={0.5}>
            {probeWarnings.map((warning, idx) => (
              <Typography key={`warn-${idx}`} variant="body2">
                {warning}
              </Typography>
            ))}
          </Stack>
        </Alert>
      )}

      <TextField
        size="small"
        label={t('cameraForm.nameLabel')}
        placeholder={t('cameraForm.namePlaceholder')}
        value={form.name}
        onChange={(e) => updateField('name', e.target.value)}
        required
        fullWidth
      />

      <ConnectionSettingsSection
        form={form}
        camera={camera}
        isEdit={isEdit}
        probing={probing}
        canProbe={canProbe}
        effectiveMainUrl={effectiveMainUrl}
        detectedLabel={detectedLabel}
        updateField={updateField}
        onProbe={() => void handleProbe()}
      />

      <RecordingFeaturesSection
        form={form}
        backupTargets={backupTargets}
        updateField={updateField}
        onToggleBackupEnabled={(enabled) =>
          setForm((prev) => {
            let nextMode: BackupOverrideMode = 'disabled';
            if (enabled) {
              nextMode = prev.backupMode === 'disabled' ? 'inherit' : prev.backupMode;
            }
            return { ...prev, backupEnabled: enabled, backupMode: nextMode };
          })
        }
        onBackupModeChange={(mode) =>
          setForm((prev) => ({
            ...prev,
            backupMode: mode,
            backupEnabled: mode !== 'disabled',
          }))
        }
        onToggleBackupTarget={(targetId) =>
          setForm((prev) => ({
            ...prev,
            backupTargetIds: prev.backupTargetIds.includes(targetId)
              ? prev.backupTargetIds.filter((id) => id !== targetId)
              : [...prev.backupTargetIds, targetId],
          }))
        }
      />

      <AdvancedSettingsDisclosure
        open={advancedOpen}
        form={form}
        camera={camera}
        isEdit={isEdit}
        customCount={countCustomAdvancedFields(form, isEdit)}
        onToggle={() => setAdvancedOpen((prev) => !prev)}
        updateField={updateField}
        onTargetWidthChange={(width) =>
          setForm((prev) => ({ ...prev, targetWidth: width, targetHeight: 0 }))
        }
      />
    </FormDialog>
  );
}
