import {
  memo,
  useEffect,
  useMemo,
  useRef,
  useState,
  type Dispatch,
  type PointerEvent as ReactPointerEvent,
  type RefObject,
  type SetStateAction,
} from 'react';
import Box from '@mui/material/Box';
import Chip from '@mui/material/Chip';
import IconButton from '@mui/material/IconButton';
import Slider from '@mui/material/Slider';
import Stack from '@mui/material/Stack';
import { keyframes, useTheme } from '@mui/material/styles';
import ToggleButton from '@mui/material/ToggleButton';
import ToggleButtonGroup from '@mui/material/ToggleButtonGroup';
import Tooltip from '@mui/material/Tooltip';
import Typography from '@mui/material/Typography';
import useMediaQuery from '@mui/material/useMediaQuery';
import ChevronLeftIcon from '@mui/icons-material/ChevronLeft';
import ChevronRightIcon from '@mui/icons-material/ChevronRight';
import type { CameraEvent, RecordingSegment } from '../api/types';
import { LegendDotItem } from '../components/common/LegendDotItem';
import { useI18n } from '../i18n/context';
import { MONO_FONT_FAMILY } from '../theme/palette';
import { formatClock, formatDurationMs } from '../utils/format';
import { formatEventType } from '../utils/labels';
import {
  DAY_MS,
  isPlayableRecording,
  MIN_WINDOW_MS,
  type TimelineView,
  type useTimelineView,
  visibleSegmentRange,
} from './recordings/timeline';

const HOUR_MS = 60 * 60 * 1000;
const MINUTE_MS = 60 * 1000;
const MAJOR_TICK_COUNT = 6;
const MINOR_SUBDIVISIONS = 5;
const EVENT_MARKER_COLOR = '#fb923c';
const RECOVERY_PENDING_COLOR = '#94a3b8';

const ZOOM_PRESETS = [
  { label: '24h', ms: 24 * HOUR_MS },
  { label: '6h', ms: 6 * HOUR_MS },
  { label: '2h', ms: 2 * HOUR_MS },
  { label: '1h', ms: HOUR_MS },
  { label: '15m', ms: 15 * MINUTE_MS },
] as const;

const activeEdgePulse = keyframes`
  0%, 100% { box-shadow: inset -2px 0 0 rgba(255, 255, 255, 0.85), 0 0 6px rgba(248, 113, 113, 0.55); }
  50% { box-shadow: inset -2px 0 0 rgba(255, 255, 255, 0.35), 0 0 2px rgba(248, 113, 113, 0.25); }
`;

function clamp(val: number, min: number, max: number): number {
  return Math.min(max, Math.max(min, val));
}

function findMatchingPreset(windowMs: number): number | null {
  for (const preset of ZOOM_PRESETS) {
    if (Math.abs(windowMs - preset.ms) / preset.ms <= 0.02) {
      return preset.ms;
    }
  }
  return null;
}

function formatSpanBadge(windowMs: number): string {
  if (windowMs < HOUR_MS) {
    return `${Math.max(1, Math.round(windowMs / MINUTE_MS))}m`;
  }
  const rounded = Math.round((windowMs / HOUR_MS) * 10) / 10;
  return Number.isInteger(rounded) ? `${rounded}h` : `${rounded.toFixed(1)}h`;
}

export interface TimelineTrack {
  cameraId: string;
  cameraName: string;
  recordings: RecordingSegment[];
  events: CameraEvent[];
}

interface RecordingTimelineProps {
  timeline: ReturnType<typeof useTimelineView>;
  tracks: TimelineTrack[];
  playheadMs: number | null;
  selectedRecordingIds: Set<string>;
  onSeekTimestamp: (tsMs: number, segment?: RecordingSegment) => void;
  onScrubStart?: () => void;
  onScrubEnd?: () => void;
}

function segmentColor(seg: RecordingSegment): string {
  if (seg.status === 'recovery_pending') return RECOVERY_PENDING_COLOR;
  if (seg.status === 'corrupted') return '#fbbf24';
  if (seg.status === 'recording') return '#f87171';
  return seg.trigger === 'event' ? '#38bdf8' : '#00b894';
}

function formatTickLabel(dayStartMs: number, offsetMs: number, includeSeconds: boolean): string {
  if (offsetMs >= DAY_MS) return includeSeconds ? '24:00:00' : '24:00';
  return formatClock(dayStartMs + offsetMs, { includeSeconds });
}

