import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { runInNewContext } from 'node:vm';
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import type { Camera } from '../api/types';
import { AppShell } from '../components/AppShell';
import { FormDialog } from '../components/common/FormDialog';
import { ThemeLangControls } from '../components/ThemeLangControls';
import { CamerasPage } from '../pages/CamerasPage';
import { DiscoverOnvifDialog } from '../pages/cameras/DiscoverOnvifDialog';
import { ApiKeysTab } from '../pages/system/ApiKeysTab';
import { AuditLogsTab } from '../pages/system/AuditLogsTab';
import { BackupTab } from '../pages/system/BackupTab';
import { UsersTab } from '../pages/system/UsersTab';
import { jsonResponse, renderWithProviders } from './testUtils';

function mockMatchMedia(predicate: (query: string) => boolean) {
  Object.defineProperty(window, 'matchMedia', {
    writable: true,
    configurable: true,
    value: (query: string) => ({
      matches: predicate(query),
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

function mockMobileViewport(options: { standalone?: boolean } = {}) {
  mockMatchMedia((query) => {
    if (query.includes('display-mode: standalone')) {
      return Boolean(options.standalone);
    }
    return query.includes('max-width');
  });
}

const RTSP_CAMERA: Camera = {
  id: 'cam-rtsp-1',
  name: 'Driveway RTSP',
  slug: 'driveway-rtsp',
  protocol: 'rtsp',
  mode: 'continuous',
  host: '192.0.2.10',
  onvif_port: 0,
  tapo_port: 0,
  main_stream_url: 'rtsp://192.0.2.10:554/stream1',
  sub_stream_url: '',
  snapshot_url: '',
  rtsp_transport: 'tcp',
  username: '',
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
    manufacturer: '',
    model: 'Generic RTSP',
    firmware_version: '',
    serial_number: '',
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
    viewers: 0,
    bitrate_bps: 1_200_000,
    privacy_active: false,
  },
  created_at: '2026-12-01T00:00:00Z',
  updated_at: '2026-12-01T00:00:00Z',
};

describe('mobile PWA shell, service worker bypass, and responsive cards', () => {
  it('renders mobile BottomNavigation and More bottom sheet while keeping TopBar decluttered', async () => {
    mockMobileViewport();
    const user = userEvent.setup();

    renderWithProviders(
      <AppShell>
        <div>Page body</div>
      </AppShell>,
      { initialEntry: '/live', isAdmin: true },
    );

    const header = screen.getByRole('banner');
    expect(within(header).getByText('Owl')).toBeInTheDocument();
    expect(within(header).queryByRole('button', { name: 'Dark' })).not.toBeInTheDocument();

    // Ensure <main> reserves mobile bottom clearance above the fixed BottomNavigation
    // without a responsive `padding` shorthand overriding `padding-bottom`.
    const main = screen.getByRole('main');
    const mainClasses = [...main.classList].filter((cls) => cls.startsWith('css-'));
    const styleText = [...document.querySelectorAll('style')]
      .map((s) => s.textContent ?? '')
      .join('\n');
    const mainCss = mainClasses
      .flatMap((cls) => styleText.match(new RegExp(`\\.${cls}[^{]*\\{[^}]*\\}`, 'g')) ?? [])
      .join('\n');
    expect(mainCss).toContain('padding-bottom:calc(80px + env(safe-area-inset-bottom, 0px))');
    expect(mainCss).not.toMatch(/(?:^|[{;])\s*padding:/);

    const bottomNav = screen.getByRole('navigation', { name: 'Open navigation menu' });
    expect(within(bottomNav).getByRole('link', { name: 'Overview' })).toBeInTheDocument();
    expect(within(bottomNav).getByRole('link', { name: 'Live Wall' })).toBeInTheDocument();
    expect(within(bottomNav).getByRole('link', { name: 'Recordings' })).toBeInTheDocument();
    expect(within(bottomNav).getByRole('link', { name: 'Events' })).toBeInTheDocument();
    expect(within(bottomNav).queryByRole('link', { name: 'Cameras' })).not.toBeInTheDocument();

    await user.click(within(bottomNav).getByRole('button', { name: 'More' }));

    expect(await screen.findByRole('link', { name: 'Cameras' })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'System' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Sign Out' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Dark' })).toBeInTheDocument();
  });

  it('triggers beforeinstallprompt install CTA and hides it when running standalone', async () => {
    mockMobileViewport({ standalone: false });
    const user = userEvent.setup();

    renderWithProviders(
      <AppShell>
        <div>Body</div>
      </AppShell>,
    );

    const promptMock = vi.fn().mockResolvedValue(undefined);
    const installEvent = new Event('beforeinstallprompt') as Event & {
      prompt: () => Promise<void>;
      userChoice: Promise<{ outcome: 'accepted' | 'dismissed'; platform: string }>;
    };
    installEvent.prompt = promptMock;
    installEvent.userChoice = Promise.resolve({ outcome: 'accepted', platform: 'web' });

    act(() => {
      window.dispatchEvent(installEvent);
    });

    const installBtn = await screen.findByRole('button', { name: 'Install App' });
    await user.click(installBtn);

    expect(promptMock).toHaveBeenCalledTimes(1);
    await waitFor(() => {
      expect(screen.queryByRole('button', { name: 'Install App' })).not.toBeInTheDocument();
    });
  });

  it('opens the 3-step iOS Add to Home Screen guide on iPhone Safari and hides it in standalone', async () => {
    mockMobileViewport({ standalone: false });
    vi.spyOn(window.navigator, 'userAgent', 'get').mockReturnValue(
      'Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1',
    );
    const user = userEvent.setup();

    const { unmount } = renderWithProviders(
      <AppShell>
        <div>Body</div>
      </AppShell>,
    );

    await user.click(screen.getByRole('button', { name: 'Install App' }));
    expect(await screen.findByText('Install Owl on Home Screen')).toBeInTheDocument();
    expect(screen.getByText(/Tap the Share button/i)).toBeInTheDocument();
    expect(screen.getByText(/Add to Home Screen/i)).toBeInTheDocument();
    unmount();

    mockMobileViewport({ standalone: true });
    renderWithProviders(
      <AppShell>
        <div>Body</div>
      </AppShell>,
    );
    expect(screen.queryByRole('button', { name: 'Install App' })).not.toBeInTheDocument();
  });

  it('syncs meta[name=theme-color] dynamically with light and dark theme mode', async () => {
    document.head.querySelectorAll('meta[name="theme-color"]').forEach((el) => el.remove());
    const user = userEvent.setup();

    renderWithProviders(<ThemeLangControls />);

    await waitFor(() => {
      const meta = document.head.querySelector<HTMLMetaElement>('meta[name="theme-color"]');
      expect(meta?.content).toBe('#ffffff');
    });

    await user.click(screen.getByRole('button', { name: 'Dark' }));
    await waitFor(() => {
      const meta = document.head.querySelector<HTMLMetaElement>('meta[name="theme-color"]');
      expect(meta?.content).toBe('#0e1219');
    });
  });

  it('enforces strict early bypass in public/sw.js for /api/*, Range, non-GET, cross-origin, and /sw.js', async () => {
    const swPath = resolve(process.cwd(), 'public/sw.js');
    const swCode = readFileSync(swPath, 'utf8');

    const listeners: Record<string, (event: unknown) => void> = {};
    const cacheStub = {
      match: vi.fn().mockResolvedValue(undefined),
      put: vi.fn().mockResolvedValue(undefined),
      addAll: vi.fn().mockResolvedValue(undefined),
    };
    const fakeSelf = {
      location: { origin: 'https://owl.local' },
      addEventListener: (type: string, cb: (event: unknown) => void) => {
        listeners[type] = cb;
      },
      skipWaiting: vi.fn().mockResolvedValue(undefined),
      clients: { claim: vi.fn().mockResolvedValue(undefined) },
    };
    const fakeCaches = {
      open: vi.fn().mockResolvedValue(cacheStub),
      keys: vi.fn().mockResolvedValue([]),
      delete: vi.fn().mockResolvedValue(true),
    };
    const fakeFetch = vi.fn().mockResolvedValue({
      ok: true,
      type: 'basic',
      clone: () => ({ ok: true }),
    });

    // eslint-disable-next-line sonarjs/code-eval -- executes local public/sw.js in an isolated test VM
    runInNewContext(swCode, { self: fakeSelf, caches: fakeCaches, fetch: fakeFetch, URL });
    expect(listeners.fetch).toBeTypeOf('function');

    const dispatchFetch = (opts: {
      url: string;
      method?: string;
      headers?: Record<string, string>;
      mode?: string;
    }) => {
      const respondWith = vi.fn();
      const headerMap = new Map(
        Object.entries(opts.headers ?? {}).map(([k, v]) => [k.toLowerCase(), v]),
      );
      const hdrs = {
        has: (name: string) => headerMap.has(name.toLowerCase()),
        get: (name: string) => headerMap.get(name.toLowerCase()) ?? null,
      };
      listeners.fetch?.({
        request: {
          url: opts.url,
          method: opts.method ?? 'GET',
          headers: hdrs,
          mode: opts.mode ?? 'cors',
        },
        respondWith,
      });
      return respondWith;
    };

    const bypassedUrls = [
      { url: 'https://owl.local/api' },
      { url: 'https://owl.local/api/v1/cameras/cam-1/streams/main/live.mp4' },
      {
        url: 'https://owl.local/api/v1/recordings/rec-1/stream',
        headers: { Range: 'bytes=0-1023' },
      },
      { url: 'https://owl.local/api/v1/updates' },
      { url: 'https://owl.local/api/v1/cameras/cam-1/snapshot.jpg' },
      { url: 'https://owl.local/api/v1/auth/oauth2/callback?code=abc' },
      { url: 'https://owl.local/sw.js' },
      { url: 'https://owl.local/assets/app.js', method: 'POST' },
      { url: 'https://owl.local/assets/chunk.mp4', headers: { Range: 'bytes=0-10' } },
      { url: 'https://other.example/assets/app.js' },
    ];

    for (const req of bypassedUrls) {
      const rw = dispatchFetch(req);
      expect(rw, `expected bypass for ${req.url} (${req.method ?? 'GET'})`).not.toHaveBeenCalled();
    }

    const assetRw = dispatchFetch({ url: 'https://owl.local/assets/index-abc123.js' });
    expect(assetRw).toHaveBeenCalledTimes(1);
    await assetRw.mock.calls[0]?.[0];

    const manifestRw = dispatchFetch({ url: 'https://owl.local/manifest.webmanifest' });
    expect(manifestRw).toHaveBeenCalledTimes(1);
    await manifestRw.mock.calls[0]?.[0];

    const navRw = dispatchFetch({ url: 'https://owl.local/live', mode: 'navigate' });
    expect(navRw).toHaveBeenCalledTimes(1);
    await navRw.mock.calls[0]?.[0];
  });

  it('renders mobile Camera Cards with always-visible Control button even for pure RTSP cameras', async () => {
    mockMobileViewport();
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/cameras') {
        return jsonResponse({ cameras: [RTSP_CAMERA] });
      }
      if (url === '/api/v1/overview') {
        return jsonResponse({ rtsp_relay: { enabled: true, listen_addr: ':8554' } });
      }
      return jsonResponse({}, 404);
    });

    renderWithProviders(<CamerasPage />);

    expect(await screen.findByText('Driveway RTSP')).toBeInTheDocument();
    expect(screen.queryByRole('table')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Control' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Relay URLs' })).toBeInTheDocument();
  });

  it('renders mobile card views for System tabs and fullScreen mobile dialogs', async () => {
    mockMobileViewport();
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/users') {
        return jsonResponse({
          users: [
            {
              id: 'u-1',
              username: 'alice',
              display_name: 'Alice',
              email: 'alice@example.com',
              role: 'admin',
              auth_provider: 'local',
              disabled: false,
              is_last_admin: true,
              created_at: '2026-12-01T00:00:00Z',
            },
          ],
        });
      }
      if (url === '/api/v1/auth/providers') {
        return jsonResponse({ local_enabled: true, oauth2: { enabled: false } });
      }
      if (url === '/api/v1/keys') {
        return jsonResponse({
          keys: [
            {
              id: 'k-1',
              name: 'CI Key',
              key_prefix: 'owl_abc',
              role: 'viewer',
              created_at: '2026-12-01T00:00:00Z',
            },
          ],
        });
      }
      if (url.startsWith('/api/v1/logs')) {
        return jsonResponse({
          logs: [
            {
              id: 1,
              actor_name: 'alice',
              action: 'camera.create',
              target_id: 'cam-1',
              status: 'succeeded',
              detail: 'Added camera',
              created_at: '2026-12-01T00:00:00Z',
            },
          ],
        });
      }
      if (url === '/api/v1/backup/targets') {
        return jsonResponse({
          summary: {
            targets_total: 1,
            targets_enabled: 1,
            pending: 0,
            uploading: 0,
            succeeded: 2,
            failed: 0,
            uploaded_bytes: 2048,
          },
          targets: [
            {
              id: 'bt-1',
              name: 'Primary S3',
              type: 's3',
              enabled: true,
              endpoint: 'https://s3.example.test',
              s3_bucket: 'owl-bucket',
              prefix: 'nvr',
              uploaded_count: 2,
              uploaded_bytes: 2048,
            },
          ],
          recent_jobs: [
            {
              id: 'job-1',
              recording_id: 'rec-1',
              camera_name: 'Driveway RTSP',
              target_name: 'Primary S3',
              target_type: 's3',
              remote_key: 'nvr/rec-1.mp4',
              size_bytes: 1024,
              status: 'succeeded',
              updated_at: '2026-12-01T00:00:00Z',
            },
          ],
        });
      }
      if (url.startsWith('/api/v1/cameras/discover')) {
        return jsonResponse({
          devices: [
            {
              name: 'Front Cam',
              host: '192.0.2.20',
              port: 2020,
              endpoint: 'https://192.0.2.20:2020/onvif/device_service',
            },
          ],
        });
      }
      return jsonResponse({}, 404);
    });

    const { unmount } = renderWithProviders(
      <>
        <UsersTab />
        <ApiKeysTab />
        <AuditLogsTab />
        <BackupTab />
      </>,
    );

    expect(await screen.findByText('Alice')).toBeInTheDocument();
    expect(await screen.findByText('CI Key')).toBeInTheDocument();
    expect(await screen.findByText('Added camera')).toBeInTheDocument();
    expect((await screen.findAllByText('Primary S3')).length).toBeGreaterThan(0);
    expect(screen.queryByRole('table')).not.toBeInTheDocument();
    unmount();

    const onSubmit = vi.fn((e: React.FormEvent) => e.preventDefault());
    const formDialog = renderWithProviders(
      <FormDialog
        open
        title="Mobile Form"
        submitLabel="Save"
        onClose={() => undefined}
        onSubmit={onSubmit}
      >
        <div>Form body</div>
      </FormDialog>,
    );

    expect(document.querySelectorAll('.MuiDialog-paperFullScreen').length).toBe(1);
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    expect(onSubmit).toHaveBeenCalledTimes(1);
    formDialog.unmount();

    renderWithProviders(
      <DiscoverOnvifDialog open onClose={() => undefined} onSelectDevice={() => undefined} />,
    );
    expect(await screen.findByText('Front Cam')).toBeInTheDocument();
    expect(document.querySelectorAll('.MuiDialog-paperFullScreen').length).toBe(1);
  });
});
