import { useCallback, useMemo, useState, type ReactNode } from 'react';
import Alert from '@mui/material/Alert';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Card from '@mui/material/Card';
import CardContent from '@mui/material/CardContent';
import Checkbox from '@mui/material/Checkbox';
import Chip, { type ChipProps } from '@mui/material/Chip';
import Divider from '@mui/material/Divider';
import FormControlLabel from '@mui/material/FormControlLabel';
import Stack from '@mui/material/Stack';
import TableBody from '@mui/material/TableBody';
import TableCell from '@mui/material/TableCell';
import TableHead from '@mui/material/TableHead';
import TableRow from '@mui/material/TableRow';
import Typography from '@mui/material/Typography';
import { useTheme } from '@mui/material/styles';
import useMediaQuery from '@mui/material/useMediaQuery';
import AddIcon from '@mui/icons-material/Add';
import DeleteOutlineIcon from '@mui/icons-material/DeleteOutline';
import EditOutlinedIcon from '@mui/icons-material/EditOutlined';
import LinkIcon from '@mui/icons-material/Link';
import RadarIcon from '@mui/icons-material/Radar';
import RefreshIcon from '@mui/icons-material/Refresh';
import TuneOutlinedIcon from '@mui/icons-material/TuneOutlined';
import { api } from '../api/client';
import type { Camera, CameraMode, DiscoveredOnvifDevice } from '../api/types';
import { useAuth } from '../auth/context';
import { CameraControlDrawer } from '../components/CameraControlDrawer';
import {
  AsyncTableContainer,
  EmptyState,
  LoadingSpinner,
} from '../components/common/AsyncTableContainer';
import { useNotify } from '../components/common/notificationContext';
import { ConfirmDialog } from '../components/ConfirmDialog';
import { MonoBadge } from '../components/MonoBadge';
import { PageHeader } from '../components/PageHeader';
import { useI18n } from '../i18n/context';
import { errorMessage, formatMediaSummary } from '../utils/format';
import {
  cameraStatus,
  formatCameraMode,
  formatCameraProtocol,
  formatCameraState,
  formatTranscodeBadge,
} from '../utils/labels';
import { renderWithCode } from '../utils/renderWithCode';
import { useConfirmAction, usePollingQuery } from '../utils/usePollingQuery';
import { CameraFormDialog } from './cameras/CameraFormDialog';
import { DiscoverOnvifDialog } from './cameras/DiscoverOnvifDialog';
import { RelayUrlsDialog } from './cameras/RelayUrlsDialog';

const MODE_COLORS: Record<CameraMode, ChipProps['color']> = {
  continuous: 'primary',
  event: 'secondary',
  watch_only: 'info',
  disabled: 'default',
};

interface CamerasPageData {
  cameras: Camera[];
  rtspInfo: { enabled: boolean; listen_addr: string };
}

interface CameraActionsProps {
  cam: Camera;
  isAdmin: boolean;
  touchSized?: boolean;
  onRelay: (cam: Camera) => void;
  onControl: (camId: string) => void;
  onEdit: (cam: Camera) => void;
  onDelete: (cam: Camera) => void;
}

function CameraActionButtons({
  cam,
  isAdmin,
  touchSized = false,
  onRelay,
  onControl,
  onEdit,
  onDelete,
}: CameraActionsProps) {
  const { t } = useI18n();
  const btnSx = touchSized ? { minHeight: 40 } : undefined;

  return (
    <Stack
      direction="row"
      spacing={0.75}
      justifyContent="flex-start"
      flexWrap={touchSized ? 'wrap' : 'nowrap'}
      useFlexGap
    >
      <Button
        size="small"
        variant="outlined"
        startIcon={<LinkIcon fontSize="small" />}
        onClick={() => onRelay(cam)}
        sx={btnSx}
      >
        {t('cameras.relayUrls')}
      </Button>
      <Button
        size="small"
        variant="outlined"
        startIcon={<TuneOutlinedIcon fontSize="small" />}
        onClick={() => onControl(cam.id)}
        sx={btnSx}
      >
        {t('live.controlButton')}
      </Button>
      {isAdmin && (
        <>
          <Button
            size="small"
            variant="outlined"
            startIcon={<EditOutlinedIcon fontSize="small" />}
            onClick={() => onEdit(cam)}
            sx={btnSx}
          >
            {t('common.edit')}
          </Button>
          <Button
            size="small"
            color="error"
            variant="outlined"
            startIcon={<DeleteOutlineIcon fontSize="small" />}
            onClick={() => onDelete(cam)}
            sx={btnSx}
          >
            {t('common.delete')}
          </Button>
        </>
      )}
    </Stack>
  );
}

