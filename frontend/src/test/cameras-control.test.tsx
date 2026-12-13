import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import type { Camera } from '../api/types';
import { CameraControlDrawer } from '../components/CameraControlDrawer';
import { CameraFormDialog } from '../pages/cameras/CameraFormDialog';
import { CamerasPage } from '../pages/CamerasPage';
import { jsonResponse, renderWithProviders } from './testUtils';

const SAMPLE_CAMERA: Camera = {
  id: 'cam-1',
  name: 'Living Room',
  slug: 'living-room',
  protocol: 'tapo',
  mode: 'continuous',
  host: '127.0.0.1',
  onvif_port: 2020,
  tapo_port: 443,
  main_stream_url: 'rtsp://127.0.0.1:554/stream1',
  sub_stream_url: 'rtsp://127.0.0.1:554/stream2',
  snapshot_url: '',
  rtsp_transport: 'tcp',
  username: 'camuser',
  onvif_profile_main: 'profile_1',
  onvif_profile_sub: 'profile_2',
  retention_days: 7,
  capabilities: {
    ptz: true,
    presets: true,
    privacy_mode: true,
    led_control: true,
    night_vision: true,
    reboot: true,
    motion_events: true,
  },
  device_info: {
    manufacturer: 'TP-Link',
    model: 'Tapo C210',
    firmware_version: '1.3.0',
    serial_number: 'SN123',
  },
  runtime: {
    state: 'recording',
    video_codec: 'h264',
    audio_codec: 'aac',
    mime_codec: 'video/mp4; codecs="avc1.640028"',
    last_error: '',
    width: 1920,
    height: 1080,
    fps: 15,
    viewers: 1,
    bitrate_bps: 1_500_000,
    privacy_active: false,
  },
  created_at: '2026-12-01T00:00:00Z',
  updated_at: '2026-12-01T00:00:00Z',
};

function renderCamerasPage() {
  return renderWithProviders(<CamerasPage />, { streamToken: 'tok-1' });
}

