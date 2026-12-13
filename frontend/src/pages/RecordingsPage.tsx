import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import dayjs, { type Dayjs } from 'dayjs';
import 'dayjs/locale/zh-cn';
import Alert from '@mui/material/Alert';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Card from '@mui/material/Card';
import CardContent from '@mui/material/CardContent';
import Chip, { type ChipProps } from '@mui/material/Chip';
import CircularProgress from '@mui/material/CircularProgress';
import Divider from '@mui/material/Divider';
import IconButton from '@mui/material/IconButton';
import Stack from '@mui/material/Stack';
import { useTheme } from '@mui/material/styles';
import TableBody from '@mui/material/TableBody';
import TableCell from '@mui/material/TableCell';
import TableHead from '@mui/material/TableHead';
import TableRow from '@mui/material/TableRow';
import Tooltip from '@mui/material/Tooltip';
import Typography from '@mui/material/Typography';
import useMediaQuery from '@mui/material/useMediaQuery';
import ChevronLeftIcon from '@mui/icons-material/ChevronLeft';
import ChevronRightIcon from '@mui/icons-material/ChevronRight';
import DeleteOutlineIcon from '@mui/icons-material/DeleteOutline';
import DownloadIcon from '@mui/icons-material/Download';
import PlayArrowIcon from '@mui/icons-material/PlayArrow';
import RefreshIcon from '@mui/icons-material/Refresh';
import { AdapterDayjs } from '@mui/x-date-pickers/AdapterDayjs';
import { DatePicker } from '@mui/x-date-pickers/DatePicker';
import { LocalizationProvider } from '@mui/x-date-pickers/LocalizationProvider';
import { api, buildRecordingStreamUrl } from '../api/client';
import type { CameraEvent, RecordingSegment, RecordingStatus } from '../api/types';
import { useAuth } from '../auth/context';
import { AsyncTableContainer, EmptyState } from '../components/common/AsyncTableContainer';
import { BackedUpChip } from '../components/common/BackedUpChip';
import { useNotify } from '../components/common/notificationContext';
import { ConfirmDialog } from '../components/ConfirmDialog';
import { MonoBadge } from '../components/MonoBadge';
import { PageHeader } from '../components/PageHeader';
import { useI18n } from '../i18n/context';
import { useRealtimeTopics } from '../realtime/realtimeContext';
import { MONO_FONT_FAMILY } from '../theme/palette';
import {
  dayRangeIso,
  errorMessage,
  formatBytes,
  formatClock,
  formatDateTime,
  formatDurationMs,
  formatMediaSummary,
  localDateInputValue,
} from '../utils/format';
import { findCameraName } from '../utils/labels';
import { useConfirmAction, useQuery } from '../utils/usePollingQuery';
import {
  RecordingCameraSelector,
  type RecordingSyncMode,
} from './recordings/RecordingCameraSelector';
import { RecordingSyncPlayer, type SyncCameraSlot } from './RecordingSyncPlayer';
import { RecordingTimeline, type TimelineTrack } from './RecordingTimeline';

const MAX_SYNC_CAMERAS = 4;
const RECORDINGS_BG_POLL_MS = 10_000;
const RECORDINGS_SSE_DEBOUNCE_MS = 300;
const RECORDINGS_SSE_TOPICS = ['recordings', 'events', 'backups'] as const;

const STATUS_COLORS: Record<RecordingStatus, ChipProps['color']> = {
  recording: 'error',
  completed: 'success',
  corrupted: 'warning',
};

function findSegmentCoveringMs(
  sorted: RecordingSegment[],
  targetMs: number,
): { segment: RecordingSegment; seekSec: number } | null {
  for (const seg of sorted) {
    if (seg.status === 'corrupted') continue;
    const startMs = Date.parse(seg.started_at);
    if (Number.isNaN(startMs)) continue;
    const hasEnded = Boolean(seg.ended_at);
    const endMs = seg.ended_at
      ? Date.parse(seg.ended_at)
      : startMs + Math.max(seg.duration_ms, 15 * 60 * 1000);
    if (Number.isNaN(endMs)) continue;
    const inRange = hasEnded
      ? targetMs >= startMs && targetMs < endMs
      : targetMs >= startMs && targetMs <= endMs;
    if (inRange) {
      return { segment: seg, seekSec: (targetMs - startMs) / 1000 };
    }
  }
  return null;
}

