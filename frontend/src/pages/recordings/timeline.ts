import { useState } from 'react';
import type { RecordingSegment } from '../../api/types';

export const DAY_MS = 24 * 60 * 60 * 1000;

export interface TimelineView {
  windowMs: number;
  offsetMs: number;
}

export function useTimelineView(dayStartMs: number) {
  const [view, setView] = useState<TimelineView>({ windowMs: DAY_MS, offsetMs: 0 });
  const windowStartMs = dayStartMs + view.offsetMs;
  return { dayStartMs, view, setView, windowStartMs, windowEndMs: windowStartMs + view.windowMs };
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
