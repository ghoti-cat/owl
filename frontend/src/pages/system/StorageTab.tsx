import { useCallback, useState, type ReactNode } from 'react';
import Alert from '@mui/material/Alert';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Card from '@mui/material/Card';
import Chip from '@mui/material/Chip';
import LinearProgress from '@mui/material/LinearProgress';
import Stack from '@mui/material/Stack';
import Tooltip from '@mui/material/Tooltip';
import Typography from '@mui/material/Typography';
import AutoAwesomeOutlinedIcon from '@mui/icons-material/AutoAwesomeOutlined';
import CleaningServicesOutlinedIcon from '@mui/icons-material/CleaningServicesOutlined';
import ErrorOutlineIcon from '@mui/icons-material/ErrorOutline';
import MemoryOutlinedIcon from '@mui/icons-material/MemoryOutlined';
import RefreshIcon from '@mui/icons-material/Refresh';
import StorageOutlinedIcon from '@mui/icons-material/StorageOutlined';
import { api } from '../../api/client';
import type { OverviewResponse, SystemDiskMetrics, SystemPolicySettings } from '../../api/types';
import { CapacityBar } from '../../components/CapacityBar';
import { LoadingSpinner } from '../../components/common/AsyncTableContainer';
import { useNotify } from '../../components/common/notificationContext';
import { SectionCard } from '../../components/common/SectionCard';
import { InlineCode, MonoBadge } from '../../components/MonoBadge';
import { useI18n } from '../../i18n/context';
import type { TranslationKey } from '../../i18n/en';
import { clampPercent, errorMessage, formatBytes, usageSeverityColor } from '../../utils/format';
import { usePollingQuery } from '../../utils/usePollingQuery';
import { StoragePolicyCard } from './StoragePolicyCard';

interface StorageTabData {
  overview: OverviewResponse;
  settings: SystemPolicySettings | null;
}

function InfoCell({
  label,
  labelEnd,
  value,
  inlineIfFits = false,
}: {
  label: string;
  labelEnd?: ReactNode;
  value: ReactNode;
  inlineIfFits?: boolean;
}) {
  return (
    <Box
      sx={{
        p: 1.5,
        border: 1,
        borderColor: 'divider',
        borderRadius: 1.5,
        minWidth: 0,
      }}
    >
      {inlineIfFits ? (
        <Stack direction="row" spacing={1} alignItems="center" flexWrap="wrap" useFlexGap>
          <Stack direction="row" spacing={0.5} alignItems="center" sx={{ flexShrink: 0 }}>
            <Typography variant="caption" color="text.secondary">
              {label}
            </Typography>
            {labelEnd}
          </Stack>
          <Box sx={{ maxWidth: '100%' }}>{value}</Box>
        </Stack>
      ) : (
        <>
          <Stack direction="row" spacing={0.5} alignItems="center" sx={{ mb: 0.5 }}>
            <Typography variant="caption" color="text.secondary">
              {label}
            </Typography>
            {labelEnd}
          </Stack>
          <Box>{value}</Box>
        </>
      )}
    </Box>
  );
}

