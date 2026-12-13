import { act, fireEvent, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { Camera, RecordingSegment } from '../api/types';
import { LiveCameraTile } from '../components/LiveCameraTile';
import { LiveStreamPlayer } from '../components/LiveStreamPlayer';
import { CamerasPage } from '../pages/CamerasPage';
import { RecordingsPage } from '../pages/RecordingsPage';
import { RecordingTimeline } from '../pages/RecordingTimeline';
import { jsonResponse, renderWithProviders } from './testUtils';

class MockEventSource {
  static readonly instances: MockEventSource[] = [];
  readonly url: string;
  onmessage: ((event: MessageEvent<string>) => void) | null = null;
  onerror: (() => void) | null = null;
  closed = false;

  constructor(url: string) {
    this.url = url;
    MockEventSource.instances.push(this);
  }

  emit(payload: unknown): void {
    this.onmessage?.(new MessageEvent('message', { data: JSON.stringify(payload) }));
  }

  close(): void {
    this.closed = true;
  }
}

function makeCamera(state: string): Camera {
  return {
    id: 'cam-1',
    name: 'Front Porch',
    slug: 'front-porch',
    protocol: 'tapo',
    mode: 'continuous',
    host: '192.0.2.15',
    onvif_port: 80,
    tapo_port: 443,
    main_stream_url: 'rtsp://192.0.2.15:554/stream1',
    sub_stream_url: 'rtsp://192.0.2.15:554/stream2',
    snapshot_url: '',
    rtsp_transport: 'tcp',
    username: 'cam',
    onvif_profile_main: '',
    onvif_profile_sub: '',
    retention_days: 7,
    capabilities: {
      ptz: false,
      presets: false,
      privacy_mode: false,
      led_control: false,
      night_vision: false,
      reboot: false,
      motion_events: true,
    },
    device_info: {
      manufacturer: 'TP-Link',
      model: 'Tapo C210',
      firmware_version: '1.0',
      serial_number: 'SN1',
    },
    runtime: {
      state,
      mime_codec: 'avc1.640032, mp4a.40.2',
      video_codec: 'h264',
      audio_codec: 'aac',
      width: 2560,
      height: 1440,
      fps: 20,
      bitrate_bps: 1_400_000,
      last_error: '',
      viewers: 0,
      privacy_active: false,
    },
    created_at: '2026-12-09T00:00:00Z',
    updated_at: '2026-12-09T00:00:00Z',
  };
}

function recording(id: string, startMs: number, durationMs: number): RecordingSegment {
  const start = new Date(startMs).toISOString();
  return {
    id,
    camera_id: 'cam-1',
    path: `${id}.mp4`,
    trigger: 'continuous',
    status: durationMs ? 'completed' : 'recording',
    video_codec: 'h264',
    audio_codec: '',
    width: 1920,
    height: 1080,
    started_at: start,
    ended_at: durationMs ? new Date(startMs + durationMs).toISOString() : null,
    duration_ms: durationMs,
    size_bytes: 1024,
    created_at: start,
  };
}

describe('recording day boundaries, pagination and event markers', () => {
  const midnight = new Date(2026, 11, 9).getTime();
  const overnight = recording('overnight', midnight - 299_500, 900_000);

  it('jumps to the first keyframe when an event precedes its recording', async () => {
    const at = new Date(midnight + 600_000).toISOString();
    const segment = { ...recording('first', Date.parse(at) + 990, 120_000), trigger: 'event' };
    const event = {
      id: 'motion',
      camera_id: segment.camera_id,
      type: 'motion',
      source: 'onvif',
      occurred_at: at,
      recording_id: segment.id,
      summary: '',
    };
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = String(input);
      if (url === '/api/v1/cameras') return jsonResponse({ cameras: [makeCamera('online')] });
      if (url.startsWith('/api/v1/recordings'))
        return jsonResponse({ recordings: [segment], total: 1 });
      if (url.startsWith('/api/v1/events')) return jsonResponse({ events: [event], total: 1 });
      return jsonResponse({}, 404);
    });
    renderWithProviders(
      <RecordingsPage />,
      `/recordings?camera_id=cam-1&date=2026-12-09&at=${at}&recording_id=first`,
    );
    const tile = await screen.findByTestId('sync-player-tile-cam-1');
    expect(tile.querySelector('video')).toHaveAttribute(
      'src',
      expect.stringContaining('/recordings/first/stream'),
    );
    fireEvent.click(screen.getByTestId('timeline-event-pin-motion'));
    expect(tile.querySelector('video')?.currentTime).toBe(0);
  });

  it('loads older recordings and event markers beyond the first 200 results', async () => {
    const recordings = Array.from({ length: 201 }, (_, i) =>
      recording(`rec-${i}`, midnight + (200 - i) * 300_000, 300_000),
    );
    const events = recordings.map((seg) => ({
      id: `evt-${seg.id}`,
      camera_id: seg.camera_id,
      type: 'motion',
      source: 'onvif',
      summary: '',
      occurred_at: seg.started_at,
    }));
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const { pathname, searchParams } = new URL(String(input), 'http://127.0.0.1');
      if (pathname === '/api/v1/cameras') return jsonResponse({ cameras: [makeCamera('online')] });
      const offset = Number(searchParams.get('offset'));
      const end = offset + Number(searchParams.get('limit'));
      if (pathname === '/api/v1/recordings') {
        return jsonResponse({
          recordings: recordings.slice(offset, end),
          total: recordings.length,
        });
      }
      if (pathname === '/api/v1/events') {
        return jsonResponse({ events: events.slice(offset, end), total: events.length });
      }
      return jsonResponse({}, 404);
    });

    renderWithProviders(<RecordingsPage />, '/recordings?date=2026-12-09&recording_id=rec-200');
    expect(await screen.findByTestId('timeline-event-pin-evt-rec-200')).toBeInTheDocument();
    expect(screen.getAllByTestId(/^timeline-event-pin-/)).toHaveLength(201);
    expect(screen.getByTestId('sync-player-tile-cam-1').querySelector('video')).toHaveAttribute(
      'src',
      expect.stringContaining('/recordings/rec-200/stream'),
    );
  });

  it('plays the in-day portion of an overnight recording and disables deletion while recording', async () => {
    const active = recording('active', midnight + 3_600_000, 0);
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = String(input);
      if (url === '/api/v1/cameras') return jsonResponse({ cameras: [makeCamera('recording')] });
      if (url.startsWith('/api/v1/recordings')) {
        return jsonResponse({ recordings: [active, overnight], total: 2 });
      }
      if (url.startsWith('/api/v1/events')) return jsonResponse({ events: [], total: 0 });
      return jsonResponse({}, 404);
    });

    renderWithProviders(<RecordingsPage />, '/recordings?date=2026-12-09&recording_id=overnight');
    const tile = await screen.findByTestId('sync-player-tile-cam-1');
    expect(tile.querySelector('video')?.currentTime).toBe(299.5);
    const [completedDelete, activeDelete] = screen.getAllByRole('button', { name: 'Delete' });
    expect(completedDelete).toBeEnabled();
    expect(activeDelete).toBeDisabled();
    const [first, second] = screen.getAllByRole('button', { name: 'Play' });
    fireEvent.click(second!);
    expect(tile.querySelector('video')?.currentTime).toBe(0);
    fireEvent.click(first!);
    expect(tile.querySelector('video')?.currentTime).toBe(299.5);
  });

  it('seeks once to the linked event instead of scrubbing under its marker', () => {
    const ts = midnight + 60_000;
    const event = {
      id: 'evt',
      camera_id: 'cam-1',
      type: 'motion',
      source: 'onvif',
      summary: '',
      recording_id: overnight.id,
      occurred_at: new Date(ts).toISOString(),
    };
    const onSeek = vi.fn();
    renderWithProviders(
      <RecordingTimeline
        dayStartMs={midnight}
        tracks={[
          { cameraId: 'cam-1', cameraName: 'Porch', recordings: [overnight], events: [event] },
        ]}
        playheadMs={midnight}
        selectedRecordingIds={new Set()}
        onSeekTimestamp={onSeek}
      />,
    );
    const marker = screen.getByTestId('timeline-event-pin-evt');
    fireEvent.pointerDown(marker);
    fireEvent.click(marker);
    expect(onSeek).toHaveBeenCalledExactlyOnceWith(ts, overnight);
  });
});

