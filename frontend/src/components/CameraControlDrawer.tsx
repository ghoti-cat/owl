import { useCallback, useEffect, useState } from 'react';
import { useTheme } from '@mui/material/styles';
import useMediaQuery from '@mui/material/useMediaQuery';
import Alert from '@mui/material/Alert';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Chip from '@mui/material/Chip';
import Divider from '@mui/material/Divider';
import Drawer from '@mui/material/Drawer';
import IconButton from '@mui/material/IconButton';
import Stack from '@mui/material/Stack';
import Switch from '@mui/material/Switch';
import TextField from '@mui/material/TextField';
import ToggleButton from '@mui/material/ToggleButton';
import ToggleButtonGroup from '@mui/material/ToggleButtonGroup';
import Tooltip from '@mui/material/Tooltip';
import Typography from '@mui/material/Typography';
import BookmarkAddOutlinedIcon from '@mui/icons-material/BookmarkAddOutlined';
import CloseIcon from '@mui/icons-material/Close';
import RadarIcon from '@mui/icons-material/Radar';
import RestartAltIcon from '@mui/icons-material/RestartAlt';
import SettingsOutlinedIcon from '@mui/icons-material/SettingsOutlined';
import { api } from '../api/client';
import type { Camera, CameraPreset, NightVisionMode } from '../api/types';
import { useAuth } from '../auth/context';
import { useI18n } from '../i18n/context';
import { errorMessage } from '../utils/format';
import { formatCameraProtocol, hasCameraControlCapabilities } from '../utils/labels';
import { renderWithCode } from '../utils/renderWithCode';
import { useConfirmAction } from '../utils/usePollingQuery';
import { ConfirmDialog } from './ConfirmDialog';
import { PtzDirectionPad } from './common/PtzDirectionPad';
import { useNotify } from './common/notificationContext';

interface CameraControlDrawerProps {
  camera: Camera | null;
  onClose: () => void;
  onChanged?: () => void;
  onEditCamera?: (cam: Camera) => void;
}

interface NoCapabilitiesPanelProps {
  camera: Camera;
  isAdmin: boolean;
  controlsDisabled: boolean;
  probing: boolean;
  onProbe: () => void;
  onEditCamera?: (cam: Camera) => void;
}

function NoCapabilitiesPanel({
  camera,
  isAdmin,
  controlsDisabled,
  probing,
  onProbe,
  onEditCamera,
}: NoCapabilitiesPanelProps) {
  const { t } = useI18n();

  if (camera.protocol === 'rtsp') {
    return (
      <Stack spacing={1.5}>
        <Alert severity="info">{t('control.rtspOnlyTip')}</Alert>
        {isAdmin && onEditCamera && (
          <Button
            variant="outlined"
            startIcon={<SettingsOutlinedIcon />}
            onClick={() => onEditCamera(camera)}
            sx={{ minHeight: 44 }}
          >
            {t('control.editCameraSettings')}
          </Button>
        )}
      </Stack>
    );
  }

  return (
    <Stack spacing={1.5}>
      <Alert severity="info">{t('control.noCapabilities')}</Alert>
      <Button
        variant="contained"
        loading={probing}
        disabled={controlsDisabled || probing}
        startIcon={<RadarIcon />}
        onClick={onProbe}
        sx={{ minHeight: 44 }}
      >
        {probing ? t('control.probingCapabilities') : t('control.probeCapabilities')}
      </Button>
      {isAdmin && onEditCamera && (
        <Button
          variant="outlined"
          startIcon={<SettingsOutlinedIcon />}
          onClick={() => onEditCamera(camera)}
          sx={{ minHeight: 40 }}
        >
          {t('control.editCameraSettings')}
        </Button>
      )}
    </Stack>
  );
}

interface PresetsSectionProps {
  presets: CameraPreset[];
  presetName: string;
  controlsDisabled: boolean;
  onPresetNameChange: (next: string) => void;
  onGotoPreset: (presetId: string) => void;
  onSavePreset: (name: string) => void;
}