function MonitoredDisksCard({ disks }: { disks: SystemDiskMetrics[] }) {
  const { t } = useI18n();
  return (
    <SectionCard
      testId="monitored-disks-card"
      icon={<StorageOutlinedIcon fontSize="small" color="primary" />}
      title={t('storage.disksTitle')}
    >
      <Box
        sx={{
          display: 'grid',
          gap: 1.5,
          gridTemplateColumns: { xs: '1fr', md: 'repeat(2, minmax(0, 1fr))' },
        }}
      >
        {disks.map((disk) => {
          const pct = clampPercent(disk.usage_percent);
          return (
            <Box
              key={disk.path}
              sx={{ p: 1.5, border: 1, borderColor: 'divider', borderRadius: 1.5, minWidth: 0 }}
            >
              <Stack
                direction="row"
                justifyContent="space-between"
                alignItems="center"
                spacing={1}
                sx={{ mb: 0.75 }}
              >
                <Typography variant="body2" fontWeight={600} noWrap title={disk.path}>
                  {disk.label || disk.path}
                </Typography>
                <Typography
                  variant="caption"
                  fontWeight={700}
                  sx={{ fontVariantNumeric: 'tabular-nums', flexShrink: 0 }}
                >
                  {`${pct}%`}
                </Typography>
              </Stack>
              <LinearProgress
                variant="determinate"
                value={pct}
                color={usageSeverityColor(pct)}
                sx={{ height: 6, borderRadius: 99, mb: 0.75 }}
              />
              <Stack
                direction="row"
                justifyContent="space-between"
                alignItems="center"
                spacing={1}
                flexWrap="wrap"
                useFlexGap
              >
                <MonoBadge value={disk.path} />
                <Typography
                  variant="caption"
                  color="text.secondary"
                  sx={{ fontVariantNumeric: 'tabular-nums' }}
                >
                  {t('telemetry.diskDetail', {
                    used: formatBytes(disk.used_bytes),
                    total: formatBytes(disk.total_bytes),
                    free: formatBytes(disk.free_bytes),
                  })}
                </Typography>
              </Stack>
            </Box>
          );
        })}
      </Box>
    </SectionCard>
  );
}

interface ServiceStatus {
  color: 'default' | 'success' | 'warning' | 'error';
  label: TranslationKey;
}

function encoderStatus(
  ffmpegAvailable: boolean,
  selected: string,
  configured: string,
): ServiceStatus {
  // Finding the FFmpeg executable does not guarantee a working H.264 encoder.
  if (!ffmpegAvailable) return { color: 'error', label: 'storage.hwaccelUnavailable' };
  if (selected === 'unavailable') return { color: 'error', label: 'storage.hwaccelNoEncoder' };
  if (configured === 'none' || selected === 'none') {
    return { color: 'default', label: 'storage.hwaccelDisabled' };
  }
  if (
    selected === 'software' ||
    selected === 'cpu' ||
    (configured === 'vaapi' && selected === 'vaapi_qp')
  ) {
    return { color: 'warning', label: 'storage.hwaccelFallback' };
  }
  return { color: 'success', label: 'storage.hwaccelAvailable' };
}

function HwaccelStatusCard({ hwaccel }: { hwaccel: NonNullable<OverviewResponse['hwaccel']> }) {
  const { t } = useI18n();
  const selected = hwaccel.selected_backend?.trim().toLowerCase() || 'unavailable';
  const configured = hwaccel.configured?.trim().toLowerCase() || 'auto';
  const { color, label } = encoderStatus(hwaccel.ffmpeg_available, selected, configured);

  return (
    <SectionCard
      sx={{ height: '100%' }}
      icon={<MemoryOutlinedIcon fontSize="small" color="primary" />}
      title={t('storage.hwaccelTitle')}
      actions={<Chip size="small" color={color} label={t(label)} />}
    >
      <Box
        sx={{
          display: 'grid',
          gap: 1.5,
          gridTemplateColumns: { xs: '1fr', sm: 'repeat(2, minmax(0, 1fr))' },
        }}
      >
        <InfoCell
          label={t('storage.hwaccelBackend')}
          value={
            <MonoBadge
              value={selected.toUpperCase()}
              tone={color === 'default' ? 'neutral' : color}
            />
          }
        />
        <InfoCell
          label={t('storage.hwaccelConfigured')}
          value={<MonoBadge value={configured.toUpperCase()} />}
        />
        {hwaccel.device && (
          <InfoCell
            label={t('storage.hwaccelDevice')}
            value={<MonoBadge value={hwaccel.device} />}
          />
        )}
        {(hwaccel.available_backends.length > 0 || hwaccel.detail) && (
          <InfoCell
            label={t('storage.hwaccelBackends')}
            labelEnd={
              hwaccel.detail ? (
                <Tooltip title={hwaccel.detail} arrow>
                  <Box
                    component="span"
                    tabIndex={0}
                    role="img"
                    aria-label={hwaccel.detail}
                    data-testid="hwaccel-detail-hint"
                    sx={{
                      display: 'inline-flex',
                      alignItems: 'center',
                      color:
                        color === 'warning' || color === 'error'
                          ? `${color}.main`
                          : 'text.secondary',
                      cursor: 'help',
                    }}
                  >
                    <ErrorOutlineIcon sx={{ fontSize: 15 }} />
                  </Box>
                </Tooltip>
              ) : undefined
            }
            value={
              hwaccel.available_backends.length > 0 ? (
                <Stack direction="row" spacing={0.5} flexWrap="wrap" useFlexGap>
                  {hwaccel.available_backends.map((backend) => (
                    <MonoBadge key={backend} value={backend.toUpperCase()} />
                  ))}
                </Stack>
              ) : (
                <Typography variant="body2" color="text.secondary">
                  —
                </Typography>
              )
            }
          />
        )}
      </Box>
    </SectionCard>
  );
}

