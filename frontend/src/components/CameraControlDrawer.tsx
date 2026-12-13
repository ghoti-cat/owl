import { useCallback, useEffect, useState } from 'react';
import { useTheme } from '@mui/material/styles';
import useMediaQuery from '@mui/material/useMediaQuery';
import Alert from '@mui/material/Alert';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Chip from '@mui/material/Chip';
import Divider from '@mui/material/Divider';
import Drawer from '@mui/material/Drawer';
import FormControlLabel from '@mui/material/FormControlLabel';
import IconButton from '@mui/material/IconButton';
import Stack from '@mui/material/Stack';
import Switch from '@mui/material/Switch';
import TextField from '@mui/material/TextField';
import ToggleButton from '@mui/material/ToggleButton';
import ToggleButtonGroup from '@mui/material/ToggleButtonGroup';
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
import { hasCameraControlCapabilities } from '../utils/labels';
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
    </Stack>
  );
}

interface PresetsSectionProps {
  camera: Camera;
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
    <Box>
      <Typography variant="subtitle2" sx={{ mb: 1 }}>
        {t('control.presetsTitle')}
      </Typography>
      {presets.length === 0 ? (
        <Typography variant="caption" color="text.secondary" display="block">
          {t('control.presetsEmpty')}
        </Typography>
      ) : (
        <Stack direction="row" spacing={0.75} flexWrap="wrap" useFlexGap sx={{ mb: 1.5 }}>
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
      <Stack direction="row" spacing={1} sx={{ mt: 1 }}>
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
        >
          {t('control.presetSave')}
        </Button>
      </Stack>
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

  return (
    <Stack spacing={1.5}>
      <Typography variant="subtitle2">{t('control.deviceTitle')}</Typography>

      {caps.privacy_mode && (
        <Box>
          <FormControlLabel
            control={
              <Switch
                checked={privacy}
                disabled={controlsDisabled}
                onChange={(_, checked) => onTogglePrivacy(checked)}
              />
            }
            label={t('control.privacyMode')}
          />
          <Typography variant="caption" color="text.secondary" display="block">
            {t('control.privacyHelp')}
          </Typography>
        </Box>
      )}

      {caps.led_control && (
        <Box>
          <FormControlLabel
            control={
              <Switch
                checked={ledEnabled}
                disabled={controlsDisabled}
                onChange={(_, checked) => onToggleLed(checked)}
              />
            }
            label={t('control.statusLed')}
          />
          <Typography variant="caption" color="text.secondary" display="block">
            {t('control.statusLedHelp')}
          </Typography>
        </Box>
      )}

      {caps.night_vision && (
        <Box>
          <Typography variant="caption" color="text.secondary" display="block" sx={{ mb: 0.75 }}>
            {t('control.nightVision')}
          </Typography>
          <ToggleButtonGroup
            size="small"
            exclusive
            fullWidth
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

      {caps.reboot && (
        <Button
          color="error"
          variant="outlined"
          startIcon={<RestartAltIcon />}
          disabled={controlsDisabled}
          onClick={onRequestReboot}
          sx={{ minHeight: 44 }}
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

  // Reset form state and fetch presets only when switching to a different camera.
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

  // Keep privacy toggle aligned with polled runtime state when idle.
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

  // Send continuous PTZ commands without toggling busy so press-and-hold stays active until release.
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
                maxHeight: '58dvh',
                borderTopLeftRadius: 16,
                borderTopRightRadius: 16,
                pb: 'env(safe-area-inset-bottom, 0px)',
              }
            : { width: { xs: '100%', sm: 372 } },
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
              <Typography variant="subtitle1" noWrap sx={{ pr: 1 }}>
                {t('control.title', { name: camera.name })}
              </Typography>
              <IconButton
                size="small"
                onClick={onClose}
                aria-label={t('common.close')}
                sx={isMobile ? { minWidth: 44, minHeight: 44 } : undefined}
              >
                <CloseIcon fontSize="small" />
              </IconButton>
            </Stack>

            <Stack spacing={2.5} sx={{ p: 2.5, overflowY: 'auto', flex: 1 }}>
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
                <Box>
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
                <>
                  {caps.ptz && <Divider />}
                  <PresetsSection
                    camera={camera}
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
                </>
              )}

              {hasDeviceControls && (
                <>
                  {(caps?.ptz || caps?.presets) && <Divider />}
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
                </>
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