function PresetsSection({
  presets,
  presetName,
  controlsDisabled,
  onPresetNameChange,
  onGotoPreset,
  onSavePreset,
}: PresetsSectionProps) {
  const { t } = useI18n();

  return (
    <Stack spacing={1.25} sx={{ p: 1.75, border: 1, borderColor: 'divider', borderRadius: 2 }}>
      <Typography variant="subtitle2">{t('control.presetsTitle')}</Typography>
      {presets.length === 0 ? (
        <Typography variant="caption" color="text.secondary" display="block">
          {t('control.presetsEmpty')}
        </Typography>
      ) : (
        <Stack direction="row" spacing={0.75} flexWrap="wrap" useFlexGap>
          {presets.map((preset) => (
            <Chip
              key={preset.id}
              label={preset.name || preset.id}
              variant="outlined"
              color="primary"
              disabled={controlsDisabled}
              onClick={() => onGotoPreset(preset.id)}
            />
          ))}
        </Stack>
      )}
      <Stack direction="row" spacing={1}>
        <TextField
          size="small"
          label={t('control.presetNameLabel')}
          value={presetName}
          onChange={(e) => onPresetNameChange(e.target.value)}
          disabled={controlsDisabled}
          fullWidth
        />
        <Button
          size="small"
          variant="outlined"
          startIcon={<BookmarkAddOutlinedIcon />}
          disabled={controlsDisabled || !presetName.trim()}
          onClick={() => onSavePreset(presetName.trim())}
          sx={{ flexShrink: 0 }}
        >
          {t('control.presetSave')}
        </Button>
      </Stack>
    </Stack>
  );
}

function ControlSwitchRow({
  label,
  description,
  checked,
  disabled,
  onChange,
}: {
  label: string;
  description: string;
  checked: boolean;
  disabled: boolean;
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
        py: 0.5,
        cursor: disabled ? 'default' : 'pointer',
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
        checked={checked}
        disabled={disabled}
        onChange={(_, next) => onChange(next)}
        slotProps={{ input: { 'aria-label': label } }}
      />
    </Box>
  );
}

interface DeviceControlsSectionProps {
  camera: Camera;
  privacy: boolean;
  ledEnabled: boolean;
  nightVision: NightVisionMode;
  controlsDisabled: boolean;
  onTogglePrivacy: (checked: boolean) => void;
  onToggleLed: (checked: boolean) => void;
  onChangeNightVision: (mode: NightVisionMode) => void;
  onRequestReboot: () => void;
}

function DeviceControlsSection({
  camera,
  privacy,
  ledEnabled,
  nightVision,
  controlsDisabled,
  onTogglePrivacy,
  onToggleLed,
  onChangeNightVision,
  onRequestReboot,
}: DeviceControlsSectionProps) {
  const { t } = useI18n();
  const caps = camera.capabilities;
  const hasCardControls = Boolean(caps.privacy_mode || caps.led_control || caps.night_vision);

  return (
    <Stack spacing={1.75}>
      {hasCardControls && (
        <Stack
          spacing={1.5}
          divider={<Divider flexItem sx={{ opacity: 0.6 }} />}
          sx={{ p: 1.75, border: 1, borderColor: 'divider', borderRadius: 2 }}
        >
          <Typography variant="subtitle2">{t('control.deviceTitle')}</Typography>

          {caps.privacy_mode && (
            <ControlSwitchRow
              label={t('control.privacyMode')}
              description={t('control.privacyHelp')}
              checked={privacy}
              disabled={controlsDisabled}
              onChange={onTogglePrivacy}
            />
          )}

          {caps.led_control && (
            <ControlSwitchRow
              label={t('control.statusLed')}
              description={t('control.statusLedHelp')}
              checked={ledEnabled}
              disabled={controlsDisabled}
              onChange={onToggleLed}
            />
          )}

          {caps.night_vision && (
            <Box>
              <Typography variant="body2" fontWeight={600} sx={{ mb: 1 }}>
                {t('control.nightVision')}
              </Typography>
              <ToggleButtonGroup
                size="small"
                exclusive
                fullWidth
                color="primary"
                aria-label={t('control.nightVision')}
                value={nightVision}
                disabled={controlsDisabled}
                onChange={(_, next: NightVisionMode | null) => {
                  if (next) onChangeNightVision(next);
                }}
              >
                <ToggleButton value="auto">{t('control.nightVision.auto')}</ToggleButton>
                <ToggleButton value="on">{t('control.nightVision.on')}</ToggleButton>
                <ToggleButton value="off">{t('control.nightVision.off')}</ToggleButton>
              </ToggleButtonGroup>
            </Box>
          )}
        </Stack>
      )}

      {caps.reboot && (
        <Button
          color="error"
          variant="outlined"
          startIcon={<RestartAltIcon />}
          disabled={controlsDisabled}
          onClick={onRequestReboot}
          sx={{ minHeight: 42 }}
        >
          {t('control.reboot')}
        </Button>
      )}
    </Stack>
  );
}

