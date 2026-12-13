import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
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
        expect(header).toHaveStyle({ backgroundColor: tone.main });
        expect(backendBadge).toHaveStyle({ color: mode === 'dark' ? tone.main : tone.dark });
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

  it('supports 2x2 multi-camera synchronized playback, timeline drag-scrubbing, and 0.5x-8x speed sync', async () => {
    const today = '2026-12-09';
    const dayStart = new Date(2026, 11, 9, 0, 0, 0, 0).getTime();
    const cam1Start = new Date(dayStart + 8 * 3600_000).toISOString();
    const cam1End = new Date(dayStart + 8 * 3600_000 + 900_000).toISOString();
    const cam2Start = new Date(dayStart + 8 * 3600_000).toISOString();
    const cam2End = new Date(dayStart + 8 * 3600_000 + 900_000).toISOString();

    const recsByCam: Record<string, RecordingSegment[]> = {
      'cam-1': [
        {
          id: 'rec-c1-1',
          camera_id: 'cam-1',
          camera_name: 'Camera 1',
          path: 'cam-1/080000.mp4',
          trigger: 'continuous',
          status: 'completed',
          video_codec: 'h264',
          audio_codec: 'aac',
          width: 1920,
          height: 1080,
          started_at: cam1Start,
          ended_at: cam1End,
          duration_ms: 900_000,
          size_bytes: 30_000_000,
          created_at: cam1Start,
        },
      ],
      'cam-2': [
        {
          id: 'rec-c2-1',
          camera_id: 'cam-2',
          camera_name: 'Camera 2',
          path: 'cam-2/080000.mp4',
          trigger: 'continuous',
          status: 'completed',
          video_codec: 'h264',
          audio_codec: 'aac',
          width: 1920,
          height: 1080,
          started_at: cam2Start,
          ended_at: cam2End,
          duration_ms: 900_000,
          size_bytes: 28_000_000,
          created_at: cam2Start,
        },
      ],
    };

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/cameras') {
        return jsonResponse({ cameras: [makeCamera(1), makeCamera(2)] });
      }
      if (url.startsWith('/api/v1/recordings')) {
        const parsed = new URL(url, 'http://localhost');
        const cid = parsed.searchParams.get('camera_id') ?? '';
        const list = recsByCam[cid] ?? [];
        return jsonResponse({ recordings: list, total: list.length });
      }
      if (url.startsWith('/api/v1/events')) {
        return jsonResponse({ events: [], total: 0 });
      }
      return jsonResponse({}, 404);
    });

    const user = userEvent.setup({ delay: null });
    renderWithProviders(<RecordingsPage />, `/recordings?camera_id=cam-1&date=${today}`);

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
    fireEvent(bar, makePointer('pointerdown', 500));
    fireEvent(bar, makePointer('pointermove', 500));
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

    // Storage directory & quota overrides
    await user.click(screen.getByLabelText(/Custom Storage Directory/i));
    await user.paste('/mnt/hdd2/owl');
    const quotaInput = screen.getByLabelText(/Max Storage Quota/i);
    await user.clear(quotaInput);
    await user.paste('50');

    // Remote backup custom targets
    await user.click(screen.getByLabelText('Remote Backup Policy'));
    await user.click(screen.getByRole('option', { name: 'Custom Targets' }));
    await user.click(await screen.findByLabelText('Octopus Tape (Octopus)'));

    // Event auto-screenshot mode & interval
    await user.click(screen.getByLabelText('Event Auto-Screenshot'));
    await user.click(screen.getByRole('option', { name: 'Always On' }));
    const camInterval = screen.getByLabelText(/Min Screenshot Interval/i);
    await user.clear(camInterval);
    await user.paste('5');

    // Enable AI detection and set confidence + cat label
    await user.click(screen.getByLabelText('Local AI Object Detection (YOLO)'));
    const confInput = screen.getByLabelText(/Min Confidence/i);
    await user.clear(confInput);
    await user.paste('0.45');
    await user.click(screen.getByLabelText(/Target Labels/i));
    await user.paste('cat, person');

    await user.click(screen.getByRole('button', { name: 'Save' }));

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

    // Verify RelayUrlsDialog API Key examples
    renderWithProviders(
      <RelayUrlsDialog
        camera={makeCamera(1)}
        rtspEnabled
        rtspListenAddr=":8554"
        onClose={() => undefined}
      />,
    );
    expect(screen.getByText('API Key Integration Examples')).toBeInTheDocument();
    expect(screen.getByText(/rtsp:\/\/api:<API_KEY>@.*:8554\/camera-1\/main/)).toBeInTheDocument();
    expect(screen.getByText(/\/api\/v1\/cameras\/camera-1\/snapshot\.jpg/)).toBeInTheDocument();
    expect(
      screen.getByText(/\/api\/v1\/events\?camera_id=camera-1&has_snapshot=true/),
    ).toBeInTheDocument();
  });

  it('prevents self-seek stutter on timeupdate, advances cleanly across back-to-back segments, and preserves 2x2 continuity', async () => {
    const today = '2026-12-09';
    const dayStart = new Date(2026, 11, 9, 0, 0, 0, 0).getTime();
    const t0 = new Date(dayStart + 8 * 3600_000).toISOString();
    const t3m = new Date(dayStart + 8 * 3600_000 + 180_000).toISOString();
    const t15m = new Date(dayStart + 8 * 3600_000 + 900_000).toISOString();
    const t30m = new Date(dayStart + 8 * 3600_000 + 1800_000).toISOString();

    const recsByCam: Record<string, RecordingSegment[]> = {
      'cam-1': [
        {
          id: 'rec-c1-1',
          camera_id: 'cam-1',
          camera_name: 'Camera 1',
          path: 'cam-1/080000.mp4',
          trigger: 'continuous',
          status: 'completed',
          video_codec: 'h264',
          audio_codec: 'aac',
          width: 1920,
          height: 1080,
          started_at: t0,
          ended_at: t15m,
          duration_ms: 900_000,
          size_bytes: 30_000_000,
          created_at: t0,
        },
        {
          id: 'rec-c1-2',
          camera_id: 'cam-1',
          camera_name: 'Camera 1',
          path: 'cam-1/081500.mp4',
          trigger: 'continuous',
          status: 'completed',
          video_codec: 'h264',
          audio_codec: 'aac',
          width: 1920,
          height: 1080,
          started_at: t15m,
          ended_at: t30m,
          duration_ms: 900_000,
          size_bytes: 30_000_000,
          created_at: t15m,
        },
      ],
      'cam-2': [
        {
          id: 'rec-c2-short',
          camera_id: 'cam-2',
          camera_name: 'Camera 2',
          path: 'cam-2/080000.mp4',
          trigger: 'event',
          status: 'completed',
          video_codec: 'h264',
          audio_codec: 'aac',
          width: 1920,
          height: 1080,
          started_at: t0,
          ended_at: t3m,
          duration_ms: 180_000,
          size_bytes: 6_000_000,
          created_at: t0,
        },
      ],
    };

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/cameras') {
        return jsonResponse({ cameras: [makeCamera(1), makeCamera(2)] });
      }
      if (url.startsWith('/api/v1/recordings')) {
        const parsed = new URL(url, 'http://localhost');
        const cid = parsed.searchParams.get('camera_id') ?? '';
        const list = recsByCam[cid] ?? [];
        return jsonResponse({ recordings: list, total: list.length });
      }
      if (url.startsWith('/api/v1/events')) {
        return jsonResponse({ events: [], total: 0 });
      }
      return jsonResponse({}, 404);
    });

    const user = userEvent.setup({ delay: null });
    renderWithProviders(
      <RecordingsPage />,
      `/recordings?camera_id=cam-1&date=${today}&at=${encodeURIComponent(t0)}`,
    );

    const tile1 = await screen.findByTestId('sync-player-tile-cam-1');
    const video1 = tile1.querySelector('video')!;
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

    // Add Camera 2 (short 3-minute event clip); ending Camera 2 at 08:03 must NOT yank Camera 1
    await user.click(screen.getByRole('button', { name: 'Sync (2×2)' }));
    await user.click(screen.getByRole('button', { name: 'Camera 2' }));
    const tile2 = await screen.findByTestId('sync-player-tile-cam-2');
    const video2 = tile2.querySelector('video')!;
    expect(video2.getAttribute('src')).toContain('/api/v1/recordings/rec-c2-short/stream');

    fireEvent.ended(video2);
    await waitFor(() => {
      expect(within(tile2).getByText('No recording at 08:03:00')).toBeInTheDocument();
    });
    expect(
      screen.getByTestId('sync-player-tile-cam-1').querySelector('video')?.getAttribute('src'),
    ).toContain('/api/v1/recordings/rec-c1-1/stream');

    // Back-to-back segment transition: ending rec-c1-1 (ended_at === rec-c1-2.started_at) advances to rec-c1-2
    fireEvent.ended(screen.getByTestId('sync-player-tile-cam-1').querySelector('video')!);
    await waitFor(() => {
      expect(
        screen.getByTestId('sync-player-tile-cam-1').querySelector('video')?.getAttribute('src'),
      ).toContain('/api/v1/recordings/rec-c1-2/stream');
    });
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
