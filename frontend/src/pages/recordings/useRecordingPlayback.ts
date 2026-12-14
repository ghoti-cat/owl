import { useCallback, useMemo, useState } from 'react';
import type { RecordingSegment } from '../../api/types';
import type { TimelineTrack } from '../RecordingTimeline';
import { segmentRange } from './timeline';

export interface SyncCameraSlot {
  cameraId: string;
  cameraName: string;
  segment: RecordingSegment | null;
  seekSec: number;
  failed: boolean;
}

function covers(seg: RecordingSegment, time: number) {
  if (seg.status === 'corrupted') return false;
  const { startMs, endMs } = segmentRange(seg);
  return startMs <= time && time < endMs;
}

export function useRecordingPlayback(source: TimelineTrack[], dayStart: number, dayEnd: number) {
  const [playheadMs, setPlayheadMs] = useState<number | null>(null);
  const [playing, setPlaying] = useState(true);
  const [autoAdvance, setAutoAdvance] = useState(true);
  const [scrubbing, setScrubbing] = useState(false);
  const [seekNonce, setSeekNonce] = useState(0);
  const [stoppedAt, setStoppedAt] = useState<number | null>(null);
  const [finished, setFinished] = useState<
    Record<string, { id: string; end: number; hold: boolean }>
  >({});
  const [failed, setFailed] = useState<Set<string>>(new Set());
  const [buffering, setBuffering] = useState<Record<string, string>>({});
  const [measured, setMeasured] = useState<
    Record<string, { duration: number; status: RecordingSegment['status'] }>
  >({});

  // An MP4 can be shorter than its catalog entry. A growing MP4, conversely,
  // can already contain frames beyond the last progress poll.
  const tracks = useMemo(
    () =>
      source.map((track) => ({
        ...track,
        recordings: track.recordings.map((seg) => {
          const media = measured[seg.id];
          if (!media || media.status !== seg.status) return seg;
          const { duration } = media;
          if (seg.status === 'recording') {
            return duration > seg.duration_ms ? { ...seg, duration_ms: duration } : seg;
          }
          return !seg.duration_ms || duration < seg.duration_ms
            ? { ...seg, duration_ms: duration }
            : seg;
        }),
      })),
    [source, measured],
  );

  const recordings = useMemo(
    () =>
      tracks
        .flatMap((tr) => tr.recordings)
        .sort((a, b) => Date.parse(a.started_at) - Date.parse(b.started_at)),
    [tracks],
  );

  const slots: SyncCameraSlot[] = tracks.map(({ cameraId, cameraName, recordings }) => {
    const seg = playheadMs === null ? null : recordings.find((r) => covers(r, playheadMs));
    const done = finished[cameraId];
    const ended =
      done && (done.hold || (done.id === seg?.id && segmentRange(seg).endMs <= done.end));
    const segment = seg && !ended ? seg : null;
    return {
      cameraId,
      cameraName,
      segment,
      failed: !!segment && failed.has(segment.id),
      seekSec:
        segment && playheadMs !== null ? (playheadMs - Date.parse(segment.started_at)) / 1000 : 0,
    };
  });
  const playable = slots.filter(
    ({ segment, failed }) =>
      segment && !failed && (segment.status !== 'recording' || segment.duration_ms > 0),
  );
  // A buffering camera must not freeze the clock for cameras still playing.
  const driver = playable.find((s) => buffering[s.cameraId] !== s.segment?.id) ?? playable[0];
  const resetPlayback = useCallback(() => {
    setFinished({});
    setFailed(new Set());
    setBuffering({});
    setStoppedAt(null);
    setSeekNonce((n) => n + 1);
  }, []);

  const seek = (ts: number, seg?: RecordingSegment, play = false) => {
    if (seg?.status === 'corrupted') return;
    const first = seg ? Date.parse(seg.started_at) : dayStart;
    setPlayheadMs(Math.min(dayEnd - 1, Math.max(dayStart, first, ts)));
    resetPlayback();
    if (play) setPlaying(true);
  };

  const nextStart = (time: number) => {
    const next = recordings.find(
      (r) =>
        r.status !== 'corrupted' &&
        !failed.has(r.id) &&
        Date.parse(r.started_at) >= time &&
        Date.parse(r.started_at) < dayEnd,
    );
    return next ? Date.parse(next.started_at) : null;
  };

  const finishTile = (seg: RecordingSegment) => {
    setFinished((prev) => ({
      ...prev,
      [seg.camera_id]: { id: seg.id, end: segmentRange(seg).endMs, hold: !autoAdvance },
    }));
  };

  const advance = (time: number) => {
    // The clock can cross a peer's boundary before the peer fires ended.
    if (!autoAdvance) {
      for (const { segment } of slots) {
        if (segment && segmentRange(segment).endMs <= time) finishTile(segment);
      }
    }
    setPlayheadMs((prev) => Math.max(prev ?? time, time));
  };

  const onSegmentEnded = (seg: RecordingSegment) => {
    if (scrubbing || !playing || !driver) return;
    const { startMs, endMs } = segmentRange(seg);
    const growing = seg.status === 'recording';
    const end = Math.min(dayEnd, endMs);
    if (driver.segment?.id !== seg.id) {
      // A peer may reach EOF before the next clock tick. Never seek the
      // other videos just because this one finished first.
      finishTile(seg);
      return;
    }

    const continuing = slots.some(
      (s) => s.segment && !s.failed && s.segment.id !== seg.id && covers(s.segment, end),
    );
    if (end < dayEnd && (continuing || autoAdvance)) {
      const covered = continuing || recordings.some((r) => !failed.has(r.id) && covers(r, end));
      const next = covered ? end : nextStart(end);
      if (next !== null || growing) {
        advance(next ?? end);
        return;
      }
    }
    // Hold the last frame without mounting a contiguous successor until Resume.
    setPlaying(false);
    setStoppedAt(end);
    setPlayheadMs(Math.max(startMs, end - 1));
  };

  const onTimeUpdate = (seg: RecordingSegment, el: HTMLVideoElement) => {
    if (scrubbing || stoppedAt !== null || driver?.segment?.id !== seg.id || el.seeking) return;
    const { startMs, endMs } = segmentRange(seg);
    const time = startMs + Math.floor(el.currentTime * 1000);
    if (time >= Math.min(dayEnd, endMs)) {
      if (!el.ended) onSegmentEnded(seg);
      return;
    }
    // pause() emits one last timeupdate. Keep the shared clock on that frame.
    if (playing || el.paused) advance(time);
  };

  const onDuration = (seg: RecordingSegment, seconds: number) => {
    const duration = Math.round(seconds * 1000);
    if (!Number.isFinite(duration) || duration <= 0) return;
    if (
      seg.status === 'recording'
        ? duration <= seg.duration_ms
        : seg.duration_ms && duration >= seg.duration_ms
    )
      return;
    setMeasured((prev) => ({ ...prev, [seg.id]: { duration, status: seg.status } }));
  };

  const onFailure = useCallback((id: string) => {
    setFailed((prev) => new Set(prev).add(id));
  }, []);

  const isPlaying = playing && !!driver;
  const resumeAt = stoppedAt ?? playheadMs;
  const next = !isPlaying && resumeAt !== null ? nextStart(resumeAt) : null;
  const togglePlaying = () => {
    if (isPlaying) {
      setPlaying(false);
    } else if (stoppedAt !== null || !driver) {
      const target = next ?? (driver?.segment && Date.parse(driver.segment.started_at));
      if (target != null) seek(target, undefined, true);
    } else {
      setPlaying(true);
    }
  };

  return {
    tracks,
    recordings,
    playheadMs,
    setPlayheadMs,
    seek,
    resetPlayback,
    setScrubbing,
    player: {
      slots,
      driver,
      playheadMs,
      seekNonce,
      scrubbing,
      autoAdvance,
      isPlaying,
      canToggle: !!driver || next !== null,
      onTogglePlaying: togglePlaying,
      onAutoAdvanceChange: (enabled: boolean) => {
        if (enabled) setFinished({});
        setAutoAdvance(enabled);
      },
      onTimeUpdate,
      onSegmentEnded,
      onDuration,
      onFailure,
      onBuffering: (seg: RecordingSegment, waiting: boolean) => {
        const id = waiting ? seg.id : '';
        setBuffering((prev) =>
          prev[seg.camera_id] === id ? prev : { ...prev, [seg.camera_id]: id },
        );
      },
      onRetry: (id: string) => {
        setFailed((prev) => {
          const remaining = new Set(prev);
          remaining.delete(id);
          return remaining;
        });
      },
    },
  };
}
