import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import type { Camera, CameraEvent, RecordingSegment } from '../api/types';
import { RecordingsPage } from '../pages/RecordingsPage';
import { TestRecordingTimeline } from './TestRecordingTimeline';
import { jsonResponse, renderWithProviders } from './testUtils';

function mockMobileViewport() {
  Object.defineProperty(window, 'matchMedia', {
    writable: true,
    configurable: true,
    value: (query: string) => ({
      matches: query.includes('max-width'),
      media: query,
      onchange: null,
      addListener: () => undefined,
      removeListener: () => undefined,
      addEventListener: () => undefined,
      removeEventListener: () => undefined,
      dispatchEvent: () => false,
    }),
  });
}

function makeCamera(idx: number, overrides: Partial<Camera> = {}): Camera {
  return {
    id: `cam-${idx}`,
    name: `Camera ${idx}`,
    slug: `camera-${idx}`,
    protocol: idx % 2 === 0 ? 'tapo' : 'onvif',
    mode: 'continuous',
    host: `192.0.2.${20 + idx}`,
    onvif_port: 80,
    tapo_port: 443,
    main_stream_url: `rtsp://192.0.2.${20 + idx}:554/stream1`,
    sub_stream_url: `rtsp://192.0.2.${20 + idx}:554/stream2`,
    snapshot_url: '',
    rtsp_transport: 'tcp',
    username: 'camuser',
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
      manufacturer: 'OwlTest',
      model: `Model-${idx}`,
      firmware_version: '1.0',
      serial_number: `SN-${idx}`,
    },
    runtime: {
      state: idx === 1 ? 'recording' : 'online',
      video_codec: 'h264',
      audio_codec: 'aac',
      mime_codec: 'video/mp4; codecs="avc1.640028"',
      last_error: '',
      width: 1920,
      height: 1080,
      fps: 20,
      viewers: 0,
      bitrate_bps: 2_000_000,
      privacy_active: false,
    },
    created_at: '2026-12-09T00:00:00Z',
    updated_at: '2026-12-09T00:00:00Z',
    ...overrides,
  };
}

function makeSegment(
  id: string,
  cameraId: string,
  cameraName: string,
  startedAt: string,
  endedAt: string,
  status: RecordingSegment['status'] = 'completed',
): RecordingSegment {
  return {
    id,
    camera_id: cameraId,
    camera_name: cameraName,
    path: `${cameraId}/${id}.mp4`,
    trigger: 'continuous',
    status,
    video_codec: 'h264',
    audio_codec: 'aac',
    width: 1920,
    height: 1080,
    started_at: startedAt,
    ended_at: endedAt,
    duration_ms: status === 'corrupted' ? 0 : 900_000,
    size_bytes: status === 'corrupted' ? 0 : 42_000_000,
    created_at: startedAt,
  };
}

