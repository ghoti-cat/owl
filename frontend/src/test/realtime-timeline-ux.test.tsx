import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { Camera, RecordingSegment } from '../api/types';
import { LiveCameraTile } from '../components/LiveCameraTile';
import { LiveStreamPlayer } from '../components/LiveStreamPlayer';
import { CamerasPage } from '../pages/CamerasPage';
import { RecordingsPage } from '../pages/RecordingsPage';
import { mockLiveSockets } from './liveSockets';
import { TestRecordingTimeline } from './TestRecordingTimeline';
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

  function mockDayRecordings(recordings: RecordingSegment[]) {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = String(input);
      if (url === '/api/v1/cameras') return jsonResponse({ cameras: [makeCamera('recording')] });
      if (url.startsWith('/api/v1/recordings')) {
        return jsonResponse({ recordings, total: recordings.length });
      }
      if (url.startsWith('/api/v1/events')) return jsonResponse({ events: [], total: 0 });
      return jsonResponse({}, 404);
    });
  }

  it('keeps a segment awaiting recovery visible while selecting the latest playable clip', async () => {
    const ready = recording('ready', midnight, 60_000);
    const pending = recording('pending', midnight + 60_000, 60_000);
    pending.status = 'recovery_pending';
    mockDayRecordings([ready, pending]);
    renderWithProviders(<RecordingsPage />, '/recordings?date=2026-12-09&recording_id=pending');

    const row = within(await screen.findByRole('row', { name: /Awaiting recovery/ }));
    for (const name of ['Play', 'Download', 'Delete']) {
      expect(row.getByRole('button', { name })).toBeDisabled();
    }
    const tile = screen.getByTestId('sync-player-tile-cam-1');
    expect(tile.querySelector('video')).toHaveAttribute(
      'src',
      expect.stringContaining('/ready/stream'),
    );
    const bar = screen.getByRole('button', { name: 'Awaiting recovery 00:01:00' });
    expect(bar).toHaveAttribute('aria-disabled', 'true');
    fireEvent.click(bar);
    expect(screen.getByTestId('timeline-playhead-badge')).toHaveTextContent('00:00:00');
  });

  it('limits a delayed file close to 05:09:12–05:14:39 on the day view, list and player', async () => {
    const start = new Date(2026, 11, 9, 5, 9, 12).getTime();
    const clip = recording('disconnected', start, 327_000);
    clip.ended_at = new Date(2026, 11, 9, 23, 47).toISOString();
    mockDayRecordings([clip]);
    const end = new Date(start + clip.duration_ms).toISOString();
    renderWithProviders(
      <RecordingsPage />,
      `/recordings?camera_id=cam-1&date=2026-12-09&at=${end}`,
    );

    const tile = await screen.findByTestId('sync-player-tile-cam-1');
    expect(tile).toHaveTextContent('No recording at 05:14:39');
    expect(screen.getByText('05:09:12 – 05:14:39')).toBeInTheDocument();
    const bar = screen.getByRole('button', { name: 'Play 05:09:12' });
    expect(parseFloat(getComputedStyle(bar).width)).toBeCloseTo((327 / 86400) * 100, 5);
    fireEvent.click(bar);
    expect(tile.querySelector('video')).toBeInTheDocument();
    expect(tile).toHaveTextContent('5:27');
  });

  it('lists only recordings overlapping the visible timeline as it zooms and pans', async () => {
    const noon = midnight + 12 * 3_600_000;
    const recordings = [-45, -20, -5, 20, 60].map((minutes) =>
      recording(`rec-${minutes}`, noon + minutes * 60_000, 15 * 60_000),
    );
    mockDayRecordings(recordings);
    renderWithProviders(
      <RecordingsPage />,
      `/recordings?camera_id=cam-1&date=2026-12-09&at=${new Date(noon).toISOString()}`,
    );
    const listedTimes = () =>
      screen.queryAllByText(/ – /, { selector: 'td' }).map((cell) => cell.textContent);
    const player = await screen.findByTestId('sync-player-tile-cam-1');
    const timeline = within(screen.getByTestId('recordings-timeline-card'));
    expect(listedTimes()).toHaveLength(5);

    // [11:30, 12:30) excludes the clip ending at 11:30 and keeps the one crossing 12:30.
    fireEvent.click(timeline.getByRole('button', { name: '1h' }));
    expect(listedTimes()).toEqual([
      '11:40:00 – 11:55:00',
      '11:55:00 – 12:10:00',
      '12:20:00 – 12:35:00',
    ]);

    // [12:00, 13:00) includes the clip crossing noon but excludes the one starting at 13:00.
    const later = timeline.getByRole('button', { name: 'Pan timeline later' });
    fireEvent.click(later);
    expect(listedTimes()).toEqual(['11:55:00 – 12:10:00', '12:20:00 – 12:35:00']);
    fireEvent.click(later);
    expect(listedTimes()).toEqual(['12:20:00 – 12:35:00', '13:00:00 – 13:15:00']);
    expect(player.querySelector('video')).toHaveAttribute(
      'src',
      expect.stringContaining('/recordings/rec--5/stream'),
    );

    fireEvent.click(timeline.getByRole('button', { name: '24h' }));
    expect(listedTimes()).toHaveLength(5);
  });

  it('plays the in-day portion of an overnight recording and disables deletion while recording', async () => {
    const active = recording('active', midnight + 3_600_000, 0);
    mockDayRecordings([active, overnight]);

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
      <TestRecordingTimeline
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

describe('recording timeline scrubbing', () => {
  const midnight = new Date(2026, 11, 9).getTime();
  const clip = recording('clip', midnight, 900_000);

  function renderTimeline(segment = clip) {
    const seek = vi.fn();
    const start = vi.fn();
    const end = vi.fn();
    renderWithProviders(
      <TestRecordingTimeline
        dayStartMs={midnight}
        tracks={[{ cameraId: 'cam-1', cameraName: 'Porch', recordings: [segment], events: [] }]}
        playheadMs={midnight}
        selectedRecordingIds={new Set()}
        onSeekTimestamp={seek}
        onScrubStart={start}
        onScrubEnd={end}
      />,
    );
    const surface = screen.getByTestId('recording-timeline-bar');
    const slider = screen.getByRole('slider');
    const rail = slider.closest('.MuiSlider-root')!;
    for (const el of [surface, rail]) {
      vi.spyOn(el, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 1000, 50));
    }
    return { seek, start, end, surface, slider, rail };
  }

  function touch(target: Element, type: string, clientX: number) {
    fireEvent(
      target,
      Object.assign(new MouseEvent(type, { bubbles: true, clientX }), {
        pointerType: 'touch',
        pointerId: 1,
        isPrimary: true,
      }),
    );
  }

  it('previews a drag locally and seeks once on release even when a click follows', () => {
    const { seek, start, end } = renderTimeline();
    const button = screen.getByRole('button', { name: 'Play 00:00:00' });
    touch(button, 'pointerdown', 1);
    touch(button, 'pointermove', 2);
    touch(button, 'pointermove', 3);
    expect(screen.getByTestId('timeline-playhead-badge')).toHaveTextContent('00:04:19');
    expect(start).toHaveBeenCalledOnce();
    expect(seek).not.toHaveBeenCalled();
    touch(button, 'pointerup', 5);
    fireEvent.click(button, { detail: 1, clientX: 5 });
    expect(end).toHaveBeenCalledOnce();
    expect(seek).toHaveBeenCalledExactlyOnceWith(midnight + 432_000);
    fireEvent.click(button, { detail: 0 });
    expect(seek).toHaveBeenLastCalledWith(midnight, clip);
  });

  it('restores the previous playhead if a touch is canceled or turns into a pinch', () => {
    const { seek, end, surface } = renderTimeline();
    touch(surface, 'pointerdown', 500);
    touch(surface, 'pointercancel', 500);
    expect(screen.getByTestId('timeline-playhead-badge')).toHaveTextContent('00:00:00');
    touch(surface, 'pointerdown', 250);
    fireEvent.touchStart(surface, {
      touches: [
        { clientX: 250, clientY: 0 },
        { clientX: 500, clientY: 0 },
      ],
    });
    touch(surface, 'pointerup', 250);
    expect(end).toHaveBeenCalledTimes(2);
    expect(seek).not.toHaveBeenCalled();
    expect(screen.getByTestId('timeline-playhead-badge')).toHaveTextContent('00:00:00');
  });

  it.each([
    [2_000, 61_999],
    [900_000, 86_400],
  ])('uses the bar position and keeps a tap inside a %i ms recording', (duration, expected) => {
    const { seek, surface } = renderTimeline(recording('target', midnight + 60_000, duration));
    const button = screen.getByRole('button', { name: 'Play 00:01:00' });
    touch(button, 'pointerdown', 1);
    touch(surface, 'pointerup', 1);
    expect(seek).toHaveBeenCalledExactlyOnceWith(midnight + expected);
  });

  it('tolerates sub-pixel touch jitter when tapping a narrow recording', () => {
    const { seek, surface } = renderTimeline(recording('narrow', midnight + 60_000, 2_000));
    const button = screen.getByRole('button', { name: 'Play 00:01:00' });
    touch(button, 'pointerdown', 1);
    touch(surface, 'pointermove', 2);
    touch(surface, 'pointerup', 2);
    expect(seek).toHaveBeenCalledExactlyOnceWith(midnight + 61_999);
  });

  it('commits slider drags once, ignores canceled gestures and seeks immediately by keyboard', () => {
    const { seek, slider, rail } = renderTimeline();
    fireEvent.mouseDown(rail, { clientX: 250 });
    fireEvent.mouseMove(document, { clientX: 500, buttons: 1 });
    expect(screen.getByTestId('timeline-playhead-badge')).toHaveTextContent('12:00:00');
    expect(seek).not.toHaveBeenCalled();
    fireEvent.mouseUp(document, { clientX: 500 });
    expect(seek).toHaveBeenCalledExactlyOnceWith(midnight + 43_200_000);
    const changedTouches = [{ clientX: 750, clientY: 0, identifier: 1 }];
    fireEvent.touchStart(rail, { changedTouches });
    expect(screen.getByTestId('timeline-playhead-badge')).toHaveTextContent('18:00:00');
    fireEvent.touchCancel(rail, { changedTouches });
    expect(screen.getByTestId('timeline-playhead-badge')).toHaveTextContent('00:00:00');
    expect(seek).toHaveBeenCalledOnce();
    fireEvent.keyDown(slider, { key: 'ArrowRight' });
    expect(seek).toHaveBeenCalledTimes(2);
    expect(seek).toHaveBeenLastCalledWith(midnight + 15_000);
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
      <TestRecordingTimeline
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

    const sockets = mockLiveSockets();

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
    expect(sockets).toHaveLength(1);
    const socket = sockets[0]!;
    expect(socket.url).toBe(
      `ws://${window.location.host}/api/v1/cameras/cam-1/streams/main/live.mp4?token=st_tok`,
    );
    expect(socket.binaryType).toBe('arraybuffer');
    act(() => socket.open());
    expect(globalThis.fetch).not.toHaveBeenCalled();

    // Connecting spinner stays visible until <video> fires loadeddata/playing
    expect(screen.getByText('Connecting to stream…')).toBeInTheDocument();

    // First chunk starts appendBuffer (sourceBuffer becomes updating=true);
    // next two chunks queue up while updating and must batch into one appendBuffer call!
    act(() => {
      socket.receive(new Uint8Array(100));
      socket.receive(new Uint8Array(200));
      socket.receive(new Uint8Array(300));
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

    // The first buffered range has stalled, but the next one has enough data to resume.
    video.currentTime = 18.45;
    ranges = [
      [10, 18.5],
      [18.65, 19.55],
    ];
    fireEvent.waiting(video);
    emitUpdateEnd();
    expect(video.currentTime).toBeCloseTo(18.65, 5);
    expect(playSpy).toHaveBeenCalledTimes(3);

    unmount();
    expect(socket.readyState).toBe(WebSocket.CLOSED);
    expect(video.playbackRate).toBe(1.0);
  });

  it('suspends MSE socket after 10s hidden, reconnects on visible, and resumes paused video under 10s', async () => {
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

    const sockets = mockLiveSockets();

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
    expect(sockets).toHaveLength(1);
    act(() => {
      sockets[0]!.open();
      sockets[0]!.receive(new Uint8Array(64));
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
    expect(sockets[0]!.readyState).toBe(WebSocket.OPEN);

    setVisibility('visible');
    expect(playSpy).toHaveBeenCalledTimes(2);
    expect(isPaused).toBe(false);
    expect(sockets).toHaveLength(1);

    // Hidden for > 10s: suspends active MSE socket cleanly without dropping to snapshot.
    setVisibility('hidden');
    await act(async () => {
      await vi.advanceTimersByTimeAsync(10_000);
    });
    expect(sockets[0]!.readyState).toBe(WebSocket.CLOSED);
    expect(modes).not.toContain('snapshot');

    // Returning visible refreshes token and cleanly reconnects a fresh MSE stream.
    ranges = [[20, 20.6]];
    setVisibility('visible');
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(sockets).toHaveLength(2);
    expect(sockets[1]!.readyState).toBe(WebSocket.CONNECTING);
    act(() => sockets[1]!.open());

    unmount();
    expect(sockets[1]!.readyState).toBe(WebSocket.CLOSED);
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

    const sockets = mockLiveSockets();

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
    expect(sockets).toHaveLength(1);
    act(() => sockets[0]!.open());

    // 1. <video> error (MEDIA_ERR_DECODE) triggers fast 400ms MSE reconnect without snapshot fallback.
    act(() => {
      fireEvent.error(video);
    });
    expect(sockets[0]!.readyState).toBe(WebSocket.CLOSED);
    expect(modes).not.toContain('snapshot');

    await act(async () => {
      await vi.advanceTimersByTimeAsync(400);
    });
    expect(sockets).toHaveLength(2);
    act(() => sockets[1]!.open());
    expect(modes).not.toContain('snapshot');

    // 2. QuotaExceededError trims to end - 1.5s, then retries the rejected fragment.
    ranges = [[0, 10.0]];
    video.currentTime = 2.0;
    throwQuotaNext = true;
    const rejected = new Uint8Array([0, 0, 0, 8, 109, 111, 111, 102]);
    act(() => {
      sockets[1]!.receive(rejected);
    });
    expect(sbSessions[1]!.remove).toHaveBeenCalledWith(0, 8.5);
    expect(sbSessions[1]!.appendBuffer).toHaveBeenCalledTimes(1);

    ranges = [[8.5, 10.0]];
    sbSessions[1]!.emitUpdateEnd();
    expect(video.currentTime).toBeCloseTo(9.1, 5);
    expect(sbSessions[1]!.appendBuffer).toHaveBeenCalledTimes(2);
    expect(sbSessions[1]!.appendBuffer).toHaveBeenNthCalledWith(2, rejected);
    sbSessions[1]!.emitUpdateEnd();

    // 3. Frozen-decoder watchdog: chunks keep arriving while currentTime stays stuck > 7s -> MSE reconnect.
    fireEvent.playing(video);
    for (let step = 0; step < 4; step += 1) {
      act(() => {
        sockets[1]!.receive(new Uint8Array(32));
      });
      sbSessions[1]!.emitUpdateEnd();
      await act(async () => {
        await vi.advanceTimersByTimeAsync(2_000);
      });
    }
    expect(sockets[1]!.readyState).toBe(WebSocket.CLOSED);
    expect(sockets).toHaveLength(3);
    expect(modes).not.toContain('snapshot');

    // 4. Second failure within 12s window falls back to snapshot mode.
    act(() => {
      sockets[2]!.open();
      sockets[2]!.close(1006);
    });
    expect(modes).toContain('snapshot');

    unmount();
  });

  function mockH264MediaSource() {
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
      return 'blob:mock-h264';
    });
    URL.revokeObjectURL = vi.fn();
  }

  it('starts all 16 players before any codec arrives and closes pending sockets on unmount', async () => {
    mockH264MediaSource();
    const sockets = mockLiveSockets();
    const cameras = Array.from({ length: 16 }, (_, index) => `cam-${index}`);
    const { unmount } = renderWithProviders(
      <>
        {cameras.map((id) => (
          <LiveStreamPlayer
            key={id}
            cameraId={id}
            cameraName={id}
            variant="sub"
            streamToken="st_tok"
            privacyActive={false}
            disabled={false}
          />
        ))}
      </>,
    );
    await waitFor(() => expect(sockets).toHaveLength(cameras.length));
    expect(new Set(sockets.map((socket) => socket.url)).size).toBe(cameras.length);
    expect(sockets.every((socket) => socket.readyState === WebSocket.CONNECTING)).toBe(true);
    expect(globalThis.fetch).not.toHaveBeenCalled();
    unmount();
    expect(sockets.every((socket) => socket.readyState === WebSocket.CLOSED)).toBe(true);
  });

  it('refreshes a failed handshake once per MSE session and delays reconnect after opening', async () => {
    vi.useFakeTimers();
    mockH264MediaSource();
    const sockets = mockLiveSockets();
    const modes: string[] = [];
    const { unmount } = renderWithProviders(
      <LiveStreamPlayer
        cameraId="cam-1"
        cameraName="Front Porch"
        variant="sub"
        streamToken="expired"
        privacyActive={false}
        disabled={false}
        onModeChange={(mode) => modes.push(mode)}
      />,
      { streamToken: 'renewed' },
    );
    const advance = (ms: number) =>
      act(async () => {
        await vi.advanceTimersByTimeAsync(ms);
      });
    await advance(0);
    expect(sockets[0]!.url).toContain('/streams/sub/live.mp4?token=expired');
    sockets[0]!.close(1006);
    await advance(0);
    expect(sockets[1]!.url).toContain('/streams/sub/live.mp4?token=renewed');
    expect(globalThis.fetch).not.toHaveBeenCalled();

    act(() => sockets[1]!.open());
    sockets[1]!.close(1006);
    await advance(399);
    expect(sockets).toHaveLength(2);
    await advance(1);
    expect(sockets).toHaveLength(3);
    expect(globalThis.fetch).not.toHaveBeenCalled();
    expect(modes).not.toContain('snapshot');

    sockets[2]!.close(1006);
    await advance(0);
    expect(sockets[3]!.url).toContain('token=renewed');
    act(() => sockets[3]!.close(1006));
    await advance(0);
    expect(sockets).toHaveLength(4);
    expect(modes).toContain('snapshot');
    unmount();
  });

  it('auto-switches LiveCameraTile from unsupported hvc1 main stream to h264 sub stream', async () => {
    mockH264MediaSource();
    const sockets = mockLiveSockets();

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
      expect(sockets).toHaveLength(1);
    });
    expect(sockets[0]!.url).toContain('/streams/sub/live.mp4?token=st_tok');
    act(() => sockets[0]!.open());
    expect(screen.getByText('LIVE')).toBeInTheDocument();

    // Runtime status can come online before MSE produces its first frame.
    rerender(tile('connecting'));
    expect(screen.queryByText('LIVE')).not.toBeInTheDocument();
    rerender(tile('recording'));
    expect(screen.getByText('LIVE')).toBeInTheDocument();
    expect(screen.getByLabelText('Front Porch')).toHaveProperty('readyState', 0);
    expect(sockets[0]!.readyState).toBe(WebSocket.OPEN);
    expect(sockets).toHaveLength(1);

    await user.click(mainButton);
    await waitFor(() => expect(sockets).toHaveLength(2));
    expect(sockets[0]!.readyState).toBe(WebSocket.CLOSED);
    expect(sockets[1]!.url).toContain('/streams/main/live.mp4?token=st_tok');
    act(() => sockets[1]!.open('hvc1.1.6.L120.90, mp4a.40.2'));

    await waitFor(() => {
      expect(subButton).toHaveAttribute('aria-pressed', 'true');
      expect(mainButton).toHaveAttribute('aria-pressed', 'false');
      expect(sockets).toHaveLength(3);
    });
    expect(sockets[1]!.readyState).toBe(WebSocket.CLOSED);
    expect(sockets[2]!.url).toBe(sockets[0]!.url);
    act(() => sockets[2]!.open());
    expect(screen.getByText('LIVE')).toBeInTheDocument();
    expect(globalThis.fetch).not.toHaveBeenCalled();

    rerender(tile('reconnecting'));
    expect(screen.queryByText('LIVE')).not.toBeInTheDocument();
    expect(screen.getByText('RECONNECTING').closest('.MuiChip-root')).toHaveClass(
      'MuiChip-colorWarning',
    );
    rerender(tile('offline'));
    expect(screen.getByText('OFFLINE').closest('.MuiChip-root')).toHaveClass('MuiChip-colorError');

    unmount();
    expect(sockets[2]!.readyState).toBe(WebSocket.CLOSED);
  });
});
