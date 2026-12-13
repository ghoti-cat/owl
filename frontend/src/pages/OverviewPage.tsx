import { useCallback } from 'react';
import { Link as RouterLink } from 'react-router-dom';
import Alert from '@mui/material/Alert';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Card from '@mui/material/Card';
import CardActionArea from '@mui/material/CardActionArea';
import CardContent from '@mui/material/CardContent';
import Chip, { type ChipProps } from '@mui/material/Chip';
import Divider from '@mui/material/Divider';
import LinearProgress from '@mui/material/LinearProgress';
import Stack from '@mui/material/Stack';
import Typography from '@mui/material/Typography';
import ArrowForwardIcon from '@mui/icons-material/ArrowForward';
import NotificationsActiveOutlinedIcon from '@mui/icons-material/NotificationsActiveOutlined';
import RefreshIcon from '@mui/icons-material/Refresh';
import VideocamOutlinedIcon from '@mui/icons-material/VideocamOutlined';
import { api } from '../api/client';
import type { Camera, CameraEvent, OverviewResponse } from '../api/types';
import { EmptyState, LoadingSpinner } from '../components/common/AsyncTableContainer';
import { KpiCard } from '../components/common/KpiCard';
import { KpiGrid } from '../components/common/KpiGrid';
import { SectionCard } from '../components/common/SectionCard';
import { PageHeader } from '../components/PageHeader';
import { SystemTelemetryBar } from '../components/SystemTelemetryBar';
import { useI18n } from '../i18n/context';
import { formatBytes, formatDateTime, formatMediaSummary, formatPercent } from '../utils/format';
import {
  findCameraName,
  formatCameraMode,
  formatCameraState,
  formatEventSource,
  formatEventType,
} from '../utils/labels';
import { usePollingQuery } from '../utils/usePollingQuery';

interface OverviewPageData {
  overview: OverviewResponse;
  cameras: Camera[];
  events: CameraEvent[];
}

function cameraStateColor(state: string): ChipProps['color'] {
  switch (state.toLowerCase()) {
    case 'recording':
    case 'online':
    case 'streaming':
      return 'success';
    case 'connecting':
    case 'reconnecting':
    case 'privacy':
      return 'warning';
    case 'offline':
    case 'error':
      return 'error';
    default:
      return 'default';
  }
}

function CameraStatusSection({ cameras }: { cameras: Camera[] }) {
  const { t } = useI18n();

  return (
    <SectionCard
      testId="overview-cameras-card"
      icon={<VideocamOutlinedIcon fontSize="small" color="primary" />}
      title={t('overview.camerasTitle')}
      actions={
        <Button
          component={RouterLink}
          to="/live"
          size="small"
          variant="outlined"
          endIcon={<ArrowForwardIcon />}
        >
          {t('overview.openLiveWall')}
        </Button>
      }
    >
      {cameras.length === 0 ? (
        <>
          <EmptyState message={t('live.empty')} />
          <Stack alignItems="center" sx={{ pb: 1 }}>
            <Button component={RouterLink} to="/cameras" variant="contained" size="small">
              {t('live.manageCameras')}
            </Button>
          </Stack>
        </>
      ) : (
        <Box
          sx={{
            display: 'grid',
            gap: 1.5,
            gridTemplateColumns: {
              xs: '1fr',
              sm: 'repeat(2, minmax(0, 1fr))',
              lg: 'repeat(3, minmax(0, 1fr))',
            },
          }}
        >
          {cameras.map((cam) => {
            const rt = cam.runtime;
            const rawState = rt?.privacy_active ? 'privacy' : rt?.state || 'offline';
            const summary = rt
              ? formatMediaSummary({
                  videoCodec: rt.video_codec,
                  audioCodec: rt.audio_codec,
                  width: rt.width,
                  height: rt.height,
                  fps: rt.fps,
                })
              : '';
            return (
              <Card key={cam.id} variant="outlined" sx={{ minWidth: 0 }}>
                <CardActionArea component={RouterLink} to="/live" sx={{ height: '100%' }}>
                  <CardContent sx={{ p: 1.5, '&:last-child': { pb: 1.5 } }}>
                    <Stack
                      direction="row"
                      spacing={1}
                      alignItems="center"
                      justifyContent="space-between"
                      sx={{ mb: 0.75 }}
                    >
                      <Typography variant="body2" fontWeight={600} noWrap title={cam.name}>
                        {cam.name}
                      </Typography>
                      <Chip
                        size="small"
                        color={cameraStateColor(rawState)}
                        label={formatCameraState(t, rawState)}
                        sx={{ flexShrink: 0 }}
                      />
                    </Stack>
                    <Stack
                      direction="row"
                      spacing={0.75}
                      alignItems="center"
                      justifyContent="space-between"
                      flexWrap="wrap"
                      useFlexGap
                    >
                      <Typography variant="caption" color="text.secondary">
                        {formatCameraMode(t, cam.mode)}
                      </Typography>
                      {summary && (
                        <Typography
                          variant="caption"
                          color="text.secondary"
                          sx={{ fontVariantNumeric: 'tabular-nums' }}
                          noWrap
                        >
                          {summary}
                        </Typography>
                      )}
                    </Stack>
                  </CardContent>
                </CardActionArea>
              </Card>
            );
          })}
        </Box>
      )}
    </SectionCard>
  );
}