function pickInitialPlayheadMs(
  recordings: RecordingSegment[],
  pendingAtIso: string,
  pendingRecId: string,
): number | null {
  const at = Date.parse(pendingAtIso);
  if (pendingRecId) {
    const found = recordings.find((r) => r.id === pendingRecId && r.status !== 'corrupted');
    if (found) {
      // The triggering event can precede the first recorded keyframe.
      const start = Date.parse(found.started_at);
      if (Number.isFinite(start)) return Number.isFinite(at) ? Math.max(at, start) : start;
    }
  }
  if (Number.isFinite(at)) return at;
  const playable = recordings.filter((r) => r.status !== 'corrupted');
  const latest = playable[playable.length - 1];
  if (!latest) return null;
  const parsed = Date.parse(latest.started_at);
  return Number.isNaN(parsed) ? null : parsed;
}

function renderCodecInfo(seg: RecordingSegment) {
  const summary = formatMediaSummary({
    videoCodec: seg.video_codec,
    audioCodec: seg.audio_codec,
    codecSeparator: ' / ',
    width: seg.width,
    height: seg.height,
  });
  return summary ? <MonoBadge value={summary} /> : '—';
}

function SegmentActions({
  segment,
  isSelected,
  isAdmin,
  streamToken,
  touchFriendly,
  onSeekTimestamp,
  onDelete,
}: {
  segment: RecordingSegment;
  isSelected: boolean;
  isAdmin: boolean;
  streamToken: string;
  touchFriendly?: boolean;
  onSeekTimestamp: (tsMs: number, seg?: RecordingSegment) => void;
  onDelete: (seg: RecordingSegment) => void;
}) {
  const { t } = useI18n();
  const isCorrupted = segment.status === 'corrupted';
  const btnSx = touchFriendly ? { minHeight: 40, flex: '1 1 auto' } : undefined;

  return (
    <Stack direction="row" spacing={0.75} flexWrap={touchFriendly ? 'wrap' : 'nowrap'} useFlexGap>
      <Button
        size="small"
        variant={isSelected ? 'contained' : 'outlined'}
        startIcon={<PlayArrowIcon fontSize="small" />}
        disabled={isCorrupted}
        sx={btnSx}
        onClick={() => {
          const start = Date.parse(segment.started_at);
          if (!Number.isNaN(start)) {
            onSeekTimestamp(start, segment);
          }
        }}
      >
        {t('recordings.play')}
      </Button>
      <Button
        size="small"
        variant="outlined"
        component={isCorrupted ? 'button' : 'a'}
        href={isCorrupted ? undefined : buildRecordingStreamUrl(segment.id, streamToken, true)}
        download={isCorrupted ? undefined : true}
        disabled={isCorrupted}
        startIcon={<DownloadIcon fontSize="small" />}
        sx={btnSx}
      >
        {t('common.download')}
      </Button>
      {isAdmin && (
        <Button
          size="small"
          color="error"
          variant="outlined"
          startIcon={<DeleteOutlineIcon fontSize="small" />}
          disabled={segment.status === 'recording'}
          sx={btnSx}
          onClick={() => onDelete(segment)}
        >
          {t('common.delete')}
        </Button>
      )}
    </Stack>
  );
}

interface SegmentListProps {
  recordings: RecordingSegment[];
  loading: boolean;
  showCameraCol: boolean;
  selectedRecordingIds: Set<string>;
  isAdmin: boolean;
  streamToken: string;
  cameraNameOf: (camId: string) => string;
  onSeekTimestamp: (tsMs: number, seg?: RecordingSegment) => void;
  onDelete: (seg: RecordingSegment) => void;
}