type Detector = NonNullable<OverviewResponse['detector']>;

function detectorStatus(detector: Detector): ServiceStatus {
  if (!detector.enabled) return { color: 'default', label: 'storage.detectorDisabled' };
  if (detector.ready) return { color: 'success', label: 'storage.detectorReady' };
  if (detector.last_error) return { color: 'error', label: 'storage.detectorUnavailable' };
  return { color: 'warning', label: 'storage.detectorNotReady' };
}

function DetectorStatusCard({ detector }: { detector: Detector }) {
  const { t } = useI18n();
  const { color, label } = detectorStatus(detector);

  const deviceLabel = [detector.active_device?.toUpperCase(), detector.device_name]
    .filter(Boolean)
    .join(' · ');
  const engineLabel = [detector.engine, detector.backend].filter(Boolean).join(' / ');

  return (
    <SectionCard
      sx={{ height: '100%' }}
      icon={<AutoAwesomeOutlinedIcon fontSize="small" color="primary" />}
      title={t('storage.detectorTitle')}
      actions={<Chip size="small" color={color} label={t(label)} />}
    >
      <Box
        sx={{
          display: 'grid',
          gap: 1.5,
          gridTemplateColumns: { xs: '1fr', sm: 'repeat(2, minmax(0, 1fr))' },
        }}
      >
        <InfoCell
          label={t('storage.detectorDevice')}
          value={deviceLabel ? <InlineCode value={deviceLabel} /> : '—'}
        />
        <InfoCell
          label={t('storage.detectorEngine')}
          value={engineLabel ? <MonoBadge value={engineLabel} /> : '—'}
        />
        {detector.model_path && (
          <Box sx={{ gridColumn: { sm: '1 / -1' } }}>
            <InfoCell
              label={t('storage.detectorModel')}
              value={<MonoBadge value={detector.model_path} copyable />}
              inlineIfFits
            />
          </Box>
        )}
      </Box>

      {detector.last_error && (
        <Alert severity={color === 'error' ? 'error' : 'warning'} sx={{ mt: 1.5 }}>
          {detector.last_error}
        </Alert>
      )}
    </SectionCard>
  );
}

