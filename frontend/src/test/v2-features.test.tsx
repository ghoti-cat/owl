import { act, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import type { BackupTarget, Camera, CameraEvent, OverviewResponse } from '../api/types';
import { LiveStreamPlayer } from '../components/LiveStreamPlayer';
import { enMessages, type TranslationKey } from '../i18n/en';
import { CameraFormDialog } from '../pages/cameras/CameraFormDialog';
import { EventsPage } from '../pages/EventsPage';
import { LiveWallPage } from '../pages/LiveWallPage';
import { RecordingsPage } from '../pages/RecordingsPage';
import { BackupTargetDialog } from '../pages/system/BackupTargetDialog';
import { SystemPage } from '../pages/SystemPage';
import { formatTranscodeBadge } from '../utils/labels';
import { mockLiveSockets } from './liveSockets';
import { jsonResponse, renderWithProviders } from './testUtils';

describe('v2 stream probing, transcoding, AI events, and remote backup UI', () => {
  it('displays probed stream info with PCMA audio tip and saves FFmpeg transcode and feature switches', async () => {
    const submittedBodies: Record<string, unknown>[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method ?? 'GET';
      if (url === '/api/v1/cameras/probe' && method === 'POST') {
        return jsonResponse({
          protocol: 'tapo',
          host: '192.0.2.20',
          main_stream_url: 'rtsp://192.0.2.20:554/stream1',
          sub_stream_url: 'rtsp://192.0.2.20:554/stream2',
          snapshot_url: '',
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
            firmware_version: '1.4.0',
            serial_number: 'SN-TEST',
          },
          main_stream_info: {
            video_codec: 'h264',
            video_profile: 'Main',
            width: 2304,
            height: 1296,
            fps: 15,
            bitrate_bps: 2_400_000,
            audio_codec: 'pcma',
            audio_sample_rate: 8000,
            audio_channels: 1,
            needs_video_transcode: false,
            needs_audio_transcode: true,
          },
        });
      }
      if (url === '/api/v1/cameras' && method === 'POST') {
        const body = JSON.parse(String(init?.body ?? '{}')) as Record<string, unknown>;
        submittedBodies.push(body);
        return jsonResponse({ id: 'cam-new', name: body.name, ...body }, 201);
      }
      return jsonResponse({}, 404);
    });

    const onSaved = vi.fn();
    const user = userEvent.setup({ delay: null });
    renderWithProviders(
      <CameraFormDialog open camera={null} onClose={() => undefined} onSaved={onSaved} />,
    );

    await user.click(screen.getByRole('tab', { name: 'TP-Link Tapo' }));
    await user.type(screen.getByLabelText(/Camera Name/i), 'Entryway');
    await user.type(screen.getByLabelText(/Camera IP Address/i), '192.0.2.20');
    await user.click(screen.getByRole('button', { name: 'Test Connection' }));

    const infoBanner = await screen.findByTestId('detected-stream-info');
    expect(infoBanner).toHaveTextContent('H264 (Main) · 2304×1296 · 15 fps · 2.4 Mbps');
    expect(infoBanner).toHaveTextContent('PCMA · 8000 Hz · 1 ch');
    expect(screen.getByText(/Detected audio codec \(PCMA\)/i)).toBeInTheDocument();

    // Click 1-click quick-fix button inside the alert -> switches Audio Mode to AAC and tip disappears
    await user.click(screen.getByRole('button', { name: 'Switch to AAC' }));
    await waitFor(() => {
      expect(screen.queryByText(/Detected audio codec \(PCMA\)/i)).not.toBeInTheDocument();
    });

    // Open Advanced Settings to configure H.264 video transcode, resolution preset, and bitrate
    await user.click(screen.getByTestId('camera-advanced-toggle'));
    await user.click(screen.getByLabelText('Video Mode'));
    await user.click(screen.getByRole('option', { name: 'Transcode to H.264 (FFmpeg)' }));

    await user.click(screen.getByLabelText('Target Resolution'));
    await user.click(screen.getByRole('option', { name: '720p (1280w)' }));

    const bitrateInput = screen.getByLabelText(/Max Bitrate/i);
    await user.clear(bitrateInput);
    await user.type(bitrateInput, '1500');

    // Toggle AI detection on and Backup off
    await user.click(screen.getByLabelText('Local AI Object Detection (YOLO)'));
    await user.click(screen.getByLabelText('Remote Backup Upload'));

    await user.click(screen.getByRole('button', { name: 'Add Camera' }));

    await waitFor(() => {
      expect(submittedBodies).toHaveLength(1);
    });
    expect(submittedBodies[0]).toMatchObject({
      name: 'Entryway',
      protocol: 'tapo',
      video_transcode: 'h264',
      audio_transcode: 'aac',
      target_width: 1280,
      target_height: 0,
      target_bitrate_kbps: 1500,
      native_events_enabled: true,
      ai_detect_enabled: true,
      backup_enabled: false,
    });
    expect(onSaved).toHaveBeenCalledTimes(1);
  }, 15000);

  it('renders YOLO AI detection chips, source badges, expanded type filters, and snapshot modal in EventsPage', async () => {
    const sampleEvents: CameraEvent[] = [
      {
        id: 'evt-yolo-1',
        camera_id: 'cam-1',
        camera_name: 'Garden',
        type: 'person',
        source: 'yolo',
        summary: 'Detected person and cat near gate',
        has_snapshot: true,
        detections: [
          { label: 'person', confidence: 0.92, box: [10, 20, 120, 240] },
          { label: 'cat', confidence: 0.88, box: [200, 150, 280, 220] },
        ],
        occurred_at: '2026-12-09T10:00:00Z',
      },
      {
        id: 'evt-tapo-2',
        camera_id: 'cam-1',
        camera_name: 'Garden',
        type: 'line_cross',
        source: 'tapo',
        summary: 'Tapo line crossing alert',
        has_snapshot: false,
        occurred_at: '2026-12-09T09:50:00Z',
      },
    ];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/cameras') {
        return jsonResponse({ cameras: [{ id: 'cam-1', name: 'Garden' }] });
      }
      if (url.startsWith('/api/v1/events')) {
        return jsonResponse({ events: sampleEvents, total: 2 });
      }
      return jsonResponse({}, 404);
    });

    const user = userEvent.setup();
    renderWithProviders(<EventsPage />);

    expect(await screen.findByText('Person 92%')).toBeInTheDocument();
    expect(screen.getByText('Cat 88%')).toBeInTheDocument();
    expect(screen.getByText('YOLO')).toBeInTheDocument();
    expect(screen.getByText('Tapo')).toBeInTheDocument();
    expect(screen.getByText('Line Cross')).toBeInTheDocument();

    // Open snapshot preview modal
    await user.click(screen.getByRole('button', { name: 'Preview event snapshot' }));
    expect(await screen.findByText('Event Snapshot — Garden')).toBeInTheDocument();
    expect(screen.getByText('AI Detections')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Close' }));

    // Check expanded Event Type filter options
    await user.click(screen.getByLabelText('Event Type'));
    expect(screen.getByRole('option', { name: 'Pet' })).toBeInTheDocument();
    expect(screen.getByRole('option', { name: 'Vehicle' })).toBeInTheDocument();
    expect(screen.getByRole('option', { name: 'Smart Alert' })).toBeInTheDocument();
  });

  it('manages S3 and Octopus backup targets, tests connections, retries failed jobs, and shows hwaccel/detector cards', async () => {
    const targets: BackupTarget[] = [
      {
        id: 'tgt-s3',
        name: 'MinIO Archive',
        type: 's3',
        enabled: true,
        endpoint: 'https://192.0.2.30:9000',
        prefix: 'owl/',
        s3_region: 'us-east-1',
        s3_bucket: 'nvr-bucket',
        s3_access_key: 'AKIAEXAMPLE',
        s3_use_path_style: true,
        has_secret: true,
        uploaded_count: 12,
        uploaded_bytes: 512 * 1024 * 1024,
        created_at: '2026-12-08T00:00:00Z',
        updated_at: '2026-12-08T00:00:00Z',
      },
    ];
    let failedCount = 2;
    const apiCalls: { method: string; url: string; body?: unknown }[] = [];

    const overview: OverviewResponse = {
      cameras: { total: 1, online: 1, recording: 1, offline: 0 },
      recordings: { segment_count: 10, total_bytes: 1024 ** 3, segment_duration_minutes: 15 },
      events_24h: 3,
      storage: {
        recordings_dir: '/var/lib/owl/recordings',
        used_bytes: 1024 ** 3,
        max_bytes: 10 * 1024 ** 3,
        disk_free_bytes: 20 * 1024 ** 3,
        disk_total_bytes: 50 * 1024 ** 3,
        default_retention_days: 14,
      },
      rtsp_relay: { enabled: true, listen_addr: '0.0.0.0:8554' },
      hwaccel: {
        ffmpeg_available: true,
        configured: 'auto',
        selected_backend: 'vaapi',
        device: '/dev/dri/renderD128',
        available_backends: ['vaapi', 'cpu'],
        detail: 'no hardware encoder available; using software libx264',
      },
      detector: {
        enabled: true,
        ready: true,
        backend: 'onnx',
        engine: 'onnxruntime',
        active_device: 'cuda',
        device_name: 'RTX 4060',
        model_path: '/var/lib/owl/models/yolov8n.onnx',
      },
    };

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method ?? 'GET';
      const parsedBody = init?.body ? (JSON.parse(String(init.body)) as unknown) : undefined;
      apiCalls.push({ method, url, body: parsedBody });

      if (url === '/api/v1/overview') {
        return jsonResponse(overview);
      }
      if (url === '/api/v1/backup/targets' && method === 'GET') {
        return jsonResponse({
          targets: [...targets],
          summary: {
            targets_total: targets.length,
            targets_enabled: targets.filter((t) => t.enabled).length,
            pending: 1,
            uploading: 0,
            succeeded: 12,
            failed: failedCount,
            uploaded_bytes: 512 * 1024 * 1024,
          },
          recent_jobs: [
            {
              id: 'job-1',
              recording_id: 'rec-1',
              camera_name: 'Driveway',
              target_id: 'tgt-s3',
              target_name: 'MinIO Archive',
              target_type: 's3',
              remote_key: 'owl/driveway/2026-12-09/080000.mp4',
              status: 'failed',
              attempts: 3,
              size_bytes: 20_000_000,
              last_error: 'connection refused',
              updated_at: '2026-12-09T08:16:00Z',
            },
          ],
        });
      }
      if (url === '/api/v1/backup/targets' && method === 'POST') {
        const body = parsedBody as Record<string, unknown>;
        const created: BackupTarget = {
          id: 'tgt-octo',
          name: String(body.name ?? ''),
          type: body.type as 's3' | 'octopus',
          enabled: Boolean(body.enabled),
          endpoint: String(body.endpoint ?? ''),
          prefix: String(body.prefix ?? ''),
          octopus_pool: body.octopus_pool ? String(body.octopus_pool) : undefined,
          has_secret: true,
          uploaded_count: 0,
          uploaded_bytes: 0,
          created_at: '2026-12-09T10:00:00Z',
          updated_at: '2026-12-09T10:00:00Z',
        };
        targets.push(created);
        return jsonResponse(created, 201);
      }
      if (url === '/api/v1/backup/targets/tgt-s3/test' && method === 'POST') {
        return jsonResponse({ ok: true, message: 'Bucket nvr-bucket reachable' });
      }
      if (url === '/api/v1/backup/retry' && method === 'POST') {
        failedCount = 0;
        return jsonResponse({ requeued: 2 });
      }
      if (url === '/api/v1/backup/targets/tgt-octo' && method === 'DELETE') {
        const idx = targets.findIndex((t) => t.id === 'tgt-octo');
        if (idx >= 0) targets.splice(idx, 1);
        return new Response(null, { status: 204 });
      }
      return jsonResponse({}, 404);
    });

    const user = userEvent.setup({ delay: null });
    renderWithProviders(<SystemPage />);

    // Verify Hardware Transcoding and YOLO Detector status cards on Storage tab
    expect(await screen.findByText('Hardware Transcoding')).toBeInTheDocument();
    expect(screen.getAllByText('VAAPI').length).toBeGreaterThan(0);
    expect(screen.getByText('AUTO')).toBeInTheDocument();
    expect(screen.getByText('/dev/dri/renderD128')).toBeInTheDocument();
    expect(
      screen.queryByText('no hardware encoder available; using software libx264'),
    ).not.toBeInTheDocument();
    const detailHint = screen.getByTestId('hwaccel-detail-hint');
    await user.hover(detailHint);
    expect(
      await screen.findByRole('tooltip', {
        name: 'no hardware encoder available; using software libx264',
      }),
    ).toBeInTheDocument();
    expect(screen.getByText('YOLO AI Object Detector')).toBeInTheDocument();
    const detectorDevice = screen.getByText('CUDA · RTX 4060');
    const detectorEngine = screen.getByText('onnxruntime / onnx');
    expect(detectorDevice.tagName).toBe('CODE');
    expect(detectorEngine.tagName).toBe('SPAN');

    // Switch to Remote Backup tab
    await user.click(screen.getByRole('tab', { name: 'Remote Backup' }));

    expect((await screen.findAllByText('MinIO Archive')).length).toBeGreaterThan(0);
    expect(screen.getByText('owl/driveway/2026-12-09/080000.mp4')).toBeInTheDocument();

    // Test connection on S3 target
    await user.click(screen.getByRole('button', { name: 'Test Connection' }));
    expect(
      await screen.findByText('MinIO Archive: Bucket nvr-bucket reachable'),
    ).toBeInTheDocument();

    // Retry failed jobs
    await user.click(screen.getByRole('button', { name: 'Retry Failed' }));
    expect(await screen.findByText('Requeued 2 failed backup job(s).')).toBeInTheDocument();

    // Create an Octopus Tape Archive target
    await user.click(screen.getByRole('button', { name: 'Add Backup Target' }));
    await user.click(screen.getByRole('tab', { name: 'Octopus Tape Archive' }));
    await user.type(screen.getByLabelText(/Target Name/i), 'LTO Tape Vault');
    await user.type(screen.getByLabelText(/Octopus Server URL/i), 'https://192.0.2.40:8080');
    await user.type(screen.getByLabelText(/Octopus Pool Name/i), 'camera-vault');
    await user.type(screen.getByLabelText(/Octopus API Key/i), 'oct_test_token_123');
    await user.click(screen.getByRole('button', { name: 'Save' }));

    expect(await screen.findByText('LTO Tape Vault')).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    });
    expect(
      apiCalls.some(
        (c) =>
          c.method === 'POST' &&
          c.url === '/api/v1/backup/targets' &&
          (c.body as Record<string, unknown>)?.type === 'octopus' &&
          (c.body as Record<string, unknown>)?.octopus_pool === 'camera-vault',
      ),
    ).toBe(true);

    // Delete the Octopus target
    const deleteButtons = await screen.findAllByRole('button', { name: 'Delete' });
    await user.click(deleteButtons[1]!);
    const confirmDeleteButtons = await screen.findAllByRole('button', { name: 'Delete' });
    await user.click(confirmDeleteButtons[confirmDeleteButtons.length - 1]!);

    await waitFor(() => {
      expect(
        apiCalls.some((c) => c.method === 'DELETE' && c.url === '/api/v1/backup/targets/tgt-octo'),
      ).toBe(true);
    });
  }, 15000);

  it('shows HW transcode badge, audio unmute toggle on LiveWallPage, and backed-up + audio codec badges on RecordingsPage', async () => {
    const today = '2026-12-09';
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/overview') {
        return jsonResponse({
          cameras: { total: 1, online: 1, recording: 1, offline: 0 },
          recordings: { segment_count: 1, total_bytes: 10_000_000, segment_duration_minutes: 15 },
          events_24h: 0,
          storage: {
            recordings_dir: '/data/rec',
            used_bytes: 10_000_000,
            max_bytes: 0,
            disk_free_bytes: 1024 ** 3,
            disk_total_bytes: 2 * 1024 ** 3,
            default_retention_days: 14,
          },
          rtsp_relay: { enabled: true, listen_addr: ':8554' },
        });
      }
      if (url === '/api/v1/cameras') {
        return jsonResponse({
          cameras: [
            {
              id: 'cam-hw',
              name: 'Front Porch',
              slug: 'front-porch',
              protocol: 'rtsp',
              mode: 'continuous',
              host: '192.0.2.50',
              onvif_port: 80,
              tapo_port: 443,
              main_stream_url: 'rtsp://192.0.2.50:554/stream1',
              sub_stream_url: '',
              snapshot_url: '',
              rtsp_transport: 'tcp',
              username: '',
              onvif_profile_main: '',
              onvif_profile_sub: '',
              retention_days: 0,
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
              runtime: {
                state: 'recording',
                video_codec: 'h264',
                audio_codec: 'aac',
                mime_codec: 'video/mp4; codecs="avc1.640028,mp4a.40.2"',
                last_error: '',
                width: 1920,
                height: 1080,
                fps: 20,
                viewers: 1,
                bitrate_bps: 2_000_000,
                privacy_active: false,
                transcode_active: true,
                hwaccel_backend: 'vaapi',
              },
              created_at: `${today}T00:00:00Z`,
              updated_at: `${today}T00:00:00Z`,
            },
          ],
        });
      }
      if (url.startsWith('/api/v1/recordings')) {
        return jsonResponse({
          recordings: [
            {
              id: 'rec-backed-1',
              camera_id: 'cam-hw',
              camera_name: 'Front Porch',
              path: 'cam-hw/2026-12-09/080000.mp4',
              trigger: 'continuous',
              status: 'completed',
              video_codec: 'h264',
              audio_codec: 'aac',
              width: 1920,
              height: 1080,
              started_at: `${today}T08:00:00.000Z`,
              ended_at: `${today}T08:15:00.000Z`,
              duration_ms: 900_000,
              size_bytes: 50_000_000,
              backed_up_count: 1,
              created_at: `${today}T08:00:00.000Z`,
            },
          ],
          total: 1,
        });
      }
      if (url.startsWith('/api/v1/events')) {
        return jsonResponse({ events: [], total: 0 });
      }
      return jsonResponse({}, 404);
    });

    const user = userEvent.setup();
    const { unmount } = renderWithProviders(<LiveWallPage />);

    expect(await screen.findByTestId('live-camera-tile-cam-hw')).toHaveTextContent('Front Porch');
    expect(screen.getByText('HW · VAAPI')).toBeInTheDocument();
    const unmuteBtn = screen.getByRole('button', { name: 'Unmute audio' });
    await user.click(unmuteBtn);
    expect(screen.getByRole('button', { name: 'Mute audio' })).toBeInTheDocument();
    unmount();

    renderWithProviders(<RecordingsPage />, `/recordings?camera_id=cam-hw&date=${today}`);
    expect(await screen.findByText('H264 / AAC · 1920×1080')).toBeInTheDocument();
    expect(screen.getAllByText('Backed up').length).toBeGreaterThan(0);
  });

  it('normalizes the first WebSocket RFC 6381 message before adding the MSE buffer', async () => {
    const supportedChecks: string[] = [];
    const addedBuffers: string[] = [];
    const modes: string[] = [];

    class FakeMediaSource extends EventTarget {
      static isTypeSupported(mime: string): boolean {
        supportedChecks.push(mime);
        return mime.startsWith('video/mp4; codecs="');
      }

      addSourceBuffer(mime: string): SourceBuffer {
        addedBuffers.push(mime);
        return new EventTarget() as unknown as SourceBuffer;
      }
    }

    const origMediaSource = globalThis.MediaSource;
    const origCreateObjectURL = URL.createObjectURL;
    const origRevokeObjectURL = URL.revokeObjectURL;
    Object.defineProperty(globalThis, 'MediaSource', {
      configurable: true,
      writable: true,
      value: FakeMediaSource,
    });
    const fakeMediaSources: FakeMediaSource[] = [];
    URL.createObjectURL = vi.fn((ms: Blob | MediaSource) => {
      if (ms instanceof FakeMediaSource) {
        fakeMediaSources.push(ms);
        queueMicrotask(() => ms.dispatchEvent(new Event('sourceopen')));
      }
      return 'blob:fake-mse-stream';
    });
    URL.revokeObjectURL = vi.fn();

    const sockets = mockLiveSockets();
    let unmountPlayer: (() => void) | null = null;
    try {
      const rendered = renderWithProviders(
        <LiveStreamPlayer
          cameraId="cam-mse"
          cameraName="Patio"
          variant="main"
          streamToken="tok-mse"
          privacyActive={false}
          disabled={false}
          isOnline
          onModeChange={(m) => modes.push(m)}
        />,
      );
      unmountPlayer = rendered.unmount;

      await waitFor(() => expect(sockets).toHaveLength(1));
      expect(sockets[0]!.readyState).toBe(WebSocket.CONNECTING);
      expect(addedBuffers).toEqual([]);
      act(() => sockets[0]!.open('avc1.640028, mp4a.40.2'));
      expect(globalThis.fetch).not.toHaveBeenCalled();
      expect(addedBuffers).toEqual(['video/mp4; codecs="avc1.640028, mp4a.40.2"']);
      expect(supportedChecks).toEqual(['video/mp4; codecs="avc1.640028, mp4a.40.2"']);
      expect(modes).toContain('mse');
      expect(modes).not.toContain('snapshot');
      expect(fakeMediaSources).toHaveLength(1);
    } finally {
      unmountPlayer?.();
      Object.defineProperty(globalThis, 'MediaSource', {
        configurable: true,
        writable: true,
        value: origMediaSource,
      });
      URL.createObjectURL = origCreateObjectURL;
      URL.revokeObjectURL = origRevokeObjectURL;
    }
    expect(sockets[0]!.readyState).toBe(WebSocket.CLOSED);
  });

  it('formats software/unavailable transcode badges as FFmpeg and sends camera_id on edit-mode probe', async () => {
    const t = (key: TranslationKey, vars?: Record<string, string | number>): string => {
      let text: string = enMessages[key];
      if (vars) {
        for (const [k, v] of Object.entries(vars)) {
          text = text.replace(`{{${k}}}`, String(v));
        }
      }
      return text;
    };

    const baseRuntime = {
      state: 'recording',
      video_codec: 'h264',
      audio_codec: 'aac',
      mime_codec: 'avc1.640028, mp4a.40.2',
      last_error: '',
      width: 1920,
      height: 1080,
      fps: 15,
      viewers: 0,
      bitrate_bps: 1_500_000,
      privacy_active: false,
      transcode_active: true,
    };

    expect(formatTranscodeBadge(t, { ...baseRuntime, hwaccel_backend: 'software' })).toBe('FFmpeg');
    expect(formatTranscodeBadge(t, { ...baseRuntime, hwaccel_backend: 'unavailable' })).toBe(
      'FFmpeg',
    );
    expect(formatTranscodeBadge(t, { ...baseRuntime, hwaccel_backend: 'cpu' })).toBe('FFmpeg');
    expect(formatTranscodeBadge(t, { ...baseRuntime, hwaccel_backend: 'none' })).toBe('FFmpeg');
    expect(formatTranscodeBadge(t, { ...baseRuntime, hwaccel_backend: 'vaapi' })).toBe(
      'HW · VAAPI',
    );

    const probeBodies: Record<string, unknown>[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/cameras/probe' && init?.method === 'POST') {
        probeBodies.push(JSON.parse(String(init.body ?? '{}')) as Record<string, unknown>);
        return jsonResponse({
          protocol: 'tapo',
          host: '192.0.2.88',
          main_stream_url: 'rtsp://192.0.2.88:554/stream1',
          sub_stream_url: 'rtsp://192.0.2.88:554/stream2',
          snapshot_url: '',
          capabilities: {
            ptz: false,
            presets: false,
            privacy_mode: true,
            led_control: true,
            night_vision: false,
            reboot: true,
            motion_events: true,
          },
          device_info: {
            manufacturer: 'TP-Link',
            model: 'Tapo C120',
            firmware_version: '1.9.3',
            serial_number: 'SN88',
          },
        });
      }
      return jsonResponse({}, 404);
    });

    const existingCam: Camera = {
      id: 'cam-edit-88',
      name: 'Hallway',
      slug: 'hallway',
      protocol: 'tapo',
      mode: 'continuous',
      host: '192.0.2.88',
      onvif_port: 2020,
      tapo_port: 443,
      main_stream_url: 'rtsp://user:xxxxx@192.0.2.88:554/stream1',
      sub_stream_url: '',
      snapshot_url: '',
      rtsp_transport: 'tcp',
      username: 'user',
      has_password: true,
      has_tapo_password: true,
      onvif_profile_main: '',
      onvif_profile_sub: '',
      retention_days: 7,
      capabilities: {
        ptz: false,
        presets: false,
        privacy_mode: true,
        led_control: true,
        night_vision: false,
        reboot: true,
        motion_events: true,
      },
      device_info: {
        manufacturer: 'TP-Link',
        model: 'Tapo C120',
        firmware_version: '1.9.3',
        serial_number: 'SN88',
      },
      created_at: '2026-12-09T00:00:00Z',
      updated_at: '2026-12-09T00:00:00Z',
    };

    const user = userEvent.setup({ delay: null });
    renderWithProviders(
      <CameraFormDialog
        open
        camera={existingCam}
        onClose={() => undefined}
        onSaved={() => undefined}
      />,
    );

    await user.click(screen.getByTestId('camera-advanced-toggle'));
    const mainInput = screen.getByLabelText(/Main Stream URL/i);
    expect(mainInput).toHaveValue('');
    expect(mainInput).toHaveAttribute('placeholder', 'rtsp://192.0.2.88:554/stream1');
    await user.click(screen.getByRole('button', { name: 'Test Connection' }));
    await waitFor(() => {
      expect(screen.getByLabelText(/Sub Stream URL/i)).toHaveValue('rtsp://192.0.2.88:554/stream2');
    });
    expect(mainInput).toHaveValue('');
    expect(probeBodies).toHaveLength(1);
    expect(probeBodies[0]?.camera_id).toBe('cam-edit-88');
  });

  it('sends an empty prefix and locks immutable type when editing a backup target', async () => {
    const patchBodies: Record<string, unknown>[] = [];
    const existingTarget: BackupTarget = {
      id: 'bt-edit-1',
      name: 'NAS S3',
      type: 's3',
      enabled: true,
      endpoint: 'https://192.0.2.50:9000',
      prefix: 'owl',
      s3_region: 'us-east-1',
      s3_bucket: 'nvr-bucket',
      s3_access_key: 'AKIAEXAMPLE',
      s3_use_path_style: true,
      octopus_pool: '',
      has_secret: true,
      uploaded_count: 0,
      uploaded_bytes: 0,
      created_at: '2026-12-09T00:00:00Z',
      updated_at: '2026-12-09T00:00:00Z',
    };

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/backup/targets/bt-edit-1' && init?.method === 'PATCH') {
        const body = JSON.parse(String(init.body ?? '{}')) as Record<string, unknown>;
        patchBodies.push(body);
        return jsonResponse({ ...existingTarget, ...body });
      }
      return jsonResponse({}, 404);
    });

    const onSaved = vi.fn();
    const onClose = vi.fn();
    const user = userEvent.setup({ delay: null });
    renderWithProviders(
      <BackupTargetDialog open target={existingTarget} onClose={onClose} onSaved={onSaved} />,
    );

    expect(screen.getByRole('tab', { name: 'Octopus Tape Archive' })).toBeDisabled();
    const prefixInput = screen.getByLabelText(/Key Prefix/i);
    expect(prefixInput).toHaveValue('owl');
    await user.clear(prefixInput);
    await user.click(screen.getByRole('button', { name: 'Save' }));

    await waitFor(() => {
      expect(patchBodies).toHaveLength(1);
    });
    expect(patchBodies[0]).toMatchObject({
      name: 'NAS S3',
      prefix: '',
      s3_region: 'us-east-1',
      s3_bucket: 'nvr-bucket',
    });
    expect(patchBodies[0]).not.toHaveProperty('type');
    expect(onSaved).toHaveBeenCalledTimes(1);
    expect(onClose).toHaveBeenCalledTimes(1);
  });
});