function pillHorizontalStyle(pct: number): {
  left?: string | number;
  right?: number;
  transform: string;
} {
  if (pct < 8) return { left: 2, transform: 'none' };
  if (pct > 92) return { right: 2, transform: 'none' };
  return { left: '50%', transform: 'translateX(-50%)' };
}

function applyWheelGesture(e: WheelEvent, rect: DOMRect, prev: TimelineView): TimelineView {
  const prevOffset = clamp(prev.offsetMs, 0, Math.max(0, DAY_MS - prev.windowMs));
  const isZoom = e.ctrlKey || Math.abs(e.deltaY) >= Math.abs(e.deltaX);
  if (isZoom) {
    const cursorRatio = clamp((e.clientX - rect.left) / rect.width, 0, 1);
    const sensitivity = e.ctrlKey ? 0.012 : 0.003;
    const nextWindowMs = clamp(
      prev.windowMs * Math.exp(e.deltaY * sensitivity),
      MIN_WINDOW_MS,
      DAY_MS,
    );
    const anchorOffset = prevOffset + cursorRatio * prev.windowMs;
    const nextOffsetMs = clamp(
      anchorOffset - cursorRatio * nextWindowMs,
      0,
      Math.max(0, DAY_MS - nextWindowMs),
    );
    return { windowMs: nextWindowMs, offsetMs: nextOffsetMs };
  }
  const deltaRatio = e.deltaX / rect.width;
  const nextOffsetMs = clamp(
    prevOffset + deltaRatio * prev.windowMs,
    0,
    Math.max(0, DAY_MS - prev.windowMs),
  );
  return { windowMs: prev.windowMs, offsetMs: nextOffsetMs };
}

function useTimelineGestures(
  surfaceRef: RefObject<HTMLDivElement | null>,
  viewRef: RefObject<TimelineView>,
  setView: Dispatch<SetStateAction<TimelineView>>,
): void {
  useEffect(() => {
    const el = surfaceRef.current;
    if (!el) return undefined;

    let pinch: { distance: number; midX: number; windowMs: number; offsetMs: number } | null = null;

    const onWheel = (e: WheelEvent) => {
      const rect = el.getBoundingClientRect();
      if (rect.width <= 0) return;
      const isZoom = e.ctrlKey || Math.abs(e.deltaY) >= Math.abs(e.deltaX);
      if ((isZoom && e.deltaY === 0) || (!isZoom && e.deltaX === 0)) return;
      e.preventDefault();
      setView((prev) => applyWheelGesture(e, rect, prev));
    };

    const onTouchStart = (e: TouchEvent) => {
      if (e.touches.length !== 2) return;
      const t0 = e.touches[0];
      const t1 = e.touches[1];
      if (!t0 || !t1) return;
      const distance = Math.hypot(t1.clientX - t0.clientX, t1.clientY - t0.clientY);
      if (distance <= 0) return;
      const cur = viewRef.current;
      pinch = {
        distance,
        midX: (t0.clientX + t1.clientX) / 2,
        windowMs: cur.windowMs,
        offsetMs: clamp(cur.offsetMs, 0, Math.max(0, DAY_MS - cur.windowMs)),
      };
    };

    const onTouchMove = (e: TouchEvent) => {
      if (!pinch || e.touches.length !== 2) return;
      const t0 = e.touches[0];
      const t1 = e.touches[1];
      const rect = el.getBoundingClientRect();
      if (!t0 || !t1 || rect.width <= 0) return;
      const dist = Math.hypot(t1.clientX - t0.clientX, t1.clientY - t0.clientY);
      if (dist <= 0) return;
      e.preventDefault();
      const startRatio = clamp((pinch.midX - rect.left) / rect.width, 0, 1);
      const midRatio = clamp(((t0.clientX + t1.clientX) / 2 - rect.left) / rect.width, 0, 1);
      const nextWindowMs = clamp(pinch.windowMs * (pinch.distance / dist), MIN_WINDOW_MS, DAY_MS);
      const anchorOffset = pinch.offsetMs + startRatio * pinch.windowMs;
      const nextOffsetMs = clamp(
        anchorOffset - midRatio * nextWindowMs,
        0,
        Math.max(0, DAY_MS - nextWindowMs),
      );
      setView({ windowMs: nextWindowMs, offsetMs: nextOffsetMs });
    };

    const onTouchEnd = (e: TouchEvent) => {
      if (e.touches.length < 2) {
        pinch = null;
      }
    };

    el.addEventListener('wheel', onWheel, { passive: false });
    el.addEventListener('touchstart', onTouchStart, { passive: true });
    el.addEventListener('touchmove', onTouchMove, { passive: false });
    el.addEventListener('touchend', onTouchEnd, { passive: true });
    el.addEventListener('touchcancel', onTouchEnd, { passive: true });
    return () => {
      el.removeEventListener('wheel', onWheel);
      el.removeEventListener('touchstart', onTouchStart);
      el.removeEventListener('touchmove', onTouchMove);
      el.removeEventListener('touchend', onTouchEnd);
      el.removeEventListener('touchcancel', onTouchEnd);
    };
  }, [surfaceRef, viewRef, setView]);
}

