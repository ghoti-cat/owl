import { useEffect, useRef } from 'react';
import type { RecordingSegment } from '../../api/types';
import { useViewPreferences } from '../../utils/useViewPreferences';

export const DAY_MS = 24 * 60 * 60 * 1000;
export const MIN_WINDOW_MS = 5 * 60 * 1000;

export interface TimelineView {
  windowMs: number;
  offsetMs: number;
}

function parseZoom({ windowMs }: Record<string, unknown>): TimelineView {
  const valid = typeof windowMs === 'number' && windowMs >= MIN_WINDOW_MS && windowMs <= DAY_MS;
  return { windowMs: valid ? windowMs : DAY_MS, offsetMs: 0 };
}

function saveZoom({ windowMs }: TimelineView) {
  return { windowMs };
}

export function useTimelineView(dayStartMs: number, playheadMs: number | null = null) {
  const [view, setView] = useViewPreferences('recordings.timeline', parseZoom, saveZoom);
  const centeredDay = useRef<number | null>(null);
  useEffect(() => {
    // Center once on the newly loaded recording, then leave panning to the user.
    if (playheadMs === null || centeredDay.current === dayStartMs) return;
    centeredDay.current = dayStartMs;
    setView((prev) => {
      const center = playheadMs - dayStartMs - prev.windowMs / 2;
      const offsetMs = Math.max(0, Math.min(DAY_MS - prev.windowMs, center));
      return prev.offsetMs === offsetMs ? prev : { ...prev, offsetMs };
    });
  }, [dayStartMs, playheadMs, setView]);
  const windowStartMs = dayStartMs + view.offsetMs;
  return { dayStartMs, view, setView, windowStartMs, windowEndMs: windowStartMs + view.windowMs };
}

export function isPlayableRecording(seg: RecordingSegment) {
  return seg.status === 'recording' || seg.status === 'completed';
}

export function segmentRange(seg: RecordingSegment) {
  const startMs = Date.parse(seg.started_at);
  const mediaEnd = startMs + seg.duration_ms;
  // Include the start of a newly opened recording until the first fragment arrives.
  if (!seg.ended_at) return { startMs, endMs: Math.max(startMs + 1, mediaEnd) };
  const closed = Date.parse(seg.ended_at);
  return { startMs, endMs: seg.duration_ms > 0 ? Math.min(closed, mediaEnd) : closed };
}

export function visibleSegmentRange(
  seg: RecordingSegment,
  windowStartMs: number,
  windowEndMs: number,
) {
  const { startMs, endMs } = segmentRange(seg);
  const start = Math.max(startMs, windowStartMs);
  const end = Math.min(endMs, windowEndMs);
  return start < end ? { start, end } : null;
}
