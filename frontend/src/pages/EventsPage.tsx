import { useCallback, useEffect, useMemo, useState, type FormEvent } from 'react';
import { Link as RouterLink } from 'react-router-dom';
import Alert from '@mui/material/Alert';
import Autocomplete from '@mui/material/Autocomplete';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import ButtonBase from '@mui/material/ButtonBase';
import Card from '@mui/material/Card';
import CardContent from '@mui/material/CardContent';
import Chip, { type ChipProps } from '@mui/material/Chip';
import Dialog from '@mui/material/Dialog';
import DialogActions from '@mui/material/DialogActions';
import DialogContent from '@mui/material/DialogContent';
import DialogTitle from '@mui/material/DialogTitle';
import FormControl from '@mui/material/FormControl';
import FormControlLabel from '@mui/material/FormControlLabel';
import IconButton from '@mui/material/IconButton';
import InputLabel from '@mui/material/InputLabel';
import MenuItem from '@mui/material/MenuItem';
import Select from '@mui/material/Select';
import Stack from '@mui/material/Stack';
import Switch from '@mui/material/Switch';
import TextField from '@mui/material/TextField';
import Typography from '@mui/material/Typography';
import { useTheme } from '@mui/material/styles';
import useMediaQuery from '@mui/material/useMediaQuery';
import AddAPhotoOutlinedIcon from '@mui/icons-material/AddAPhotoOutlined';
import AutoAwesomeOutlinedIcon from '@mui/icons-material/AutoAwesomeOutlined';
import BoltOutlinedIcon from '@mui/icons-material/BoltOutlined';
import CloseIcon from '@mui/icons-material/Close';
import DeleteOutlineIcon from '@mui/icons-material/DeleteOutline';
import DownloadIcon from '@mui/icons-material/Download';
import PlayCircleOutlineIcon from '@mui/icons-material/PlayCircleOutline';
import RefreshIcon from '@mui/icons-material/Refresh';
import { api, buildEventSnapshotUrl } from '../api/client';
import type { CameraEvent, EventDetection } from '../api/types';
import { useAuth } from '../auth/context';
import { EmptyState, LoadingSpinner } from '../components/common/AsyncTableContainer';
import { FormDialog } from '../components/common/FormDialog';
import { useNotify } from '../components/common/notificationContext';
import { ConfirmDialog } from '../components/ConfirmDialog';
import { PageHeader } from '../components/PageHeader';
import { useI18n } from '../i18n/context';
import { errorMessage, formatDateTime, localDateInputValue } from '../utils/format';
import {
  AI_QUICK_LABELS,
  findCameraName,
  formatEventSource,
  formatEventType,
} from '../utils/labels';
import {
  useConfirmAction,
  useLastTruthy,
  usePollingQuery,
  useQuery,
} from '../utils/usePollingQuery';

const EVENT_TYPES = [
  'person',
  'pet',
  'vehicle',
  'motion',
  'tamper',
  'line_cross',
  'intrusion',
  'smart',
  'baby_cry',
  'bark',
  'meow',
  'doorbell',
  'offline',
  'online',
  'webhook',
  'system',
] as const;

const SOURCE_CHIP_COLORS: Record<string, ChipProps['color']> = {
  yolo: 'secondary',
  tapo: 'info',
  onvif: 'primary',
};

function formatDetectionLabel(det: EventDetection): string {
  const clean = det.label.trim();
  const label = clean ? clean.charAt(0).toUpperCase() + clean.slice(1) : 'Object';
  const pct = Math.round(Math.max(0, Math.min(1, det.confidence)) * 100);
  return `${label} ${pct}%`;
}

function DetectionChips({ detections }: { detections?: EventDetection[] }) {
  if (!detections || detections.length === 0) return null;
  return (
    <Stack direction="row" spacing={0.75} flexWrap="wrap" useFlexGap sx={{ mt: 0.75 }}>
      {detections.map((det, idx) => (
        <Chip
          key={`${det.label}-${idx}`}
          size="small"
          color="secondary"
          variant="outlined"
          icon={<AutoAwesomeOutlinedIcon sx={{ fontSize: 14 }} />}
          label={formatDetectionLabel(det)}
        />
      ))}
    </Stack>
  );
}

function resolveEventSnapshotUrl(evt: CameraEvent, streamToken: string): string {
  if (evt.snapshot_url) {
    if (!streamToken || evt.snapshot_url.includes('token=')) {
      return evt.snapshot_url;
    }
    const sep = evt.snapshot_url.includes('?') ? '&' : '?';
    return `${evt.snapshot_url}${sep}token=${encodeURIComponent(streamToken)}`;
  }
  return buildEventSnapshotUrl(evt.id, streamToken);
}

