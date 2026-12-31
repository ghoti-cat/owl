import { alpha } from '@mui/material/styles';
import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, onTestFinished, vi } from 'vitest';
import { api } from '../api/client';
import type {
  BackupTarget,
  Camera,
  CameraEvent,
  OverviewResponse,
  RecordingSegment,
  SystemPolicySettings,
} from '../api/types';
import { InTilePtzOverlay } from '../components/InTilePtzOverlay';
import { SystemTelemetryBar } from '../components/SystemTelemetryBar';
import { CameraFormDialog } from '../pages/cameras/CameraFormDialog';
import { RelayUrlsDialog } from '../pages/cameras/RelayUrlsDialog';
import { EventsPage } from '../pages/EventsPage';
import { LiveWallPage } from '../pages/LiveWallPage';
import { OverviewPage } from '../pages/OverviewPage';
import { RecordingsPage } from '../pages/RecordingsPage';
import { StorageTab } from '../pages/system/StorageTab';
import { createOwlTheme } from '../theme/palette';
import { jsonResponse, renderWithProviders } from './testUtils';

function makeCamera(idx: number, overrides: Partial<Camera> = {}): Camera {
  return {
    id: `cam-${idx}`,
    name: `Camera ${idx}`,
    slug: `camera-${idx}`,
    protocol: 'onvif',
    mode: 'continuous',
    host: `192.0.2.${10 + idx}`,
    onvif_port: 80,
    tapo_port: 443,
    main_stream_url: `rtsp://192.0.2.${10 + idx}:554/stream1`,
    sub_stream_url: `rtsp://192.0.2.${10 + idx}:554/stream2`,
    snapshot_url: '',
    rtsp_transport: 'tcp',
    username: 'camuser',
    onvif_profile_main: '',
    onvif_profile_sub: '',
    retention_days: 0,
    capabilities: {
      ptz: idx === 1,
      presets: false,
      privacy_mode: false,
      led_control: false,
      night_vision: false,
      reboot: false,
      motion_events: true,
    },
    device_info: {
      manufacturer: 'OwlTest',
      model: `Cam-${idx}`,
      firmware_version: '1.0',
      serial_number: `SN-${idx}`,
    },
    runtime: {
      state: 'recording',
      video_codec: 'h264',
      audio_codec: 'aac',
      mime_codec: 'video/mp4; codecs="avc1.640028"',
      last_error: '',
      width: 1920,
      height: 1080,
      fps: 20,
      viewers: 1,
      bitrate_bps: 2_000_000,
      privacy_active: false,
    },
    created_at: '2026-12-09T00:00:00Z',
    updated_at: '2026-12-09T00:00:00Z',
    ...overrides,
  };
}

const SAMPLE_OVERVIEW: OverviewResponse = {
  cameras: { total: 9, online: 9, recording: 9, offline: 0 },
  recordings: { segment_count: 18, total_bytes: 12 * 1024 ** 3, segment_duration_minutes: 15 },
  events_24h: 5,
  storage: {
    recordings_dir: '/var/lib/owl/recordings',
    used_bytes: 12 * 1024 ** 3,
    max_bytes: 0,
    disk_free_bytes: 80 * 1024 ** 3,
    disk_total_bytes: 200 * 1024 ** 3,
    default_retention_days: 14,
  },
  rtsp_relay: { enabled: true, listen_addr: ':8554' },
  telemetry: {
    cpu: { usage_percent: 34.2, cores: 8, model: 'Intel Core i5-8500T' },
    gpu: {
      available: true,
      usage_percent: 42.6,
      render_percent: 25,
      video_percent: 60,
      name: 'Intel HD Graphics 630',
      driver: 'i915',
      freq_mhz: 650,
      max_freq_mhz: 1100,
    },
    memory: {
      used_bytes: 6 * 1024 ** 3,
      available_bytes: 10 * 1024 ** 3,
      total_bytes: 16 * 1024 ** 3,
      usage_percent: 37.5,
    },
    disk: {
      path: '/var/lib/owl/recordings',
      label: 'Primary NVMe',
      used_bytes: 120 * 1024 ** 3,
      free_bytes: 80 * 1024 ** 3,
      total_bytes: 200 * 1024 ** 3,
      usage_percent: 60,
    },
    disks: [
      {
        path: '/var/lib/owl/recordings',
        label: 'Primary NVMe',
        used_bytes: 120 * 1024 ** 3,
        free_bytes: 80 * 1024 ** 3,
        total_bytes: 200 * 1024 ** 3,
        usage_percent: 60,
      },
      {
        path: '/mnt/hdd2/owl',
        label: 'Archive HDD',
        used_bytes: 1000 * 1024 ** 3,
        free_bytes: 3000 * 1024 ** 3,
        total_bytes: 4000 * 1024 ** 3,
        usage_percent: 25,
      },
    ],
    sampled_at: '2026-12-09T12:00:00Z',
  },
};