function TimelineRuler({
  majorTicks,
  minorTickPcts,
}: {
  majorTicks: Array<{ key: number; pct: number; label: string }>;
  minorTickPcts: number[];
}) {
  return (
    <Box
      data-testid="timeline-ruler"
      sx={{
        position: 'relative',
        containerType: 'inline-size',
        height: 28,
        bgcolor: '#08100f',
        borderBottom: '1px solid rgba(255, 255, 255, 0.09)',
        pointerEvents: 'none',
      }}
    >
      {minorTickPcts.map((pct, idx) => (
        <Box
          key={idx}
          sx={{
            position: 'absolute',
            bottom: 0,
            left: `${pct}%`,
            width: '1px',
            height: 5,
            bgcolor: 'rgba(226, 241, 238, 0.18)',
          }}
        />
      ))}

      {majorTicks.map((tick, idx) => {
        const isFirst = idx === 0;
        const isLast = idx === majorTicks.length - 1;
        let labelLeft: number | string | undefined = `${tick.pct}%`;
        if (isFirst) {
          labelLeft = 6;
        } else if (isLast) {
          labelLeft = undefined;
        }
        return (
          <Box key={tick.key}>
            <Box
              sx={{
                position: 'absolute',
                bottom: 0,
                left: `${tick.pct}%`,
                width: '1px',
                height: 10,
                bgcolor: 'rgba(226, 241, 238, 0.42)',
              }}
            />
            <Typography
              component="span"
              sx={{
                position: 'absolute',
                top: 3,
                left: labelLeft,
                '@container (max-width: 540px)': { display: idx % 2 ? 'none' : 'block' },
                right: isLast ? 6 : undefined,
                transform: isFirst || isLast ? 'none' : 'translateX(-50%)',
                fontFamily: MONO_FONT_FAMILY,
                fontSize: '0.65rem',
                fontWeight: 600,
                fontVariantNumeric: 'tabular-nums',
                color: '#9ec4bc',
                lineHeight: 1.2,
                whiteSpace: 'nowrap',
              }}
            >
              {tick.label}
            </Typography>
          </Box>
        );
      })}
    </Box>
  );
}

function PlayheadOverlay({
  playheadPct,
  activeMs,
  dragging,
}: {
  playheadPct: number;
  activeMs: number;
  dragging: boolean;
}) {
  return (
    <Box
      data-testid="timeline-playhead"
      sx={{
        position: 'absolute',
        top: 0,
        bottom: 0,
        left: `${playheadPct}%`,
        width: 2,
        ml: '-1px',
        bgcolor: '#00b894',
        boxShadow: '0 0 8px rgba(0, 184, 148, 0.65)',
        pointerEvents: 'none',
        zIndex: 6,
      }}
    >
      <Box
        sx={{
          position: 'absolute',
          top: 17,
          left: '50%',
          transform: 'translateX(-50%)',
          width: 12,
          height: 10,
          bgcolor: '#00b894',
          clipPath: 'polygon(0 0, 100% 0, 100% 55%, 50% 100%, 0 55%)',
        }}
      />
      <Box
        data-testid="timeline-playhead-badge"
        sx={{
          position: 'absolute',
          top: 2,
          ...pillHorizontalStyle(playheadPct),
          px: 0.75,
          py: 0.15,
          borderRadius: 0.75,
          bgcolor: dragging ? '#26d0ae' : '#00b894',
          color: '#041714',
          fontSize: '0.67rem',
          fontWeight: 800,
          fontFamily: MONO_FONT_FAMILY,
          lineHeight: 1.25,
          whiteSpace: 'nowrap',
          boxShadow: '0 2px 8px rgba(0, 0, 0, 0.5)',
        }}
      >
        {formatClock(activeMs)}
      </Box>
    </Box>
  );
}