export function StorageTab() {
  const { t } = useI18n();
  const notify = useNotify();
  const [pruning, setPruning] = useState(false);

  const fetcher = useCallback(async (signal: AbortSignal): Promise<StorageTabData> => {
    const [overview, fetchedSettings] = await Promise.all([
      api.getOverview(signal),
      api.getSystemSettings(signal).catch(() => null),
    ]);
    return { overview, settings: fetchedSettings ?? overview.settings ?? null };
  }, []);

  const {
    data,
    loading,
    error: pollError,
    clearError,
    reload,
  } = usePollingQuery(fetcher, 6000, ['storage', 'recordings', 'settings', 'cameras']);

  const overview = data?.overview ?? null;
  const settings = data?.settings ?? null;

  const handlePrune = async () => {
    setPruning(true);
    try {
      const res = await api.pruneStorage();
      if (res.deleted_segments > 0) {
        notify.success(
          t('storage.pruneResult', {
            count: res.deleted_segments,
            bytes: formatBytes(res.reclaimed_bytes),
          }),
        );
      } else {
        notify.success(t('storage.pruneNone'));
      }
      reload();
    } catch (err: unknown) {
      notify.error(errorMessage(err));
    } finally {
      setPruning(false);
    }
  };

  return (
    <Stack spacing={2.5}>
      {pollError && (
        <Alert severity="error" onClose={clearError}>
          {pollError}
        </Alert>
      )}

      {!overview && loading ? (
        <Card>
          <LoadingSpinner />
        </Card>
      ) : (
        overview && (
          <>
            <SectionCard
              title={t('storage.diskTitle')}
              actions={
                <>
                  <Button
                    size="small"
                    variant="outlined"
                    startIcon={<RefreshIcon />}
                    onClick={reload}
                    disabled={loading}
                  >
                    {t('common.refresh')}
                  </Button>
                  <Button
                    size="small"
                    variant="contained"
                    startIcon={<CleaningServicesOutlinedIcon />}
                    loading={pruning}
                    loadingPosition="start"
                    onClick={() => void handlePrune()}
                  >
                    {t('storage.pruneButton')}
                  </Button>
                </>
              }
            >
              <Box sx={{ mb: 2.5 }}>
                <CapacityBar
                  recordingsBytes={overview.storage.used_bytes}
                  diskFreeBytes={overview.storage.disk_free_bytes}
                  diskTotalBytes={overview.storage.disk_total_bytes}
                  quotaBytes={overview.storage.max_bytes}
                />
              </Box>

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
                <InfoCell
                  label={t('storage.recordingsDir')}
                  value={<MonoBadge value={overview.storage.recordings_dir} copyable />}
                />
                <InfoCell
                  label={t('storage.segmentDuration')}
                  value={
                    <Typography variant="body2" fontWeight={600}>
                      {t('storage.segmentMinutes', {
                        minutes: overview.recordings.segment_duration_minutes,
                      })}
                    </Typography>
                  }
                />
                <InfoCell
                  label={t('storage.defaultRetention')}
                  value={
                    <Typography variant="body2" fontWeight={600}>
                      {t('storage.retentionDays', {
                        days: overview.storage.default_retention_days,
                      })}
                    </Typography>
                  }
                />
                <InfoCell
                  label={t('storage.quota')}
                  value={
                    <Typography variant="body2" fontWeight={600}>
                      {overview.storage.max_bytes > 0
                        ? formatBytes(overview.storage.max_bytes)
                        : t('storage.quotaUnlimited')}
                    </Typography>
                  }
                />
                <InfoCell
                  label={t('storage.rtspRelay')}
                  value={
                    <Stack
                      direction="row"
                      spacing={1}
                      alignItems="center"
                      flexWrap="wrap"
                      useFlexGap
                    >
                      <Chip
                        size="small"
                        color={overview.rtsp_relay.enabled ? 'success' : 'default'}
                        label={
                          overview.rtsp_relay.enabled ? t('common.enabled') : t('common.disabled')
                        }
                      />
                      {overview.rtsp_relay.enabled && overview.rtsp_relay.listen_addr && (
                        <MonoBadge value={overview.rtsp_relay.listen_addr} />
                      )}
                    </Stack>
                  }
                />
              </Box>
            </SectionCard>

            {overview.telemetry && overview.telemetry.disks.length > 1 && (
              <MonitoredDisksCard disks={overview.telemetry.disks} />
            )}

            {settings && (
              <StoragePolicyCard
                settings={settings}
                onSaved={() => {
                  notify.success(t('storage.policySaved'));
                  reload();
                }}
                onError={(msg) => notify.error(msg)}
              />
            )}

            {(overview.hwaccel || overview.detector) && (
              <Box
                sx={{
                  display: 'grid',
                  gap: 2.5,
                  gridTemplateColumns: { xs: '1fr', lg: 'repeat(2, minmax(0, 1fr))' },
                }}
              >
                {overview.hwaccel && <HwaccelStatusCard hwaccel={overview.hwaccel} />}
                {overview.detector && <DetectorStatusCard detector={overview.detector} />}
              </Box>
            )}
          </>
        )
      )}
    </Stack>
  );
}