function RecordingSegmentTable({
  recordings,
  loading,
  showCameraCol,
  selectedRecordingIds,
  isAdmin,
  streamToken,
  cameraNameOf,
  onSeekTimestamp,
  onDelete,
}: SegmentListProps) {
  const { t } = useI18n();

  return (
    <Card>
      <AsyncTableContainer
        loading={loading && recordings.length === 0}
        empty={recordings.length === 0}
        emptyMessage={t('recordings.timelineEmpty')}
      >
        <TableHead>
          <TableRow>
            {showCameraCol && <TableCell>{t('recordings.col.camera')}</TableCell>}
            <TableCell>{t('recordings.col.time')}</TableCell>
            <TableCell>{t('recordings.col.trigger')}</TableCell>
            <TableCell>{t('recordings.col.status')}</TableCell>
            <TableCell>{t('recordings.col.duration')}</TableCell>
            <TableCell>{t('recordings.col.size')}</TableCell>
            <TableCell>{t('recordings.col.codec')}</TableCell>
            <TableCell>{t('common.actions')}</TableCell>
          </TableRow>
        </TableHead>
        <TableBody>
          {recordings.map((seg) => {
            const isSelected = selectedRecordingIds.has(seg.id);
            return (
              <TableRow key={seg.id} hover selected={isSelected}>
                {showCameraCol && (
                  <TableCell sx={{ whiteSpace: 'nowrap', fontWeight: 600 }}>
                    {seg.camera_name || cameraNameOf(seg.camera_id)}
                  </TableCell>
                )}
                <TableCell sx={{ whiteSpace: 'nowrap', fontVariantNumeric: 'tabular-nums' }}>
                  {formatClock(seg.started_at)}
                  {seg.ended_at ? ` – ${formatClock(seg.ended_at)}` : ''}
                </TableCell>
                <TableCell sx={{ whiteSpace: 'nowrap' }}>
                  <Chip
                    size="small"
                    variant="outlined"
                    color={seg.trigger === 'event' ? 'secondary' : 'primary'}
                    label={t(`recordings.trigger.${seg.trigger}`)}
                  />
                </TableCell>
                <TableCell sx={{ whiteSpace: 'nowrap' }}>
                  <Stack direction="row" spacing={0.75} alignItems="center">
                    <Chip
                      size="small"
                      color={STATUS_COLORS[seg.status] ?? 'default'}
                      label={t(`recordings.status.${seg.status}`)}
                    />
                    <BackedUpChip count={seg.backed_up_count} />
                  </Stack>
                </TableCell>
                <TableCell sx={{ whiteSpace: 'nowrap', fontVariantNumeric: 'tabular-nums' }}>
                  {formatDurationMs(seg.duration_ms)}
                </TableCell>
                <TableCell sx={{ whiteSpace: 'nowrap', fontVariantNumeric: 'tabular-nums' }}>
                  {formatBytes(seg.size_bytes)}
                </TableCell>
                <TableCell sx={{ whiteSpace: 'nowrap' }}>{renderCodecInfo(seg)}</TableCell>
                <TableCell sx={{ whiteSpace: 'nowrap' }}>
                  <SegmentActions
                    segment={seg}
                    isSelected={isSelected}
                    isAdmin={isAdmin}
                    streamToken={streamToken}
                    onSeekTimestamp={onSeekTimestamp}
                    onDelete={onDelete}
                  />
                </TableCell>
              </TableRow>
            );
          })}
        </TableBody>
      </AsyncTableContainer>
    </Card>
  );
}