function EventSnapshotModal({
  event,
  cameraName,
  streamToken,
  onClose,
}: {
  event: CameraEvent | null;
  cameraName: string;
  streamToken: string;
  onClose: () => void;
}) {
  const { locale, t } = useI18n();
  const theme = useTheme();
  const fullScreen = useMediaQuery(theme.breakpoints.down('sm'));
  const shown = useLastTruthy(event ? { event, cameraName } : null);
  const active = event ? { event, cameraName } : shown;
  const snapshotHref = active ? resolveEventSnapshotUrl(active.event, streamToken) : '';

  return (
    <Dialog open={Boolean(event)} onClose={onClose} maxWidth="md" fullWidth fullScreen={fullScreen}>
      {active && (
        <>
          <DialogTitle
            sx={
              fullScreen
                ? {
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    gap: 1,
                    pr: 1.5,
                    pt: 'calc(16px + env(safe-area-inset-top, 0px))',
                  }
                : undefined
            }
          >
            <span>{t('events.snapshotModalTitle', { camera: active.cameraName })}</span>
            {fullScreen && (
              <IconButton
                size="small"
                aria-label={t('common.close')}
                onClick={onClose}
                sx={{ width: 44, height: 44 }}
              >
                <CloseIcon fontSize="small" />
              </IconButton>
            )}
          </DialogTitle>
          <DialogContent dividers>
            <Stack spacing={1.5}>
              <Box
                component="img"
                src={snapshotHref}
                alt={active.event.summary || active.event.type}
                sx={{
                  width: '100%',
                  maxHeight: fullScreen ? '62dvh' : 540,
                  objectFit: 'contain',
                  borderRadius: 1,
                  bgcolor: '#050b0a',
                  touchAction: 'pinch-zoom',
                }}
              />
              <Stack direction="row" spacing={1} alignItems="center" flexWrap="wrap" useFlexGap>
                <Chip size="small" color="primary" label={formatEventType(t, active.event.type)} />
                <Chip
                  size="small"
                  variant="outlined"
                  color={SOURCE_CHIP_COLORS[active.event.source.toLowerCase()] ?? 'default'}
                  label={formatEventSource(t, active.event.source)}
                />
                <Typography variant="caption" color="text.secondary">
                  {formatDateTime(active.event.occurred_at, locale)}
                </Typography>
              </Stack>
              {active.event.summary && (
                <Typography variant="body2" color="text.secondary">
                  {active.event.summary}
                </Typography>
              )}
              {active.event.detections && active.event.detections.length > 0 && (
                <Box>
                  <Typography variant="caption" color="text.secondary" fontWeight={700}>
                    {t('events.detectionsLabel')}
                  </Typography>
                  <DetectionChips detections={active.event.detections} />
                </Box>
              )}
            </Stack>
          </DialogContent>
          <DialogActions
            sx={
              fullScreen
                ? {
                    px: 2,
                    py: 1.5,
                    pb: 'calc(12px + env(safe-area-inset-bottom, 0px))',
                    '& .MuiButton-root': { minHeight: 44 },
                  }
                : undefined
            }
          >
            <Button
              component="a"
              href={snapshotHref}
              download={`event-${active.event.id}.jpg`}
              startIcon={<DownloadIcon fontSize="small" />}
            >
              {t('events.downloadSnapshot')}
            </Button>
            {!fullScreen && <Button onClick={onClose}>{t('common.close')}</Button>}
          </DialogActions>
        </>
      )}
    </Dialog>
  );
}

