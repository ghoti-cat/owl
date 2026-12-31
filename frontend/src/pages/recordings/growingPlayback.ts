import { api } from '../../api/client';
import type { RecordingSegment } from '../../api/types';
import { isPlayableRecording } from './timeline';

interface GrowingPlaybackOptions {
  id: string;
  mseCtor: typeof MediaSource;
  startSec: number;
  getUrl: () => string;
  onProgress: (segment: RecordingSegment) => void;
  onComplete: () => void;
  onFallback: () => void;
}

const CHUNK_BYTES = 2 * 1024 * 1024;
const PROBE_BYTES = 512 * 1024;

// The recording is already fragmented MP4. Keep one decoder open across
// writes and only request byte ranges the recorder has finished writing.
export function startGrowingPlayback(video: HTMLVideoElement, options: GrowingPlaybackOptions) {
  const { id, mseCtor, startSec, onProgress, onComplete, onFallback } = options;
  const controller = new AbortController();
  const { signal } = controller;
  const source = new mseCtor();
  const url = URL.createObjectURL(source);
  let timer: number | undefined;

  function fallback() {
    if (signal.aborted) return;
    controller.abort();
    onFallback();
  }

  function canContinue(rec: RecordingSegment) {
    if (signal.aborted) return false;
    if (isPlayableRecording(rec)) return true;
    controller.abort();
    onComplete();
    return false;
  }

  async function read(start: number, end: number) {
    const response = await fetch(options.getUrl(), {
      headers: { Range: `bytes=${start}-${end - 1}` },
      cache: 'no-store',
      signal,
    });
    if (response.status !== 206) throw new Error('Recording range unavailable');
    const data = await response.arrayBuffer();
    if (data.byteLength !== end - start) throw new Error('Incomplete recording range');
    return data;
  }

  async function open() {
    let rec = await api.getRecording(id, Math.floor(startSec * 1000), signal);
    if (!canContinue(rec)) return;
    const { playback } = rec;
    if (!playback) return fallback();
    const mime = `video/mp4; codecs="${playback.mime_codec}"`;
    if (!mseCtor.isTypeSupported(mime)) return fallback();

    const buffer = source.addSourceBuffer(mime);
    // Make the target seekable before the first media fragment arrives.
    const growing = rec.status === 'recording';
    if (growing) {
      if (rec.duration_ms > 0) source.setLiveSeekableRange?.(0, rec.duration_ms / 1000);
      onProgress(rec);
    } else {
      source.duration = rec.duration_ms / 1000;
    }
    const initBytes = playback.init_bytes;
    const startOffset = playback.offset;
    let offset = startOffset;
    let busy = false;
    // Fetch just the target GOP (plus audio preroll) before switching to
    // larger sequential reads. Older files only provide a start offset.
    const firstEnd =
      playback.end_offset && playback.end_offset > offset
        ? playback.end_offset
        : offset + PROBE_BYTES;

    function isSourceOpen() {
      return !source.readyState || source.readyState === 'open';
    }

    // readyState 1 (HAVE_METADATA) can precede loadedmetadata setting currentTime.
    function playbackTime() {
      return video.readyState >= 2 || (video.readyState >= 1 && video.currentTime > 0)
        ? video.currentTime
        : startSec;
    }

    function waitForPlayback(ranges: TimeRanges, time: number) {
      if (!ranges.length) return false;
      const ahead = ranges.end(ranges.length - 1) - time;
      const coversStart =
        ranges.start(0) <= time ||
        (time === 0 && startOffset === initBytes && ranges.start(0) < 0.25);
      if (video.paused && coversStart && ahead > 0) {
        // A paused seek only needs the frame at the target. Resume prefetch
        // immediately on play, even at high playback speeds.
        video.addEventListener('play', wake, { once: true, signal });
        return true;
      }
      if (ahead <= Math.max(12, video.playbackRate * 5)) return false;
      timer = window.setTimeout(wake, 500);
      return true;
    }

    async function awaitMoreBytes() {
      rec = await api.getRecording(id, undefined, signal);
      if (!canContinue(rec)) return false;
      onProgress(rec);
      if (offset < rec.size_bytes) return true;
      timer = window.setTimeout(wake, rec.status === 'recording' ? 750 : 0);
      return false;
    }

    // Each append or eviction schedules the next read via updateend. At
    // the live edge leave the last decoded frame displayed until more arrives.
    async function pump() {
      if (signal.aborted || busy || buffer.updating || !isSourceOpen()) return;
      busy = true;
      try {
        const ranges = buffer.buffered;
        const time = playbackTime();
        if (ranges.length && ranges.start(0) < time - 45) {
          buffer.remove(0, time - 25);
          return;
        }
        if (offset >= rec.size_bytes && rec.status !== 'recording') {
          if (isSourceOpen()) source.endOfStream();
          if (growing) onComplete();
          return;
        }
        if (waitForPlayback(ranges, time)) return;
        if (offset >= rec.size_bytes && !(await awaitMoreBytes())) return;
        const limit = offset === startOffset ? firstEnd : rec.size_bytes;
        const end = Math.min(offset + CHUNK_BYTES, limit, rec.size_bytes);
        const data = await read(offset, end);
        if (signal.aborted || !isSourceOpen()) return;
        offset = end;
        buffer.appendBuffer(data);
      } finally {
        busy = false;
      }
    }

    function next() {
      pump().catch(fallback);
    }

    function wake() {
      window.clearTimeout(timer);
      timer = undefined;
      next();
    }

    buffer.addEventListener('error', fallback, { signal });
    buffer.addEventListener('updateend', next, { signal });
    video.addEventListener('seeking', wake, { signal });
    video.addEventListener('ratechange', wake, { signal });
    const init = playback.init_data
      ? Uint8Array.from(atob(playback.init_data), (char) => char.charCodeAt(0)).buffer
      : await read(0, playback.init_bytes);
    if (init.byteLength !== playback.init_bytes) return fallback();
    if (!signal.aborted) buffer.appendBuffer(init);
  }

  source.addEventListener('sourceopen', () => open().catch(fallback), { once: true, signal });
  video.src = url;
  return () => {
    controller.abort();
    window.clearTimeout(timer);
    URL.revokeObjectURL(url);
  };
}