function RecordingSegmentCards({
  recordings,
  loading,
  showCameraCol,
  selectedRecordingIds,
  isAdmin,
  streamToken,
  cameraNameOf,
  onSeekTimestamp,
  onDelete,
}: SegmentListProps) {
  const { t } = useI18n();

  if (loading && recordings.length === 0) {
    return (
      <Card>
        <Stack alignItems="center" justifyContent="center" sx={{ py: 4 }}>
          <CircularProgress size={26} />
        </Stack>
      </Card>
    );
  }

  if (recordings.length === 0) {
    return (
      <Card>
        <EmptyState message={t('recordings.timelineEmpty')} />
      </Card>
    );
  }

  return (
    <Stack spacing={1.25} data-testid="recordings-mobile-cards">
      {recordings.map((seg) => {
        const isSelected = selectedRecordingIds.has(seg.id);
        return (
          <Card
            key={seg.id}
            data-testid={`recording-segment-card-${seg.id}`}
            sx={{
              borderColor: isSelected ? 'primary.main' : undefined,
              boxShadow: isSelected ? '0 0 0 1px rgba(0, 184, 148, 0.35)' : undefined,
            }}
          >
            <CardContent sx={{ p: 1.5, '&:last-child': { pb: 1.5 } }}>
              <Stack spacing={1}>
                <Stack
                  direction="row"
                  justifyContent="space-between"
                  alignItems="center"
                  spacing={1}
                  flexWrap="wrap"
                  useFlexGap
                >
                  <Typography
                    variant="subtitle2"
                    sx={{
                      fontFamily: MONO_FONT_FAMILY,
                      fontVariantNumeric: 'tabular-nums',
                      fontWeight: 700,
                    }}
                  >
                    {formatClock(seg.started_at)}
                    {seg.ended_at ? ` – ${formatClock(seg.ended_at)}` : ''}
                  </Typography>
                  <Stack
                    direction="row"
                    spacing={0.5}
                    alignItems="center"
                    flexWrap="wrap"
                    useFlexGap
                  >
                    <Chip
                      size="small"
                      variant="outlined"
                      color={seg.trigger === 'event' ? 'secondary' : 'primary'}
                      label={t(`recordings.trigger.${seg.trigger}`)}
                    />
                    <Chip
                      size="small"
                      color={STATUS_COLORS[seg.status] ?? 'default'}
                      label={t(`recordings.status.${seg.status}`)}
                    />
                    <BackedUpChip count={seg.backed_up_count} />
                  </Stack>
                </Stack>

                <Stack
                  direction="row"
                  spacing={0.75}
                  alignItems="center"
                  flexWrap="wrap"
                  useFlexGap
                >
                  {showCameraCol && (
                    <Typography variant="caption" fontWeight={700} color="text.primary">
                      {seg.camera_name || cameraNameOf(seg.camera_id)}
                    </Typography>
                  )}
                  <MonoBadge value={formatDurationMs(seg.duration_ms)} />
                  <MonoBadge value={formatBytes(seg.size_bytes)} />
                  {renderCodecInfo(seg)}
                </Stack>

                <Divider />

                <SegmentActions
                  segment={seg}
                  isSelected={isSelected}
                  isAdmin={isAdmin}
                  streamToken={streamToken}
                  touchFriendly
                  onSeekTimestamp={onSeekTimestamp}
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

async function fetchAllPages<T extends { id: string }>(
  fetchPage: (offset: number) => Promise<{ items: T[]; total: number }>,
): Promise<T[]> {
  // New rows can shift an item onto the next page while a day is loading.
  const rows = new Map<string, T>();
  let offset = 0;
  let total: number;
  do {
    const page = await fetchPage(offset);
    if (page.items.length === 0) break;
    for (const item of page.items) rows.set(item.id, item);
    offset += page.items.length;
    total = page.total;
  } while (offset < total);
  return [...rows.values()];
}

async function fetchDayRecordingsForCameras(
  cameraIds: string[],
  from: string,
  to: string,
  signal?: AbortSignal,
): Promise<{
  recordingsByCam: Record<string, RecordingSegment[]>;
  eventsByCam: Record<string, CameraEvent[]>;
  merged: RecordingSegment[];
}> {
  const results = await Promise.all(
    cameraIds.map(async (cid) => {
      const query = { camera_id: cid, from, to, limit: 200 };
      const [recordings, events] = await Promise.all([
        fetchAllPages(async (offset) => {
          const { recordings, total } = await api.listRecordings({ ...query, offset }, signal);
          return { items: recordings, total };
        }),
        fetchAllPages(async (offset) => {
          const { events, total } = await api.listEvents({ ...query, offset }, signal);
          return { items: events, total };
        }),
      ]);
      recordings.sort((a, b) => Date.parse(a.started_at) - Date.parse(b.started_at));
      return { cid, recordings, events };
    }),
  );

  const recordingsByCam: Record<string, RecordingSegment[]> = {};
  const eventsByCam: Record<string, CameraEvent[]> = {};
  const merged: RecordingSegment[] = [];
  for (const item of results) {
    recordingsByCam[item.cid] = item.recordings;
    eventsByCam[item.cid] = item.events;
    merged.push(...item.recordings);
  }
  merged.sort((a, b) => Date.parse(a.started_at) - Date.parse(b.started_at));
  return { recordingsByCam, eventsByCam, merged };
}

function RecordingDateControls({
  dateStr,
  locale,
  isMobile,
  onSelectDate,
}: {
  dateStr: string;
  locale: 'en' | 'zh';
  isMobile: boolean;
  onSelectDate: (nextDate: string) => void;
}) {
  const { t } = useI18n();
  const todayStr = localDateInputValue();
  const parsedDate = dayjs(dateStr);
  const pickerValue = parsedDate.isValid() ? parsedDate : null;
  const iconBtnSx = { minWidth: isMobile ? 38 : 32, minHeight: isMobile ? 38 : 32 };

  const shiftDate = (deltaDays: number) => {
    const base = parsedDate.isValid() ? parsedDate : dayjs();
    onSelectDate(base.add(deltaDays, 'day').format('YYYY-MM-DD'));
  };

  return (
    <Stack
      direction="row"
      spacing={0.75}
      alignItems="center"
      justifyContent={{ xs: 'space-between', sm: 'flex-start' }}
      flexWrap="wrap"
      useFlexGap
    >
      <Tooltip title={t('recordings.prevDay')}>
        <IconButton
          size="small"
          aria-label={t('recordings.prevDay')}
          onClick={() => shiftDate(-1)}
          sx={iconBtnSx}
        >
          <ChevronLeftIcon fontSize="small" />
        </IconButton>
      </Tooltip>
      <LocalizationProvider
        dateAdapter={AdapterDayjs}
        adapterLocale={locale === 'zh' ? 'zh-cn' : 'en'}
      >
        <DatePicker
          label={t('recordings.dateLabel')}
          format="YYYY-MM-DD"
          value={pickerValue}
          onChange={(val: Dayjs | null) => {
            if (val && val.isValid()) {
              onSelectDate(val.format('YYYY-MM-DD'));
            }
          }}
          slotProps={{
            textField: {
              size: 'small',
              sx: { width: { xs: 156, sm: 170 } },
            },
          }}
        />
      </LocalizationProvider>
      <Button
        size="small"
        variant="outlined"
        onClick={() => onSelectDate(todayStr)}
        disabled={dateStr === todayStr}
        sx={{ minWidth: 'auto', px: 1.25, minHeight: isMobile ? 38 : 32 }}
      >
        {t('recordings.today')}
      </Button>
      <Tooltip title={t('recordings.nextDay')}>
        <IconButton
          size="small"
          aria-label={t('recordings.nextDay')}
          onClick={() => shiftDate(1)}
          sx={iconBtnSx}
        >
          <ChevronRightIcon fontSize="small" />
        </IconButton>
      </Tooltip>
    </Stack>
  );
}

export function RecordingsPage() {
  const { locale, t } = useI18n();
  const { isAdmin, streamToken } = useAuth();
  const notify = useNotify();
  const theme = useTheme();
  const isMobile = useMediaQuery(theme.breakpoints.down('md'));
  const [searchParams] = useSearchParams();

  const paramCameraId = searchParams.get('camera_id') ?? '';
  const paramDate = searchParams.get('date') ?? '';
  const paramRecordingId = searchParams.get('recording_id') ?? '';
  const paramAt = searchParams.get('at') ?? '';

  const [selectedCameraIds, setSelectedCameraIds] = useState<string[]>(
    paramCameraId ? [paramCameraId] : [],
  );
  const [syncMode, setSyncMode] = useState<RecordingSyncMode>('single');
  const [dateStr, setDateStr] = useState(paramDate || localDateInputValue());
  const [recordingsByCam, setRecordingsByCam] = useState<Record<string, RecordingSegment[]>>({});
  const [eventsByCam, setEventsByCam] = useState<Record<string, CameraEvent[]>>({});
  const [playheadMs, setPlayheadMs] = useState<number | null>(null);
  const [seekNonce, setSeekNonce] = useState(0);
  const [isPlaying, setIsPlaying] = useState(true);
  const [scrubbing, setScrubbing] = useState(false);
  const [speed, setSpeed] = useState<number>(1);
  const [autoAdvance, setAutoAdvance] = useState(true);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const pendingAtRef = useRef(paramAt);
  const pendingRecIdRef = useRef(paramRecordingId);
  const silentControllerRef = useRef<AbortController | null>(null);
  const sseTimerRef = useRef<number | null>(null);

  useEffect(() => {
    if (paramCameraId) setSelectedCameraIds([paramCameraId]);
    if (paramDate) setDateStr(paramDate);
    if (paramAt) pendingAtRef.current = paramAt;
    if (paramRecordingId) pendingRecIdRef.current = paramRecordingId;
  }, [paramCameraId, paramDate, paramRecordingId, paramAt]);

  const fetchCameras = useCallback((signal: AbortSignal) => api.listCameras(signal), []);
  const {
    data: camerasData,
    loading: camerasLoading,
    error: camerasError,
    clearError: clearCamerasError,
  } = useQuery(fetchCameras, ['cameras']);
  const cameras = useMemo(() => camerasData ?? [], [camerasData]);

  useEffect(() => {
    if (cameras[0]) {
      setSelectedCameraIds((prev) => (prev.length > 0 ? prev : [cameras[0]!.id]));
    }
  }, [cameras]);

  const effectiveSyncMode: RecordingSyncMode = selectedCameraIds.length > 1 ? 'multi' : syncMode;

  const { from, to, startMs } = useMemo(() => dayRangeIso(dateStr), [dateStr]);
  const endMs = Date.parse(to);

  const loadDay = useCallback(
    async (signal?: AbortSignal, options?: { silent?: boolean }) => {
      const silent = Boolean(options?.silent);
      if (selectedCameraIds.length === 0) {
        if (!silent) setLoading(false);
        return;
      }
      if (!silent) {
        setLoading(true);
      }
      try {
        const fetched = await fetchDayRecordingsForCameras(selectedCameraIds, from, to, signal);
        if (signal?.aborted) return;

        setRecordingsByCam(fetched.recordingsByCam);
        setEventsByCam(fetched.eventsByCam);

        const nextAt = pendingAtRef.current;
        const nextRecId = pendingRecIdRef.current;
        pendingAtRef.current = '';
        pendingRecIdRef.current = '';

        setPlayheadMs((prev) => {
          // A live event may acquire its recording link on a later refresh.
          const at = nextAt || (prev === Date.parse(paramAt) ? paramAt : '');
          if (!at && !nextRecId && prev !== null && prev >= startMs && prev < endMs) {
            return prev;
          }
          const linked =
            at && fetched.eventsByCam[paramCameraId]?.find((e) => e.occurred_at === at);
          const initial = pickInitialPlayheadMs(
            fetched.merged,
            at,
            nextRecId || (linked && linked.recording_id) || '',
          );
          return initial === null ? null : Math.max(startMs, Math.min(initial, endMs - 1));
        });
        if (!silent) {
          setSeekNonce((n) => n + 1);
        }
        setError(null);
      } catch (err: unknown) {
        if (!signal?.aborted) {
          setError(errorMessage(err));
        }
      } finally {
        if (!signal?.aborted && !silent) {
          setLoading(false);
        }
      }
    },
    [selectedCameraIds, from, to, startMs, endMs, paramCameraId, paramAt],
  );

  const triggerSilentRefresh = useCallback(() => {
    silentControllerRef.current?.abort();
    const controller = new AbortController();
    silentControllerRef.current = controller;
    void loadDay(controller.signal, { silent: true });
  }, [loadDay]);

  useEffect(() => {
    const controller = new AbortController();
    void loadDay(controller.signal);
    const intervalId = window.setInterval(() => {
      if (document.visibilityState === 'visible') {
        triggerSilentRefresh();
      }
    }, RECORDINGS_BG_POLL_MS);
    const handleVisibility = () => {
      if (document.visibilityState === 'visible') {
        triggerSilentRefresh();
      }
    };
    document.addEventListener('visibilitychange', handleVisibility);
    return () => {
      controller.abort();
      silentControllerRef.current?.abort();
      window.clearInterval(intervalId);
      document.removeEventListener('visibilitychange', handleVisibility);
    };
  }, [loadDay, triggerSilentRefresh]);

  useEffect(
    () => () => {
      if (sseTimerRef.current !== null) {
        window.clearTimeout(sseTimerRef.current);
        sseTimerRef.current = null;
      }
    },
    [],
  );

  useRealtimeTopics(RECORDINGS_SSE_TOPICS, () => {
    if (sseTimerRef.current !== null) {
      window.clearTimeout(sseTimerRef.current);
    }
    sseTimerRef.current = window.setTimeout(() => {
      sseTimerRef.current = null;
      triggerSilentRefresh();
    }, RECORDINGS_SSE_DEBOUNCE_MS);
  });

  const cameraNameOf = useCallback((camId: string) => findCameraName(cameras, camId), [cameras]);

  const tracks: TimelineTrack[] = useMemo(
    () =>
      selectedCameraIds.map((cid) => ({
        cameraId: cid,
        cameraName: cameraNameOf(cid),
        recordings: recordingsByCam[cid] ?? [],
        events: eventsByCam[cid] ?? [],
      })),
    [selectedCameraIds, cameraNameOf, recordingsByCam, eventsByCam],
  );

  const allRecordings = useMemo(() => {
    const merged: RecordingSegment[] = [];
    for (const cid of selectedCameraIds) {
      merged.push(...(recordingsByCam[cid] ?? []));
    }
    return merged.sort((a, b) => Date.parse(a.started_at) - Date.parse(b.started_at));
  }, [selectedCameraIds, recordingsByCam]);

  const syncSlots: SyncCameraSlot[] = useMemo(
    () =>
      selectedCameraIds.map((cid) => {
        const segs = recordingsByCam[cid] ?? [];
        const match = playheadMs !== null ? findSegmentCoveringMs(segs, playheadMs) : null;
        return {
          cameraId: cid,
          cameraName: cameraNameOf(cid),
          segment: match?.segment ?? null,
          seekSec: match?.seekSec ?? 0,
        };
      }),
    [selectedCameraIds, recordingsByCam, playheadMs, cameraNameOf],
  );

  const selectedRecordingIds = useMemo(() => {
    const ids = new Set<string>();
    for (const slot of syncSlots) {
      if (slot.segment) ids.add(slot.segment.id);
    }
    return ids;
  }, [syncSlots]);

  const handleSyncModeChange = (nextMode: RecordingSyncMode) => {
    setSyncMode(nextMode);
    if (nextMode === 'single' && selectedCameraIds.length > 1) {
      setSelectedCameraIds((prev) => (prev[0] ? [prev[0]] : prev));
    }
  };

  const handleSelectSingleCamera = (cameraId: string) => {
    setSelectedCameraIds([cameraId]);
  };

  const handleToggleMultiCamera = (cameraId: string) => {
    setSelectedCameraIds((prev) => {
      if (prev.includes(cameraId)) {
        return prev.length > 1 ? prev.filter((id) => id !== cameraId) : prev;
      }
      if (prev.length >= MAX_SYNC_CAMERAS) return prev;
      return [...prev, cameraId];
    });
  };

  const handleAddToSync = (cameraId: string) => {
    setSyncMode('multi');
    setSelectedCameraIds((prev) => {
      if (prev.includes(cameraId) || prev.length >= MAX_SYNC_CAMERAS) return prev;
      return [...prev, cameraId];
    });
  };

  const handleSeekTimestamp = (tsMs: number, seg?: RecordingSegment) => {
    if (seg && seg.status === 'corrupted') return;
    const firstFrame = seg ? Date.parse(seg.started_at) : startMs;
    setPlayheadMs(Math.max(startMs, firstFrame, Math.min(tsMs, endMs - 1)));
    setSeekNonce((n) => n + 1);
  };

  const handleSegmentEnded = (endedSeg: RecordingSegment) => {
    if (!autoAdvance) return;
    const endMs = endedSeg.ended_at
      ? Date.parse(endedSeg.ended_at)
      : Date.parse(endedSeg.started_at) + endedSeg.duration_ms;
    if (Number.isNaN(endMs)) return;

    const hasCoverageAtEnd = selectedCameraIds.some((cid) =>
      Boolean(findSegmentCoveringMs(recordingsByCam[cid] ?? [], endMs)),
    );
    if (hasCoverageAtEnd) {
      setPlayheadMs(endMs);
      return;
    }

    const next = allRecordings.find(
      (r) => r.status !== 'corrupted' && Date.parse(r.started_at) >= endMs,
    );
    if (next) {
      const nextStart = Date.parse(next.started_at);
      if (!Number.isNaN(nextStart)) {
        setPlayheadMs(nextStart);
        setSeekNonce((n) => n + 1);
      }
    }
  };

  const deleteAction = useConfirmAction<RecordingSegment>(
    useCallback(
      async (target) => {
        await api.deleteRecording(target.id);
        notify.success(t('recordings.deleted'));
        await loadDay();
      },
      [loadDay, notify, t],
    ),
    useCallback((err: unknown) => notify.error(errorMessage(err)), [notify]),
  );

  const showCameraCol = selectedCameraIds.length > 1;
  const hasAnyActiveSegment = syncSlots.some((s) => s.segment !== null);
  const displayError = error || camerasError;

  const selectDate = (nextDate: string) => {
    if (!nextDate || nextDate === dateStr) return;
    setDateStr(nextDate);
    setPlayheadMs(null);
  };

  const compactCardSx = isMobile ? { p: 1.25, '&:last-child': { pb: 1.25 } } : undefined;
  const segmentListProps: SegmentListProps = {
    recordings: allRecordings,
    loading,
    showCameraCol,
    selectedRecordingIds,
    isAdmin,
    streamToken,
    cameraNameOf,
    onSeekTimestamp: handleSeekTimestamp,
    onDelete: deleteAction.request,
  };

  return (
    <Box>
      <PageHeader
        title={t('recordings.title')}
        subtitle={t('recordings.subtitle')}
        actions={
          <Button
            variant="outlined"
            startIcon={<RefreshIcon />}
            onClick={() => void loadDay()}
            disabled={loading || selectedCameraIds.length === 0}
          >
            {t('common.refresh')}
          </Button>
        }
      />

      {displayError && (
        <Alert
          severity="error"
          onClose={() => {
            setError(null);
            clearCamerasError();
          }}
          sx={{ mb: 2 }}
        >
          {displayError}
        </Alert>
      )}

      {cameras.length === 0 && !loading && !camerasLoading ? (
        <Card>
          <EmptyState message={t('recordings.noCameras')} />
        </Card>
      ) : (
        <Stack spacing={isMobile ? 1.5 : 2}>
          <Card>
            <CardContent sx={compactCardSx}>
              <Stack spacing={1.5}>
                <RecordingCameraSelector
                  cameras={cameras}
                  selectedCameraIds={selectedCameraIds}
                  syncMode={effectiveSyncMode}
                  streamToken={streamToken}
                  maxSyncCameras={MAX_SYNC_CAMERAS}
                  onSyncModeChange={handleSyncModeChange}
                  onSelectSingle={handleSelectSingleCamera}
                  onToggleMulti={handleToggleMultiCamera}
                  onAddToSync={handleAddToSync}
                />

                <RecordingDateControls
                  dateStr={dateStr}
                  locale={locale}
                  isMobile={isMobile}
                  onSelectDate={selectDate}
                />
              </Stack>
            </CardContent>
          </Card>

          <Card data-testid="recordings-player-card">
            <CardContent sx={compactCardSx}>
              {playheadMs !== null || hasAnyActiveSegment ? (
                <RecordingSyncPlayer
                  slots={syncSlots}
                  playheadMs={playheadMs}
                  seekNonce={seekNonce}
                  isPlaying={isPlaying}
                  speed={speed}
                  autoAdvance={autoAdvance}
                  streamToken={streamToken}
                  scrubbing={scrubbing}
                  onTogglePlaying={() => setIsPlaying((p) => !p)}
                  onSpeedChange={setSpeed}
                  onAutoAdvanceChange={setAutoAdvance}
                  onAdvancePlayhead={setPlayheadMs}
                  onSegmentEnded={handleSegmentEnded}
                />
              ) : (
                <EmptyState message={t('recordings.selectPrompt')} />
              )}
            </CardContent>
          </Card>

          <Card data-testid="recordings-timeline-card">
            <CardContent sx={compactCardSx}>
              <RecordingTimeline
                dayStartMs={startMs}
                tracks={tracks}
                playheadMs={playheadMs}
                selectedRecordingIds={selectedRecordingIds}
                onSeekTimestamp={handleSeekTimestamp}
                onScrubStart={() => setScrubbing(true)}
                onScrubEnd={() => setScrubbing(false)}
              />
            </CardContent>
          </Card>

          {isMobile ? (
            <RecordingSegmentCards {...segmentListProps} />
          ) : (
            <RecordingSegmentTable {...segmentListProps} />
          )}
        </Stack>
      )}

      <ConfirmDialog
        open={deleteAction.open}
        title={t('recordings.deleteTitle')}
        description={t('recordings.deleteConfirm', {
          time: deleteAction.target ? formatDateTime(deleteAction.target.started_at, locale) : '',
        })}
        confirmLabel={t('common.delete')}
        loading={deleteAction.busy}
        onCancel={deleteAction.cancel}
        onConfirm={deleteAction.confirm}
      />
    </Box>
  );
}
