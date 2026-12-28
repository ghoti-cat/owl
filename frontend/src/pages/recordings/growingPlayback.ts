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
    // An unbounded MediaSource has no seekable range before the first
    // fragment arrives. Make the requested position seekable from metadata.
    if (rec.duration_ms > 0) source.setLiveSeekableRange?.(0, rec.duration_ms / 1000);
    let offset = playback.offset;
    onProgress(rec);

    // Each append or eviction schedules the next read via updateend. At
    // the live edge leave the last decoded frame displayed until more arrives.
    async function pump() {
      if (signal.aborted) return;
      const ranges = buffer.buffered;
      const time = video.readyState ? video.currentTime : startSec;
      if (ranges.length && ranges.start(0) < time - 45) {
        buffer.remove(0, time - 25);
        return;
      }
      if (offset >= rec.size_bytes && rec.status !== 'recording') {
        source.endOfStream();
        onComplete();
        return;
      }
      const ahead = ranges.length ? ranges.end(ranges.length - 1) - time : 0;
      if (ahead > (video.paused ? 3 : Math.max(12, video.playbackRate * 5))) {
        timer = window.setTimeout(next, 500);
        return;
      }
      if (offset >= rec.size_bytes) {
        rec = await api.getRecording(id, undefined, signal);
        if (!canContinue(rec)) return;
        onProgress(rec);
        if (offset >= rec.size_bytes) {
          timer = window.setTimeout(next, rec.status === 'recording' ? 750 : 0);
          return;
        }
      }
      const end = Math.min(offset + CHUNK_BYTES, rec.size_bytes);
      const data = await read(offset, end);
      if (signal.aborted) return;
      offset = end;
      buffer.appendBuffer(data);
    }

    function next() {
      pump().catch(fallback);
    }

    buffer.addEventListener('error', fallback, { signal });
    buffer.addEventListener('updateend', next, { signal });
    const init = await read(0, playback.init_bytes);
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