function HoverCursorOverlay({ hoverPct, hoverMs }: { hoverPct: number; hoverMs: number }) {
  return (
    <Box
      data-testid="timeline-hover-cursor"
      sx={{
        position: 'absolute',
        top: 0,
        bottom: 0,
        left: `${hoverPct}%`,
        width: 0,
        borderLeft: '1px dashed rgba(255, 255, 255, 0.45)',
        pointerEvents: 'none',
        zIndex: 5,
      }}
    >
      <Box
        data-testid="timeline-hover-badge"
        sx={{
          position: 'absolute',
          bottom: 4,
          ...pillHorizontalStyle(hoverPct),
          px: 0.65,
          py: 0.1,
          borderRadius: 0.75,
          bgcolor: 'rgba(8, 16, 15, 0.94)',
          border: '1px solid rgba(255, 255, 255, 0.2)',
          color: '#e2f1ee',
          fontSize: '0.64rem',
          fontWeight: 700,
          fontFamily: MONO_FONT_FAMILY,
          lineHeight: 1.25,
          whiteSpace: 'nowrap',
          boxShadow: '0 2px 6px rgba(0, 0, 0, 0.45)',
        }}
      >
        {formatClock(hoverMs)}
      </Box>
    </Box>
  );
}

function trackDotColor(recordings: RecordingSegment[]): string {
  if (recordings.some((seg) => seg.status === 'recording')) return '#ef4444';
  if (recordings.some((seg) => seg.status === 'completed')) return '#00b894';
  return recordings.some((seg) => seg.status === 'corrupted') ? '#fbbf24' : '#94a3b8';
}

interface SegmentPress {
  clientX: number;
  start: number;
  end: number;
}

