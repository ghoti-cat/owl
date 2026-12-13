import { useCallback, useEffect, useState, type FormEvent } from 'react';
import Alert from '@mui/material/Alert';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import FormControl from '@mui/material/FormControl';
import InputLabel from '@mui/material/InputLabel';
import MenuItem from '@mui/material/MenuItem';
import Select from '@mui/material/Select';
import Stack from '@mui/material/Stack';
import Tab from '@mui/material/Tab';
import Tabs from '@mui/material/Tabs';
import TextField from '@mui/material/TextField';
import Typography from '@mui/material/Typography';
import TravelExploreIcon from '@mui/icons-material/TravelExplore';
import { api } from '../../api/client';
import type {
  AudioTranscodeMode,
  BackupOverrideMode,
  BackupTarget,
  Camera,
  CameraCapabilities,
  CameraDeviceInfo,
  CameraMode,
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
import { bytesToGibString, errorMessage, gibStringToBytes } from '../../utils/format';
import { formatCameraMode } from '../../utils/labels';
import { useQuery } from '../../utils/usePollingQuery';
import { CameraOverridesFields } from './CameraOverridesFields';
import { DetectedStreamInfoBanner, StreamProcessingSection } from './StreamProcessingFields';

const CAMERA_MODES: CameraMode[] = ['continuous', 'event', 'watch_only', 'disabled'];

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

function initialFormState(
  camera: Camera | null,
  prefillDevice?: DiscoveredOnvifDevice | null,
): FormState {
  if (camera) {
    const resolvedBackupMode: BackupOverrideMode =
      camera.backup_mode ?? (camera.backup_enabled === false ? 'disabled' : 'inherit');
    return {
      protocol: camera.protocol,
      name: camera.name,
      slug: camera.slug,
      host: camera.host,
      onvifPort: String(camera.onvif_port || (camera.protocol === 'tapo' ? 2020 : 80)),
      tapoPort: String(camera.tapo_port || 443),
      username: camera.username,
      password: '',
      tapoPassword: '',
      mainStreamUrl: camera.main_stream_url,
      subStreamUrl: camera.sub_stream_url,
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
  const baseDefaults: FormState = {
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
  if (prefillDevice) {
    const isTapoPort = prefillDevice.port === 2020;
    return {
      ...baseDefaults,
      protocol: isTapoPort ? 'tapo' : 'onvif',
      name: prefillDevice.name || prefillDevice.host,
      host: prefillDevice.host,
      onvifPort: String(prefillDevice.port || 80),
    };
  }
  return baseDefaults;
}

function optionalString(raw: string, isEdit: boolean): string | undefined {
  const trimmed = raw.trim();
  if (trimmed) return trimmed;
  return isEdit ? '' : undefined;
}

function parseUrlSafe(raw: string): URL | null {
  try {
    return new URL(raw);
  } catch {
    return null;
  }
}

function splitMalformedAuthority(raw: string): {
  prefix: string;
  userInfo: string;
  hostPort: string;
  suffix: string;
} | null {
  const schemeIdx = raw.indexOf('://');
  if (schemeIdx < 0) return null;
  const rest = raw.slice(schemeIdx + 3);
  const endIdx = rest.search(/[/?#]/);
  const authority = endIdx >= 0 ? rest.slice(0, endIdx) : rest;
  const suffix = endIdx >= 0 ? rest.slice(endIdx) : '';
  const atIdx = authority.lastIndexOf('@');
  if (atIdx < 0) return null;
  return {
    prefix: raw.slice(0, schemeIdx + 3),
    userInfo: authority.slice(0, atIdx),
    hostPort: authority.slice(atIdx + 1),
    suffix,
  };
}

function stripUrlUserinfo(raw: string): string {
  const parsed = parseUrlSafe(raw);
  if (parsed) {
    parsed.username = '';
    parsed.password = '';
    return parsed.toString();
  }
  const parts = splitMalformedAuthority(raw);
  if (!parts) return raw;
  return `${parts.prefix}${parts.hostPort}${parts.suffix}`;
}

function isMaskedCounterpart(currentUrl: string, probedUrl: string): boolean {
  const cur = parseUrlSafe(currentUrl);
  const probed = parseUrlSafe(probedUrl);
  if (!cur || !probed) return false;
  if (!cur.password || cur.password === 'xxxxx') return false;
  if (probed.password !== 'xxxxx') return false;
  return (
    cur.protocol === probed.protocol &&
    cur.username === probed.username &&
    cur.host === probed.host &&
    cur.pathname === probed.pathname &&
    cur.search === probed.search &&
    cur.hash === probed.hash
  );
}

function hasMaskedPassword(raw: string): boolean {
  const parsed = parseUrlSafe(raw);
  if (parsed) return parsed.password === 'xxxxx';
  const parts = splitMalformedAuthority(raw);
  return Boolean(parts?.userInfo.endsWith(':xxxxx'));
}

function mergeProbedUrl(
  currentUrl: string,
  probedUrl?: string,
  options?: { protocol?: CameraProtocol; stripMaskedCredentials?: boolean },
): string {
  const trimmedProbed = probedUrl?.trim() ?? '';
  if (!trimmedProbed) return currentUrl;

  const trimmedCurrent = currentUrl.trim();
  if (options?.protocol === 'rtsp') {
    return trimmedCurrent ? currentUrl : trimmedProbed;
  }

  if (trimmedCurrent && isMaskedCounterpart(trimmedCurrent, trimmedProbed)) {
    return currentUrl;
  }

  if (hasMaskedPassword(trimmedProbed) && options?.stripMaskedCredentials) {
    return stripUrlUserinfo(trimmedProbed);
  }

  return trimmedProbed;
}

function buildPayload(form: FormState, isEdit: boolean): CameraUpsertRequest {
  const isVideoTranscode = form.videoTranscode === 'h264';
  const parsedConfidence = Number.parseFloat(form.aiMinConfidence);
  const aiMinConfidence =
    Number.isFinite(parsedConfidence) && parsedConfidence > 0
      ? Math.min(0.99, Math.max(0.05, parsedConfidence))
      : 0;
  const payload: CameraUpsertRequest = {
    name: form.name.trim(),
    slug: form.slug.trim() || undefined,
    protocol: form.protocol,
    mode: form.mode,
    host: optionalString(form.host, isEdit),
    onvif_port: Number.parseInt(form.onvifPort, 10) || undefined,
    tapo_port: Number.parseInt(form.tapoPort, 10) || undefined,
    main_stream_url: form.mainStreamUrl.trim(),
    sub_stream_url: optionalString(form.subStreamUrl, isEdit),
    snapshot_url: optionalString(form.snapshotUrl, isEdit),
    rtsp_transport: form.rtspTransport,
    username: optionalString(form.username, isEdit),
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
  if (form.password || !isEdit) {
    payload.password = form.password || undefined;
  }
  if (form.tapoPassword || !isEdit) {
    payload.tapo_password = form.tapoPassword || undefined;
  }
  return payload;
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
  const [probing, setProbing] = useState(false);
  const [submitting, setSubmitting] = useState(false);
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

  useEffect(() => {
    if (!open) return;
    setForm(initialFormState(camera, prefillDevice));
    setError(null);
    setProbeInfo(null);
    setProbeWarnings([]);
  }, [open, camera, prefillDevice]);

  const updateField = <K extends keyof FormState>(field: K, value: FormState[K]) => {
    setForm((prev) => ({ ...prev, [field]: value }));
  };

  const handleProtocolChange = (next: CameraProtocol) => {
    setForm((prev) => {
      let nextOnvifPort = prev.onvifPort;
      if (next === 'tapo') {
        nextOnvifPort = '2020';
      } else if (prev.onvifPort === '2020') {
        nextOnvifPort = '80';
      }
      return { ...prev, protocol: next, onvifPort: nextOnvifPort };
    });
  };

  const handleProbe = async () => {
    const canProbeDevice = form.protocol !== 'rtsp' && Boolean(form.host.trim());
    const canProbeRtsp = form.protocol === 'rtsp' && Boolean(form.mainStreamUrl.trim());
    if (!canProbeDevice && !canProbeRtsp) return;
    setProbing(true);
    setError(null);
    setProbeInfo(null);
    setProbeWarnings([]);
    try {
      const result = await api.probeCamera({
        camera_id: camera?.id,
        protocol: form.protocol,
        host: form.host.trim(),
        onvif_port: Number.parseInt(form.onvifPort, 10) || undefined,
        tapo_port: Number.parseInt(form.tapoPort, 10) || undefined,
        username: form.username.trim() || undefined,
        password: form.password || undefined,
        tapo_password: form.tapoPassword || undefined,
        main_stream_url: form.mainStreamUrl.trim() || undefined,
        sub_stream_url: form.subStreamUrl.trim() || undefined,
      });
      setForm((prev) => {
        const mergeOpts = {
          protocol: prev.protocol,
          stripMaskedCredentials:
            prev.protocol !== 'rtsp' &&
            Boolean(prev.username.trim() || prev.password || (isEdit && camera?.has_password)),
        };
        return {
          ...prev,
          mainStreamUrl: mergeProbedUrl(prev.mainStreamUrl, result.main_stream_url, mergeOpts),
          subStreamUrl: mergeProbedUrl(prev.subStreamUrl, result.sub_stream_url, mergeOpts),
          snapshotUrl: mergeProbedUrl(prev.snapshotUrl, result.snapshot_url, mergeOpts),
          onvifProfileMain: result.onvif_profile_main || prev.onvifProfileMain,
          onvifProfileSub: result.onvif_profile_sub || prev.onvifProfileSub,
          capabilities: result.capabilities,
          deviceInfo: result.device_info,
          streamInfo: result.main_stream_info ?? prev.streamInfo,
          subStreamInfo: result.sub_stream_info ?? prev.subStreamInfo,
          name: prev.name || result.device_info.model || prev.host,
        };
      });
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

  const handleSubmit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (!form.name.trim() || !form.mainStreamUrl.trim()) return;
    setSubmitting(true);
    setError(null);
    try {
      const payload = buildPayload(form, isEdit);
      const saved = camera
        ? await api.updateCamera(camera.id, payload)
        : await api.createCamera(payload);
      onSaved(saved);
      onClose();
    } catch (err: unknown) {
      setError(errorMessage(err));
    } finally {
      setSubmitting(false);
    }
  };

  const showDeviceFields = form.protocol === 'onvif' || form.protocol === 'tapo';
  const detectedLabel = [form.deviceInfo?.manufacturer, form.deviceInfo?.model]
    .filter(Boolean)
    .join(' ');

  return (
    <FormDialog
      open={open}
      title={isEdit ? t('cameraForm.editTitle') : t('cameraForm.createTitle')}
      maxWidth="md"
      submitting={submitting}
      submitLabel={t('common.save')}
      submitDisabled={!form.name.trim() || !form.mainStreamUrl.trim()}
      error={error}
      onClose={onClose}
      onSubmit={(e) => void handleSubmit(e)}
    >
      <Tabs
        value={form.protocol}
        onChange={(_, next: CameraProtocol) => handleProtocolChange(next)}
        sx={{ borderBottom: 1, borderColor: 'divider' }}
      >
        <Tab value="rtsp" label={t('protocol.rtsp')} />
        <Tab value="onvif" label={t('protocol.onvif')} />
        <Tab value="tapo" label={t('protocol.tapo')} />
      </Tabs>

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

      <Box
        sx={{
          display: 'grid',
          gap: 2,
          gridTemplateColumns: { xs: '1fr', sm: 'repeat(2, minmax(0, 1fr))' },
        }}
      >
        <TextField
          size="small"
          label={t('cameraForm.nameLabel')}
          placeholder={t('cameraForm.namePlaceholder')}
          value={form.name}
          onChange={(e) => updateField('name', e.target.value)}
          required
          fullWidth
        />
        <TextField
          size="small"
          label={t('cameraForm.slugLabel')}
          helperText={t('cameraForm.slugHelper')}
          value={form.slug}
          onChange={(e) => updateField('slug', e.target.value)}
          fullWidth
        />
      </Box>

      {showDeviceFields && (
        <Stack spacing={2} sx={{ p: 2, border: 1, borderColor: 'divider', borderRadius: 1.5 }}>
          <Box
            sx={{
              display: 'grid',
              gap: 2,
              gridTemplateColumns: { xs: '1fr', sm: '2fr 1fr 1fr' },
            }}
          >
            <TextField
              size="small"
              label={t('cameraForm.hostLabel')}
              value={form.host}
              onChange={(e) => updateField('host', e.target.value)}
              fullWidth
            />
            <TextField
              size="small"
              type="number"
              label={t('cameraForm.onvifPortLabel')}
              value={form.onvifPort}
              onChange={(e) => updateField('onvifPort', e.target.value)}
              fullWidth
            />
            {form.protocol === 'tapo' && (
              <TextField
                size="small"
                type="number"
                label={t('cameraForm.tapoPortLabel')}
                value={form.tapoPort}
                onChange={(e) => updateField('tapoPort', e.target.value)}
                fullWidth
              />
            )}
          </Box>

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

          {form.protocol === 'tapo' && (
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

          <Stack direction="row" spacing={1.5} alignItems="center" flexWrap="wrap" useFlexGap>
            <Button
              variant="outlined"
              size="small"
              startIcon={<TravelExploreIcon />}
              loading={probing}
              loadingPosition="start"
              disabled={!form.host.trim()}
              onClick={() => void handleProbe()}
            >
              {t('cameraForm.probeButton')}
            </Button>
            {detectedLabel && (
              <Typography variant="caption" color="text.secondary">
                {t('cameraForm.deviceDetected', { info: detectedLabel })}
              </Typography>
            )}
          </Stack>
        </Stack>
      )}

      <Stack direction={{ xs: 'column', sm: 'row' }} spacing={1.5} alignItems={{ sm: 'center' }}>
        <TextField
          size="small"
          label={t('cameraForm.mainStreamLabel')}
          value={form.mainStreamUrl}
          onChange={(e) => updateField('mainStreamUrl', e.target.value)}
          required
          fullWidth
        />
        {!showDeviceFields && (
          <Button
            variant="outlined"
            size="small"
            startIcon={<TravelExploreIcon />}
            loading={probing}
            loadingPosition="start"
            disabled={!form.mainStreamUrl.trim()}
            onClick={() => void handleProbe()}
            sx={{ flexShrink: 0, whiteSpace: 'nowrap' }}
          >
            {t('cameraForm.probeStreamButton')}
          </Button>
        )}
      </Stack>

      <DetectedStreamInfoBanner
        streamInfo={form.streamInfo}
        subStreamInfo={form.subStreamInfo}
        videoTranscode={form.videoTranscode}
        audioTranscode={form.audioTranscode}
      />

      <TextField
        size="small"
        label={t('cameraForm.subStreamLabel')}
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

      <Box
        sx={{
          display: 'grid',
          gap: 2,
          gridTemplateColumns: { xs: '1fr', sm: 'repeat(3, minmax(0, 1fr))' },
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

        <TextField
          size="small"
          type="number"
          label={t('cameraForm.retentionLabel')}
          value={form.retentionDays}
          onChange={(e) => updateField('retentionDays', e.target.value)}
          slotProps={{ htmlInput: { min: 0 } }}
          fullWidth
        />
      </Box>

      <StreamProcessingSection
        videoTranscode={form.videoTranscode}
        audioTranscode={form.audioTranscode}
        targetWidth={form.targetWidth}
        targetBitrateKbps={form.targetBitrateKbps}
        nativeEventsEnabled={form.nativeEventsEnabled}
        aiDetectEnabled={form.aiDetectEnabled}
        backupEnabled={form.backupEnabled}
        onVideoTranscodeChange={(mode) => updateField('videoTranscode', mode)}
        onAudioTranscodeChange={(mode) => updateField('audioTranscode', mode)}
        onTargetWidthChange={(width) =>
          setForm((prev) => ({ ...prev, targetWidth: width, targetHeight: 0 }))
        }
        onTargetBitrateChange={(kbps) => updateField('targetBitrateKbps', kbps)}
        onNativeEventsChange={(enabled) => updateField('nativeEventsEnabled', enabled)}
        onAiDetectChange={(enabled) => updateField('aiDetectEnabled', enabled)}
        onBackupEnabledChange={(enabled) =>
          setForm((prev) => {
            let nextMode: BackupOverrideMode = 'disabled';
            if (enabled) {
              nextMode = prev.backupMode === 'disabled' ? 'inherit' : prev.backupMode;
            }
            return { ...prev, backupEnabled: enabled, backupMode: nextMode };
          })
        }
      />

      <CameraOverridesFields
        storagePath={form.storagePath}
        maxStorageGib={form.maxStorageGib}
        backupMode={form.backupMode}
        backupTargetIds={form.backupTargetIds}
        backupTargets={backupTargets}
        eventSnapshotMode={form.eventSnapshotMode}
        eventSnapshotIntervalSec={form.eventSnapshotIntervalSec}
        aiDetectEnabled={form.aiDetectEnabled}
        aiMinConfidence={form.aiMinConfidence}
        aiLabels={form.aiLabels}
        onStoragePathChange={(val) => updateField('storagePath', val)}
        onMaxStorageGibChange={(val) => updateField('maxStorageGib', val)}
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
        onEventSnapshotModeChange={(mode) => updateField('eventSnapshotMode', mode)}
        onEventSnapshotIntervalChange={(val) => updateField('eventSnapshotIntervalSec', val)}
        onAiMinConfidenceChange={(val) => updateField('aiMinConfidence', val)}
        onAiLabelsChange={(val) => updateField('aiLabels', val)}
      />
    </FormDialog>
  );
}