describe('commercial recordings switcher, monitor-over-timeline mobile layout, and precision timeline', () => {
  it('supports 1-click single camera switching, 2x2 sync slot badges, quick search for >5 cameras, and snapshot fallback', async () => {
    const today = '2026-12-09';
    const dayStart = new Date(2026, 11, 9, 0, 0, 0, 0).getTime();
    const t8 = new Date(dayStart + 8 * 3600_000).toISOString();
    const t815 = new Date(dayStart + 8 * 3600_000 + 900_000).toISOString();

    const cameras = Array.from({ length: 6 }, (_, i) => makeCamera(i + 1));
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/cameras') {
        return jsonResponse({ cameras });
      }
      if (url.startsWith('/api/v1/recordings')) {
        const parsed = new URL(url, 'http://localhost');
        const cid = parsed.searchParams.get('camera_id') ?? 'cam-1';
        const seg = makeSegment(`rec-${cid}`, cid, cid, t8, t815);
        return jsonResponse({ recordings: [seg], total: 1 });
      }
      if (url.startsWith('/api/v1/events')) {
        return jsonResponse({ events: [], total: 0 });
      }
      return jsonResponse({}, 404);
    });

    const user = userEvent.setup({ delay: null });
    renderWithProviders(<RecordingsPage />, `/recordings?camera_id=cam-1&date=${today}`);

    expect(await screen.findByTestId('sync-player-tile-cam-1')).toBeInTheDocument();
    expect(screen.getByTestId('recording-sync-grid')).toHaveAttribute('data-count', '1');

    // Snapshot image error falls back gracefully without crashing
    const cam1Card = screen.getByTestId('recording-camera-card-cam-1');
    const img = cam1Card.querySelector('img');
    expect(img).not.toBeNull();
    fireEvent.error(img!);
    expect(cam1Card.querySelector('img')).toBeNull();

    // Quick search filter appears for >5 cameras and filters camera cards
    const searchInput = screen.getByLabelText('Filter cameras…');
    await user.type(searchInput, 'Camera 6');
    expect(screen.getByTestId('recording-camera-card-cam-6')).toBeInTheDocument();
    expect(screen.queryByTestId('recording-camera-card-cam-2')).not.toBeInTheDocument();
    await user.clear(searchInput);

    // In default Single (1x1) mode, 1 click on Camera 2 switches immediately to [cam-2]
    await user.click(screen.getByRole('button', { name: 'Camera 2' }));
    expect(await screen.findByTestId('sync-player-tile-cam-2')).toBeInTheDocument();
    expect(screen.getByTestId('recording-sync-grid')).toHaveAttribute('data-count', '1');
    expect(screen.queryByTestId('sync-player-tile-cam-1')).not.toBeInTheDocument();

    // Quick-add (+) button adds Camera 3 directly into 2x2 Sync mode with #1/#2 badges
    await user.click(screen.getByRole('button', { name: 'Add Camera 3 to 2×2 sync' }));
    expect(await screen.findByTestId('sync-player-tile-cam-3')).toBeInTheDocument();
    expect(screen.getByTestId('recording-sync-grid')).toHaveAttribute('data-count', '2');
    expect(screen.getByTestId('recording-camera-slot-cam-2')).toHaveTextContent('#1');
    expect(screen.getByTestId('recording-camera-slot-cam-3')).toHaveTextContent('#2');

    // Switching back to Single (1x1) mode collapses selection to the primary camera
    await user.click(screen.getByRole('button', { name: /Single \(1×1\)/i }));
    await waitFor(() => {
      expect(screen.getByTestId('recording-sync-grid')).toHaveAttribute('data-count', '1');
    });
    expect(screen.getByTestId('sync-player-tile-cam-2')).toBeInTheDocument();
  });

  it('renders monitor above timeline, playsInline on video, and mobile segment cards on narrow viewports', async () => {
    mockMobileViewport();

    const today = '2026-12-09';
    const dayStart = new Date(2026, 11, 9, 0, 0, 0, 0).getTime();
    const t8 = new Date(dayStart + 8 * 3600_000).toISOString();
    const t815 = new Date(dayStart + 8 * 3600_000 + 900_000).toISOString();
    const t9 = new Date(dayStart + 9 * 3600_000).toISOString();
    const t915 = new Date(dayStart + 9 * 3600_000 + 900_000).toISOString();

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/cameras') {
        return jsonResponse({ cameras: [makeCamera(1)] });
      }
      if (url.startsWith('/api/v1/recordings')) {
        return jsonResponse({
          recordings: [
            makeSegment('rec-ok', 'cam-1', 'Camera 1', t8, t815, 'completed'),
            makeSegment('rec-bad', 'cam-1', 'Camera 1', t9, t915, 'corrupted'),
          ],
          total: 2,
        });
      }
      if (url.startsWith('/api/v1/events')) {
        return jsonResponse({ events: [], total: 0 });
      }
      return jsonResponse({}, 404);
    });

    renderWithProviders(<RecordingsPage />, `/recordings?camera_id=cam-1&date=${today}`);

    const playerCard = await screen.findByTestId('recordings-player-card');
    const timelineCard = screen.getByTestId('recordings-timeline-card');

    // Player monitor sits ABOVE scrubbing timeline in DOM order
    expect(
      playerCard.compareDocumentPosition(timelineCard) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();

    // <video> carries playsInline for iOS Safari inline playback
    const video = await waitFor(() => {
      const el = playerCard.querySelector('video');
      expect(el).not.toBeNull();
      return el!;
    });
    expect(video.hasAttribute('playsinline')).toBe(true);

    // Mobile renders segment cards instead of 8-column HTML table
    expect(screen.queryByRole('table')).not.toBeInTheDocument();
    const cardsContainer = screen.getByTestId('recordings-mobile-cards');
    const okCard = within(cardsContainer).getByTestId('recording-segment-card-rec-ok');
    const badCard = within(cardsContainer).getByTestId('recording-segment-card-rec-bad');

    expect(within(okCard).getByRole('button', { name: 'Play' })).toBeEnabled();
    expect(within(badCard).getByRole('button', { name: 'Play' })).toBeDisabled();

    fireEvent.click(screen.getByRole('button', { name: '1h' }));
    expect(okCard).toBeInTheDocument();
    expect(badCard).not.toBeInTheDocument();
    const later = screen.getByRole('button', { name: 'Pan timeline later' });
    fireEvent.click(later);
    expect(screen.queryByTestId('recording-segment-card-rec-bad')).not.toBeInTheDocument();
    fireEvent.click(later);
    expect(screen.queryByTestId('recording-segment-card-rec-ok')).not.toBeInTheDocument();
    expect(screen.getByTestId('recording-segment-card-rec-bad')).toBeInTheDocument();
  });

  it('renders precision graduated ruler, hover ghost cursor, and 24px touch event markers on RecordingTimeline', () => {
    const dayStart = new Date(2026, 11, 9, 0, 0, 0, 0).getTime();
    const evtTs = dayStart + 10 * 3600_000 + 30 * 60_000;
    const sampleEvent: CameraEvent = {
      id: 'evt-1',
      camera_id: 'cam-1',
      camera_name: 'Driveway',
      type: 'person',
      source: 'yolo',
      summary: 'Delivery at porch',
      occurred_at: new Date(evtTs).toISOString(),
    };

    const onSeek = vi.fn();
    renderWithProviders(
      <TestRecordingTimeline
        dayStartMs={dayStart}
        tracks={[
          {
            cameraId: 'cam-1',
            cameraName: 'Driveway',
            recordings: [],
            events: [sampleEvent],
          },
        ]}
        playheadMs={dayStart + 12 * 3600_000}
        selectedRecordingIds={new Set()}
        onSeekTimestamp={onSeek}
      />,
    );

    expect(screen.getByTestId('timeline-ruler')).toBeInTheDocument();
    expect(screen.getByTestId('timeline-playhead')).toBeInTheDocument();
    expect(screen.getByTestId('timeline-playhead-badge')).toHaveTextContent('12:00:00');

    const surface = screen.getByTestId('recording-timeline-bar');
    vi.spyOn(surface, 'getBoundingClientRect').mockReturnValue({
      x: 0,
      y: 0,
      left: 0,
      top: 0,
      right: 1000,
      bottom: 80,
      width: 1000,
      height: 80,
      toJSON: () => ({}),
    });

    // Hovering at 25% of 24h bar displays 06:00:00 ghost cursor pill
    fireEvent(
      surface,
      Object.assign(new MouseEvent('pointermove', { bubbles: true, clientX: 250 }), {
        pointerType: 'mouse',
      }),
    );
    expect(screen.getByTestId('timeline-hover-cursor')).toBeInTheDocument();
    expect(screen.getByTestId('timeline-hover-badge')).toHaveTextContent('06:00:00');

    // Leaving clears hover ghost cursor
    fireEvent.pointerLeave(surface);
    expect(screen.queryByTestId('timeline-hover-cursor')).not.toBeInTheDocument();

    // Event marker pin has accessible summary tooltip & seeks to event timestamp on click
    const eventPin = screen.getByTestId('timeline-event-pin-evt-1');
    expect(eventPin).toHaveAttribute('aria-label', expect.stringContaining('Delivery at porch'));
    expect(eventPin).toHaveAttribute('aria-label', expect.stringContaining('10:30:00'));
    fireEvent.click(eventPin);
    expect(onSeek).toHaveBeenCalledWith(evtTs);
  });
});