export function CameraControlDrawer({
  camera,
  onClose,
  onChanged,
  onEditCamera,
}: CameraControlDrawerProps) {
  const { t } = useI18n();
  const { isAdmin } = useAuth();
  const notify = useNotify();
  const theme = useTheme();
  const isMobile = useMediaQuery(theme.breakpoints.down('sm'));
  const [presets, setPresets] = useState<CameraPreset[]>([]);
  const [presetName, setPresetName] = useState('');
  const [privacy, setPrivacy] = useState(false);
  const [ledEnabled, setLedEnabled] = useState(true);
  const [nightVision, setNightVision] = useState<NightVisionMode>('auto');
  const [busy, setBusy] = useState(false);
  const [probing, setProbing] = useState(false);

  const cameraId = camera?.id ?? null;
  const hasPresets = Boolean(camera?.capabilities.presets);
  const runtimePrivacy = Boolean(camera?.runtime?.privacy_active);

  const loadPresets = useCallback(async (camId: string) => {
    try {
      const list = await api.listCameraPresets(camId);
      setPresets(list);
    } catch {
      setPresets([]);
    }
  }, []);

  useEffect(() => {
    if (!cameraId) return;
    setPresetName('');
    setLedEnabled(true);
    setNightVision('auto');
    if (hasPresets) {
      void loadPresets(cameraId);
    } else {
      setPresets([]);
    }
  }, [cameraId, hasPresets, loadPresets]);

  useEffect(() => {
    if (!busy && cameraId) {
      setPrivacy(runtimePrivacy);
    }
  }, [busy, cameraId, runtimePrivacy]);

  const runAction = useCallback(
    async (fn: () => Promise<void>, successMessage?: string, onError?: () => void) => {
      setBusy(true);
      try {
        await fn();
        if (successMessage) {
          notify.success(successMessage);
        }
        onChanged?.();
      } catch (err: unknown) {
        onError?.();
        notify.error(errorMessage(err));
      } finally {
        setBusy(false);
      }
    },
    [notify, onChanged],
  );

  const sendPtz = useCallback(
    (payload: { action: 'move' | 'stop'; pan?: number; tilt?: number; zoom?: number }) => {
      if (!cameraId) return;
      api.cameraPTZ(cameraId, payload).catch((err: unknown) => {
        notify.error(errorMessage(err));
      });
    },
    [cameraId, notify],
  );

  const handleProbeCapabilities = useCallback(async () => {
    if (!camera) return;
    setProbing(true);
    try {
      const res = await api.probeCamera({
        camera_id: camera.id,
        protocol: camera.protocol,
        host: camera.host,
        onvif_port: camera.onvif_port,
        tapo_port: camera.tapo_port,
      });
      await api.updateCamera(camera.id, {
        capabilities: res.capabilities,
        device_info: res.device_info,
      });
      onChanged?.();
      if (hasCameraControlCapabilities({ ...camera, capabilities: res.capabilities })) {
        notify.success(t('control.probeUpdated'));
      } else {
        notify.show(t('control.probeNoFeatures'), 'info');
      }
    } catch (err: unknown) {
      notify.error(errorMessage(err));
    } finally {
      setProbing(false);
    }
  }, [camera, notify, onChanged, t]);

  const rebootAction = useConfirmAction<Camera>(
    useCallback(
      async (target) => {
        await api.rebootCamera(target.id);
        notify.success(t('control.rebootSent', { name: target.name }));
        onChanged?.();
      },
      [notify, onChanged, t],
    ),
    useCallback((err: unknown) => notify.error(errorMessage(err)), [notify]),
  );

  const caps = camera?.capabilities;
  const hasDeviceControls = Boolean(
    caps && (caps.privacy_mode || caps.led_control || caps.night_vision || caps.reboot),
  );
  const hasAnyCap = Boolean(camera && hasCameraControlCapabilities(camera));
  const controlsDisabled = busy || rebootAction.busy || !isAdmin;
  const anchor = isMobile ? 'bottom' : 'right';

  const headerSubtitle = camera
    ? [formatCameraProtocol(t, camera.protocol), camera.device_info?.model, camera.host]
        .filter(Boolean)
        .join(' · ')
    : '';

  return (
    <>
      <Drawer
        anchor={anchor}
        open={Boolean(camera)}
        onClose={onClose}
        slotProps={{
          backdrop: isMobile ? { sx: { bgcolor: 'rgba(0, 0, 0, 0.2)' } } : undefined,
        }}
        PaperProps={{
          sx: isMobile
            ? {
                maxHeight: '62dvh',
                borderTopLeftRadius: 16,
                borderTopRightRadius: 16,
                pb: 'env(safe-area-inset-bottom, 0px)',
              }
            : { width: { xs: '100%', sm: 384 } },
        }}
      >
        {camera && (
          <Box
            data-testid="camera-control-drawer"
            data-anchor={anchor}
            sx={{ display: 'flex', flexDirection: 'column', height: '100%', minHeight: 0 }}
          >
            {isMobile && (
              <Box sx={{ display: 'flex', justifyContent: 'center', pt: 1, pb: 0.25 }}>
                <Box
                  sx={{
                    width: 36,
                    height: 4,
                    borderRadius: 99,
                    bgcolor: 'text.disabled',
                    opacity: 0.6,
                  }}
                />
              </Box>
            )}

            <Stack
              direction="row"
              alignItems="center"
              justifyContent="space-between"
              sx={{
                px: 2.5,
                py: isMobile ? 1.25 : 2,
                borderBottom: 1,
                borderColor: 'divider',
              }}
            >
              <Box sx={{ minWidth: 0, pr: 1 }}>
                <Typography variant="subtitle1" noWrap>
                  {t('control.title', { name: camera.name })}
                </Typography>
                {headerSubtitle && (
                  <Typography variant="caption" color="text.secondary" display="block" noWrap>
                    {headerSubtitle}
                  </Typography>
                )}
              </Box>
              <Stack direction="row" spacing={0.5} alignItems="center" sx={{ flexShrink: 0 }}>
                {isAdmin && camera.protocol !== 'rtsp' && hasAnyCap && (
                  <Tooltip title={t('control.refreshCapabilities')}>
                    <span>
                      <IconButton
                        size="small"
                        aria-label={t('control.refreshCapabilities')}
                        disabled={controlsDisabled || probing}
                        onClick={() => void handleProbeCapabilities()}
                      >
                        <RadarIcon fontSize="small" />
                      </IconButton>
                    </span>
                  </Tooltip>
                )}
                <IconButton
                  size="small"
                  onClick={onClose}
                  aria-label={t('common.close')}
                  sx={isMobile ? { minWidth: 44, minHeight: 44 } : undefined}
                >
                  <CloseIcon fontSize="small" />
                </IconButton>
              </Stack>
            </Stack>

            <Stack spacing={2} sx={{ p: 2.5, overflowY: 'auto', flex: 1 }}>
              {!isAdmin && <Alert severity="info">{t('control.viewerOnly')}</Alert>}
              {!hasAnyCap && (
                <NoCapabilitiesPanel
                  camera={camera}
                  isAdmin={isAdmin}
                  controlsDisabled={controlsDisabled}
                  probing={probing}
                  onProbe={() => void handleProbeCapabilities()}
                  onEditCamera={onEditCamera}
                />
              )}

              {caps?.ptz && (
                <Box sx={{ p: 1.75, border: 1, borderColor: 'divider', borderRadius: 2 }}>
                  <Typography variant="subtitle2" sx={{ mb: 1.25 }}>
                    {t('control.ptzTitle')}
                  </Typography>
                  <PtzDirectionPad
                    mode="hold"
                    variant="panel"
                    disabled={controlsDisabled}
                    showCalibrate={camera.protocol === 'tapo'}
                    onMove={(pan, tilt, zoom) => sendPtz({ action: 'move', pan, tilt, zoom })}
                    onStop={() => sendPtz({ action: 'stop' })}
                    onCalibrate={() =>
                      void runAction(
                        () => api.cameraPTZ(camera.id, { action: 'calibrate' }),
                        t('control.actionSent'),
                      )
                    }
                  />
                </Box>
              )}

              {caps?.presets && (
                <PresetsSection
                  presets={presets}
                  presetName={presetName}
                  controlsDisabled={controlsDisabled}
                  onPresetNameChange={setPresetName}
                  onGotoPreset={(presetId) =>
                    void runAction(
                      () =>
                        api.cameraPresetAction(camera.id, {
                          action: 'goto',
                          preset_id: presetId,
                        }),
                      t('control.actionSent'),
                    )
                  }
                  onSavePreset={(targetName) =>
                    void runAction(
                      async () => {
                        await api.cameraPresetAction(camera.id, {
                          action: 'set',
                          name: targetName,
                        });
                        setPresetName('');
                        await loadPresets(camera.id);
                      },
                      t('control.presetSaved', { name: targetName }),
                    )
                  }
                />
              )}

              {hasDeviceControls && (
                <DeviceControlsSection
                  camera={camera}
                  privacy={privacy}
                  ledEnabled={ledEnabled}
                  nightVision={nightVision}
                  controlsDisabled={controlsDisabled}
                  onTogglePrivacy={(checked) => {
                    const prev = privacy;
                    setPrivacy(checked);
                    void runAction(
                      () => api.setCameraPrivacy(camera.id, checked),
                      t('control.actionSent'),
                      () => setPrivacy(prev),
                    );
                  }}
                  onToggleLed={(checked) => {
                    const prev = ledEnabled;
                    setLedEnabled(checked);
                    void runAction(
                      () => api.setCameraLed(camera.id, checked),
                      t('control.actionSent'),
                      () => setLedEnabled(prev),
                    );
                  }}
                  onChangeNightVision={(next) => {
                    const prev = nightVision;
                    setNightVision(next);
                    void runAction(
                      () => api.setCameraNightVision(camera.id, next),
                      t('control.actionSent'),
                      () => setNightVision(prev),
                    );
                  }}
                  onRequestReboot={() => rebootAction.request(camera)}
                />
              )}
            </Stack>
          </Box>
        )}
      </Drawer>

      <ConfirmDialog
        open={rebootAction.open}
        title={renderWithCode(t('control.rebootTitle'), { name: rebootAction.target?.name ?? '' })}
        description={renderWithCode(t('control.rebootConfirm'), {
          name: rebootAction.target?.name ?? '',
        })}
        confirmLabel={t('control.reboot')}
        confirmColor="warning"
        loading={rebootAction.busy}
        onCancel={rebootAction.cancel}
        onConfirm={rebootAction.confirm}
      />
    </>
  );
}