export function EventsPage() {
  const { locale, t } = useI18n();
  const { isAdmin, streamToken } = useAuth();
  const notify = useNotify();
  const [cameraFilter, setCameraFilter] = useState('');
  const [typeFilter, setTypeFilter] = useState('');
  const [labelFilter, setLabelFilter] = useState('');
  const [hasSnapshotOnly, setHasSnapshotOnly] = useState(false);
  const [capturing, setCapturing] = useState(false);
  const [previewEvent, setPreviewEvent] = useState<CameraEvent | null>(null);

  const [triggerOpen, setTriggerOpen] = useState(false);
  const [triggerCameraId, setTriggerCameraId] = useState('');
  const [triggerType, setTriggerType] = useState('motion');
  const [triggerSummary, setTriggerSummary] = useState('');
  const [triggerCaptureSnapshot, setTriggerCaptureSnapshot] = useState(true);
  const [triggerError, setTriggerError] = useState<string | null>(null);
  const [triggering, setTriggering] = useState(false);

  const fetchCameras = useCallback(
    (signal: AbortSignal) => api.listCameras(signal).catch(() => []),
    [],
  );
  const { data: camerasData } = useQuery(fetchCameras, ['cameras']);
  const cameras = useMemo(() => camerasData ?? [], [camerasData]);

  useEffect(() => {
    if (cameras[0]) {
      setTriggerCameraId((prev) => prev || cameras[0]!.id);
    }
  }, [cameras]);

  const openTriggerDialog = () => {
    setTriggerType('motion');
    setTriggerSummary('');
    setTriggerCaptureSnapshot(true);
    setTriggerError(null);
    if (!triggerCameraId && cameras[0]) {
      setTriggerCameraId(cameras[0].id);
    }
    setTriggerOpen(true);
  };

  const fetchEvents = useCallback(
    (signal: AbortSignal) =>
      api
        .listEvents(
          {
            camera_id: cameraFilter || undefined,
            type: typeFilter || undefined,
            label: labelFilter.trim() || undefined,
            has_snapshot: hasSnapshotOnly ? true : undefined,
            limit: 100,
          },
          signal,
        )
        .then((res) => res.events),
    [cameraFilter, typeFilter, labelFilter, hasSnapshotOnly],
  );

  const {
    data: events,
    loading,
    error: pollError,
    clearError,
    reload,
  } = usePollingQuery(fetchEvents, 6000, ['events']);

  const deleteAction = useConfirmAction<CameraEvent>(
    useCallback(
      async (target) => {
        await api.deleteEvent(target.id);
        notify.success(t('events.deleted'));
        reload();
      },
      [notify, reload, t],
    ),
    useCallback((err: unknown) => notify.error(errorMessage(err)), [notify]),
  );

  const handleManualCapture = async () => {
    const targetCamId = cameraFilter || cameras[0]?.id;
    if (!targetCamId) return;
    setCapturing(true);
    try {
      await api.triggerCameraEvent(targetCamId, {
        type: 'system',
        source: 'system',
        summary: t('events.triggerSummaryDefault'),
        capture_snapshot: true,
      });
      notify.success(t('events.snapshotCaptured'));
      reload();
    } catch (err: unknown) {
      notify.error(errorMessage(err));
    } finally {
      setCapturing(false);
    }
  };

  const handleTriggerSubmit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (!triggerCameraId) return;
    setTriggering(true);
    setTriggerError(null);
    try {
      await api.triggerCameraEvent(triggerCameraId, {
        type: triggerType,
        source: 'webhook',
        summary: triggerSummary.trim() || t('events.triggerSummaryDefault'),
        capture_snapshot: triggerCaptureSnapshot,
      });
      setTriggerOpen(false);
      setTriggerSummary('');
      setTriggerError(null);
      notify.success(t('events.triggered'));
      reload();
    } catch (err: unknown) {
      setTriggerError(errorMessage(err));
    } finally {
      setTriggering(false);
    }
  };

  const buildRecordingLink = (evt: CameraEvent): string => {
    const parsed = new Date(evt.occurred_at);
    const dateParam = Number.isNaN(parsed.getTime())
      ? localDateInputValue()
      : localDateInputValue(parsed);
    const qs = new URLSearchParams({
      camera_id: evt.camera_id,
      date: dateParam,
      at: evt.occurred_at,
    });
    if (evt.recording_id) {
      qs.set('recording_id', evt.recording_id);
    }
    return `/recordings?${qs.toString()}`;
  };

  const renderEventsContent = () => {
    if (events === null) {
      return (
        <Card>
          <LoadingSpinner />
        </Card>
      );
    }
    if (events.length === 0) {
      return (
        <Card>
          <EmptyState message={t('events.empty')} />
        </Card>
      );
    }
    return (
      <Stack spacing={1.5}>
        {events.map((evt) => {
          const hasThumb = Boolean(evt.has_snapshot || evt.snapshot_path || evt.snapshot_url);
          const snapshotHref = hasThumb ? resolveEventSnapshotUrl(evt, streamToken) : '';
          return (
            <Card key={evt.id}>
              <CardContent>
                <Stack
                  direction={{ xs: 'column', sm: 'row' }}
                  spacing={2}
                  alignItems={{ xs: 'stretch', sm: 'center' }}
                >
                  {hasThumb && (
                    <ButtonBase
                      aria-label={t('events.previewSnapshot')}
                      onClick={() => setPreviewEvent(evt)}
                      sx={{
                        borderRadius: 1,
                        overflow: 'hidden',
                        flexShrink: 0,
                        display: 'block',
                        width: { xs: '100%', sm: 144 },
                        height: { xs: 140, sm: 81 },
                      }}
                    >
                      <Box
                        component="img"
                        src={snapshotHref}
                        alt={evt.summary || evt.type}
                        sx={{
                          width: '100%',
                          height: '100%',
                          objectFit: 'cover',
                          bgcolor: '#050b0a',
                          display: 'block',
                        }}
                      />
                    </ButtonBase>
                  )}
                  <Box sx={{ flex: 1, minWidth: 0 }}>
                    <Stack
                      direction="row"
                      spacing={1}
                      alignItems="center"
                      flexWrap="wrap"
                      useFlexGap
                      sx={{ mb: 0.75 }}
                    >
                      <Typography variant="subtitle2">
                        {findCameraName(cameras, evt.camera_id, evt.camera_name)}
                      </Typography>
                      <Chip size="small" color="primary" label={formatEventType(t, evt.type)} />
                      <Chip
                        size="small"
                        variant={evt.source.toLowerCase() === 'yolo' ? 'filled' : 'outlined'}
                        color={SOURCE_CHIP_COLORS[evt.source.toLowerCase()] ?? 'default'}
                        label={formatEventSource(t, evt.source)}
                      />
                      <Typography variant="caption" color="text.secondary">
                        {formatDateTime(evt.occurred_at, locale)}
                      </Typography>
                    </Stack>
                    <Typography variant="body2" color="text.secondary">
                      {evt.summary || '—'}
                    </Typography>
                    <DetectionChips detections={evt.detections} />
                  </Box>

                  <Stack
                    direction="row"
                    spacing={1}
                    alignItems="center"
                    flexWrap="wrap"
                    useFlexGap
                    sx={{ flexShrink: 0 }}
                  >
                    {hasThumb && (
                      <Button
                        size="small"
                        variant="outlined"
                        component="a"
                        href={snapshotHref}
                        download={`event-${evt.id}.jpg`}
                        startIcon={<DownloadIcon fontSize="small" />}
                        sx={{ minHeight: { xs: 40, md: 'auto' } }}
                      >
                        {t('events.downloadSnapshot')}
                      </Button>
                    )}
                    <Button
                      size="small"
                      variant="outlined"
                      component={RouterLink}
                      to={buildRecordingLink(evt)}
                      startIcon={<PlayCircleOutlineIcon fontSize="small" />}
                      sx={{ minHeight: { xs: 40, md: 'auto' } }}
                    >
                      {t('events.jumpToRecording')}
                    </Button>
                    {isAdmin && (
                      <Button
                        size="small"
                        color="error"
                        variant="outlined"
                        startIcon={<DeleteOutlineIcon fontSize="small" />}
                        onClick={() => deleteAction.request(evt)}
                        sx={{ minHeight: { xs: 40, md: 'auto' } }}
                      >
                        {t('common.delete')}
                      </Button>
                    )}
                  </Stack>
                </Stack>
              </CardContent>
            </Card>
          );
        })}
      </Stack>
    );
  };

  return (
    <Box>
      <PageHeader
        title={t('events.title')}
        subtitle={t('events.subtitle')}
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
            {isAdmin && cameras.length > 0 && (
              <>
                <Button
                  variant="outlined"
                  startIcon={<AddAPhotoOutlinedIcon />}
                  loading={capturing}
                  loadingPosition="start"
                  onClick={() => void handleManualCapture()}
                >
                  {t('events.captureSnapshotButton')}
                </Button>
                <Button
                  variant="contained"
                  startIcon={<BoltOutlinedIcon />}
                  onClick={openTriggerDialog}
                >
                  {t('events.triggerTestButton')}
                </Button>
              </>
            )}
          </>
        }
      />

      {pollError && (
        <Alert severity="error" onClose={clearError} sx={{ mb: 2 }}>
          {pollError}
        </Alert>
      )}

      <Box
        sx={{
          display: 'grid',
          gridTemplateColumns: {
            xs: 'repeat(2, minmax(0, 1fr))',
            md: '200px 160px 200px auto',
          },
          gap: 1.5,
          alignItems: 'center',
          mb: 2.5,
        }}
      >
        <FormControl size="small" fullWidth>
          <InputLabel id="events-camera-filter">{t('events.filterCamera')}</InputLabel>
          <Select
            labelId="events-camera-filter"
            label={t('events.filterCamera')}
            value={cameraFilter}
            onChange={(e) => setCameraFilter(e.target.value)}
          >
            <MenuItem value="">{t('common.all')}</MenuItem>
            {cameras.map((cam) => (
              <MenuItem key={cam.id} value={cam.id}>
                {cam.name}
              </MenuItem>
            ))}
          </Select>
        </FormControl>

        <FormControl size="small" fullWidth>
          <InputLabel id="events-type-filter">{t('events.filterType')}</InputLabel>
          <Select
            labelId="events-type-filter"
            label={t('events.filterType')}
            value={typeFilter}
            onChange={(e) => setTypeFilter(e.target.value)}
          >
            <MenuItem value="">{t('common.all')}</MenuItem>
            {EVENT_TYPES.map((et) => (
              <MenuItem key={et} value={et}>
                {formatEventType(t, et)}
              </MenuItem>
            ))}
          </Select>
        </FormControl>

        <Autocomplete
          freeSolo
          size="small"
          options={[...AI_QUICK_LABELS]}
          value={labelFilter}
          inputValue={labelFilter}
          onChange={(_, next) => setLabelFilter(next ?? '')}
          onInputChange={(_, next) => setLabelFilter(next)}
          sx={{ gridColumn: { xs: '1 / -1', md: 'auto' } }}
          renderInput={(params) => (
            <TextField
              {...params}
              fullWidth
              label={t('events.filterLabel')}
              placeholder={t('events.filterLabelPlaceholder')}
            />
          )}
        />

        <FormControlLabel
          control={
            <Switch
              size="small"
              checked={hasSnapshotOnly}
              onChange={(_, checked) => setHasSnapshotOnly(checked)}
            />
          }
          label={<Typography variant="body2">{t('events.withSnapshotOnly')}</Typography>}
          sx={{ mr: 0, gridColumn: { xs: '1 / -1', md: 'auto' } }}
        />
      </Box>

      {renderEventsContent()}

      <FormDialog
        open={triggerOpen}
        title={t('events.triggerDialogTitle')}
        maxWidth="xs"
        submitting={triggering}
        submitLabel={t('events.triggerSubmit')}
        submitDisabled={!triggerCameraId}
        error={triggerError}
        onClearError={() => setTriggerError(null)}
        onClose={() => setTriggerOpen(false)}
        onSubmit={(e) => void handleTriggerSubmit(e)}
      >
        <FormControl size="small" fullWidth required>
          <InputLabel id="trigger-cam-label">{t('events.filterCamera')}</InputLabel>
          <Select
            labelId="trigger-cam-label"
            label={t('events.filterCamera')}
            value={triggerCameraId}
            onChange={(e) => setTriggerCameraId(e.target.value)}
          >
            {cameras.map((cam) => (
              <MenuItem key={cam.id} value={cam.id}>
                {cam.name}
              </MenuItem>
            ))}
          </Select>
        </FormControl>

        <FormControl size="small" fullWidth>
          <InputLabel id="trigger-type-label">{t('events.filterType')}</InputLabel>
          <Select
            labelId="trigger-type-label"
            label={t('events.filterType')}
            value={triggerType}
            onChange={(e) => setTriggerType(e.target.value)}
          >
            {EVENT_TYPES.map((et) => (
              <MenuItem key={et} value={et}>
                {formatEventType(t, et)}
              </MenuItem>
            ))}
          </Select>
        </FormControl>

        <TextField
          size="small"
          label={t('events.triggerSummaryLabel')}
          value={triggerSummary}
          onChange={(e) => setTriggerSummary(e.target.value)}
          placeholder={t('events.triggerSummaryDefault')}
          fullWidth
        />

        <FormControlLabel
          control={
            <Switch
              size="small"
              checked={triggerCaptureSnapshot}
              onChange={(_, checked) => setTriggerCaptureSnapshot(checked)}
            />
          }
          label={<Typography variant="body2">{t('events.captureSnapshotOption')}</Typography>}
        />
      </FormDialog>

      <EventSnapshotModal
        event={previewEvent}
        cameraName={
          previewEvent
            ? findCameraName(cameras, previewEvent.camera_id, previewEvent.camera_name)
            : ''
        }
        streamToken={streamToken}
        onClose={() => setPreviewEvent(null)}
      />

      <ConfirmDialog
        open={deleteAction.open}
        title={t('events.deleteTitle')}
        description={t('events.deleteConfirm')}
        confirmLabel={t('common.delete')}
        loading={deleteAction.busy}
        onCancel={deleteAction.cancel}
        onConfirm={deleteAction.confirm}
      />
    </Box>
  );
}