function CameraMobileCards({
  cameras,
  loading,
  isAdmin,
  renderTelemetry,
  onRelay,
  onControl,
  onEdit,
  onDelete,
}: {
  cameras: Camera[];
  loading: boolean;
  isAdmin: boolean;
  renderTelemetry: (cam: Camera) => ReactNode;
  onRelay: (cam: Camera) => void;
  onControl: (camId: string) => void;
  onEdit: (cam: Camera) => void;
  onDelete: (cam: Camera) => void;
}) {
  const { t } = useI18n();
  if (loading && cameras.length === 0) {
    return (
      <Card>
        <LoadingSpinner />
      </Card>
    );
  }
  if (cameras.length === 0) {
    return (
      <Card>
        <EmptyState message={t('cameras.empty')} />
      </Card>
    );
  }

  return (
    <Stack spacing={1.5}>
      {cameras.map((cam) => (
        <Card key={cam.id}>
          <CardContent>
            <Stack spacing={1.25}>
              <Stack direction="row" spacing={1} justifyContent="space-between" alignItems="start">
                <Box sx={{ minWidth: 0 }}>
                  <Typography variant="subtitle1" fontWeight={700} noWrap>
                    {cam.name}
                  </Typography>
                  <Typography variant="caption" color="text.secondary" display="block" noWrap>
                    {cam.slug}
                    {cam.device_info?.model ? ` · ${cam.device_info.model}` : ''}
                  </Typography>
                </Box>
                <Chip
                  size="small"
                  color={MODE_COLORS[cam.mode] ?? 'default'}
                  label={formatCameraMode(t, cam.mode)}
                />
              </Stack>

              <Stack direction="row" spacing={1} alignItems="center" flexWrap="wrap" useFlexGap>
                <MonoBadge value={formatCameraProtocol(t, cam.protocol)} tone="primary" />
                <Typography variant="caption" color="text.secondary">
                  {cam.retention_days > 0
                    ? t('cameras.retentionDays', { days: cam.retention_days })
                    : t('cameras.retentionDefault')}
                </Typography>
              </Stack>

              <Box>{renderTelemetry(cam)}</Box>

              <Divider />

              <CameraActionButtons
                cam={cam}
                isAdmin={isAdmin}
                touchSized
                onRelay={onRelay}
                onControl={onControl}
                onEdit={onEdit}
                onDelete={onDelete}
              />
            </Stack>
          </CardContent>
        </Card>
      ))}
    </Stack>
  );
}