describe('status badge colors', () => {
  const theme = createOwlTheme();

  it.each([
    ['light', true, ' unavailable ', 'auto', 'No H.264 Encoder Available', 'error'],
    ['dark', true, 'UNAVAILABLE', 'auto', 'No H.264 Encoder Available', 'error'],
    ['light', false, 'unavailable', 'auto', 'FFmpeg Unavailable', 'error'],
    ['light', true, 'software', 'auto', 'Using Fallback Encoder', 'warning'],
    ['dark', true, 'vaapi_qp', 'vaapi', 'Using Fallback Encoder', 'warning'],
    ['light', true, 'software', 'none', 'Hardware Acceleration Off', 'default'],
    ['dark', true, 'nvenc', 'auto', 'FFmpeg Ready', 'success'],
  ] as const)(
    'shows the %s encoder status for ffmpeg=%s backend=%s mode=%s',
    async (mode, available, backend, configured, label, color) => {
      window.localStorage.setItem('owl.theme', mode);
      vi.spyOn(api, 'getOverview').mockResolvedValue({
        ...SAMPLE_OVERVIEW,
        hwaccel: {
          ffmpeg_available: available,
          selected_backend: backend,
          configured,
          available_backends: [],
          detail: 'Probe details',
        },
      });
      vi.spyOn(api, 'getSystemSettings').mockRejectedValue(new Error('No settings'));
      renderWithProviders(<StorageTab />);

      const header = (await screen.findByText(label)).closest('.MuiChip-root');
      const palette = theme.colorSchemes[mode]!.palette;
      const backendBadge = screen.getByText(backend.trim().toUpperCase()).parentElement;
      const configuredBadge = screen.getByText(configured.toUpperCase()).parentElement;
      expect(configuredBadge).toHaveStyle({ color: palette.text.primary });
      if (color === 'default') {
        expect(header).toHaveClass('MuiChip-colorDefault');
        expect(backendBadge).toHaveStyle({ color: palette.text.primary });
      } else {
        const tone = palette[color];
        const accessibleFg = mode === 'dark' ? tone.main : tone.dark;
        expect(header).toHaveStyle({
          backgroundColor: alpha(tone.main, mode === 'dark' ? 0.13 : 0.08),
          color: accessibleFg,
        });
        expect(backendBadge).toHaveStyle({ color: accessibleFg });
        if (color !== 'success') {
          expect(screen.getByTestId('hwaccel-detail-hint')).toHaveStyle({ color: tone.main });
        }
      }
    },
  );

  it.each([
    [false, false, '', 'Disabled', 'Default'],
    [true, false, '', 'Not Ready', 'Warning'],
    [true, false, 'Failed to load model', 'Unavailable', 'Error'],
    [true, true, '', 'Ready', 'Success'],
  ] as const)(
    'shows detector enabled=%s ready=%s error="%s" as %s',
    async (enabled, ready, last_error, label, color) => {
      vi.spyOn(api, 'getOverview').mockResolvedValue({
        ...SAMPLE_OVERVIEW,
        detector: { enabled, ready, last_error, backend: 'managed' },
      });
      vi.spyOn(api, 'getSystemSettings').mockRejectedValue(new Error('No settings'));
      renderWithProviders(<StorageTab />);
      expect((await screen.findByText(label)).closest('.MuiChip-root')).toHaveClass(
        `MuiChip-color${color}`,
      );
    },
  );

  it('distinguishes camera faults, intentional stops and event severity on the overview', async () => {
    const cameras = Array.from({ length: 4 }, (_, i) => makeCamera(i + 1));
    cameras[0]!.runtime!.state = 'offline';
    cameras[1]!.mode = 'disabled';
    cameras[2]!.runtime!.privacy_active = true;
    cameras[3]!.runtime!.state = 'reconnecting';
    const events = ['OFFLINE', 'online', 'intrusion', 'motion'].map((type) => ({
      id: type,
      camera_id: 'cam-1',
      type,
      source: 'system',
      summary: '',
      occurred_at: '2026-12-09T12:00:00Z',
    }));
    vi.spyOn(api, 'getOverview').mockResolvedValue(SAMPLE_OVERVIEW);
    vi.spyOn(api, 'listCameras').mockResolvedValue(cameras);
    vi.spyOn(api, 'listEvents').mockResolvedValue({ events, total: events.length });
    renderWithProviders(<OverviewPage />);

    const cameraCard = within(await screen.findByTestId('overview-cameras-card'));
    const eventCard = within(screen.getByTestId('overview-events-card'));
    function expectChip(card: typeof cameraCard, label: string, color: string) {
      const chip = card.getByText(label, { selector: '.MuiChip-label' });
      expect(chip.parentElement).toHaveClass(`MuiChip-color${color}`);
    }
    expectChip(cameraCard, 'Offline', 'Error');
    expectChip(cameraCard, 'Disabled', 'Default');
    expectChip(cameraCard, 'Privacy', 'Warning');
    expectChip(cameraCard, 'Reconnecting', 'Warning');
    expectChip(eventCard, 'Offline', 'Error');
    expectChip(eventCard, 'Online', 'Success');
    expectChip(eventCard, 'Intrusion', 'Warning');
    expectChip(eventCard, 'Motion', 'Default');
  });
});

