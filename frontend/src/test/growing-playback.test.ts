import { afterEach, describe, expect, it, vi } from 'vitest';
import { api } from '../api/client';
import type { RecordingSegment } from '../api/types';
import { startGrowingPlayback } from '../pages/recordings/growingPlayback';

function startPlayer(supported = true) {
  vi.useFakeTimers();
  const video = document.createElement('video');
  const appended: number[][] = [];
  const buffer = Object.assign(new EventTarget(), {
    buffered: video.buffered,
    appendBuffer: (data: ArrayBuffer) => appended.push([...new Uint8Array(data)]),
  });
  const addSourceBuffer = vi.fn(() => buffer);
  const endOfStream = vi.fn();
  class FakeMediaSource extends EventTarget {
    static readonly isTypeSupported = vi.fn(() => supported);
    addSourceBuffer = addSourceBuffer;
    endOfStream = endOfStream;
    constructor() {
      super();
      queueMicrotask(() => this.dispatchEvent(new Event('sourceopen')));
    }
  }
  vi.stubGlobal(
    'URL',
    class extends URL {
      static readonly createObjectURL = () => 'blob:growing';
      static readonly revokeObjectURL = vi.fn();
    },
  );

  const start = '2026-12-09T08:00:00Z';
  const recording: RecordingSegment = {
    id: 'rec-1',
    camera_id: 'cam-1',
    path: 'rec-1.mp4',
    trigger: 'continuous',
    status: 'recording',
    started_at: start,
    created_at: start,
    duration_ms: 11_000,
    size_bytes: 12,
    width: 1920,
    height: 1080,
    video_codec: 'h264',
    audio_codec: '',
  };
  const playback = { init_bytes: 3, offset: 8, mime_codec: 'avc1.42E01E' };
  const metadata = vi
    .spyOn(api, 'getRecording')
    .mockImplementation(async (_, atMs) =>
      atMs === undefined ? { ...recording } : { ...recording, playback },
    );
  const ranges: string[] = [];
  const bytes = Uint8Array.from({ length: 20 }, (_, index) => index);
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (_, init) => {
    const range = (init?.headers as Record<string, string>).Range!;
    ranges.push(range);
    const [, first, last] = /^bytes=(\d+)-(\d+)$/.exec(range)!;
    return new Response(bytes.slice(Number(first), Number(last) + 1), {
      status: 206,
      headers: { 'Content-Range': `bytes ${first}-${last}/${recording.size_bytes}` },
    });
  });

  const onProgress = vi.fn();
  const onComplete = vi.fn();
  const onFallback = vi.fn();
  const dispose = startGrowingPlayback(video, {
    id: recording.id,
    mseCtor: FakeMediaSource as unknown as typeof MediaSource,
    startSec: 10.25,
    getUrl: () => '/api/v1/recordings/rec-1/stream',
    onProgress,
    onComplete,
    onFallback,
  });
  const updateEnd = async () => {
    buffer.dispatchEvent(new Event('updateend'));
    await vi.advanceTimersByTimeAsync(0);
  };
  return {
    recording,
    metadata,
    ranges,
    appended,
    addSourceBuffer,
    endOfStream,
    onProgress,
    onComplete,
    onFallback,
    updateEnd,
    dispose,
  };
}

describe('growing recording playback', () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it('appends initialization and the seek range once, waits for growth and drains the final bytes', async () => {
    const player = startPlayer();
    await vi.advanceTimersByTimeAsync(0);
    expect(player.metadata).toHaveBeenCalledWith('rec-1', 10_250, expect.any(AbortSignal));
    expect(player.addSourceBuffer).toHaveBeenCalledWith('video/mp4; codecs="avc1.42E01E"');
    expect(player.appended).toEqual([[0, 1, 2]]);
    await player.updateEnd();
    await player.updateEnd();
    await vi.advanceTimersToNextTimerAsync();
    expect(player.metadata).toHaveBeenCalledWith('rec-1', undefined, expect.any(AbortSignal));
    expect(player.ranges).toEqual(['bytes=0-2', 'bytes=8-11']);

    player.recording.size_bytes = 15;
    player.recording.duration_ms = 12_000;
    await vi.advanceTimersToNextTimerAsync();
    expect(player.onProgress).toHaveBeenLastCalledWith(player.recording);
    await player.updateEnd();
    expect(player.endOfStream).not.toHaveBeenCalled();
    expect(player.onComplete).not.toHaveBeenCalled();

    player.recording.size_bytes = 17;
    player.recording.status = 'completed';
    await vi.advanceTimersToNextTimerAsync();
    expect(player.ranges).toEqual(['bytes=0-2', 'bytes=8-11', 'bytes=12-14', 'bytes=15-16']);
    expect(player.appended).toEqual([
      [0, 1, 2],
      [8, 9, 10, 11],
      [12, 13, 14],
      [15, 16],
    ]);
    expect(player.endOfStream).not.toHaveBeenCalled();
    await player.updateEnd();
    expect(player.endOfStream).toHaveBeenCalledOnce();
    expect(player.onComplete).toHaveBeenCalledOnce();
    expect(player.onFallback).not.toHaveBeenCalled();
    player.dispose();
  });

  it('refreshes the catalog when a growing recording starts awaiting recovery', async () => {
    const player = startPlayer();
    await vi.advanceTimersByTimeAsync(0);
    await player.updateEnd();
    player.recording.status = 'recovery_pending';
    player.recording.size_bytes = 15;
    await player.updateEnd();
    expect(player.onComplete).toHaveBeenCalledOnce();
    expect(player.ranges).toEqual(['bytes=0-2', 'bytes=8-11']);
    expect(player.onFallback).not.toHaveBeenCalled();
    player.dispose();
  });

  it('aborts pending work, cancels polling and ignores late buffer events on disposal', async () => {
    const player = startPlayer();
    await vi.advanceTimersByTimeAsync(0);
    await player.updateEnd();
    await player.updateEnd();
    const signal = player.metadata.mock.calls[0]![2];
    player.metadata.mockClear();
    player.dispose();
    expect(signal?.aborted).toBe(true);
    expect(URL.revokeObjectURL).toHaveBeenCalledWith('blob:growing');
    await player.updateEnd();
    await vi.advanceTimersByTimeAsync(5_000);
    expect(player.metadata).not.toHaveBeenCalled();
    expect(player.onFallback).not.toHaveBeenCalled();
  });

  it('falls back before fetching media for an unsupported codec', async () => {
    const player = startPlayer(false);
    await vi.advanceTimersByTimeAsync(0);
    expect(player.onFallback).toHaveBeenCalledOnce();
    expect(player.addSourceBuffer).not.toHaveBeenCalled();
    expect(globalThis.fetch).not.toHaveBeenCalled();
    player.dispose();
  });
});