function RecentEventsSection({ cameras, events }: { cameras: Camera[]; events: CameraEvent[] }) {
  const { locale, t } = useI18n();

  return (
    <SectionCard
      testId="overview-events-card"
      icon={<NotificationsActiveOutlinedIcon fontSize="small" color="primary" />}
      title={t('overview.recentEventsTitle')}
      actions={
        <Button
          component={RouterLink}
          to="/events"
          size="small"
          variant="outlined"
          endIcon={<ArrowForwardIcon />}
        >
          {t('overview.viewAllEvents')}
        </Button>
      }
    >
      {events.length === 0 ? (
        <EmptyState message={t('overview.noEvents')} />
      ) : (
        <Stack divider={<Divider flexItem />} spacing={1.25}>
          {events.map((evt) => (
            <Stack
              key={evt.id}
              direction={{ xs: 'column', sm: 'row' }}
              spacing={1}
              justifyContent="space-between"
              alignItems={{ xs: 'flex-start', sm: 'center' }}
            >
              <Box sx={{ minWidth: 0, flex: 1 }}>
                <Stack
                  direction="row"
                  spacing={0.75}
                  alignItems="center"
                  flexWrap="wrap"
                  useFlexGap
                >
                  <Typography variant="body2" fontWeight={600}>
                    {findCameraName(cameras, evt.camera_id, evt.camera_name)}
                  </Typography>
                  <Chip size="small" color="primary" label={formatEventType(t, evt.type)} />
                  <Chip size="small" variant="outlined" label={formatEventSource(t, evt.source)} />
                </Stack>
                {evt.summary && (
                  <Typography variant="caption" color="text.secondary" display="block" noWrap>
                    {evt.summary}
                  </Typography>
                )}
              </Box>
              <Typography
                variant="caption"
                color="text.secondary"
                sx={{ whiteSpace: 'nowrap', fontVariantNumeric: 'tabular-nums', flexShrink: 0 }}
              >
                {formatDateTime(evt.occurred_at, locale)}
              </Typography>
            </Stack>
          ))}
        </Stack>
      )}
    </SectionCard>
  );
}

export function OverviewPage() {
  const { t } = useI18n();

  const fetcher = useCallback(async (signal: AbortSignal): Promise<OverviewPageData> => {
    const [overview, cameras, eventResp] = await Promise.all([
      api.getOverview(signal),
      api.listCameras(signal).catch(() => []),
      api.listEvents({ limit: 5 }, signal).catch(() => ({ events: [], total: 0 })),
    ]);
    return { overview, cameras, events: eventResp.events };
  }, []);

  const { data, loading, error, clearError, reload } = usePollingQuery(fetcher, 4000, [
    'cameras',
    'overview',
    'events',
    'recordings',
    'storage',
  ]);

  const overview = data?.overview;
  let storagePct = 0;
  if (overview) {
    storagePct =
      overview.storage.max_bytes > 0
        ? formatPercent(overview.storage.used_bytes, overview.storage.max_bytes)
        : formatPercent(
            Math.max(0, overview.storage.disk_total_bytes - overview.storage.disk_free_bytes),
            overview.storage.disk_total_bytes,
          );
  }

  return (
    <Box>
      <PageHeader
        title={t('overview.title')}
        subtitle={t('overview.subtitle')}
        actions={
          <Button
            variant="outlined"
            startIcon={<RefreshIcon />}
            onClick={reload}
            disabled={loading}
          >
            {t('common.refresh')}
          </Button>
        }
      />

      {error && (
        <Alert severity="error" onClose={clearError} sx={{ mb: 2 }}>
          {error}
        </Alert>
      )}

      {!data && loading && (
        <Card>
          <LoadingSpinner />
        </Card>
      )}

      {data && overview && (
        <Stack spacing={{ xs: 2, sm: 3 }}>
          <KpiGrid>
            <KpiCard
              label={t('live.kpi.online')}
              value={`${overview.cameras.online}/${overview.cameras.total}`}
              footer={t('live.kpi.onlineDetail', {
                online: overview.cameras.online,
                offline: overview.cameras.offline,
                total: overview.cameras.total,
              })}
            />
            <KpiCard
              label={t('live.kpi.recording')}
              value={overview.cameras.recording}
              footer={t('live.kpi.recordingDetail', {
                segments: overview.recordings.segment_count,
                duration: overview.recordings.segment_duration_minutes,
              })}
            />
            <KpiCard
              label={t('live.kpi.events')}
              value={overview.events_24h}
              footer={t('live.kpi.eventsDetail')}
            />
            <KpiCard
              label={t('live.kpi.storage')}
              value={`${storagePct}%`}
              bar={
                <LinearProgress
                  variant="determinate"
                  value={storagePct}
                  sx={{ height: 6, borderRadius: 99, mb: 1 }}
                />
              }
              footer={
                overview.storage.max_bytes > 0
                  ? t('live.kpi.storageQuotaDetail', {
                      used: formatBytes(overview.storage.used_bytes),
                      quota: formatBytes(overview.storage.max_bytes),
                      free: formatBytes(overview.storage.disk_free_bytes),
                    })
                  : t('live.kpi.storageDetail', {
                      used: formatBytes(overview.storage.used_bytes),
                      free: formatBytes(overview.storage.disk_free_bytes),
                      total: formatBytes(overview.storage.disk_total_bytes),
                    })
              }
            />
          </KpiGrid>

          {overview.telemetry && <SystemTelemetryBar telemetry={overview.telemetry} />}

          <CameraStatusSection cameras={data.cameras} />

          <RecentEventsSection cameras={data.cameras} events={data.events} />
        </Stack>
      )}
    </Box>
  );
}
