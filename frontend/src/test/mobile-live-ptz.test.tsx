import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { Camera, SystemTelemetry } from '../api/types';
import { CameraControlDrawer } from '../components/CameraControlDrawer';
import { PinchZoomSurface } from '../components/common/PinchZoomSurface';
import { LiveCameraTile } from '../components/LiveCameraTile';
import { LiveStreamPlayer } from '../components/LiveStreamPlayer';
import { SystemTelemetryBar } from '../components/SystemTelemetryBar';
import { LiveWallPage } from '../pages/LiveWallPage';
import { mockLiveSockets } from './liveSockets';
import { jsonResponse, renderWithProviders } from './testUtils';

function mockMobileMatchMedia(mobile: boolean) {
  Object.defineProperty(window, 'matchMedia', {
    writable: true,
    configurable: true,
    value: (query: string) => ({
      matches: mobile && query.includes('max-width'),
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
    protocol: 'onvif',
    mode: 'continuous',
    host: `192.0.2.${20 + idx}`,
    onvif_port: 2020,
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
      motion_events: false,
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
      bitrate_bps: 1_800_000,
      privacy_active: false,
    },
    created_at: '2026-12-10T00:00:00Z',
    updated_at: '2026-12-10T00:00:00Z',
    ...overrides,
  };
}

const SAMPLE_TELEMETRY: SystemTelemetry = {
  cpu: { usage_percent: 34, cores: 8, model: 'Intel Core i5' },
  gpu: {
    available: true,
    usage_percent: 43,
    name: 'Intel UHD',
    driver: 'i915',
  },
  memory: {
    used_bytes: 6 * 1024 ** 3,
    available_bytes: 10 * 1024 ** 3,
    total_bytes: 16 * 1024 ** 3,
    usage_percent: 38,
  },
  disk: {
    path: '/var/lib/owl/recordings',
    label: 'NVMe',
    used_bytes: 120 * 1024 ** 3,
    free_bytes: 80 * 1024 ** 3,
    total_bytes: 200 * 1024 ** 3,
    usage_percent: 60,
  },
  disks: [],
  sampled_at: '2026-12-10T12:00:00Z',
};

function makePointerEvent(
  type: string,
  pointerId: number,
  clientX: number,
  clientY: number,
): Event {
  return Object.assign(
    new MouseEvent(type, { bubbles: true, cancelable: true, clientX, clientY }),
    { pointerId, pointerType: 'touch' },
  );
}

describe('commercial NVR live monitor center, controls discovery, and mobile live UX', () => {
  const originalMediaSource = window.MediaSource;
  const originalManagedMediaSource = (window as { ManagedMediaSource?: unknown })
    .ManagedMediaSource;
  const originalCreateObjectURL = URL.createObjectURL;
  const originalRevokeObjectURL = URL.revokeObjectURL;
  const originalWakeLockDescriptor = Object.getOwnPropertyDescriptor(navigator, 'wakeLock');
  const originalVisibilityDescriptor = Object.getOwnPropertyDescriptor(document, 'visibilityState');

  afterEach(() => {
    vi.useRealTimers();
    Object.defineProperty(window, 'MediaSource', {
      configurable: true,
      writable: true,
      value: originalMediaSource,
    });
    Object.defineProperty(window, 'ManagedMediaSource', {
      configurable: true,
      writable: true,
      value: originalManagedMediaSource,
    });
    URL.createObjectURL = originalCreateObjectURL;
    URL.revokeObjectURL = originalRevokeObjectURL;
    if (originalWakeLockDescriptor) {
      Object.defineProperty(navigator, 'wakeLock', originalWakeLockDescriptor);
    } else {
      Reflect.deleteProperty(navigator, 'wakeLock');
    }
    if (originalVisibilityDescriptor) {
      Object.defineProperty(document, 'visibilityState', originalVisibilityDescriptor);
    } else {
      Object.defineProperty(document, 'visibilityState', {
        configurable: true,
        get: () => 'visible',
      });
    }
  });

  it('supports Multi-Camera Wall Fullscreen fallback, HUD layout switching, F/Escape shortcuts, 2-col layout, and double-click solo', async () => {
    const cameras = Array.from({ length: 6 }, (_, i) => makeCamera(i + 1));
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/cameras') {
        return jsonResponse({ cameras });
      }
      return jsonResponse({}, 404);
    });

    const user = userEvent.setup({ delay: null });
    renderWithProviders(<LiveWallPage />);

    expect(await screen.findByTestId('live-camera-grid')).toBeInTheDocument();

    // 2-col mobile grid layout shows 2 cameras per page
    await user.click(screen.getByRole('button', { name: '2' }));
    expect(screen.getAllByTestId(/^live-camera-tile-/)).toHaveLength(2);

    // Switch to 4-camera layout and double-click tile 2 to solo, then double-click again to restore
    await user.click(screen.getByRole('button', { name: '4' }));
    expect(screen.getAllByTestId(/^live-camera-tile-/)).toHaveLength(4);

    const tile2Stage = within(screen.getByTestId('live-camera-tile-cam-2')).getByTestId(
      'pinch-zoom-surface',
    );
    fireEvent.doubleClick(tile2Stage);
    expect(screen.getByTestId('live-camera-grid')).toHaveAttribute('data-layout', 'solo');
    expect(screen.getAllByTestId(/^live-camera-tile-/)).toHaveLength(1);

    fireEvent.doubleClick(
      within(screen.getByTestId('live-camera-tile-cam-2')).getByTestId('pinch-zoom-surface'),
    );
    expect(screen.getByTestId('live-camera-grid')).toHaveAttribute('data-layout', '4');
    expect(screen.getAllByTestId(/^live-camera-tile-/)).toHaveLength(4);

    // Typing 'f' inside filter input does NOT trigger Wall Fullscreen
    const filterInput = screen.getByLabelText('Filter cameras');
    await user.type(filterInput, 'f');
    expect(screen.getByTestId('live-wall-stage')).toHaveAttribute('data-wall-fullscreen', 'false');
    await user.clear(filterInput);
    await user.tab();

    // Click Monitor Fullscreen (jsdom lacks requestFullscreen -> activates iOS/PWA fixed fallback)
    await user.click(screen.getByRole('button', { name: 'Monitor Fullscreen' }));
    expect(screen.getByTestId('live-wall-stage')).toHaveAttribute('data-wall-fullscreen', 'true');
    const hud = screen.getByTestId('wall-fullscreen-hud');
    expect(hud).toHaveAttribute('data-visible', 'true');
    expect(within(hud).getByTestId('wall-fullscreen-clock')).toBeInTheDocument();

    // Live switch layout to 8 (1+7) while staying in Wall Fullscreen
    await user.click(within(hud).getByRole('button', { name: '8' }));
    expect(screen.getByTestId('live-camera-grid')).toHaveAttribute('data-layout', '8');
    expect(screen.getByTestId('live-wall-stage')).toHaveAttribute('data-wall-fullscreen', 'true');

    // Escape exits Wall Fullscreen
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.getByTestId('live-wall-stage')).toHaveAttribute('data-wall-fullscreen', 'false');

    // Pressing F enters Wall Fullscreen again, and Exit Fullscreen button exits
    fireEvent.keyDown(window, { key: 'f' });
    expect(screen.getByTestId('live-wall-stage')).toHaveAttribute('data-wall-fullscreen', 'true');
    await user.click(screen.getByRole('button', { name: 'Exit Fullscreen' }));
    expect(screen.getByTestId('live-wall-stage')).toHaveAttribute('data-wall-fullscreen', 'false');
  });

  it('always shows Control button, probes capabilities in 1 click for ONVIF/Tapo, shows RTSP tip, and uses hold PTZ + mobile bottom sheet', async () => {
    const requests: { method: string; url: string; body?: Record<string, unknown> }[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method ?? 'GET';
      const body = init?.body
        ? (JSON.parse(String(init.body)) as Record<string, unknown>)
        : undefined;
      requests.push({ method, url, body });

      if (url === '/api/v1/cameras/probe' && method === 'POST') {
        return jsonResponse({
          protocol: 'onvif',
          host: '192.0.2.21',
          main_stream_url: 'rtsp://192.0.2.21:554/stream1',
          sub_stream_url: 'rtsp://192.0.2.21:554/stream2',
          snapshot_url: '',
          capabilities: {
            ptz: true,
            presets: true,
            privacy_mode: false,
            led_control: false,
            night_vision: false,
            reboot: false,
            motion_events: true,
          },
          device_info: {
            manufacturer: 'Tapo',
            model: 'C225',
            firmware_version: '1.2',
            serial_number: 'SN-1',
          },
        });
      }
      if (url === '/api/v1/cameras/cam-1' && method === 'PATCH') {
        return jsonResponse(
          makeCamera(1, { capabilities: { ...makeCamera(1).capabilities, ptz: true } }),
        );
      }
      if (url === '/api/v1/cameras/cam-ptz/control/ptz' && method === 'POST') {
        return new Response(null, { status: 204 });
      }
      return jsonResponse({}, 404);
    });

    const user = userEvent.setup({ delay: null });

    // 1. LiveCameraTile always displays Control button even when all capabilities are false
    const onOpenControl = vi.fn();
    const noCapCam = makeCamera(1);
    const { unmount: unmountTile } = renderWithProviders(
      <LiveCameraTile
        camera={noCapCam}
        streamToken="tok-1"
        isAdmin
        onOpenControl={onOpenControl}
      />,
    );
    const controlBtn = screen.getByRole('button', { name: 'Control' });
    expect(screen.getByTestId('live-recording-indicator')).toHaveAttribute(
      'aria-label',
      'Recording',
    );
    expect(screen.queryByText('RECORDING')).not.toBeInTheDocument();
    expect(getComputedStyle(screen.getByText('ONVIF').parentElement!).whiteSpace).toBe('nowrap');
    await user.click(controlBtn);
    expect(onOpenControl).toHaveBeenCalledWith(noCapCam);
    unmountTile();

    // 2. CameraControlDrawer 1-click Probe Control Capabilities on ONVIF camera
    const onChanged = vi.fn();
    const { unmount: unmountProbe } = renderWithProviders(
      <CameraControlDrawer camera={noCapCam} onClose={() => undefined} onChanged={onChanged} />,
    );
    await user.click(screen.getByRole('button', { name: 'Probe Control Capabilities' }));
    await waitFor(() => {
      expect(requests.some((r) => r.method === 'POST' && r.url === '/api/v1/cameras/probe')).toBe(
        true,
      );
      expect(requests.some((r) => r.method === 'PATCH' && r.url === '/api/v1/cameras/cam-1')).toBe(
        true,
      );
      expect(onChanged).toHaveBeenCalledTimes(1);
    });
    unmountProbe();

    // 3. Pure RTSP camera shows clear tip + Open Camera Settings button
    const onEditCamera = vi.fn();
    const rtspCam = makeCamera(2, { protocol: 'rtsp' });
    const { unmount: unmountRtsp } = renderWithProviders(
      <CameraControlDrawer
        camera={rtspCam}
        onClose={() => undefined}
        onEditCamera={onEditCamera}
      />,
    );
    expect(screen.getByText(/Pure RTSP streams carry media only/i)).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Open Camera Settings' }));
    expect(onEditCamera).toHaveBeenCalledWith(rtspCam);
    unmountRtsp();

    // 4. Mobile split-screen anchor="bottom" drawer with smooth press-and-hold PTZ
    mockMobileMatchMedia(true);
    const ptzCam = makeCamera(3, {
      id: 'cam-ptz',
      capabilities: { ...makeCamera(3).capabilities, ptz: true },
    });
    renderWithProviders(<CameraControlDrawer camera={ptzCam} onClose={() => undefined} />);
    expect(screen.getByTestId('camera-control-drawer')).toHaveAttribute('data-anchor', 'bottom');

    const rightBtn = screen.getByRole('button', { name: 'Pan right' });
    fireEvent.pointerDown(rightBtn);
    fireEvent.pointerUp(rightBtn);

    await waitFor(() => {
      const ptzCalls = requests
        .filter((r) => r.url === '/api/v1/cameras/cam-ptz/control/ptz')
        .map((r) => r.body);
      expect(ptzCalls).toEqual([
        { action: 'move', pan: 0.5, tilt: 0, zoom: 0 },
        { action: 'stop' },
      ]);
    });
  });

  it('uses iOS 17.1+ ManagedMediaSource and sets disableRemotePlayback before assigning video.src', async () => {
    let remotePlaybackDisabledAtAttach = false;
    const appendBuffer = vi.fn();
    const sockets = mockLiveSockets();
    class FakeManagedMediaSource extends EventTarget {
      static readonly isTypeSupported = vi.fn(() => true);
      addSourceBuffer() {
        return {
          updating: false,
          buffered: { length: 0, start: () => 0, end: () => 0 },
          appendBuffer,
          remove: vi.fn(),
          addEventListener: vi.fn(),
          removeEventListener: vi.fn(),
        } as unknown as SourceBuffer;
      }
    }

    Object.defineProperty(window, 'MediaSource', {
      configurable: true,
      writable: true,
      value: undefined,
    });
    Object.defineProperty(window, 'ManagedMediaSource', {
      configurable: true,
      writable: true,
      value: FakeManagedMediaSource,
    });
    URL.createObjectURL = vi.fn((ms: Blob | MediaSource) => {
      if (ms instanceof FakeManagedMediaSource) {
        queueMicrotask(() => ms.dispatchEvent(new Event('sourceopen')));
      }
      return 'blob:ios-mms';
    });
    URL.revokeObjectURL = vi.fn();

    vi.spyOn(HTMLMediaElement.prototype, 'src', 'set').mockImplementation(function (
      this: HTMLMediaElement,
      src: string,
    ) {
      remotePlaybackDisabledAtAttach = this.disableRemotePlayback;
      this.setAttribute('src', src);
    });

    const modes: string[] = [];
    const { unmount } = renderWithProviders(
      <LiveStreamPlayer
        cameraId="cam-ios"
        cameraName="iOS Cam"
        variant="main"
        streamToken="tok-ios"
        privacyActive={false}
        disabled={false}
        isOnline
        onModeChange={(m) => modes.push(m)}
      />,
    );

    const video = screen.getByLabelText('iOS Cam') as HTMLVideoElement;
    await waitFor(() => expect(sockets).toHaveLength(1));
    expect(video.src).toBe('blob:ios-mms');
    expect(remotePlaybackDisabledAtAttach).toBe(true);
    expect(sockets[0]!.binaryType).toBe('arraybuffer');
    const fragment = new Uint8Array([1, 2, 3]);
    act(() => {
      sockets[0]!.open('avc1.640028');
      sockets[0]!.receive(fragment);
    });
    expect(FakeManagedMediaSource.isTypeSupported).toHaveBeenCalledWith(
      'video/mp4; codecs="avc1.640028"',
    );
    expect(modes).toContain('mse');
    expect(globalThis.fetch).not.toHaveBeenCalled();
    expect(appendBuffer).toHaveBeenCalledWith(fragment);
    unmount();
    expect(sockets[0]!.readyState).toBe(WebSocket.CLOSED);
  });

  it('toggles iOS Theater Fullscreen while preserving PTZ HUD, supports 1x-4x pinch-zoom, Wake Lock, and collapsible mobile telemetry', async () => {
    const user = userEvent.setup({ delay: null });

    // 1. iOS Theater Fullscreen on LiveCameraTile (requestFullscreen undefined) preserves PTZ overlay
    const ptzCam = makeCamera(1, {
      capabilities: { ...makeCamera(1).capabilities, ptz: true },
    });
    const { unmount: unmountTile } = renderWithProviders(
      <LiveCameraTile
        camera={ptzCam}
        streamToken="tok-1"
        isAdmin
        onOpenControl={() => undefined}
      />,
    );

    await user.click(screen.getByRole('button', { name: 'Toggle on-screen PTZ controls' }));
    expect(screen.getByTestId('in-tile-ptz-cam-1')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Toggle fullscreen' }));
    expect(screen.getByTestId('live-camera-stage-cam-1')).toHaveAttribute('data-theater', 'true');
    expect(screen.getByTestId('in-tile-ptz-cam-1')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Exit fullscreen' })).toBeInTheDocument();

    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.getByTestId('live-camera-stage-cam-1')).toHaveAttribute('data-theater', 'false');
    unmountTile();

    // 2. PinchZoomSurface: two-finger pinch to 2x, Ctrl+Wheel zoom, and reset chip / double-click reset
    const onDoubleUnzoomed = vi.fn();
    const { unmount: unmountZoom } = renderWithProviders(
      <div style={{ width: 400, height: 225, position: 'relative' }}>
        <PinchZoomSurface onUnzoomedDoubleClick={onDoubleUnzoomed}>
          <div data-testid="zoom-child">Video</div>
        </PinchZoomSurface>
      </div>,
    );

    const surface = screen.getByTestId('pinch-zoom-surface');
    vi.spyOn(surface, 'getBoundingClientRect').mockReturnValue({
      x: 0,
      y: 0,
      left: 0,
      top: 0,
      right: 400,
      bottom: 225,
      width: 400,
      height: 225,
      toJSON: () => ({}),
    });

    // Two-finger pinch out: distance 100 -> 200 => scale 2.00
    fireEvent(surface, makePointerEvent('pointerdown', 1, 150, 100));
    fireEvent(surface, makePointerEvent('pointerdown', 2, 250, 100));
    fireEvent(surface, makePointerEvent('pointermove', 1, 100, 100));
    fireEvent(surface, makePointerEvent('pointermove', 2, 300, 100));
    fireEvent(surface, makePointerEvent('pointerup', 2, 300, 100));
    fireEvent(surface, makePointerEvent('pointerup', 1, 100, 100));

    expect(surface).toHaveAttribute('data-zoom', '2.00');
    const resetChip = screen.getByTestId('pinch-zoom-reset-chip');
    expect(resetChip).toHaveTextContent('2.0×');

    // Click reset chip restores 1.00x
    await user.click(resetChip);
    expect(surface).toHaveAttribute('data-zoom', '1.00');

    // Ctrl+Wheel zooms in and double-click resets without firing onUnzoomedDoubleClick
    act(() => {
      surface.dispatchEvent(
        new WheelEvent('wheel', { bubbles: true, cancelable: true, ctrlKey: true, deltaY: -200 }),
      );
    });
    expect(Number(surface.getAttribute('data-zoom'))).toBeGreaterThan(1.5);
    fireEvent.doubleClick(surface);
    expect(surface).toHaveAttribute('data-zoom', '1.00');
    expect(onDoubleUnzoomed).not.toHaveBeenCalled();

    // Unzoomed double-click forwards to onUnzoomedDoubleClick
    fireEvent.doubleClick(surface);
    expect(onDoubleUnzoomed).toHaveBeenCalledTimes(1);
    unmountZoom();

    // 3. Screen Wake Lock lifecycle on LiveWallPage
    const releaseSpy = vi.fn(() => Promise.resolve());
    const requestSpy = vi.fn(() => Promise.resolve({ released: false, release: releaseSpy }));
    Object.defineProperty(navigator, 'wakeLock', {
      configurable: true,
      value: { request: requestSpy },
    });
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/cameras') {
        return jsonResponse({ cameras: [makeCamera(1)] });
      }
      return jsonResponse({}, 404);
    });

    const { unmount: unmountWall } = renderWithProviders(<LiveWallPage />);
    await waitFor(() => {
      expect(requestSpy).toHaveBeenCalledWith('screen');
    });

    Object.defineProperty(document, 'visibilityState', {
      configurable: true,
      get: () => 'hidden',
    });
    fireEvent(document, new Event('visibilitychange'));
    expect(releaseSpy).toHaveBeenCalledTimes(1);

    Object.defineProperty(document, 'visibilityState', {
      configurable: true,
      get: () => 'visible',
    });
    fireEvent(document, new Event('visibilitychange'));
    await waitFor(() => {
      expect(requestSpy).toHaveBeenCalledTimes(2);
    });
    unmountWall();
    expect(releaseSpy).toHaveBeenCalledTimes(2);

    // 4. Collapsible single-row mobile SystemTelemetryBar
    mockMobileMatchMedia(true);
    renderWithProviders(<SystemTelemetryBar telemetry={SAMPLE_TELEMETRY} />);
    expect(screen.getByTestId('system-telemetry-bar')).toBeInTheDocument();
    const toggleBtn = screen.getByTestId('telemetry-mobile-toggle');
    expect(toggleBtn).toHaveAttribute('aria-expanded', 'false');
    expect(toggleBtn).toHaveTextContent('CPU 34%');
    expect(screen.queryByTestId('telemetry-cpu-card')).not.toBeInTheDocument();

    await user.click(toggleBtn);
    expect(toggleBtn).toHaveAttribute('aria-expanded', 'true');
    expect(await screen.findByTestId('telemetry-cpu-card')).toBeInTheDocument();
    expect(screen.getByTestId('telemetry-gpu-card')).toHaveTextContent('43%');
  });
});