describe('v3 dashboard gauges, NVR layouts, sync playback, overrides, and event filtering', () => {
  it('renders CPU/iGPU/RAM/Disk gauges, switches 1/4/8(1+7)/9/16 layouts with spotlight swap, and sends in-tile PTZ hold/release commands', async () => {
    const cameras = Array.from({ length: 9 }, (_, i) => makeCamera(i + 1));
    const ptzPayloads: Record<string, unknown>[] = [];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method ?? 'GET';
      if (url === '/api/v1/overview') {
        return jsonResponse(SAMPLE_OVERVIEW);
      }
      if (url === '/api/v1/cameras') {
        return jsonResponse({ cameras });
      }
      if (url === '/api/v1/cameras/cam-1/control/ptz' && method === 'POST') {
        ptzPayloads.push(JSON.parse(String(init?.body ?? '{}')) as Record<string, unknown>);
        return new Response(null, { status: 204 });
      }
      return jsonResponse({}, 404);
    });

    const user = userEvent.setup({ delay: null });
    const { unmount: unmountOverview } = renderWithProviders(<OverviewPage />);

    // Verify telemetry gauges and summary sections on OverviewPage
    expect(await screen.findByTestId('system-telemetry-bar')).toBeInTheDocument();
    expect(screen.getByTestId('telemetry-cpu-card')).toHaveTextContent('34%');
    expect(screen.getByTestId('telemetry-gpu-card')).toHaveTextContent('43%');
    expect(screen.getByTestId('telemetry-gpu-card')).toHaveTextContent('Intel HD Graphics 630');
    expect(screen.getByTestId('telemetry-memory-card')).toHaveTextContent('38%');
    expect(screen.getByTestId('telemetry-disk-card')).toHaveTextContent('60%');
    expect(screen.getByTestId('overview-cameras-card')).toHaveTextContent('Camera 1');
    expect(screen.getByTestId('overview-events-card')).toBeInTheDocument();
    unmountOverview();

    renderWithProviders(<LiveWallPage />);
    expect(await screen.findByTestId('live-camera-grid')).toBeInTheDocument();
    expect(screen.queryByTestId('system-telemetry-bar')).not.toBeInTheDocument();

    // Switch to 4-camera layout -> MUI Pagination shows 3 pages (9 cameras / 4)
    await user.click(screen.getByRole('button', { name: '4' }));
    const pagination4 = screen.getByRole('navigation');
    expect(within(pagination4).getByRole('button', { name: 'page 1' })).toBeInTheDocument();
    expect(within(pagination4).getByRole('button', { name: 'Go to page 3' })).toBeInTheDocument();
    expect(screen.getAllByTestId(/^live-camera-tile-/)).toHaveLength(4);

    // Switch to 1-camera layout -> 9 pages
    await user.click(screen.getByRole('button', { name: '1' }));
    expect(
      within(screen.getByRole('navigation')).getByRole('button', { name: 'Go to page 9' }),
    ).toBeInTheDocument();
    expect(screen.getAllByTestId(/^live-camera-tile-/)).toHaveLength(1);

    // Switch to 9-camera layout & 16-camera layout
    await user.click(screen.getByRole('button', { name: '9' }));
    expect(screen.getAllByTestId(/^live-camera-tile-/)).toHaveLength(9);
    await user.click(screen.getByRole('button', { name: '16' }));
    expect(screen.getAllByTestId(/^live-camera-tile-/)).toHaveLength(9);

    // Switch to classic 8-camera (1+7) layout -> 2 pages, cam-1 is primary
    await user.click(screen.getByRole('button', { name: '8' }));
    expect(
      within(screen.getByRole('navigation')).getByRole('button', { name: 'Go to page 2' }),
    ).toBeInTheDocument();
    expect(screen.getByTestId('live-camera-tile-cam-1')).toHaveAttribute('data-primary', 'true');
    expect(screen.getByTestId('live-camera-tile-cam-2')).toHaveAttribute('data-primary', 'false');

    // Promote Camera 2 into the 3x3 primary spotlight slot
    await user.click(screen.getByRole('button', { name: 'Set as Primary Camera 2' }));
    expect(screen.getByTestId('live-camera-tile-cam-2')).toHaveAttribute('data-primary', 'true');
    expect(screen.getByTestId('live-camera-tile-cam-1')).toHaveAttribute('data-primary', 'false');

    // Toggle in-tile on-video PTZ HUD on Camera 1 and test press-and-hold move + release stop
    const cam1Tile = screen.getByTestId('live-camera-tile-cam-1');
    await user.click(
      within(cam1Tile).getByRole('button', { name: 'Toggle on-screen PTZ controls' }),
    );
    const overlay = screen.getByTestId('in-tile-ptz-cam-1');
    const upBtn = within(overlay).getByRole('button', { name: 'Tilt up' });
    fireEvent.pointerDown(upBtn);
    fireEvent.pointerUp(upBtn);

    await waitFor(() => {
      expect(ptzPayloads).toEqual([
        { action: 'move', pan: 0, tilt: 0.5, zoom: 0 },
        { action: 'stop' },
      ]);
    });
  }, 15000);

  function playerSegment(
    camera: number,
    id: string,
    minute = 0,
    durationSec = 900,
    day = new Date(2026, 11, 9),
  ): RecordingSegment {
    const start = new Date(day);
    start.setHours(8, minute, 0, 0);
    return {
      id,
      camera_id: `cam-${camera}`,
      camera_name: `Camera ${camera}`,
      path: `cam-${camera}/${id}.mp4`,
      trigger: 'continuous',
      status: 'completed',
      video_codec: 'h264',
      audio_codec: 'aac',
      width: 1920,
      height: 1080,
      started_at: start.toISOString(),
      ended_at: new Date(start.getTime() + durationSec * 1000).toISOString(),
      duration_ms: durationSec * 1000,
      size_bytes: camera === 1 ? 30_000_000 : 28_000_000,
      created_at: start.toISOString(),
    };
  }

  function mockRecordingApi(
    cameras: Camera[],
    recordingsFor: (cameraId: string, day: Date) => RecordingSegment[],
  ) {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const { pathname, searchParams } = new URL(String(input), 'http://127.0.0.1');
      if (pathname === '/api/v1/cameras') return jsonResponse({ cameras });
      if (pathname === '/api/v1/recordings') {
        const list = recordingsFor(
          searchParams.get('camera_id')!,
          new Date(searchParams.get('from')!),
        );
        return jsonResponse({ recordings: list, total: list.length });
      }
      if (pathname === '/api/v1/events') return jsonResponse({ events: [], total: 0 });
      return jsonResponse({}, 404);
    });
  }

  function renderRecordingPlayer(
    first = [playerSegment(1, 'rec-c1-1')],
    second = [playerSegment(2, 'rec-c2-1')],
  ) {
    const recsByCam: Record<string, RecordingSegment[]> = { 'cam-1': first, 'cam-2': second };
    mockRecordingApi([makeCamera(1), makeCamera(2)], (id) => recsByCam[id] ?? []);
    const user = userEvent.setup({ delay: null });
    const at = encodeURIComponent(first[0]!.started_at);
    renderWithProviders(<RecordingsPage />, `/recordings?camera_id=cam-1&date=2026-12-09&at=${at}`);
    return user;
  }

  function setupRecordingVisits() {
    const cameras = [makeCamera(1), makeCamera(2), makeCamera(3)];
    mockRecordingApi(cameras, (id, day) => [
      playerSegment(Number(id.slice(4)), `clip-${id}`, 0, 900, day),
    ]);
    const user = userEvent.setup({ delay: null });
    const click = (name: string) => user.click(screen.getByRole('button', { name }));
    const visit = async (expected = [1], route = '/recordings') => {
      const { unmount } = renderWithProviders(<RecordingsPage />, route);
      const grid = await screen.findByTestId('recording-sync-grid');
      const tiles = within(grid).getAllByTestId(/^sync-player-tile-/);
      expect(tiles.map((tile) => tile.dataset.testid)).toEqual(
        expected.map((id) => `sync-player-tile-cam-${id}`),
      );
      return unmount;
    };
    return { cameras, click, user, visit };
  }

  it('shows search before the date for two cameras and filters only the thumbnail strip', async () => {
    const user = renderRecordingPlayer();
    const first = await screen.findByTestId('sync-player-tile-cam-1');
    const search = screen.getByLabelText('Filter cameras');
    expect(search).toBeVisible();
    expect(
      search.compareDocumentPosition(screen.getByLabelText('Date')) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();

    await user.click(screen.getByRole('button', { name: 'Add Camera 2 to 2×2 sync' }));
    const video = first.querySelector('video')!;
    video.currentTime = 42;
    fireEvent.timeUpdate(video);
    const strip = within(screen.getByTestId('recording-camera-strip'));
    await user.type(search, 'Camera 2');
    expect(strip.queryByTestId('recording-camera-card-cam-1')).not.toBeInTheDocument();
    expect(strip.getByTestId('recording-camera-card-cam-2')).toBeVisible();
    expect(video).toBeInTheDocument();

    await user.clear(search);
    expect(strip.getByTestId('recording-camera-slot-cam-1')).toHaveTextContent('#1');
    expect(strip.getByTestId('recording-camera-slot-cam-2')).toHaveTextContent('#2');
    expect(screen.getByTestId('sync-player-tile-cam-1').querySelector('video')).toBe(video);
    expect(video.currentTime).toBe(42);
  });

  it('restores ordered cameras, audio, speed, auto-next and zoom on a fresh recording day', async () => {
    const { click, user, visit } = setupRecordingVisits();
    const leave = await visit();
    const today = (screen.getByLabelText('Date') as HTMLInputElement).value;
    await click('Previous day');
    expect(screen.getByLabelText('Date')).not.toHaveValue(today);
    await click('Camera 3');
    await click('Add Camera 2 to 2×2 sync');
    const tile = (id: number) => screen.getByTestId(`sync-player-tile-cam-${id}`);
    await user.click(within(tile(2)).getByRole('button', { name: 'Unmute audio' }));
    await click('2×');
    await user.click(screen.getByLabelText('Auto-next'));
    const primary = tile(3).querySelector('video')!;
    primary.currentTime = 125;
    fireEvent.timeUpdate(primary);
    expect(screen.getByTestId('timeline-playhead-badge')).toHaveTextContent('08:02:05');
    await click('1h');
    await click('Pan timeline later');
    const bar = () => screen.getByTestId('recording-timeline-bar');
    const pannedOffset = bar().dataset.offsetMs;
    leave();

    await visit([3, 2]);
    expect(screen.getByLabelText('Date')).toHaveValue(today);
    expect(tile(2).querySelector('video')?.muted).toBe(false);
    expect(tile(3).querySelector('video')?.muted).toBe(true);
    expect(tile(3).querySelector('video')?.playbackRate).toBe(2);
    expect(screen.getByLabelText('Auto-next')).not.toBeChecked();
    expect(screen.getByRole('button', { name: '1h' })).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByTestId('timeline-playhead-badge')).toHaveTextContent('08:00:00');
    expect(bar().dataset.offsetMs).not.toBe(pannedOffset);
    expect(screen.getByTestId('timeline-playhead')).toHaveStyle({ left: '50%' });
  });

  it('continues muted when autoplay with saved audio is blocked and keeps the explicit choice', async () => {
    const { click, visit } = setupRecordingVisits();
    const leave = await visit();
    await click('Unmute audio');
    leave();

    const play = vi.mocked(HTMLMediaElement.prototype.play).mockClear();
    play.mockRejectedValueOnce(new DOMException('Gesture required', 'NotAllowedError'));
    const leaveMuted = await visit();
    const video = () => screen.getByTestId('sync-player-tile-cam-1').querySelector('video')!;
    await waitFor(() => expect(play).toHaveBeenCalledTimes(2));
    expect(video().muted).toBe(true);
    expect(await screen.findByRole('button', { name: 'Unmute audio' })).toBeEnabled();
    leaveMuted();

    await visit();
    expect(video().muted).toBe(false);
  });

  it('opens an event link temporarily and remembers explicit sync and single modes with one camera', async () => {
    const { click, visit } = setupRecordingVisits();
    const leave = await visit();
    await click('Camera 2');
    await click('Sync (2×2)');
    leave();

    const at = new Date(2026, 11, 9, 8, 5).toISOString();
    const leaveEvent = await visit([3], `/recordings?camera_id=cam-3&date=2026-12-09&at=${at}`);
    expect(screen.getByTestId('sync-player-tile-cam-3').querySelector('video')?.currentTime).toBe(
      300,
    );
    leaveEvent();

    const leaveSync = await visit([2]);
    expect(screen.getByRole('button', { name: 'Sync (2×2)' })).toHaveAttribute(
      'aria-pressed',
      'true',
    );
    await click('Single (1×1)');
    leaveSync();

    await visit([2]);
    expect(screen.getByRole('button', { name: 'Single (1×1)' })).toHaveAttribute(
      'aria-pressed',
      'true',
    );
  });

  it('drops deleted cameras on return and falls back to the first available camera', async () => {
    const { cameras, click, visit } = setupRecordingVisits();
    const leave = await visit();
    await click('Camera 3');
    await click('Add Camera 2 to 2×2 sync');
    leave();

    cameras.pop();
    const leaveRemaining = await visit([2]);
    leaveRemaining();

    cameras.splice(1, 1, makeCamera(4));
    await visit([1]);
  });

  function loadVideo(video: HTMLVideoElement, duration: number) {
    Object.defineProperty(video, 'duration', { configurable: true, value: duration });
    fireEvent.loadedMetadata(video);
  }

  function finishVideo(video: HTMLVideoElement) {
    video.currentTime = video.duration;
    Object.defineProperty(video, 'ended', { configurable: true, value: true });
    fireEvent.timeUpdate(video);
    fireEvent.pause(video);
    fireEvent.ended(video);
  }

  it('keeps tile headers and shared pause state while adding and removing a second camera', async () => {
    const user = renderRecordingPlayer();
    const tile = await screen.findByTestId('sync-player-tile-cam-1');
    const player = within(screen.getByTestId('recordings-player-card'));
    const video = tile.querySelector('video')!;
    const expectTile = (camera: number, size: string) => {
      const current = screen.getByTestId(`sync-player-tile-cam-${camera}`);
      const header = current.firstElementChild as HTMLElement;
      const media = current.querySelector('video')!;
      expect(media.controls).toBe(false);
      expect(header).not.toContainElement(media);
      expect(getComputedStyle(header).position).not.toBe('absolute');
      expect(header).toHaveTextContent('08:00:00');
      expect(header).toHaveTextContent('15:00');
      expect(header).toHaveTextContent(size);
      const link = within(header).getByRole('link', { name: /Download MP4/ });
      expect(link).toHaveAttribute('download');
      expect(link).toHaveAttribute(
        'href',
        `/api/v1/recordings/rec-c${camera}-1/stream?token=st_test_tok&download=true`,
      );
    };
    const expectPaused = () => {
      expect(screen.getByTestId('sync-player-tile-cam-1').querySelector('video')).toBe(video);
      expect(video.currentTime).toBe(42.25);
      expect(screen.getByTestId('timeline-playhead-badge')).toHaveTextContent('08:00:42');
      expect(player.getByRole('button', { name: 'Resume playback' })).toBeEnabled();
      expectTile(1, '28.6 MiB');
    };

    video.currentTime = 42.25;
    fireEvent.timeUpdate(video);
    const pause = player.getByRole('button', { name: 'Pause playback' });
    const belowGrid = screen.getByTestId('recording-sync-grid').nextElementSibling;
    expect(belowGrid?.firstElementChild).toContainElement(pause);
    expect(belowGrid?.firstElementChild).toHaveTextContent('08:00:42');
    video.pause = vi.fn();
    video.play = vi.fn(() => Promise.resolve());
    await user.click(pause);
    expect(video.pause).toHaveBeenCalledOnce();
    expectPaused();
    expect(player.getAllByRole('link')).toHaveLength(1);

    await user.click(screen.getByRole('button', { name: 'Add Camera 2 to 2×2 sync' }));
    const second = await screen.findByTestId('sync-player-tile-cam-2');
    await waitFor(() => expect(second.querySelector('video')?.currentTime).toBe(42.25));
    expectPaused();
    expectTile(2, '26.7 MiB');
    expect(player.getAllByRole('link')).toHaveLength(2);

    const peer = second.querySelector('video')!;
    expect(peer.autoplay).toBe(false);
    expect(video.play).not.toHaveBeenCalled();
    peer.play = vi.fn(() => Promise.resolve());
    peer.pause = vi.fn();
    await user.click(player.getByRole('button', { name: 'Resume playback' }));
    expect(video.play).toHaveBeenCalledOnce();
    expect(peer.play).toHaveBeenCalledOnce();
    await user.click(player.getByRole('button', { name: 'Pause playback' }));
    expect(video.pause).toHaveBeenCalledTimes(2);
    expect(peer.pause).toHaveBeenCalledOnce();

    await user.click(screen.getByRole('button', { name: 'Single (1×1)' }));
    expect(second).not.toBeInTheDocument();
    expectPaused();
    expect(video.play).toHaveBeenCalledOnce();
    expect(player.getAllByRole('link')).toHaveLength(1);
  });

  it('follows a playing peer during buffering and catches up the original camera before handing back the clock', async () => {
    const user = renderRecordingPlayer();
    const first = await screen.findByTestId('sync-player-tile-cam-1');
    await user.click(screen.getByRole('button', { name: 'Add Camera 2 to 2×2 sync' }));
    const second = await screen.findByTestId('sync-player-tile-cam-2');
    const primary = first.querySelector('video')!;
    const peer = second.querySelector('video')!;
    const clock = screen.getByTestId('timeline-playhead-badge');
    primary.currentTime = 5;
    fireEvent.timeUpdate(primary);
    fireEvent.waiting(primary);
    peer.currentTime = 9;
    fireEvent.timeUpdate(peer);
    expect(clock).toHaveTextContent('08:00:09');
    expect(primary.currentTime).toBe(5);

    Object.defineProperty(primary, 'readyState', { configurable: true, value: 4 });
    fireEvent.playing(primary);
    expect(primary.currentTime).toBe(9);
    primary.currentTime = 10;
    fireEvent.timeUpdate(primary);
    expect(clock).toHaveTextContent('08:00:10');
  });

  it('keeps one audio source and retries only the failed camera at the shared paused time', async () => {
    const user = renderRecordingPlayer();
    const first = await screen.findByTestId('sync-player-tile-cam-1');
    await user.click(screen.getByRole('button', { name: 'Add Camera 2 to 2×2 sync' }));
    const second = await screen.findByTestId('sync-player-tile-cam-2');
    const primary = first.querySelector('video')!;
    const peer = second.querySelector('video')!;
    await user.click(within(first).getByRole('button', { name: 'Unmute audio' }));
    expect(primary.muted).toBe(false);
    await user.click(within(second).getByRole('button', { name: 'Unmute audio' }));
    expect(primary.muted).toBe(true);
    expect(peer.muted).toBe(false);

    fireEvent.error(primary);
    expect(first).toHaveTextContent('Unable to play this recording.');
    peer.currentTime = 42.5;
    fireEvent.timeUpdate(peer);
    await user.click(screen.getByRole('button', { name: 'Pause playback' }));
    await user.click(within(first).getByRole('button', { name: 'Retry' }));
    expect(second.querySelector('video')).toBe(peer);
    expect(first.querySelector('video')?.currentTime).toBe(42.5);
    expect(screen.getByRole('button', { name: 'Resume playback' })).toBeEnabled();
  });

  it('reopens a growing MP4 at its old EOF without restarting it on a progress refresh', async () => {
    const clip: RecordingSegment = {
      ...playerSegment(1, 'growing', 0, 5),
      status: 'recording',
      ended_at: null,
    };
    const user = renderRecordingPlayer([clip]);
    const tile = await screen.findByTestId('sync-player-tile-cam-1');
    const video = tile.querySelector('video')!;
    const original = video.src;
    loadVideo(video, 6);
    video.currentTime = 4.5;
    fireEvent.timeUpdate(video);
    clip.duration_ms = 10_000;
    clip.size_bytes *= 2;
    clip.status = 'completed';
    clip.ended_at = new Date(Date.parse(clip.started_at) + clip.duration_ms).toISOString();
    await user.click(screen.getByRole('button', { name: 'Refresh' }));
    await waitFor(() => expect(tile).toHaveTextContent('0:10'));
    expect(video.src).toBe(original);
    expect(video.currentTime).toBe(4.5);

    finishVideo(video);
    const reopened = tile.querySelector('video')!;
    expect(reopened.src).not.toBe(original);
    loadVideo(reopened, 10);
    expect(reopened.currentTime).toBe(6);
    expect(screen.getByRole('button', { name: 'Pause playback' })).toBeEnabled();
  });

  it('keeps a growing file mounted while a peer crosses its last flushed frame with auto-next off', async () => {
    const clip: RecordingSegment = {
      ...playerSegment(1, 'growing', 0, 5),
      status: 'recording',
      ended_at: null,
    };
    const user = renderRecordingPlayer([clip]);
    const tile = await screen.findByTestId('sync-player-tile-cam-1');
    await user.click(screen.getByRole('button', { name: 'Add Camera 2 to 2×2 sync' }));
    await user.click(screen.getByLabelText('Auto-next'));
    const video = tile.querySelector('video')!;
    const peer = screen.getByTestId('sync-player-tile-cam-2').querySelector('video')!;
    const src = video.src;
    loadVideo(video, 5);
    finishVideo(video);
    peer.currentTime = 6.5;
    fireEvent.timeUpdate(peer);
    expect(screen.getByTestId('timeline-playhead-badge')).toHaveTextContent('08:00:06');
    expect(tile.querySelector('video')).toBe(video);
    expect(video.src).toBe(src);

    clip.size_bytes *= 2;
    clip.duration_ms = 10_000;
    await user.click(screen.getByRole('button', { name: 'Refresh' }));
    await waitFor(() => expect(video.src).not.toBe(src));
    loadVideo(video, 10);
    expect(video.currentTime).toBe(6.5);
    expect(tile.querySelector('video')).toBe(video);
    expect(peer.currentTime).toBe(6.5);
  });

  it('shows recording status until the active segment has duration and size', async () => {
    const primary: RecordingSegment = {
      ...playerSegment(1, 'active'),
      status: 'recording',
      ended_at: null,
      duration_ms: 0,
      size_bytes: 0,
    };
    const user = renderRecordingPlayer([primary]);
    const tile = await screen.findByTestId('sync-player-tile-cam-1');
    expect(within(tile).getByText('Recording')).toBeInTheDocument();
    expect(within(tile).queryByText('0:00')).not.toBeInTheDocument();
    expect(within(tile).queryByText('0 B')).not.toBeInTheDocument();

    primary.duration_ms = 65_000;
    primary.size_bytes = 2 * 1024 ** 2;
    await user.click(screen.getByRole('button', { name: 'Refresh' }));
    await waitFor(() => expect(tile).toHaveTextContent('1:05'));
    expect(tile).toHaveTextContent('2.0 MiB');

    // Moving past the recorded 65 seconds must not show the rest of a planned 15-minute segment.
    const timeline = within(screen.getByTestId('recordings-timeline-card'));
    fireEvent.click(timeline.getByRole('button', { name: '15m' }));
    const later = timeline.getByRole('button', { name: 'Pan timeline later' });
    fireEvent.click(later);
    expect(timeline.getByRole('button', { name: 'Play 08:00:00' })).toBeInTheDocument();
    fireEvent.click(later);
    expect(timeline.queryByRole('button', { name: 'Play 08:00:00' })).not.toBeInTheDocument();
    expect(screen.getByText('No recordings in this time range.')).toBeInTheDocument();
  });

  it('supports 2x2 multi-camera synchronized playback, timeline drag-scrubbing, and 0.5x-8x speed sync', async () => {
    const user = renderRecordingPlayer();

    expect(await screen.findByTestId('sync-player-tile-cam-1')).toBeInTheDocument();

    // Switch to 2x2 sync mode and select Camera 2 -> 2x2 sync grid with 2 mounted <video> elements
    await user.click(screen.getByRole('button', { name: 'Sync (2×2)' }));
    await user.click(screen.getByRole('button', { name: 'Camera 2' }));
    expect(await screen.findByTestId('sync-player-tile-cam-2')).toBeInTheDocument();
    expect(screen.getByTestId('recording-sync-grid')).toHaveAttribute('data-count', '2');

    // Verify 0.5x and 8x speed sync across all <video> elements
    const speed8x = screen.getByRole('button', { name: '8×' });
    await user.click(speed8x);
    expect(speed8x).toHaveAttribute('aria-pressed', 'true');
    const videos = document.querySelectorAll('video');
    expect(videos).toHaveLength(2);
    videos.forEach((v) => {
      expect(v.playbackRate).toBe(8);
    });

    await user.click(screen.getByRole('button', { name: '0.5×' }));
    document.querySelectorAll('video').forEach((v) => {
      expect(v.playbackRate).toBe(0.5);
    });

    // Pointer drag-scrub across the timeline to 12:00:00 (50% of 24h bar) -> both tiles show "No recording at 12:00:00"
    const bar = screen.getByTestId('recording-timeline-bar');
    vi.spyOn(bar, 'getBoundingClientRect').mockReturnValue({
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

    const makePointer = (type: string, clientX: number) =>
      Object.assign(new MouseEvent(type, { bubbles: true, clientX, button: 0 }), {
        pointerId: 1,
        pointerType: 'mouse',
      });
    fireEvent(bar, makePointer('pointerdown', 335));
    fireEvent(bar, makePointer('pointermove', 338));
    fireEvent(bar, makePointer('pointermove', 375));
    expect(screen.getByTestId('timeline-playhead-badge')).toHaveTextContent('09:00:00');
    videos.forEach((video) => {
      expect(video).toBeInTheDocument();
      expect(video.currentTime).toBe(0);
    });
    fireEvent(bar, makePointer('pointerup', 500));

    expect(screen.getByTestId('timeline-playhead-badge')).toHaveTextContent('12:00:00');
    expect(screen.getAllByText('No recording at 12:00:00')).toHaveLength(2);

    // Zoom timeline to 2h
    const zoom2h = screen.getByRole('button', { name: '2h' });
    await user.click(zoom2h);
    expect(zoom2h).toHaveAttribute('aria-pressed', 'true');
  }, 15000);

  it('edits global SystemPolicySettings in StorageTab and per-camera overrides in CameraFormDialog', async () => {
    const GIB = 1024 ** 3;
    const initialSettings: SystemPolicySettings = {
      min_free_bytes: 5 * GIB,
      min_free_percent: 10,
      max_storage_bytes: 100 * GIB,
      default_retention_days: 14,
      event_snapshot_min_interval_sec: 15,
    };
    const patchSettingsBodies: Record<string, unknown>[] = [];
    const cameraCreateBodies: Record<string, unknown>[] = [];

    const targets: BackupTarget[] = [
      {
        id: 'tgt-s3',
        name: 'MinIO NAS',
        type: 's3',
        enabled: true,
        endpoint: 'https://192.0.2.50:9000',
        prefix: 'owl/',
        has_secret: true,
        uploaded_count: 0,
        uploaded_bytes: 0,
        created_at: '2026-12-09T00:00:00Z',
        updated_at: '2026-12-09T00:00:00Z',
      },
      {
        id: 'tgt-octo',
        name: 'Octopus Tape',
        type: 'octopus',
        enabled: true,
        endpoint: 'https://192.0.2.60:8080',
        prefix: '',
        octopus_pool: 'vault',
        has_secret: true,
        uploaded_count: 0,
        uploaded_bytes: 0,
        created_at: '2026-12-09T00:00:00Z',
        updated_at: '2026-12-09T00:00:00Z',
      },
    ];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method ?? 'GET';
      if (url === '/api/v1/overview') {
        return jsonResponse({ ...SAMPLE_OVERVIEW, settings: initialSettings });
      }
      if (url === '/api/v1/system/settings' && method === 'GET') {
        return jsonResponse(initialSettings);
      }
      if (url === '/api/v1/system/settings' && method === 'PATCH') {
        const body = JSON.parse(String(init?.body ?? '{}')) as Record<string, unknown>;
        patchSettingsBodies.push(body);
        return jsonResponse({ ...initialSettings, ...body });
      }
      if (url === '/api/v1/backup/targets' && method === 'GET') {
        return jsonResponse({
          targets,
          summary: {
            targets_total: 2,
            targets_enabled: 2,
            pending: 0,
            uploading: 0,
            succeeded: 0,
            failed: 0,
            uploaded_bytes: 0,
          },
          recent_jobs: [],
        });
      }
      if (url === '/api/v1/cameras' && method === 'POST') {
        const body = JSON.parse(String(init?.body ?? '{}')) as Record<string, unknown>;
        cameraCreateBodies.push(body);
        return jsonResponse({ id: 'cam-ovr', ...body }, 201);
      }
      return jsonResponse({}, 404);
    });

    const user = userEvent.setup({ delay: null });
    const { unmount } = renderWithProviders(<StorageTab />);

    expect(await screen.findByTestId('monitored-disks-card')).toBeInTheDocument();
    expect(screen.getByText('Archive HDD')).toBeInTheDocument();
    expect(screen.getByTestId('storage-policy-card')).toBeInTheDocument();

    const minFreeGibInput = screen.getByLabelText('Minimum Free Disk Space (GiB)');
    await user.clear(minFreeGibInput);
    await user.type(minFreeGibInput, '12');

    const minFreePctInput = screen.getByLabelText('Minimum Free Disk Ratio (%)');
    await user.clear(minFreePctInput);
    await user.type(minFreePctInput, '15');

    const snapIntervalInput = screen.getByLabelText('Event Auto-Screenshot Min Interval (sec)');
    await user.clear(snapIntervalInput);
    await user.type(snapIntervalInput, '30');

    await user.click(screen.getByRole('button', { name: 'Save Policy' }));

    await waitFor(() => {
      expect(patchSettingsBodies).toHaveLength(1);
    });
    expect(patchSettingsBodies[0]).toMatchObject({
      min_free_bytes: 12 * GIB,
      min_free_percent: 15,
      event_snapshot_min_interval_sec: 30,
    });
    unmount();

    // Test per-camera overrides in CameraFormDialog
    const onSaved = vi.fn();
    renderWithProviders(
      <CameraFormDialog open camera={null} onClose={() => undefined} onSaved={onSaved} />,
    );

    await user.click(screen.getByLabelText(/Camera Name/i));
    await user.paste('Cat Room');
    await user.click(screen.getByLabelText(/Main Stream URL/i));
    await user.paste('rtsp://192.0.2.77:554/stream1');

    // Remote backup custom targets (shown inline under Remote Backup Upload when targets exist)
    await user.click(await screen.findByLabelText('Remote Backup Policy'));
    await user.click(screen.getByRole('option', { name: 'Custom Targets' }));
    await user.click(await screen.findByLabelText('Octopus Tape (Octopus)'));

    // Enable AI detection and set inline confidence + cat label
    await user.click(screen.getByLabelText('Local AI Object Detection (YOLO)'));
    const confInput = screen.getByLabelText(/Min Confidence/i);
    await user.clear(confInput);
    await user.paste('0.45');
    await user.click(screen.getByLabelText(/Target Labels/i));
    await user.paste('cat, person');

    // Expand Advanced Settings for storage directory, quota, and event auto-screenshot overrides
    await user.click(screen.getByTestId('camera-advanced-toggle'));
    await user.click(screen.getByLabelText(/Custom Storage Directory/i));
    await user.paste('/mnt/hdd2/owl');
    const quotaInput = screen.getByLabelText(/Max Storage Quota/i);
    await user.clear(quotaInput);
    await user.paste('50');

    await user.click(screen.getByLabelText('Event Auto-Screenshot'));
    await user.click(screen.getByRole('option', { name: 'Always On' }));
    const camInterval = screen.getByLabelText(/Min Screenshot Interval/i);
    await user.clear(camInterval);
    await user.paste('5');

    await user.click(screen.getByRole('button', { name: 'Add Camera' }));

    await waitFor(() => {
      expect(cameraCreateBodies).toHaveLength(1);
    });
    expect(cameraCreateBodies[0]).toMatchObject({
      name: 'Cat Room',
      storage_path: '/mnt/hdd2/owl',
      max_storage_bytes: 50 * GIB,
      backup_mode: 'custom',
      backup_target_ids: ['tgt-octo'],
      event_snapshot_mode: 'on',
      event_snapshot_interval_sec: 5,
      ai_detect_enabled: true,
      ai_min_confidence: 0.45,
      ai_labels: ['cat', 'person'],
    });
  }, 30000);

  it('filters EventsPage by label="cat" and has_snapshot=true, downloads screenshot, and shows RelayUrlsDialog API examples', async () => {
    const requestedUrls: string[] = [];
    const triggeredBodies: Record<string, unknown>[] = [];
    const catEvent: CameraEvent = {
      id: 'evt-cat-99',
      camera_id: 'cam-1',
      camera_name: 'Camera 1',
      type: 'pet',
      source: 'yolo',
      summary: 'Cat jumped onto sofa',
      has_snapshot: true,
      snapshot_url: '/api/v1/events/evt-cat-99/snapshot.jpg',
      detections: [{ label: 'cat', confidence: 0.94, box: [10, 10, 100, 120] }],
      occurred_at: '2026-12-09T11:30:00Z',
    };

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method ?? 'GET';
      requestedUrls.push(url);
      if (url === '/api/v1/cameras') {
        return jsonResponse({ cameras: [makeCamera(1)] });
      }
      if (url === '/api/v1/cameras/cam-1/events' && method === 'POST') {
        triggeredBodies.push(JSON.parse(String(init?.body ?? '{}')) as Record<string, unknown>);
        return jsonResponse(catEvent, 201);
      }
      if (url.startsWith('/api/v1/events')) {
        return jsonResponse({ events: [catEvent], total: 1 });
      }
      return jsonResponse({}, 404);
    });

    const user = userEvent.setup({ delay: null });
    const { unmount } = renderWithProviders(<EventsPage />, { streamToken: 'st_v3_tok' });

    expect(await screen.findByText('Cat 94%')).toBeInTheDocument();

    // Filter by Autocomplete option "cat" and toggle "With Screenshot Only"
    await user.click(screen.getByLabelText('Object Label'));
    await user.click(await screen.findByRole('option', { name: 'cat' }));
    await user.click(screen.getByLabelText('With Screenshot Only'));

    await waitFor(() => {
      expect(
        requestedUrls.some((u) => u.includes('label=cat') && u.includes('has_snapshot=true')),
      ).toBe(true);
    });

    // Trigger manual event screenshot capture
    await user.click(screen.getByRole('button', { name: 'Capture Screenshot' }));
    await waitFor(() => {
      expect(triggeredBodies).toHaveLength(1);
    });
    expect(triggeredBodies[0]?.capture_snapshot).toBe(true);

    // Verify screenshot download link on event card
    const downloadBtn = screen.getByRole('link', { name: 'Download Screenshot' });
    expect(downloadBtn).toHaveAttribute(
      'href',
      '/api/v1/events/evt-cat-99/snapshot.jpg?token=st_v3_tok',
    );
    unmount();

    // Verify graceful GPU unavailable state in SystemTelemetryBar
    const { unmount: unmountBar } = renderWithProviders(
      <SystemTelemetryBar
        telemetry={{
          ...SAMPLE_OVERVIEW.telemetry!,
          gpu: { available: false, usage_percent: 0 },
        }}
      />,
    );
    expect(screen.getByTestId('telemetry-gpu-card')).toHaveTextContent('N/A');
    expect(screen.getByTestId('telemetry-gpu-card')).toHaveTextContent('Not detected');
    unmountBar();

    // Verify RelayUrlsDialog authenticated URLs (?token, HTTP Basic Auth, RTSP api:<API_KEY>, CLI)
    renderWithProviders(
      <RelayUrlsDialog
        camera={makeCamera(1)}
        rtspEnabled
        rtspListenAddr=":8554"
        onClose={() => undefined}
      />,
    );
    expect(screen.getByText('API Key Integration Examples')).toBeInTheDocument();
    expect(screen.queryByText(/^rtsp:\/\/[^@]+:8554\/camera-1\/main$/)).not.toBeInTheDocument();
    expect(screen.getByText(/rtsp:\/\/api:<API_KEY>@.*:8554\/camera-1\/main/)).toBeInTheDocument();
    expect(
      screen.getByText(/\/api\/v1\/cameras\/camera-1\/streams\/main\/live\.mp4\?token=<API_KEY>/),
    ).toBeInTheDocument();
    expect(
      screen.getByText(/\/api\/v1\/cameras\/camera-1\/snapshot\.jpg\?token=<API_KEY>/),
    ).toBeInTheDocument();
    expect(
      screen.getByText(/https?:\/\/api:<API_KEY>@.*\/api\/v1\/cameras\/camera-1\/snapshot\.jpg$/),
    ).toBeInTheDocument();
    expect(
      screen.getByText(
        /curl -H "X-API-Key: <API_KEY>" ".*\/api\/v1\/cameras\/camera-1\/snapshot\.jpg"/,
      ),
    ).toBeInTheDocument();
    expect(
      screen.getByText(/\/api\/v1\/events\?camera_id=camera-1&has_snapshot=true/),
    ).toBeInTheDocument();
  });

  it('prevents self-seek stutter on timeupdate, advances cleanly across back-to-back segments, and preserves 2x2 continuity', async () => {
    const user = renderRecordingPlayer(
      [playerSegment(1, 'rec-c1-1'), playerSegment(1, 'rec-c1-2', 15)],
      [{ ...playerSegment(2, 'rec-c2-short', 0, 180), trigger: 'event' }],
    );
    const tile1 = await screen.findByTestId('sync-player-tile-cam-1');
    const video1 = tile1.querySelector('video')!;
    loadVideo(video1, 900);
    expect(video1.getAttribute('src')).toContain('/api/v1/recordings/rec-c1-1/stream');

    // Track programmatic currentTime assignments during normal playback timeupdate ticks
    let curTime = 0;
    const currentTimeWrites: number[] = [];
    Object.defineProperty(video1, 'currentTime', {
      configurable: true,
      get: () => curTime,
      set: (val: number) => {
        curTime = val;
        currentTimeWrites.push(val);
      },
    });

    curTime = 1.35;
    fireEvent.timeUpdate(video1);
    curTime = 2.75;
    fireEvent.timeUpdate(video1);
    expect(currentTimeWrites).toHaveLength(0);
    expect(screen.getByTestId('timeline-playhead-badge')).toHaveTextContent('08:00:02');

    // A slightly faster secondary camera must not seek or pause the primary.
    await user.click(screen.getByRole('button', { name: 'Sync (2×2)' }));
    await user.click(screen.getByRole('button', { name: 'Camera 2' }));
    const tile2 = await screen.findByTestId('sync-player-tile-cam-2');
    const video2 = tile2.querySelector('video')!;
    expect(video2.getAttribute('src')).toContain('/api/v1/recordings/rec-c2-short/stream');

    loadVideo(video2, 180);
    const autoNext = screen.getByLabelText('Auto-next');
    await user.click(autoNext);
    curTime = 179.9;
    fireEvent.timeUpdate(video1);
    currentTimeWrites.length = 0;
    finishVideo(video2);
    expect(tile1.querySelector('video')).toBe(video1);
    expect(currentTimeWrites).toEqual([]);
    curTime = 180.1;
    fireEvent.timeUpdate(video1);
    expect(tile2).toHaveTextContent('No recording at 08:03:00');
    expect(screen.getByRole('button', { name: 'Pause playback' })).toBeEnabled();

    await user.click(autoNext);
    finishVideo(video1);
    expect(tile1.querySelector('video')?.src).toContain('/recordings/rec-c1-2/stream');
    expect(screen.getByTestId('timeline-playhead-badge')).toHaveTextContent('08:15:00');
  });

  it.each(['primary', 'peer'])(
    'keeps both tiles across a cut when the %s drains first',
    async (firstToEnd) => {
      const current = playerSegment(1, 'first', 0, 60);
      const next: RecordingSegment = {
        ...playerSegment(1, 'next', 1),
        status: 'recording',
        ended_at: null,
      };
      next.started_at = new Date(Date.parse(next.started_at) + 12).toISOString();
      current.ended_at = next.started_at;
      const peerClip = playerSegment(2, 'peer', 0, 60.005);
      const growing: RecordingSegment = {
        ...playerSegment(2, 'peer-next', 1, 0),
        started_at: new Date(Date.parse(next.started_at) + 5).toISOString(),
        status: 'recording',
        ended_at: null,
      };
      peerClip.ended_at = growing.started_at;
      const user = renderRecordingPlayer([current, next], [peerClip, growing]);
      const first = await screen.findByTestId('sync-player-tile-cam-1');
      await user.click(screen.getByRole('button', { name: 'Add Camera 2 to 2×2 sync' }));
      const primary = first.querySelector('video')!;
      const peer = screen.getByTestId('sync-player-tile-cam-2').querySelector('video')!;
      loadVideo(primary, 60);
      loadVideo(peer, 60.005);
      primary.currentTime = 59.96;
      fireEvent.timeUpdate(primary);
      const [firstVideo, lastVideo] = firstToEnd === 'primary' ? [primary, peer] : [peer, primary];
      finishVideo(firstVideo);
      expect(firstVideo).toBeInTheDocument();
      finishVideo(lastVideo);
      expect(peer).toBeInTheDocument();
      const successor = first.querySelector('video')!;
      expect(successor.src).toContain('/recordings/next/stream');
      successor.currentTime = 0.2;
      fireEvent.timeUpdate(successor);
      expect(peer).not.toBeInTheDocument();
      expect(screen.getByTestId('sync-player-tile-cam-2')).toHaveTextContent('Recording');
      expect(screen.getByRole('button', { name: 'Pause playback' })).toBeEnabled();
    },
  );

  function stubRecordingMse() {
    onTestFinished(() => {
      vi.unstubAllGlobals();
    });
    vi.stubGlobal('MediaSource', class extends EventTarget {});
    vi.stubGlobal(
      'URL',
      class extends URL {
        static readonly createObjectURL = () => 'blob:recording';
        static readonly revokeObjectURL = vi.fn();
      },
    );
  }

  it('retries native playback if the browser rejects MSE startup', async () => {
    stubRecordingMse();
    const play = vi.mocked(HTMLMediaElement.prototype.play);
    play.mockRejectedValueOnce(new DOMException('Decode error', 'NotSupportedError'));
    renderRecordingPlayer();
    const tile = await screen.findByTestId('sync-player-tile-cam-1');
    await waitFor(() =>
      expect(tile.querySelector('video')?.src).toContain('/recordings/rec-c1-1/stream'),
    );
    expect(play).toHaveBeenCalledTimes(2);
  });

  it.each(['native', 'MSE'])(
    'hands the clock to a surviving camera when the %s file is shorter than its metadata',
    async (mode) => {
      if (mode === 'MSE') stubRecordingMse();
      const user = renderRecordingPlayer(
        [playerSegment(1, 'short'), playerSegment(1, 'after-gap', 20)],
        [playerSegment(2, 'continuing', -1)],
      );
      const first = await screen.findByTestId('sync-player-tile-cam-1');
      await user.click(screen.getByRole('button', { name: 'Add Camera 2 to 2×2 sync' }));
      const second = await screen.findByTestId('sync-player-tile-cam-2');
      const primary = first.querySelector('video')!;
      const peer = second.querySelector('video')!;
      if (mode === 'MSE') {
        loadVideo(primary, 900);
        Object.defineProperty(primary, 'duration', { configurable: true, value: 120 });
        fireEvent.durationChange(primary);
      } else {
        loadVideo(primary, 120);
      }
      loadVideo(peer, 900);

      // Camera 2 started one minute earlier, so its media clock is already at 03:00.
      peer.currentTime = 180;
      primary.currentTime = 119.9;
      fireEvent.timeUpdate(primary);
      finishVideo(primary);
      expect(second.querySelector('video')).toBe(peer);
      expect(peer.currentTime).toBe(180);
      peer.currentTime = 181.25;
      fireEvent.timeUpdate(peer);
      expect(first).toHaveTextContent('No recording at 08:02:01');
      expect(screen.getByTestId('timeline-playhead-badge')).toHaveTextContent('08:02:01');
      expect(screen.getByRole('button', { name: 'Pause playback' })).toBeEnabled();

      // Once all cameras are out of footage, skip the gap from 08:14 to 08:20.
      finishVideo(peer);
      expect(first.querySelector('video')?.src).toContain(
        mode === 'MSE' ? 'blob:recording' : '/recordings/after-gap/stream',
      );
      expect(second).toHaveTextContent('No recording at 08:20:00');
      expect(screen.getByTestId('timeline-playhead-badge')).toHaveTextContent('08:20:00');
    },
  );

  it('stops at the actual duration with auto-next disabled until the shared control resumes', async () => {
    const user = renderRecordingPlayer([
      { ...playerSegment(1, 'short'), duration_ms: 180_000 },
      playerSegment(1, 'next', 3),
    ]);
    const tile = await screen.findByTestId('sync-player-tile-cam-1');
    const video = tile.querySelector('video')!;
    loadVideo(video, 180);
    await user.click(screen.getByLabelText('Auto-next'));
    video.currentTime = 179.99;
    fireEvent.timeUpdate(video);
    finishVideo(video);
    expect(tile.querySelector('video')).toBe(video);
    expect(video.currentTime).toBeCloseTo(180, 2);
    const resume = screen.getByRole('button', { name: 'Resume playback' });
    await user.click(resume);
    expect(tile.querySelector('video')?.src).toContain('/recordings/next/stream');
    expect(screen.getByRole('button', { name: 'Pause playback' })).toBeEnabled();
  });

  it('sends PTZ stop if InTilePtzOverlay unmounts while a direction button is held', async () => {
    const ptzPayloads: Record<string, unknown>[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/cameras/cam-1/control/ptz' && init?.method === 'POST') {
        ptzPayloads.push(JSON.parse(String(init.body ?? '{}')) as Record<string, unknown>);
        return new Response(null, { status: 204 });
      }
      return jsonResponse({}, 404);
    });

    const { unmount } = renderWithProviders(<InTilePtzOverlay cameraId="cam-1" />);
    const leftBtn = screen.getByRole('button', { name: 'Pan left' });
    fireEvent.pointerDown(leftBtn);
    unmount();

    await waitFor(() => {
      expect(ptzPayloads).toEqual([
        { action: 'move', pan: -0.5, tilt: 0, zoom: 0 },
        { action: 'stop' },
      ]);
    });
  });
});