const TrackRow = memo(function TrackRow({
  track,
  isMobile,
  windowStartMs,
  windowMs,
  selectedRecordingIds,
  segmentPress,
  onSeekTimestamp,
}: {
  track: TimelineTrack;
  isMobile: boolean;
  windowStartMs: number;
  windowMs: number;
  selectedRecordingIds: Set<string>;
  segmentPress: RefObject<SegmentPress | null>;
  onSeekTimestamp: (tsMs: number, segment?: RecordingSegment) => void;
}) {
  const { t } = useI18n();
  const windowEndMs = windowStartMs + windowMs;

  return (
    <Box
      data-testid={`timeline-track-${track.cameraId}`}
      role="group"
      aria-label={track.cameraName}
      sx={{
        position: 'relative',
        height: isMobile ? 44 : 40,
        borderRadius: 1,
        bgcolor: '#111e1c',
        border: '1px solid rgba(255, 255, 255, 0.08)',
        overflow: 'hidden',
      }}
    >
      {track.recordings.map((seg) => {
        const visible = visibleSegmentRange(seg, windowStartMs, windowEndMs);
        if (!visible) return null;
        const { start: clampedStart, end: clampedEnd } = visible;
        const leftPct = ((clampedStart - windowStartMs) / windowMs) * 100;
        const widthPct = ((clampedEnd - clampedStart) / windowMs) * 100;
        const isSelected = selectedRecordingIds.has(seg.id);
        const playable = isPlayableRecording(seg);
        const startClock = formatClock(seg.started_at);
        const status = t(`recordings.status.${seg.status}`);
        const durationLabel =
          playable && seg.duration_ms ? formatDurationMs(seg.duration_ms) : status;
        let segOpacity = 0.9;
        if (!playable) {
          segOpacity = 0.72;
        } else if (isSelected) {
          segOpacity = 1;
        }

        return (
          <Tooltip key={seg.id} title={`${track.cameraName} · ${startClock} (${durationLabel})`}>
            <Box
              component="button"
              type="button"
              aria-label={`${playable ? t('recordings.play') : status} ${startClock}`}
              aria-disabled={!playable}
              onPointerDown={(event) => {
                if (!playable) return event.stopPropagation();
                if (event.button !== 0 || !event.isPrimary) return;
                // Even a sub-pixel recording has a one-pixel hit area. A tap
                // should land inside that clip even at the widest zoom.
                segmentPress.current = {
                  clientX: event.clientX,
                  start: clampedStart,
                  end: clampedEnd,
                };
              }}
              onClick={(event) => {
                event.stopPropagation();
                // Keyboard activation has no pointer release.
                if (playable && !event.detail) onSeekTimestamp(clampedStart, seg);
              }}
              sx={{
                position: 'absolute',
                top: 5,
                bottom: 5,
                left: `${leftPct}%`,
                width: `${widthPct}%`,
                minWidth: '1px',
                bgcolor: segmentColor(seg),
                border: 0,
                borderRight: '1px solid rgba(8, 16, 15, 0.45)',
                borderRadius: 0,
                outline: isSelected ? '2px solid #fff' : undefined,
                outlineOffset: -2,
                animation:
                  seg.status === 'recording'
                    ? `${activeEdgePulse} 1.8s ease-in-out infinite`
                    : 'none',
                opacity: segOpacity,
                cursor: playable ? 'pointer' : 'not-allowed',
                p: 0,
                transition: 'opacity 120ms ease, filter 120ms ease',
                '&:hover': { opacity: 1, filter: 'brightness(1.08)' },
              }}
            />
          </Tooltip>
        );
      })}

      {track.events.map((evt) => {
        const ts = Date.parse(evt.occurred_at);
        if (Number.isNaN(ts) || ts < windowStartMs || ts > windowEndMs) return null;
        const leftPct = ((ts - windowStartMs) / windowMs) * 100;
        const typeLabel = formatEventType(t, evt.type);
        const summaryPart = evt.summary ? ` · ${evt.summary}` : '';
        const pinTitle = `${typeLabel}${summaryPart} · ${formatClock(evt.occurred_at)}`;

        return (
          <Tooltip key={evt.id} title={pinTitle}>
            <Box
              component="button"
              type="button"
              data-testid={`timeline-event-pin-${evt.id}`}
              aria-label={pinTitle}
              onPointerDown={(event) => event.stopPropagation()}
              onClick={(event) => {
                event.stopPropagation();
                const linked = track.recordings.find((seg) => seg.id === evt.recording_id);
                if (linked) onSeekTimestamp(ts, linked);
                else onSeekTimestamp(ts);
              }}
              sx={{
                position: 'absolute',
                top: 0,
                bottom: 0,
                left: `${leftPct}%`,
                width: 24,
                ml: '-12px',
                p: 0,
                border: 'none',
                bgcolor: 'transparent',
                cursor: 'pointer',
                zIndex: 4,
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'center',
                '&:hover .owl-event-diamond': {
                  transform: 'rotate(45deg) scale(1.2)',
                },
              }}
            >
              <Box
                sx={{
                  display: 'grid',
                  placeContent: 'center',
                  width: 3,
                  height: '100%',
                  bgcolor: 'rgba(245, 158, 11, 0.85)',
                  pointerEvents: 'none',
                }}
              >
                <Box
                  className="owl-event-diamond"
                  sx={{
                    width: 8,
                    height: 8,
                    bgcolor: EVENT_MARKER_COLOR,
                    border: '1px solid #0b1413',
                    transform: 'rotate(45deg)',
                    boxShadow: '0 0 6px rgba(245, 158, 11, 0.85)',
                    transition: 'transform 120ms ease',
                  }}
                />
              </Box>
            </Box>
          </Tooltip>
        );
      })}
    </Box>
  );
});