export function CamerasPage() {
  const { t } = useI18n();
  const { isAdmin } = useAuth();
  const notify = useNotify();
  const theme = useTheme();
  const isMobile = useMediaQuery(theme.breakpoints.down('md'));

  const [formOpen, setFormOpen] = useState(false);
  const [editingCamera, setEditingCamera] = useState<Camera | null>(null);
  const [prefillDevice, setPrefillDevice] = useState<DiscoveredOnvifDevice | null>(null);
  const [discoverOpen, setDiscoverOpen] = useState(false);
  const [relayCamera, setRelayCamera] = useState<Camera | null>(null);
  const [controlCameraId, setControlCameraId] = useState<string | null>(null);
  const [deleteRecordings, setDeleteRecordings] = useState(false);

  const fetcher = useCallback(async (signal: AbortSignal): Promise<CamerasPageData> => {
    const [camList, overview] = await Promise.all([
      api.listCameras(signal),
      api.getOverview(signal).catch(() => null),
    ]);
    return {
      cameras: camList,
      rtspInfo: overview?.rtsp_relay ?? { enabled: true, listen_addr: ':8554' },
    };
  }, []);

  const { data, loading, error, clearError, reload } = usePollingQuery(fetcher, 4000, [
    'cameras',
    'overview',
  ]);
  const cameras = useMemo(() => data?.cameras ?? [], [data?.cameras]);
  const rtspInfo = data?.rtspInfo ?? { enabled: true, listen_addr: ':8554' };

  const deleteAction = useConfirmAction<Camera>(
    useCallback(
      async (target) => {
        await api.deleteCamera(target.id, deleteRecordings);
        setDeleteRecordings(false);
        notify.success(t('cameras.deleted', { name: target.name }));
        reload();
      },
      [deleteRecordings, notify, reload, t],
    ),
    useCallback((err: unknown) => notify.error(errorMessage(err)), [notify]),
  );

  const activeControlCamera = useMemo(
    () => cameras.find((c) => c.id === controlCameraId) ?? null,
    [cameras, controlCameraId],
  );

  const handleOpenAdd = () => {
    setEditingCamera(null);
    setPrefillDevice(null);
    setFormOpen(true);
  };

  const handleOpenEdit = (cam: Camera) => {
    setEditingCamera(cam);
    setPrefillDevice(null);
    setFormOpen(true);
  };

  const handleSelectDiscovered = (dev: DiscoveredOnvifDevice) => {
    setDiscoverOpen(false);
    setEditingCamera(null);
    setPrefillDevice(dev);
    setFormOpen(true);
  };

  const handleRequestDelete = (cam: Camera) => {
    setDeleteRecordings(false);
    deleteAction.request(cam);
  };

  const renderTelemetry = (cam: Camera) => {
    const rt = cam.runtime;
    if (!rt) return '—';
    const status = cameraStatus(cam);
    const summary = formatMediaSummary({
      videoCodec: rt.video_codec,
      audioCodec: rt.audio_codec,
      width: rt.width,
      height: rt.height,
      fps: rt.fps,
      bitrateBps: rt.bitrate_bps,
    });
    const transcodeBadge = formatTranscodeBadge(t, rt);
    const showLastError =
      Boolean(rt.last_error) &&
      ['offline', 'error', 'reconnecting', 'connecting'].includes(status.key);

    return (
      <Stack spacing={0.25}>
        <Stack direction="row" spacing={0.75} alignItems="center" flexWrap="wrap" useFlexGap>
          <Typography
            variant="body2"
            fontWeight={600}
            color={status.color === 'default' ? 'text.secondary' : `${status.color}.main`}
          >
            {formatCameraState(t, status.key)}
          </Typography>
          {transcodeBadge && <MonoBadge value={transcodeBadge} />}
        </Stack>
        {summary && (
          <Typography variant="caption" color="text.secondary">
            {summary}
          </Typography>
        )}
        {showLastError && (
          <Typography
            variant="caption"
            color="error"
            sx={{ maxWidth: 260 }}
            noWrap
            title={rt.last_error}
          >
            {rt.last_error}
          </Typography>
        )}
      </Stack>
    );
  };

  return (
    <Box>
      <PageHeader
        title={t('cameras.title')}
        subtitle={t('cameras.subtitle')}
        actions={
          <>
            <Button
              variant="outlined"
              startIcon={<RefreshIcon />}
              onClick={reload}
              disabled={loading}
            >
              {t('common.refresh')}
            </Button>
            {isAdmin && (
              <>
                <Button
                  variant="outlined"
                  startIcon={<RadarIcon />}
                  onClick={() => setDiscoverOpen(true)}
                >
                  {t('cameras.discoverButton')}
                </Button>
                <Button variant="contained" startIcon={<AddIcon />} onClick={handleOpenAdd}>
                  {t('cameras.addButton')}
                </Button>
              </>
            )}
          </>
        }
      />

      {error && (
        <Alert severity="error" onClose={clearError} sx={{ mb: 2 }}>
          {error}
        </Alert>
      )}

      {isMobile ? (
        <CameraMobileCards
          cameras={cameras}
          loading={loading}
          isAdmin={isAdmin}
          renderTelemetry={renderTelemetry}
          onRelay={setRelayCamera}
          onControl={setControlCameraId}
          onEdit={handleOpenEdit}
          onDelete={handleRequestDelete}
        />
      ) : (
        <Card>
          <AsyncTableContainer
            loading={loading && cameras.length === 0}
            empty={cameras.length === 0}
            emptyMessage={t('cameras.empty')}
          >
            <TableHead>
              <TableRow>
                <TableCell>{t('cameras.col.name')}</TableCell>
                <TableCell>{t('cameras.col.protocol')}</TableCell>
                <TableCell>{t('cameras.col.mode')}</TableCell>
                <TableCell>{t('cameras.col.telemetry')}</TableCell>
                <TableCell>{t('cameras.col.retention')}</TableCell>
                <TableCell>{t('common.actions')}</TableCell>
              </TableRow>
            </TableHead>
            <TableBody>
              {cameras.map((cam) => (
                <TableRow key={cam.id} hover>
                  <TableCell>
                    <Stack spacing={0.25}>
                      <Typography variant="body2" fontWeight={600}>
                        {cam.name}
                      </Typography>
                      <Typography variant="caption" color="text.secondary">
                        {cam.slug}
                        {cam.device_info?.model ? ` · ${cam.device_info.model}` : ''}
                      </Typography>
                    </Stack>
                  </TableCell>
                  <TableCell sx={{ whiteSpace: 'nowrap' }}>
                    <MonoBadge value={formatCameraProtocol(t, cam.protocol)} tone="primary" />
                  </TableCell>
                  <TableCell sx={{ whiteSpace: 'nowrap' }}>
                    <Chip
                      size="small"
                      color={MODE_COLORS[cam.mode] ?? 'default'}
                      label={formatCameraMode(t, cam.mode)}
                    />
                  </TableCell>
                  <TableCell>{renderTelemetry(cam)}</TableCell>
                  <TableCell sx={{ whiteSpace: 'nowrap' }}>
                    {cam.retention_days > 0
                      ? t('cameras.retentionDays', { days: cam.retention_days })
                      : t('cameras.retentionDefault')}
                  </TableCell>
                  <TableCell sx={{ whiteSpace: 'nowrap' }}>
                    <CameraActionButtons
                      cam={cam}
                      isAdmin={isAdmin}
                      onRelay={setRelayCamera}
                      onControl={setControlCameraId}
                      onEdit={handleOpenEdit}
                      onDelete={handleRequestDelete}
                    />
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </AsyncTableContainer>
        </Card>
      )}

      <CameraFormDialog
        open={formOpen}
        camera={editingCamera}
        prefillDevice={prefillDevice}
        onClose={() => setFormOpen(false)}
        onSaved={(saved) => {
          notify.success(t('cameras.saved', { name: saved.name }));
          reload();
        }}
      />

      <DiscoverOnvifDialog
        open={discoverOpen}
        onClose={() => setDiscoverOpen(false)}
        onSelectDevice={handleSelectDiscovered}
      />

      <RelayUrlsDialog
        camera={relayCamera}
        rtspEnabled={rtspInfo.enabled}
        rtspListenAddr={rtspInfo.listen_addr}
        onClose={() => setRelayCamera(null)}
      />

      <CameraControlDrawer
        camera={activeControlCamera}
        onClose={() => setControlCameraId(null)}
        onChanged={reload}
        onEditCamera={
          isAdmin
            ? (cam) => {
                setControlCameraId(null);
                handleOpenEdit(cam);
              }
            : undefined
        }
      />

      <ConfirmDialog
        open={deleteAction.open}
        title={renderWithCode(t('cameras.deleteTitle'), {
          name: deleteAction.target?.name ?? '',
        })}
        description={renderWithCode(t('cameras.deleteConfirm'), {
          name: deleteAction.target?.name ?? '',
        })}
        extraContent={
          <Box sx={{ mt: 1.5 }}>
            <FormControlLabel
              control={
                <Checkbox
                  size="small"
                  checked={deleteRecordings}
                  onChange={(e) => setDeleteRecordings(e.target.checked)}
                />
              }
              label={<Typography variant="body2">{t('cameras.deleteRecordingsLabel')}</Typography>}
            />
          </Box>
        }
        confirmLabel={t('common.delete')}
        loading={deleteAction.busy}
        onCancel={deleteAction.cancel}
        onConfirm={deleteAction.confirm}
      />
    </Box>
  );
}