describe('realtime SSE refresh, trackpad timeline zoom/pan, and MUI DatePicker', () => {
  const originalEventSource = window.EventSource;
  const originalMediaSource = window.MediaSource;
  const originalCreateObjectURL = URL.createObjectURL;
  const originalRevokeObjectURL = URL.revokeObjectURL;
  const originalVisibilityDescriptor = Object.getOwnPropertyDescriptor(document, 'visibilityState');

  afterEach(() => {
    vi.useRealTimers();
    MockEventSource.instances.length = 0;
    Object.defineProperty(window, 'EventSource', {
      configurable: true,
      writable: true,
      value: originalEventSource,
    });
    Object.defineProperty(window, 'MediaSource', {
      configurable: true,
      writable: true,
      value: originalMediaSource,
    });
    if (originalVisibilityDescriptor) {
      Object.defineProperty(document, 'visibilityState', originalVisibilityDescriptor);
    } else {
      Object.defineProperty(document, 'visibilityState', {
        configurable: true,
        get: () => 'visible',
      });
    }
    URL.createObjectURL = originalCreateObjectURL;
    URL.revokeObjectURL = originalRevokeObjectURL;
  });

  it('auto-updates CamerasPage status from connecting to recording when SSE emits cameras topic', async () => {
    Object.defineProperty(window, 'EventSource', {
      configurable: true,
      writable: true,
      value: MockEventSource,
    });

    let cameraState = 'connecting';
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/cameras') {
        return jsonResponse({ cameras: [makeCamera(cameraState)] });
      }
      if (url === '/api/v1/overview') {
        return jsonResponse({ rtsp_relay: { enabled: true, listen_addr: ':8554' } });
      }
      return jsonResponse({}, 404);
    });

    renderWithProviders(<CamerasPage />, { streamToken: 'st_live_sse' });

    expect(await screen.findByText('Connecting')).toBeInTheDocument();
    expect(MockEventSource.instances).toHaveLength(1);
    expect(MockEventSource.instances[0]!.url).toBe('/api/v1/updates?token=st_live_sse');

    cameraState = 'recording';
    act(() => {
      MockEventSource.instances[0]!.emit({ topic: 'cameras', ts: '2026-12-09T12:00:00Z' });
    });

    expect(await screen.findByText('Recording')).toBeInTheDocument();
    expect(screen.queryByText('Connecting')).not.toBeInTheDocument();
  });

  it('supports trackpad pinch-zoom anchored at cursor and horizontal pan on RecordingTimeline', () => {
    const dayStart = new Date(2026, 11, 9, 0, 0, 0, 0).getTime();
    renderWithProviders(
      <RecordingTimeline
        dayStartMs={dayStart}
        tracks={[{ cameraId: 'cam-1', cameraName: 'Front Porch', recordings: [], events: [] }]}
        playheadMs={dayStart + 12 * 3600_000}
        selectedRecordingIds={new Set()}
        onSeekTimestamp={() => undefined}
      />,
    );

    const surface = screen.getByTestId('recording-timeline-bar');
    vi.spyOn(surface, 'getBoundingClientRect').mockReturnValue({
      x: 0,
      y: 0,
      left: 0,
      top: 0,
      right: 1000,
      bottom: 60,
      width: 1000,
      height: 60,
      toJSON: () => ({}),
    });

    const dayMs = 24 * 3600_000;
    expect(Number(surface.getAttribute('data-window-ms'))).toBe(dayMs);
    expect(Number(surface.getAttribute('data-offset-ms'))).toBe(0);

    // Trackpad pinch-in (ctrlKey + negative deltaY) at 25% across the bar (06:00 anchor)
    const pinchEvent = new WheelEvent('wheel', {
      bubbles: true,
      cancelable: true,
      ctrlKey: true,
      deltaY: -100,
      clientX: 250,
    });
    act(() => {
      surface.dispatchEvent(pinchEvent);
    });
    expect(pinchEvent.defaultPrevented).toBe(true);

    const zoomedWindowMs = Number(surface.getAttribute('data-window-ms'));
    const zoomedOffsetMs = Number(surface.getAttribute('data-offset-ms'));
    expect(zoomedWindowMs).toBeLessThan(dayMs);
    // Anchor at 25% of 24h (6h = 21_600_000ms) stays pinned under clientX = 250
    const anchorAfterZoom = zoomedOffsetMs + 0.25 * zoomedWindowMs;
    expect(Math.abs(anchorAfterZoom - 0.25 * dayMs)).toBeLessThan(1000);
    expect(screen.getByTestId('timeline-zoom-badge')).toBeInTheDocument();

    // Two-finger horizontal pan right (positive deltaX shifts window later)
    const panEvent = new WheelEvent('wheel', {
      bubbles: true,
      cancelable: true,
      ctrlKey: false,
      deltaX: 100,
      deltaY: 0,
      clientX: 500,
    });
    act(() => {
      surface.dispatchEvent(panEvent);
    });
    expect(panEvent.defaultPrevented).toBe(true);

    const pannedOffsetMs = Number(surface.getAttribute('data-offset-ms'));
    expect(pannedOffsetMs).toBeGreaterThan(zoomedOffsetMs);
    expect(Math.abs(pannedOffsetMs - (zoomedOffsetMs + 0.1 * zoomedWindowMs))).toBeLessThan(1000);

    // Preset 15m zoom button activates seconds-level tick labels
    fireEvent.click(screen.getByRole('button', { name: '15m' }));
    expect(Number(surface.getAttribute('data-window-ms'))).toBe(15 * 60_000);
    expect(screen.getByRole('button', { name: '15m' })).toHaveAttribute('aria-pressed', 'true');
  });

  it('renders MUI X DatePicker and navigates previous/next days on RecordingsPage', async () => {
    const requestedUrls: string[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      requestedUrls.push(url);
      if (url === '/api/v1/cameras') {
        return jsonResponse({ cameras: [makeCamera('recording')] });
      }
      if (url.startsWith('/api/v1/recordings')) {
        return jsonResponse({ recordings: [], total: 0 });
      }
      if (url.startsWith('/api/v1/events')) {
        return jsonResponse({ events: [], total: 0 });
      }
      return jsonResponse({}, 404);
    });

    const user = userEvent.setup();
    renderWithProviders(<RecordingsPage />, '/recordings?camera_id=cam-1&date=2026-12-08');

    const dateInput = (await screen.findByLabelText('Date')) as HTMLInputElement;
    expect(dateInput.value).toBe('2026-12-08');

    await user.click(screen.getByRole('button', { name: 'Previous day' }));
    await waitFor(() => {
      expect(dateInput.value).toBe('2026-12-07');
    });

    await user.click(screen.getByRole('button', { name: 'Next day' }));
    await waitFor(() => {
      expect(dateInput.value).toBe('2026-12-08');
    });

    expect(
      requestedUrls.filter((u) => u.startsWith('/api/v1/recordings')).length,
    ).toBeGreaterThanOrEqual(3);
  });

  it('gates MSE playout behind 0.45s cushion, batches chunks, handles waiting stalls, and tunes GOP catch-up', async () => {
    const appendedSizes: number[] = [];
    let updating = false;
    const updateEndListeners: Array<() => void> = [];
    let ranges: Array<[number, number]> = [[10, 10.2]];
    const mockBuffered: TimeRanges = {
      get length() {
        return ranges.length;
      },
      start: (idx: number) => ranges[idx]![0],
      end: (idx: number) => ranges[idx]![1],
    };

    const mockSourceBuffer = {
      get updating() {
        return updating;
      },
      buffered: mockBuffered,
      appendBuffer: vi.fn((buf: ArrayBufferView) => {
        appendedSizes.push(buf.byteLength);
        updating = true;
      }),
      remove: vi.fn(),
      addEventListener: vi.fn((type: string, cb: () => void) => {
        if (type === 'updateend') updateEndListeners.push(cb);
      }),
    };

    let openListener: (() => void) | null = null;
    class MockMediaSource {
      static readonly isTypeSupported = vi.fn(() => true);
      addEventListener(type: string, cb: () => void) {
        if (type === 'sourceopen') openListener = cb;
      }
      addSourceBuffer() {
        return mockSourceBuffer;
      }
    }

    Object.defineProperty(window, 'MediaSource', {
      configurable: true,
      writable: true,
      value: MockMediaSource,
    });
    URL.createObjectURL = vi.fn(() => 'blob:mock-live');
    URL.revokeObjectURL = vi.fn();

    let enqueueChunk: ((chunk: Uint8Array) => void) | null = null;
    const stream = new ReadableStream<Uint8Array>({
      start(controller) {
        enqueueChunk = (c) => controller.enqueue(c);
      },
    });

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.includes('/codecs')) {
        return jsonResponse({ mime_codec: 'avc1.640032, mp4a.40.2' });
      }
      return new Response(stream, { status: 200 });
    });

    const { unmount } = renderWithProviders(
      <LiveStreamPlayer
        cameraId="cam-1"
        cameraName="Front Porch"
        variant="main"
        streamToken="st_tok"
        privacyActive={false}
        disabled={false}
        isOnline
      />,
    );

    const video = screen.getByLabelText('Front Porch') as HTMLVideoElement;
    expect(video.autoplay).toBe(false);

    let isPaused = true;
    const playSpy = vi.fn(() => {
      isPaused = false;
      return Promise.resolve();
    });
    const pauseSpy = vi.fn(() => {
      isPaused = true;
    });
    Object.defineProperty(video, 'buffered', {
      configurable: true,
      get: () => mockBuffered,
    });
    Object.defineProperty(video, 'paused', {
      configurable: true,
      get: () => isPaused,
    });
    Object.defineProperty(video, 'play', {
      configurable: true,
      value: playSpy,
    });
    Object.defineProperty(video, 'pause', {
      configurable: true,
      value: pauseSpy,
    });

    const emitUpdateEnd = () => {
      act(() => {
        updating = false;
        for (const cb of updateEndListeners) cb();
      });
    };

    await waitFor(() => {
      expect(openListener).not.toBeNull();
    });
    act(() => {
      openListener?.();
    });
    await waitFor(() => {
      expect(enqueueChunk).not.toBeNull();
    });

    // Connecting spinner stays visible until <video> fires loadeddata/playing
    expect(screen.getByText('Connecting to stream…')).toBeInTheDocument();

    // First chunk starts appendBuffer (sourceBuffer becomes updating=true);
    // next two chunks queue up while updating and must batch into one appendBuffer call!
    await act(async () => {
      enqueueChunk?.(new Uint8Array(100));
      enqueueChunk?.(new Uint8Array(200));
      enqueueChunk?.(new Uint8Array(300));
      await Promise.resolve();
    });

    await waitFor(() => {
      expect(appendedSizes).toHaveLength(1);
    });
    // currentTime started at 0 before buffered.start(0)=10 -> advanced to 10;
    // cushion is 0.2s (< 0.45s) so play() must wait!
    expect(video.currentTime).toBe(10);
    expect(playSpy).not.toHaveBeenCalled();
    expect(video.playbackRate).toBe(1.0);

    // Finish first append -> queued 200 + 300 byte chunks flush in a single 500-byte append;
    // buffer grows to 0.50s cushion (>= 0.45s) -> play() engages at 1.0x native pacing.
    ranges = [[10, 10.5]];
    emitUpdateEnd();
    expect(appendedSizes).toEqual([100, 500]);
    expect(playSpy).toHaveBeenCalledTimes(1);
    expect(video.playbackRate).toBe(1.0);

    // First frame ready clears the connecting spinner overlay.
    fireEvent.playing(video);
    expect(screen.queryByText('Connecting to stream…')).not.toBeInTheDocument();

    // 1.8s GOP latency stays at pure 1.0x native playbackRate (no premature catch-up).
    ranges = [[10, 11.8]];
    video.currentTime = 10.0;
    emitUpdateEnd();
    expect(video.playbackRate).toBe(1.0);
    expect(video.currentTime).toBe(10.0);

    // 3.0s latency (> 2.4s, <= 5.0s) engages gentle 1.05x catch-up without hard-seek.
    ranges = [[10, 13.0]];
    video.currentTime = 10.0;
    emitUpdateEnd();
    expect(video.playbackRate).toBe(1.05);
    expect(video.currentTime).toBe(10.0);

    // Dropping below 1.1s exit threshold restores 1.0x native playbackRate.
    ranges = [[10, 13.0]];
    video.currentTime = 12.0;
    emitUpdateEnd();
    expect(video.playbackRate).toBe(1.0);

    // > 5.0s latency hard-seeks to end - 0.9s with 1.0x playbackRate.
    ranges = [[10, 18.0]];
    video.currentTime = 12.0;
    emitUpdateEnd();
    expect(video.currentTime).toBeCloseTo(17.1, 5);
    expect(video.playbackRate).toBe(1.0);

    // Underrun (waiting) pauses catch-up and waits until >= 0.45s cushion returns before resuming.
    ranges = [[10, 18.05]];
    video.currentTime = 18.0;
    video.playbackRate = 1.05;
    fireEvent.waiting(video);
    expect(video.playbackRate).toBe(1.0);
    expect(pauseSpy).toHaveBeenCalledTimes(1);

    ranges = [[10, 18.25]];
    emitUpdateEnd();
    expect(playSpy).toHaveBeenCalledTimes(1);

    ranges = [[10, 18.5]];
    emitUpdateEnd();
    expect(playSpy).toHaveBeenCalledTimes(2);

    unmount();
    expect(video.playbackRate).toBe(1.0);
  });

  it('suspends MSE fetch after 10s hidden, reconnects on visible, and resumes paused video under 10s', async () => {
    vi.useFakeTimers();

    const setVisibility = (state: DocumentVisibilityState) => {
      Object.defineProperty(document, 'visibilityState', {
        configurable: true,
        get: () => state,
      });
      act(() => {
        document.dispatchEvent(new Event('visibilitychange'));
      });
    };
    setVisibility('visible');

    let ranges: Array<[number, number]> = [[10, 10.6]];
    const mockBuffered: TimeRanges = {
      get length() {
        return ranges.length;
      },
      start: (idx: number) => ranges[idx]![0],
      end: (idx: number) => ranges[idx]![1],
    };

    const sessions: Array<{
      emitUpdateEnd: () => void;
    }> = [];

    class FakeMediaSource extends EventTarget {
      static readonly isTypeSupported = vi.fn(() => true);
      addSourceBuffer() {
        let updating = false;
        const listeners = new Map<string, Set<() => void>>();
        const sb = {
          get updating() {
            return updating;
          },
          buffered: mockBuffered,
          appendBuffer: vi.fn(() => {
            updating = true;
          }),
          remove: vi.fn(() => {
            updating = true;
          }),
          addEventListener: vi.fn((type: string, cb: () => void) => {
            const set = listeners.get(type) ?? new Set<() => void>();
            set.add(cb);
            listeners.set(type, set);
          }),
          removeEventListener: vi.fn((type: string, cb: () => void) => {
            listeners.get(type)?.delete(cb);
          }),
        };
        sessions.push({
          emitUpdateEnd: () => {
            act(() => {
              updating = false;
              for (const cb of listeners.get('updateend') ?? []) cb();
            });
          },
        });
        return sb;
      }
    }

    Object.defineProperty(window, 'MediaSource', {
      configurable: true,
      writable: true,
      value: FakeMediaSource,
    });
    URL.createObjectURL = vi.fn((ms: Blob | MediaSource) => {
      if (ms instanceof FakeMediaSource) {
        queueMicrotask(() => ms.dispatchEvent(new Event('sourceopen')));
      }
      return `blob:mock-vis-${sessions.length}`;
    });
    URL.revokeObjectURL = vi.fn();

    const liveSignals: AbortSignal[] = [];
    const liveControllers: Array<ReadableStreamDefaultController<Uint8Array>> = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.includes('/codecs')) {
        return jsonResponse({ mime_codec: 'avc1.640032, mp4a.40.2' });
      }
      if (init?.signal) {
        liveSignals.push(init.signal);
      }
      const stream = new ReadableStream<Uint8Array>({
        start(controller) {
          liveControllers.push(controller);
        },
      });
      return new Response(stream, { status: 200 });
    });

    const modes: string[] = [];
    const { unmount } = renderWithProviders(
      <LiveStreamPlayer
        cameraId="cam-1"
        cameraName="Front Porch"
        variant="main"
        streamToken="st_tok"
        privacyActive={false}
        disabled={false}
        isOnline
        onModeChange={(m) => modes.push(m)}
      />,
    );

    const video = screen.getByLabelText('Front Porch') as HTMLVideoElement;
    let isPaused = true;
    const playSpy = vi.fn(() => {
      isPaused = false;
      return Promise.resolve();
    });
    Object.defineProperty(video, 'buffered', { configurable: true, get: () => mockBuffered });
    Object.defineProperty(video, 'paused', { configurable: true, get: () => isPaused });
    Object.defineProperty(video, 'play', { configurable: true, value: playSpy });

    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(liveSignals).toHaveLength(1);
    expect(liveControllers).toHaveLength(1);

    await act(async () => {
      liveControllers[0]!.enqueue(new Uint8Array(64));
      await Promise.resolve();
    });
    sessions[0]!.emitUpdateEnd();
    expect(playSpy).toHaveBeenCalledTimes(1);
    expect(isPaused).toBe(false);

    // Hidden for < 10s while browser pauses <video>: returning visible resumes without reconnecting.
    isPaused = true;
    setVisibility('hidden');
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5_000);
    });
    expect(liveSignals[0]!.aborted).toBe(false);

    setVisibility('visible');
    expect(playSpy).toHaveBeenCalledTimes(2);
    expect(isPaused).toBe(false);
    expect(liveSignals).toHaveLength(1);

    // Hidden for > 10s: suspends active MSE fetch cleanly without dropping to snapshot.
    setVisibility('hidden');
    await act(async () => {
      await vi.advanceTimersByTimeAsync(10_000);
    });
    expect(liveSignals[0]!.aborted).toBe(true);
    expect(modes).not.toContain('snapshot');

    // Returning visible refreshes token and cleanly reconnects a fresh MSE stream.
    ranges = [[20, 20.6]];
    setVisibility('visible');
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(liveSignals).toHaveLength(2);
    expect(liveSignals[1]!.aborted).toBe(false);

    unmount();
  });

  it('self-heals MSE on MEDIA_ERR_DECODE, QuotaExceededError backlog, and frozen-decoder watchdog', async () => {
    vi.useFakeTimers();

    let ranges: Array<[number, number]> = [[10, 10.6]];
    const mockBuffered: TimeRanges = {
      get length() {
        return ranges.length;
      },
      start: (idx: number) => ranges[idx]![0],
      end: (idx: number) => ranges[idx]![1],
    };

    let throwQuotaNext = false;
    const sbSessions: Array<{
      appendBuffer: ReturnType<typeof vi.fn>;
      remove: ReturnType<typeof vi.fn>;
      emitUpdateEnd: () => void;
    }> = [];

    class FakeMediaSource extends EventTarget {
      static readonly isTypeSupported = vi.fn(() => true);
      addSourceBuffer() {
        let updating = false;
        const listeners = new Map<string, Set<() => void>>();
        const appendBuffer = vi.fn(() => {
          if (throwQuotaNext) {
            throwQuotaNext = false;
            throw new DOMException('Quota exceeded', 'QuotaExceededError');
          }
          updating = true;
        });
        const remove = vi.fn(() => {
          updating = true;
        });
        const sb = {
          get updating() {
            return updating;
          },
          buffered: mockBuffered,
          appendBuffer,
          remove,
          addEventListener: vi.fn((type: string, cb: () => void) => {
            const set = listeners.get(type) ?? new Set<() => void>();
            set.add(cb);
            listeners.set(type, set);
          }),
          removeEventListener: vi.fn((type: string, cb: () => void) => {
            listeners.get(type)?.delete(cb);
          }),
        };
        sbSessions.push({
          appendBuffer,
          remove,
          emitUpdateEnd: () => {
            act(() => {
              updating = false;
              for (const cb of listeners.get('updateend') ?? []) cb();
            });
          },
        });
        return sb;
      }
    }

    Object.defineProperty(window, 'MediaSource', {
      configurable: true,
      writable: true,
      value: FakeMediaSource,
    });
    URL.createObjectURL = vi.fn((ms: Blob | MediaSource) => {
      if (ms instanceof FakeMediaSource) {
        queueMicrotask(() => ms.dispatchEvent(new Event('sourceopen')));
      }
      return `blob:mock-heal-${sbSessions.length}`;
    });
    URL.revokeObjectURL = vi.fn();

    const liveSignals: AbortSignal[] = [];
    const liveControllers: Array<ReadableStreamDefaultController<Uint8Array>> = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.includes('/codecs')) {
        return jsonResponse({ mime_codec: 'avc1.640032, mp4a.40.2' });
      }
      if (init?.signal) {
        liveSignals.push(init.signal);
      }
      const stream = new ReadableStream<Uint8Array>({
        start(controller) {
          liveControllers.push(controller);
        },
      });
      return new Response(stream, { status: 200 });
    });

    const modes: string[] = [];
    const { unmount } = renderWithProviders(
      <LiveStreamPlayer
        cameraId="cam-1"
        cameraName="Front Porch"
        variant="main"
        streamToken="st_tok"
        privacyActive={false}
        disabled={false}
        isOnline
        onModeChange={(m) => modes.push(m)}
      />,
    );

    const video = screen.getByLabelText('Front Porch') as HTMLVideoElement;
    let isPaused = true;
    const playSpy = vi.fn(() => {
      isPaused = false;
      return Promise.resolve();
    });
    Object.defineProperty(video, 'buffered', { configurable: true, get: () => mockBuffered });
    Object.defineProperty(video, 'paused', { configurable: true, get: () => isPaused });
    Object.defineProperty(video, 'play', { configurable: true, value: playSpy });

    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(liveSignals).toHaveLength(1);

    // 1. <video> error (MEDIA_ERR_DECODE) triggers fast 400ms MSE reconnect without snapshot fallback.
    act(() => {
      fireEvent.error(video);
    });
    expect(liveSignals[0]!.aborted).toBe(true);
    expect(modes).not.toContain('snapshot');

    await act(async () => {
      await vi.advanceTimersByTimeAsync(400);
    });
    expect(liveSignals).toHaveLength(2);
    expect(modes).not.toContain('snapshot');

    // 2. QuotaExceededError clears stale backlog, trims aggressively to end - 1.5s, and snaps on updateend.
    ranges = [[0, 10.0]];
    video.currentTime = 2.0;
    throwQuotaNext = true;
    await act(async () => {
      liveControllers[1]!.enqueue(new Uint8Array(128));
      await Promise.resolve();
    });
    expect(sbSessions[1]!.remove).toHaveBeenCalledWith(0, 8.5);
    expect(sbSessions[1]!.appendBuffer).toHaveBeenCalledTimes(1);

    // Updateend after trim snaps currentTime to live edge (10.0 - 0.9 = 9.1) without re-appending dropped backlog.
    ranges = [[8.5, 10.0]];
    sbSessions[1]!.emitUpdateEnd();
    expect(video.currentTime).toBeCloseTo(9.1, 5);
    expect(sbSessions[1]!.appendBuffer).toHaveBeenCalledTimes(1);

    // 3. Frozen-decoder watchdog: chunks keep arriving while currentTime stays stuck > 7s -> MSE reconnect.
    fireEvent.playing(video);
    for (let step = 0; step < 4; step += 1) {
      await act(async () => {
        liveControllers[1]!.enqueue(new Uint8Array(32));
        await Promise.resolve();
      });
      sbSessions[1]!.emitUpdateEnd();
      await act(async () => {
        await vi.advanceTimersByTimeAsync(2_000);
      });
    }
    expect(liveSignals[1]!.aborted).toBe(true);
    expect(liveSignals).toHaveLength(3);
    expect(modes).not.toContain('snapshot');

    // 4. Second failure within 12s window falls back to snapshot mode.
    act(() => {
      fireEvent.error(video);
    });
    expect(modes).toContain('snapshot');

    unmount();
  });

  it('auto-switches LiveCameraTile from unsupported hvc1 main stream to h264 sub stream', async () => {
    class H264OnlyMediaSource extends EventTarget {
      static isTypeSupported(mime: string): boolean {
        return mime.includes('avc1');
      }

      addSourceBuffer(): SourceBuffer {
        return new EventTarget() as unknown as SourceBuffer;
      }
    }

    Object.defineProperty(window, 'MediaSource', {
      configurable: true,
      writable: true,
      value: H264OnlyMediaSource,
    });
    URL.createObjectURL = vi.fn((ms: Blob | MediaSource) => {
      if (ms instanceof H264OnlyMediaSource) {
        queueMicrotask(() => ms.dispatchEvent(new Event('sourceopen')));
      }
      return 'blob:mock-hvc1-fallback';
    });
    URL.revokeObjectURL = vi.fn();

    const requestedUrls: string[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      requestedUrls.push(url);
      if (url.includes('/streams/main/codecs')) {
        return jsonResponse({
          mime_codec: 'hvc1.1.6.L120.90, mp4a.40.2',
          video_codec: 'h265',
          audio_codec: 'aac',
        });
      }
      if (url.includes('/streams/sub/codecs')) {
        return jsonResponse({
          mime_codec: 'avc1.64001f, mp4a.40.2',
          video_codec: 'h264',
          audio_codec: 'aac',
        });
      }
      return new Promise<Response>(() => undefined);
    });

    const user = userEvent.setup();
    const tile = (state: string) => (
      <LiveCameraTile
        camera={makeCamera(state)}
        streamToken="st_tok"
        isAdmin
        onOpenControl={() => undefined}
      />
    );
    const { unmount, rerender } = renderWithProviders(tile('recording'));

    const subButton = screen.getByRole('button', { name: 'SUB' });
    const mainButton = screen.getByRole('button', { name: 'MAIN' });

    await waitFor(() => {
      expect(subButton).toHaveAttribute('aria-pressed', 'true');
      expect(screen.getByText('LIVE')).toBeInTheDocument();
    });

    await user.click(mainButton);

    await waitFor(() => {
      expect(requestedUrls.some((u) => u.includes('/streams/main/codecs'))).toBe(true);
      expect(subButton).toHaveAttribute('aria-pressed', 'true');
      expect(mainButton).toHaveAttribute('aria-pressed', 'false');
      expect(screen.getByText('LIVE')).toBeInTheDocument();
    });

    rerender(tile('reconnecting'));
    expect(screen.queryByText('LIVE')).not.toBeInTheDocument();
    expect(screen.getByText('RECONNECTING').closest('.MuiChip-root')).toHaveClass(
      'MuiChip-colorWarning',
    );
    rerender(tile('offline'));
    expect(screen.getByText('OFFLINE').closest('.MuiChip-root')).toHaveClass('MuiChip-colorError');

    unmount();
  });
});
