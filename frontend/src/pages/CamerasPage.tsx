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
import IconButton from '@mui/material/IconButton';
import Stack from '@mui/material/Stack';
import TableBody from '@mui/material/TableBody';
import TableCell from '@mui/material/TableCell';
import TableHead from '@mui/material/TableHead';
import TableRow from '@mui/material/TableRow';
import Tooltip from '@mui/material/Tooltip';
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
import VideocamOutlinedIcon from '@mui/icons-material/VideocamOutlined';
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
  event: 'info',
  watch_only: 'default',
  disabled: 'default',
};

interface CamerasPageData {
  cameras: Camera[];
  rtspInfo: { enabled: boolean; listen_addr: string };
}

function StatusDot({ color }: { color: 'default' | 'success' | 'warning' | 'error' }) {
  return (
    <Box
      component="span"
      sx={{
        width: 8,
        height: 8,
        borderRadius: '50%',
        flexShrink: 0,
        bgcolor: color === 'default' ? 'text.disabled' : `${color}.main`,
      }}
    />
  );
}

function formatCameraSubtitle(cam: Camera): string {
  return [cam.device_info?.model, cam.host, cam.slug].filter(Boolean).join(' · ');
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

  if (touchSized) {
    const btnSx = { minHeight: 40 };
    return (
      <Stack direction="row" spacing={0.75} justifyContent="flex-start" flexWrap="wrap" useFlexGap>
        <Button
          size="small"
          variant="outlined"
          startIcon={<TuneOutlinedIcon fontSize="small" />}
          onClick={() => onControl(cam.id)}
          sx={btnSx}
        >
          {t('live.controlButton')}
        </Button>
        <Button
          size="small"
          variant="outlined"
          startIcon={<LinkIcon fontSize="small" />}
          onClick={() => onRelay(cam)}
          sx={btnSx}
        >
          {t('cameras.relayUrls')}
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

  return (
    <Stack direction="row" spacing={0.5} alignItems="center" justifyContent="flex-start">
      <Button
        size="small"
        variant="outlined"
        startIcon={<TuneOutlinedIcon fontSize="small" />}
        onClick={() => onControl(cam.id)}
      >
        {t('live.controlButton')}
      </Button>
      {isAdmin && (
        <Button
          size="small"
          variant="outlined"
          startIcon={<EditOutlinedIcon fontSize="small" />}
          onClick={() => onEdit(cam)}
        >
          {t('common.edit')}
        </Button>
      )}
      <Tooltip title={t('cameras.relayUrls')}>
        <IconButton
          size="small"
          aria-label={t('cameras.relayUrls')}
          onClick={() => onRelay(cam)}
          sx={{ color: 'text.secondary' }}
        >
          <LinkIcon fontSize="small" />
        </IconButton>
      </Tooltip>
      {isAdmin && (
        <Tooltip title={t('common.delete')}>
          <IconButton
            size="small"
            color="error"
            aria-label={t('common.delete')}
            onClick={() => onDelete(cam)}
          >
            <DeleteOutlineIcon fontSize="small" />
          </IconButton>
        </Tooltip>
      )}
    </Stack>
  );
}

function CameraEmptyOnboarding({
  isAdmin,
  onAdd,
  onDiscover,
}: {
  isAdmin: boolean;
  onAdd: () => void;
  onDiscover: () => void;
}) {
  const { t } = useI18n();

  return (
    <EmptyState
      icon={<VideocamOutlinedIcon />}
      message={t('cameras.empty')}
      description={t('cameras.emptyDesc')}
      action={
        isAdmin ? (
          <Stack direction="row" spacing={1.25} justifyContent="center" flexWrap="wrap" useFlexGap>
            <Button variant="contained" size="small" startIcon={<AddIcon />} onClick={onAdd}>
              {t('cameras.addButton')}
            </Button>
            <Button variant="outlined" size="small" startIcon={<RadarIcon />} onClick={onDiscover}>
              {t('cameras.discoverButton')}
            </Button>
          </Stack>
        ) : undefined
      }
    />
  );
}

function CameraMobileCards({
  cameras,
  loading,
  isAdmin,
  renderTelemetry,
  onAdd,
  onDiscover,
  onRelay,
  onControl,
  onEdit,
  onDelete,
}: {
  cameras: Camera[];
  loading: boolean;
  isAdmin: boolean;
  renderTelemetry: (cam: Camera) => ReactNode;
  onAdd: () => void;
  onDiscover: () => void;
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
        <CameraEmptyOnboarding isAdmin={isAdmin} onAdd={onAdd} onDiscover={onDiscover} />
      </Card>
    );
  }

  return (
    <Stack spacing={1.5}>
      {cameras.map((cam) => {
        const status = cameraStatus(cam);
        return (
          <Card key={cam.id}>
            <CardContent>
              <Stack spacing={1.25}>
                <Stack
                  direction="row"
                  spacing={1}
                  justifyContent="space-between"
                  alignItems="start"
                >
                  <Box sx={{ minWidth: 0 }}>
                    <Stack direction="row" spacing={0.75} alignItems="center">
                      <StatusDot color={status.color} />
                      <Typography variant="subtitle1" fontWeight={700} noWrap>
                        {cam.name}
                      </Typography>
                    </Stack>
                    <Typography variant="caption" color="text.secondary" display="block" noWrap>
                      {formatCameraSubtitle(cam)}
                    </Typography>
                  </Box>
                  <Chip
                    size="small"
                    color={MODE_COLORS[cam.mode] ?? 'default'}
                    label={formatCameraMode(t, cam.mode)}
                    sx={{ flexShrink: 0 }}
                  />
                </Stack>

                <Stack direction="row" spacing={1} alignItems="center" flexWrap="wrap" useFlexGap>
                  <MonoBadge value={formatCameraProtocol(t, cam.protocol)} noWrap />
                  {cam.capabilities.ptz && <MonoBadge value={t('cameraForm.cap.ptz')} noWrap />}
                  {cam.ai_detect_enabled && <MonoBadge value="AI" noWrap />}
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
        );
      })}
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
          <StatusDot color={status.color} />
          <Typography
            variant="body2"
            fontWeight={600}
            color={status.color === 'default' ? 'text.secondary' : `${status.color}.main`}
          >
            {formatCameraState(t, status.key)}
          </Typography>
          {transcodeBadge && <MonoBadge value={transcodeBadge} noWrap />}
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
            sx={{ maxWidth: '100%' }}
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
          onAdd={handleOpenAdd}
          onDiscover={() => setDiscoverOpen(true)}
          onRelay={setRelayCamera}
          onControl={setControlCameraId}
          onEdit={handleOpenEdit}
          onDelete={handleRequestDelete}
        />
      ) : (
        <Card>
          {!loading && cameras.length === 0 ? (
            <CameraEmptyOnboarding
              isAdmin={isAdmin}
              onAdd={handleOpenAdd}
              onDiscover={() => setDiscoverOpen(true)}
            />
          ) : (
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
                          {formatCameraSubtitle(cam)}
                        </Typography>
                      </Stack>
                    </TableCell>
                    <TableCell sx={{ whiteSpace: 'nowrap' }}>
                      <Stack direction="row" spacing={0.5} alignItems="center">
                        <MonoBadge value={formatCameraProtocol(t, cam.protocol)} />
                        {cam.capabilities.ptz && <MonoBadge value={t('cameraForm.cap.ptz')} />}
                        {cam.ai_detect_enabled && <MonoBadge value="AI" />}
                      </Stack>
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
          )}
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
