import { useCallback } from 'react';
import { Link as RouterLink } from 'react-router-dom';
import Alert from '@mui/material/Alert';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Card from '@mui/material/Card';
import CardActionArea from '@mui/material/CardActionArea';
import CardContent from '@mui/material/CardContent';
import Chip from '@mui/material/Chip';
import Divider from '@mui/material/Divider';
import LinearProgress from '@mui/material/LinearProgress';
import Stack from '@mui/material/Stack';
import Typography from '@mui/material/Typography';
import ArrowForwardIcon from '@mui/icons-material/ArrowForward';
import FiberManualRecordOutlinedIcon from '@mui/icons-material/FiberManualRecordOutlined';
import NotificationsActiveOutlinedIcon from '@mui/icons-material/NotificationsActiveOutlined';
import RefreshIcon from '@mui/icons-material/Refresh';
import StorageOutlinedIcon from '@mui/icons-material/StorageOutlined';
import VideocamOutlinedIcon from '@mui/icons-material/VideocamOutlined';
import { api } from '../api/client';
import type { Camera, CameraEvent, OverviewResponse } from '../api/types';
import { EmptyState, LoadingSpinner } from '../components/common/AsyncTableContainer';
import { EventBadges } from '../components/common/EventBadges';
import { KpiCard } from '../components/common/KpiCard';
import { KpiGrid } from '../components/common/KpiGrid';
import { SectionCard } from '../components/common/SectionCard';
import { PageHeader } from '../components/PageHeader';
import { SystemTelemetryBar } from '../components/SystemTelemetryBar';
import { useI18n } from '../i18n/context';
import { formatBytes, formatDateTime, formatMediaSummary, formatPercent } from '../utils/format';
import { cameraStatus, findCameraName, formatCameraMode, formatCameraState } from '../utils/labels';
import { usePollingQuery } from '../utils/usePollingQuery';

interface OverviewPageData {
  overview: OverviewResponse;
  cameras: Camera[];
  events: CameraEvent[];
}

function CameraStatusSection({ cameras }: { cameras: Camera[] }) {
  const { t } = useI18n();

  return (
    <SectionCard
      testId="overview-cameras-card"
      icon={<VideocamOutlinedIcon fontSize="small" sx={{ color: 'text.secondary' }} />}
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
        <EmptyState
          icon={<VideocamOutlinedIcon />}
          message={t('live.empty')}
          action={
            <Button component={RouterLink} to="/cameras" variant="contained" size="small">
              {t('live.manageCameras')}
            </Button>
          }
        />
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
            const status = cameraStatus(cam);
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
              <Card
                key={cam.id}
                variant="outlined"
                sx={{
                  minWidth: 0,
                  transition: 'border-color 150ms ease',
                  '&:hover': { borderColor: 'primary.main' },
                }}
              >
                <CardActionArea component={RouterLink} to="/live" sx={{ height: '100%' }}>
                  <CardContent sx={{ p: 1.5, '&:last-child': { pb: 1.5 } }}>
                    <Stack
                      direction="row"
                      spacing={1}
                      alignItems="center"
                      justifyContent="space-between"
                      sx={{ mb: 0.75 }}
                    >
                      <Stack
                        direction="row"
                        spacing={0.75}
                        alignItems="center"
                        sx={{ minWidth: 0 }}
                      >
                        <Box
                          component="span"
                          sx={{
                            width: 8,
                            height: 8,
                            borderRadius: '50%',
                            flexShrink: 0,
                            bgcolor:
                              status.color === 'default' ? 'text.disabled' : `${status.color}.main`,
                          }}
                        />
                        <Typography variant="body2" fontWeight={600} noWrap title={cam.name}>
                          {cam.name}
                        </Typography>
                      </Stack>
                      <Chip
                        size="small"
                        color={status.color}
                        label={formatCameraState(t, status.key)}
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
                          sx={{
                            fontVariantNumeric: 'tabular-nums',
                            minWidth: 0,
                            maxWidth: '100%',
                          }}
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
      icon={<NotificationsActiveOutlinedIcon fontSize="small" sx={{ color: 'text.secondary' }} />}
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
              alignItems={{ xs: 'stretch', sm: 'center' }}
            >
              <Box sx={{ minWidth: 0, flex: 1, maxWidth: '100%' }}>
                <Stack
                  direction="row"
                  spacing={0.75}
                  alignItems="center"
                  flexWrap="wrap"
                  useFlexGap
                >
                  <Typography variant="body2" fontWeight={600} sx={{ overflowWrap: 'anywhere' }}>
                    {findCameraName(cameras, evt.camera_id, evt.camera_name)}
                  </Typography>
                  <EventBadges event={evt} />
                </Stack>
                {evt.summary && (
                  <Typography
                    variant="caption"
                    color="text.secondary"
                    display="block"
                    sx={{ mt: 0.25, overflowWrap: 'anywhere' }}
                  >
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
              icon={<VideocamOutlinedIcon fontSize="small" />}
              label={t('live.kpi.online')}
              value={`${overview.cameras.online}/${overview.cameras.total}`}
              footer={t('live.kpi.onlineDetail', {
                online: overview.cameras.online,
                offline: overview.cameras.offline,
                total: overview.cameras.total,
              })}
            />
            <KpiCard
              icon={<FiberManualRecordOutlinedIcon fontSize="small" />}
              label={t('live.kpi.recording')}
              value={overview.cameras.recording}
              footer={t('live.kpi.recordingDetail', {
                segments: overview.recordings.segment_count,
                duration: overview.recordings.segment_duration_minutes,
              })}
            />
            <KpiCard
              icon={<NotificationsActiveOutlinedIcon fontSize="small" />}
              label={t('live.kpi.events')}
              value={overview.events_24h}
              footer={t('live.kpi.eventsDetail')}
            />
            <KpiCard
              icon={<StorageOutlinedIcon fontSize="small" />}
              label={t('live.kpi.storage')}
              value={`${storagePct}%`}
              bar={
                <LinearProgress
                  variant="determinate"
                  value={storagePct}
                  sx={{ height: 5, borderRadius: '3px', mb: 1 }}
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