describe('cameras management, probe, and control UI', () => {
  it('probes a Tapo camera and auto-fills stream URLs before creating it', async () => {
    const calls: string[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method ?? 'GET';
      calls.push(`${method} ${url}`);

      if (url === '/api/v1/cameras' && method === 'GET') {
        return jsonResponse({ cameras: [SAMPLE_CAMERA] });
      }
      if (url === '/api/v1/overview') {
        return jsonResponse({
          cameras: { total: 1, online: 1, recording: 1, offline: 0 },
          recordings: { segment_count: 2, total_bytes: 1024, segment_duration_minutes: 15 },
          events_24h: 0,
          storage: {
            recordings_dir: '/data/rec',
            used_bytes: 1024,
            max_bytes: 0,
            disk_free_bytes: 1024 ** 3,
            disk_total_bytes: 2 * 1024 ** 3,
            default_retention_days: 14,
          },
          rtsp_relay: { enabled: true, listen_addr: '0.0.0.0:8554' },
        });
      }
      if (url === '/api/v1/cameras/probe' && method === 'POST') {
        return jsonResponse({
          protocol: 'tapo',
          host: '127.0.0.2',
          main_stream_url: 'rtsp://127.0.0.2:554/stream1',
          sub_stream_url: 'rtsp://127.0.0.2:554/stream2',
          snapshot_url: 'http://127.0.0.2/snapshot.jpg',
          onvif_profile_main: 'p1',
          onvif_profile_sub: 'p2',
          capabilities: SAMPLE_CAMERA.capabilities,
          device_info: {
            manufacturer: 'TP-Link',
            model: 'Tapo C225',
            firmware_version: '1.0',
            serial_number: 'SN2',
          },
          warnings: ['Tapo HTTPS control unavailable: enable Third-Party Compatibility'],
        });
      }
      if (url === '/api/v1/cameras' && method === 'POST') {
        return jsonResponse({ ...SAMPLE_CAMERA, id: 'cam-2', name: 'Porch' }, 201);
      }
      return jsonResponse({}, 404);
    });

    const user = userEvent.setup();
    renderCamerasPage();

    expect(await screen.findByText('Living Room')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Add Camera' }));
    await user.click(screen.getByRole('tab', { name: 'Tapo' }));

    expect(screen.getByLabelText('ONVIF Port')).toHaveValue(2020);
    expect(screen.getByLabelText('Tapo HTTPS Port')).toHaveValue(443);

    await user.type(screen.getByLabelText(/Camera Name/i), 'Porch');
    await user.type(screen.getByLabelText(/Camera Host/i), '127.0.0.2');
    await user.click(screen.getByRole('button', { name: 'Probe & Auto-Fill' }));

    expect(await screen.findByText(/Detected TP-Link Tapo C225/i)).toBeInTheDocument();
    expect(
      screen.getByText(/Tapo HTTPS control unavailable: enable Third-Party Compatibility/i),
    ).toBeInTheDocument();
    expect(screen.getByLabelText(/Main Stream URL/i)).toHaveValue('rtsp://127.0.0.2:554/stream1');
    expect(screen.getByLabelText(/Sub Stream URL/i)).toHaveValue('rtsp://127.0.0.2:554/stream2');

    await user.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => {
      expect(calls).toContain('POST /api/v1/cameras');
    });
  });

  it('sends PTZ, preset, and Tapo privacy commands from the CameraControlDrawer', async () => {
    const requests: { url: string; body?: string }[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method ?? 'GET';
      requests.push({ url: `${method} ${url}`, body: init?.body as string | undefined });

      if (url === '/api/v1/cameras' && method === 'GET') {
        return jsonResponse({ cameras: [SAMPLE_CAMERA] });
      }
      if (url === '/api/v1/overview') {
        return jsonResponse({
          cameras: { total: 1, online: 1, recording: 1, offline: 0 },
          recordings: { segment_count: 0, total_bytes: 0, segment_duration_minutes: 15 },
          events_24h: 0,
          storage: {
            recordings_dir: '/data/rec',
            used_bytes: 0,
            max_bytes: 0,
            disk_free_bytes: 1024 ** 3,
            disk_total_bytes: 2 * 1024 ** 3,
            default_retention_days: 14,
          },
          rtsp_relay: { enabled: true, listen_addr: '0.0.0.0:8554' },
        });
      }
      if (url === '/api/v1/cameras/cam-1/control/presets' && method === 'GET') {
        return jsonResponse({ presets: [{ id: 'p-door', name: 'Doorway' }] });
      }
      if (url.startsWith('/api/v1/cameras/cam-1/control/')) {
        return new Response(null, { status: 204 });
      }
      return jsonResponse({}, 404);
    });

    const user = userEvent.setup();
    renderCamerasPage();

    expect(await screen.findByText('Living Room')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Control' }));

    expect(await screen.findByText('Camera Control — Living Room')).toBeInTheDocument();
    expect(await screen.findByText('Doorway')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Tilt up' }));
    await user.click(screen.getByRole('button', { name: 'Doorway' }));
    await user.click(screen.getByLabelText('Privacy Mode (Lens Mask)'));

    await waitFor(() => {
      expect(requests.some((r) => r.url === 'POST /api/v1/cameras/cam-1/control/ptz')).toBe(true);
      expect(requests.some((r) => r.url === 'POST /api/v1/cameras/cam-1/control/presets')).toBe(
        true,
      );
      expect(requests.some((r) => r.url === 'POST /api/v1/cameras/cam-1/control/privacy')).toBe(
        true,
      );
    });
  });

  it('preserves preset input across camera object refreshes and rolls back failed privacy toggles', async () => {
    let presetFetches = 0;
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method ?? 'GET';
      if (url === '/api/v1/cameras/cam-1/control/presets' && method === 'GET') {
        presetFetches += 1;
        return jsonResponse({ presets: [] });
      }
      if (url === '/api/v1/cameras/cam-1/control/privacy' && method === 'POST') {
        return jsonResponse({ error: { code: 'upstream', message: 'Tapo offline' } }, 502);
      }
      return jsonResponse({}, 404);
    });

    const user = userEvent.setup();
    const { rerender } = renderWithProviders(
      <CameraControlDrawer camera={SAMPLE_CAMERA} onClose={() => undefined} />,
      { streamToken: 'tok-1' },
    );
    const presetInput = await screen.findByLabelText('New preset name');
    await user.type(presetInput, 'Sofa');

    // Simulate a 5s poll producing a new Camera object reference for the same camera id.
    rerender(<CameraControlDrawer camera={{ ...SAMPLE_CAMERA }} onClose={() => undefined} />);
    expect(presetInput).toHaveValue('Sofa');
    expect(presetFetches).toBe(1);

    const privacyToggle = screen.getByLabelText('Privacy Mode (Lens Mask)');
    expect(privacyToggle).not.toBeChecked();
    await user.click(privacyToggle);

    expect(await screen.findByText('Tapo offline')).toBeInTheDocument();
    expect(privacyToggle).not.toBeChecked();
  });

  it('sends empty strings on camera edit to clear optional fields', async () => {
    const patches: Record<string, unknown>[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method ?? 'GET';
      if (url === '/api/v1/cameras' && method === 'GET') {
        return jsonResponse({ cameras: [SAMPLE_CAMERA] });
      }
      if (url === '/api/v1/overview') {
        return jsonResponse({
          cameras: { total: 1, online: 1, recording: 1, offline: 0 },
          recordings: { segment_count: 0, total_bytes: 0, segment_duration_minutes: 15 },
          events_24h: 0,
          storage: {
            recordings_dir: '/data/rec',
            used_bytes: 0,
            max_bytes: 0,
            disk_free_bytes: 1024 ** 3,
            disk_total_bytes: 2 * 1024 ** 3,
            default_retention_days: 14,
          },
          rtsp_relay: { enabled: true, listen_addr: '0.0.0.0:8554' },
        });
      }
      if (url === '/api/v1/cameras/cam-1' && method === 'PATCH') {
        patches.push(JSON.parse(String(init?.body ?? '{}')) as Record<string, unknown>);
        return jsonResponse({ ...SAMPLE_CAMERA, sub_stream_url: '' });
      }
      return jsonResponse({}, 404);
    });

    const user = userEvent.setup();
    renderCamerasPage();
    expect(await screen.findByText('Living Room')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Edit' }));
    const subInput = screen.getByLabelText(/Sub Stream URL/i);
    await user.clear(subInput);
    await user.click(screen.getByRole('button', { name: 'Save' }));

    await waitFor(() => {
      expect(patches.length).toBeGreaterThan(0);
    });
    expect(patches[0]?.sub_stream_url).toBe('');
  });

  it('preserves real RTSP URL credentials across repeated probes and save', async () => {
    const rawMainUrl = 'rtsp://camuser:RealSecret123@192.0.2.50:554/stream1';
    const rawSubUrl = 'rtsp://camuser:RealSecret123@192.0.2.50:554/stream2';
    const probeBodies: Record<string, unknown>[] = [];
    const createBodies: Record<string, unknown>[] = [];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method ?? 'GET';
      if (url === '/api/v1/cameras/probe' && method === 'POST') {
        probeBodies.push(JSON.parse(String(init?.body ?? '{}')) as Record<string, unknown>);
        return jsonResponse({
          protocol: 'rtsp',
          host: '192.0.2.50',
          main_stream_url: 'rtsp://camuser:xxxxx@192.0.2.50:554/stream1',
          sub_stream_url: 'rtsp://camuser:xxxxx@192.0.2.50:554/stream2',
          snapshot_url: '',
          capabilities: {
            ptz: false,
            presets: false,
            privacy_mode: false,
            led_control: false,
            night_vision: false,
            reboot: false,
            motion_events: false,
          },
          device_info: {
            manufacturer: '',
            model: '',
            firmware_version: '',
            serial_number: '',
          },
          main_stream_info: {
            video_codec: 'H264',
            width: 1920,
            height: 1080,
            fps: 25,
            bitrate_bps: 2_000_000,
          },
        });
      }
      if (url === '/api/v1/cameras' && method === 'POST') {
        const body = JSON.parse(String(init?.body ?? '{}')) as Record<string, unknown>;
        createBodies.push(body);
        return jsonResponse({ ...SAMPLE_CAMERA, id: 'cam-rtsp-new', name: 'Garage' }, 201);
      }
      return jsonResponse({}, 404);
    });

    const user = userEvent.setup({ delay: null });
    renderWithProviders(
      <CameraFormDialog open camera={null} onClose={() => undefined} onSaved={() => undefined} />,
    );

    await user.type(screen.getByLabelText(/Camera Name/i), 'Garage');
    const mainInput = screen.getByLabelText(/Main Stream URL/i);
    const subInput = screen.getByLabelText(/Sub Stream URL/i);
    await user.type(mainInput, rawMainUrl);
    await user.type(subInput, rawSubUrl);

    const probeBtn = screen.getByRole('button', { name: 'Probe Stream Format' });
    await user.click(probeBtn);
    await waitFor(() => {
      expect(probeBodies).toHaveLength(1);
    });
    expect(mainInput).toHaveValue(rawMainUrl);
    expect(subInput).toHaveValue(rawSubUrl);

    await user.click(probeBtn);
    await waitFor(() => {
      expect(probeBodies).toHaveLength(2);
    });
    expect(probeBodies[1]?.main_stream_url).toBe(rawMainUrl);
    expect(probeBodies[1]?.sub_stream_url).toBe(rawSubUrl);
    expect(mainInput).toHaveValue(rawMainUrl);

    await user.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => {
      expect(createBodies).toHaveLength(1);
    });
    expect(createBodies[0]?.main_stream_url).toBe(rawMainUrl);
    expect(createBodies[0]?.sub_stream_url).toBe(rawSubUrl);
  });

  it('strips masked xxxxx credentials on ONVIF probe and preserves unmasked manual URL passwords', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/cameras/probe' && init?.method === 'POST') {
        return jsonResponse({
          protocol: 'onvif',
          host: '192.0.2.51',
          main_stream_url: 'rtsp://onvifuser:xxxxx@192.0.2.51:554/stream1',
          sub_stream_url: 'rtsp://onvifuser:xxxxx@192.0.2.51:554/stream2',
          snapshot_url: 'https://onvifuser:xxxxx@192.0.2.51/snap.jpg',
          capabilities: SAMPLE_CAMERA.capabilities,
          device_info: {
            manufacturer: 'TestCam',
            model: 'ONVIF-1',
            firmware_version: '1.0',
            serial_number: 'SN51',
          },
        });
      }
      return jsonResponse({}, 404);
    });

    const user = userEvent.setup({ delay: null });
    renderWithProviders(
      <CameraFormDialog open camera={null} onClose={() => undefined} onSaved={() => undefined} />,
    );

    await user.click(screen.getByRole('tab', { name: 'ONVIF' }));
    await user.type(screen.getByLabelText(/Camera Host/i), '192.0.2.51');
    await user.type(screen.getByLabelText(/Camera Account Username/i), 'onvifuser');
    await user.type(
      screen.getByLabelText(/Sub Stream URL/i),
      'rtsp://onvifuser:KeepMe99@192.0.2.51:554/stream2',
    );

    await user.click(screen.getByRole('button', { name: 'Probe & Auto-Fill' }));

    expect(await screen.findByText(/Detected TestCam ONVIF-1/i)).toBeInTheDocument();
    expect(screen.getByLabelText(/Main Stream URL/i)).toHaveValue('rtsp://192.0.2.51:554/stream1');
    expect(screen.getByLabelText(/Sub Stream URL/i)).toHaveValue(
      'rtsp://onvifuser:KeepMe99@192.0.2.51:554/stream2',
    );
    expect(screen.getByLabelText(/Snapshot JPEG URL/i)).toHaveValue('https://192.0.2.51/snap.jpg');
  });
});