export function RecordingTimeline({
  timeline,
  tracks,
  playheadMs,
  selectedRecordingIds,
  onSeekTimestamp,
  onScrubStart,
  onScrubEnd,
}: RecordingTimelineProps) {
  const { t } = useI18n();
  const theme = useTheme();
  const isMobile = useMediaQuery(theme.breakpoints.down('md'));
  const { dayStartMs, view, setView, windowStartMs, windowEndMs } = timeline;
  const { windowMs, offsetMs } = view;
  const scrubSource = useRef<number | 'slider' | null>(null);
  const segmentPress = useRef<SegmentPress | null>(null);
  const [dragMs, setDragMs] = useState<number | null>(null);
  const [hoverMs, setHoverMs] = useState<number | null>(null);
  const surfaceRef = useRef<HTMLDivElement | null>(null);
  const viewRef = useRef<TimelineView>(view);
  viewRef.current = view;
  const onScrubEndRef = useRef(onScrubEnd);
  onScrubEndRef.current = onScrubEnd;

  useEffect(
    () => () => {
      if (scrubSource.current !== null) {
        scrubSource.current = null;
        onScrubEndRef.current?.();
      }
    },
    [],
  );

  useTimelineGestures(surfaceRef, viewRef, setView);

  const maxOffsetMs = DAY_MS - windowMs;
  const activePreset = findMatchingPreset(windowMs);
  const includeTickSeconds = windowMs < 2 * HOUR_MS;

  const dragging = dragMs !== null;
  const activeMs = dragMs ?? playheadMs;
  const playheadPct =
    activeMs !== null && activeMs >= windowStartMs && activeMs <= windowEndMs
      ? ((activeMs - windowStartMs) / windowMs) * 100
      : null;

  const hoverPct =
    !dragging && hoverMs !== null && hoverMs >= windowStartMs && hoverMs <= windowEndMs
      ? ((hoverMs - windowStartMs) / windowMs) * 100
      : null;

  const sliderValue =
    activeMs !== null ? clamp(activeMs, windowStartMs, windowEndMs) : windowStartMs;

  const totalRecordings = useMemo(
    () => tracks.reduce((sum, tr) => sum + tr.recordings.length, 0),
    [tracks],
  );

  const majorTicks = useMemo(() => {
    const step = windowMs / MAJOR_TICK_COUNT;
    return Array.from({ length: MAJOR_TICK_COUNT + 1 }, (_, i) => {
      const offset = offsetMs + i * step;
      return {
        key: i,
        pct: (i / MAJOR_TICK_COUNT) * 100,
        label: formatTickLabel(dayStartMs, offset, includeTickSeconds),
      };
    });
  }, [dayStartMs, offsetMs, windowMs, includeTickSeconds]);

  const minorTickPcts = useMemo(() => {
    const pcts: number[] = [];
    for (let i = 0; i < MAJOR_TICK_COUNT; i += 1) {
      for (let sub = 1; sub < MINOR_SUBDIVISIONS; sub += 1) {
        pcts.push(((i + sub / MINOR_SUBDIVISIONS) / MAJOR_TICK_COUNT) * 100);
      }
    }
    return pcts;
  }, []);

  const gridLinePcts = useMemo(
    () =>
      Array.from({ length: MAJOR_TICK_COUNT - 1 }, (_, i) => ((i + 1) / MAJOR_TICK_COUNT) * 100),
    [],
  );

  const handleZoomPresetChange = (nextWindowMs: number) => {
    const clampedNext = clamp(nextWindowMs, MIN_WINDOW_MS, DAY_MS);
    const nextMax = Math.max(0, DAY_MS - clampedNext);
    if (clampedNext >= DAY_MS) {
      setView({ windowMs: DAY_MS, offsetMs: 0 });
      return;
    }
    const anchor = playheadMs ?? windowStartMs + windowMs / 2;
    const centered = anchor - dayStartMs - clampedNext / 2;
    setView({ windowMs: clampedNext, offsetMs: clamp(centered, 0, nextMax) });
  };

  const handlePan = (direction: -1 | 1) => {
    const step = Math.round(windowMs / 2);
    setView((prev) => {
      const maxOff = Math.max(0, DAY_MS - prev.windowMs);
      return {
        windowMs: prev.windowMs,
        offsetMs: clamp(prev.offsetMs + direction * step, 0, maxOff),
      };
    });
  };

  const timestampFromClientX = (clientX: number): number => {
    const rect = surfaceRef.current?.getBoundingClientRect();
    const ratio =
      rect && rect.width > 0 && Number.isFinite(clientX)
        ? clamp((clientX - rect.left) / rect.width, 0, 1)
        : 0;
    const ts = Math.round(windowStartMs + ratio * windowMs);
    const press = segmentPress.current;
    return press && Math.abs(clientX - press.clientX) <= 2
      ? clamp(ts, press.start, press.end - 1)
      : ts;
  };

  // Keep every camera on its current file until the user releases the scrubber.
  const previewScrub = (source: number | 'slider', ts: number) => {
    if (scrubSource.current === null) {
      scrubSource.current = source;
      setHoverMs(null);
      onScrubStart?.();
    }
    if (scrubSource.current === source) setDragMs(ts);
  };

  const finishScrub = (source: number | 'slider', ts?: number) => {
    if (scrubSource.current !== source) return;
    scrubSource.current = null;
    segmentPress.current = null;
    setDragMs(null);
    if (ts !== undefined) onSeekTimestamp(ts);
    onScrubEnd?.();
  };

  const handlePointerDown = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (e.button !== 0 && e.pointerType === 'mouse') return;
    if (e.pointerType === 'touch' && !e.isPrimary) return;
    e.currentTarget.setPointerCapture?.(e.pointerId);
    previewScrub(e.pointerId, timestampFromClientX(e.clientX));
  };

  const handlePointerMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (scrubSource.current === e.pointerId) {
      if (segmentPress.current && Math.abs(e.clientX - segmentPress.current.clientX) > 2) {
        segmentPress.current = null;
      }
      setDragMs(timestampFromClientX(e.clientX));
    } else if (scrubSource.current === null && e.pointerType !== 'touch') {
      setHoverMs(timestampFromClientX(e.clientX));
    }
  };

  return (
    <Box>
      <Stack
        direction="row"
        justifyContent="space-between"
        alignItems="center"
        flexWrap="wrap"
        spacing={1}
        useFlexGap
        sx={{ mb: 1.25 }}
      >
        <Stack direction="row" spacing={1.5} alignItems="center" flexWrap="wrap" useFlexGap>
          <Typography variant="subtitle2">{t('recordings.timelineTitle')}</Typography>
          <Stack direction="row" spacing={1.25} flexWrap="wrap" useFlexGap>
            <LegendDotItem color="#00b894" label={t('recordings.legend.continuous')} />
            <LegendDotItem color="#38bdf8" label={t('recordings.legend.event')} />
            <LegendDotItem color="#f87171" label={t('recordings.legend.recording')} />
            <LegendDotItem color="#fbbf24" label={t('recordings.legend.corrupted')} />
            {tracks.some((tr) =>
              tr.recordings.some((seg) => seg.status === 'recovery_pending'),
            ) && (
              <LegendDotItem
                color={RECOVERY_PENDING_COLOR}
                label={t('recordings.status.recovery_pending')}
              />
            )}
            <LegendDotItem
              shape="diamond"
              color={EVENT_MARKER_COLOR}
              label={t('recordings.legend.events')}
            />
          </Stack>
        </Stack>

        <Stack
          direction="row"
          spacing={0.5}
          alignItems="center"
          sx={{
            width: { xs: '100%', sm: 'auto' },
            justifyContent: { xs: 'space-between', sm: 'flex-end' },
          }}
        >
          <IconButton
            size="small"
            aria-label={t('recordings.panPrev')}
            disabled={offsetMs <= 0}
            onClick={() => handlePan(-1)}
            sx={{ minWidth: isMobile ? 34 : 30, minHeight: isMobile ? 36 : 30, flexShrink: 0 }}
          >
            <ChevronLeftIcon fontSize="small" />
          </IconButton>

          <ToggleButtonGroup
            size="small"
            exclusive
            value={activePreset}
            aria-label={t('recordings.zoomLabel')}
            onChange={(_, next: number | null) => {
              if (next) handleZoomPresetChange(next);
            }}
            sx={{
              flex: { xs: '1 1 auto', sm: '0 0 auto' },
              minWidth: 0,
              '& .MuiToggleButton-root': {
                flex: { xs: 1, sm: '0 0 auto' },
                minWidth: 0,
              },
            }}
          >
            {ZOOM_PRESETS.map((preset) => (
              <ToggleButton
                key={preset.label}
                value={preset.ms}
                sx={{
                  py: isMobile ? 0.5 : 0.25,
                  px: { xs: 0.5, sm: 0.9 },
                  minHeight: isMobile ? 36 : 28,
                  fontSize: '0.72rem',
                  fontFamily: MONO_FONT_FAMILY,
                }}
              >
                {preset.label}
              </ToggleButton>
            ))}
          </ToggleButtonGroup>

          {activePreset === null && (
            <Chip
              size="small"
              color="primary"
              variant="outlined"
              data-testid="timeline-zoom-badge"
              label={formatSpanBadge(windowMs)}
              sx={{
                height: 24,
                flexShrink: 0,
                fontFamily: MONO_FONT_FAMILY,
                fontSize: '0.7rem',
                fontWeight: 700,
              }}
            />
          )}

          <IconButton
            size="small"
            aria-label={t('recordings.panNext')}
            disabled={offsetMs >= maxOffsetMs}
            onClick={() => handlePan(1)}
            sx={{ minWidth: isMobile ? 34 : 30, minHeight: isMobile ? 36 : 30, flexShrink: 0 }}
          >
            <ChevronRightIcon fontSize="small" />
          </IconButton>
        </Stack>
      </Stack>

      <Box
        sx={{
          bgcolor: '#0b1413',
          borderRadius: 2,
          border: '1px solid rgba(255, 255, 255, 0.08)',
          overflow: 'hidden',
          boxShadow: 'inset 0 1px 0 rgba(255, 255, 255, 0.04)',
        }}
      >
        <Box
          ref={surfaceRef}
          data-testid="recording-timeline-bar"
          data-window-ms={Math.round(windowMs)}
          data-offset-ms={Math.round(offsetMs)}
          onPointerDown={handlePointerDown}
          onPointerMove={handlePointerMove}
          onPointerUp={(e) => finishScrub(e.pointerId, timestampFromClientX(e.clientX))}
          onPointerCancel={(e) => finishScrub(e.pointerId)}
          onLostPointerCapture={(e) => finishScrub(e.pointerId)}
          onTouchStart={(e) => {
            if (e.touches.length > 1 && typeof scrubSource.current === 'number') {
              finishScrub(scrubSource.current);
            }
          }}
          onPointerLeave={() => setHoverMs(null)}
          sx={{
            position: 'relative',
            userSelect: 'none',
            touchAction: 'none',
            cursor: dragging ? 'grabbing' : 'ew-resize',
          }}
        >
          <TimelineRuler majorTicks={majorTicks} minorTickPcts={minorTickPcts} />

          <Box sx={{ position: 'relative', py: 1, px: 0 }}>
            {gridLinePcts.map((pct) => (
              <Box
                key={pct}
                sx={{
                  position: 'absolute',
                  top: 0,
                  bottom: 0,
                  left: `${pct}%`,
                  borderLeft: '1px dashed rgba(255, 255, 255, 0.07)',
                  pointerEvents: 'none',
                  zIndex: 1,
                }}
              />
            ))}

            <Stack spacing={0.75} sx={{ position: 'relative', zIndex: 2 }}>
              {tracks.map((track, index) => (
                <Box key={track.cameraId}>
                  {tracks.length > 1 && (
                    <Stack
                      direction="row"
                      spacing={0.75}
                      alignItems="center"
                      sx={{ px: 1, mb: 0.5 }}
                    >
                      <Box
                        sx={{
                          width: 6,
                          height: 6,
                          borderRadius: '50%',
                          flexShrink: 0,
                          bgcolor: trackDotColor(track.recordings),
                        }}
                      />
                      <Typography
                        variant="caption"
                        noWrap
                        sx={{ color: '#e2f1ee', fontWeight: 600 }}
                      >
                        #{index + 1} {track.cameraName}
                      </Typography>
                    </Stack>
                  )}
                  <TrackRow
                    track={track}
                    isMobile={isMobile}
                    windowStartMs={windowStartMs}
                    windowMs={windowMs}
                    selectedRecordingIds={selectedRecordingIds}
                    segmentPress={segmentPress}
                    onSeekTimestamp={onSeekTimestamp}
                  />
                </Box>
              ))}
            </Stack>
          </Box>

          {hoverPct !== null && hoverMs !== null && (
            <HoverCursorOverlay hoverPct={hoverPct} hoverMs={hoverMs} />
          )}

          {playheadPct !== null && activeMs !== null && (
            <PlayheadOverlay playheadPct={playheadPct} activeMs={activeMs} dragging={dragging} />
          )}
        </Box>
      </Box>

      <Slider
        size="small"
        aria-label={t('recordings.timelineTitle')}
        min={windowStartMs}
        max={windowEndMs}
        step={15_000}
        value={sliderValue}
        getAriaValueText={(val) => formatClock(val)}
        valueLabelDisplay="auto"
        valueLabelFormat={(val) => formatClock(val)}
        onChange={(_, val) =>
          previewScrub('slider', Array.isArray(val) ? (val[0] ?? windowStartMs) : val)
        }
        onChangeCommitted={(_, val) => finishScrub('slider', Array.isArray(val) ? val[0] : val)}
        onPointerCancel={() => finishScrub('slider')}
        onTouchCancel={() => finishScrub('slider')}
        sx={{
          py: isMobile ? 1.25 : 0.75,
          mt: 0.25,
          display: 'block',
          '& .MuiSlider-rail': { opacity: 0.25 },
          '& .MuiSlider-thumb': {
            width: isMobile ? 20 : 14,
            height: isMobile ? 20 : 14,
          },
        }}
      />

      {totalRecordings === 0 && (
        <Typography variant="caption" color="text.secondary" display="block" sx={{ mt: 0.5 }}>
          {t('recordings.timelineEmpty')}
        </Typography>
      )}
    </Box>
  );
}
