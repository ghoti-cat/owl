import { fireEvent, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import { LiveStreamPlayer } from '../components/LiveStreamPlayer';
import { RecordingsPage } from '../pages/RecordingsPage';
import { SystemPage } from '../pages/SystemPage';
import { jsonResponse, renderWithProviders } from './testUtils';

describe('recordings timeline and users last-admin protection', () => {
  it('renders 24-hour timeline segments, playback speed switcher, and download link with stream token', async () => {
    const today = '2026-12-08';
    const seg1Start = `${today}T08:00:00.000Z`;
    const seg1End = `${today}T08:15:00.000Z`;
    const seg2Start = `${today}T09:00:00.000Z`;
    const seg2End = `${today}T09:15:00.000Z`;

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/cameras') {
        return jsonResponse({
          cameras: [
            {
              id: 'cam-1',
              name: 'Driveway',
              slug: 'driveway',
              protocol: 'rtsp',
              mode: 'continuous',
              host: '',
              onvif_port: 80,
              tapo_port: 443,
              main_stream_url: 'mock://driveway',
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
              created_at: seg1Start,
              updated_at: seg1Start,
            },
          ],
        });
      }
      if (url.startsWith('/api/v1/recordings')) {
        return jsonResponse({
          recordings: [
            {
              id: 'rec-1',
              camera_id: 'cam-1',
              camera_name: 'Driveway',
              path: 'cam-1/2026-12-08/080000_abcd.mp4',
              trigger: 'continuous',
              status: 'completed',
              video_codec: 'h264',
              audio_codec: 'aac',
              width: 1920,
              height: 1080,
              started_at: seg1Start,
              ended_at: seg1End,
              duration_ms: 900_000,
              size_bytes: 52_428_800,
              created_at: seg1Start,
            },
            {
              id: 'rec-2',
              camera_id: 'cam-1',
              camera_name: 'Driveway',
              path: 'cam-1/2026-12-08/090000_efgh.mp4',
              trigger: 'continuous',
              status: 'corrupted',
              video_codec: 'h264',
              audio_codec: '',
              width: 1920,
              height: 1080,
              started_at: seg2Start,
              ended_at: seg2End,
              duration_ms: 0,
              size_bytes: 0,
              created_at: seg2Start,
            },
          ],
          total: 2,
        });
      }
      if (url.startsWith('/api/v1/events')) {
        return jsonResponse({ events: [], total: 0 });
      }
      return jsonResponse({}, 404);
    });

    const targetAt = `${today}T08:05:00.000Z`;
    const user = userEvent.setup();
    renderWithProviders(<RecordingsPage />, {
      initialEntry: `/recordings?camera_id=cam-1&date=${today}&at=${encodeURIComponent(targetAt)}`,
      streamToken: 'st_token_42',
    });

    expect(await screen.findByTestId('recording-timeline-bar')).toBeInTheDocument();
    const downloadLink = await screen.findByRole('link', { name: 'Download MP4' });
    expect(downloadLink).toHaveAttribute(
      'href',
      '/api/v1/recordings/rec-1/stream?token=st_token_42&download=true',
    );

    // Corrupted segment row disables Play and Download
    const playButtons = screen.getAllByRole('button', { name: 'Play' });
    expect(playButtons[0]).toBeEnabled();
    expect(playButtons[1]).toBeDisabled();

    const speed2x = screen.getByRole('button', { name: '2×' });
    await user.click(speed2x);
    expect(speed2x).toHaveAttribute('aria-pressed', 'true');
  });

  it('protects the last local admin user from deletion, demotion, and disabling', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/overview') {
        return jsonResponse({
          cameras: { total: 0, online: 0, recording: 0, offline: 0 },
          recordings: { segment_count: 0, total_bytes: 0, segment_duration_minutes: 15 },
          events_24h: 0,
          storage: {
            recordings_dir: '/var/lib/owl/recordings',
            used_bytes: 0,
            max_bytes: 0,
            disk_free_bytes: 1024 ** 3,
            disk_total_bytes: 2 * 1024 ** 3,
            default_retention_days: 14,
          },
          rtsp_relay: { enabled: true, listen_addr: '0.0.0.0:8554' },
        });
      }
      if (url === '/api/v1/users') {
        return jsonResponse({
          users: [
            {
              id: 'usr-admin',
              username: 'admin',
              display_name: 'Primary Admin',
              role: 'admin',
              auth_provider: 'local',
              disabled: false,
              is_last_admin: true,
              created_at: '2026-12-01T00:00:00Z',
              updated_at: '2026-12-01T00:00:00Z',
            },
            {
              id: 'usr-viewer',
              username: 'alice',
              display_name: 'Alice Viewer',
              role: 'viewer',
              auth_provider: 'oauth2',
              disabled: false,
              is_last_admin: false,
              created_at: '2026-12-02T00:00:00Z',
              updated_at: '2026-12-02T00:00:00Z',
            },
          ],
        });
      }
      if (url === '/api/v1/auth/providers') {
        return jsonResponse({
          local_enabled: true,
          oauth2: { enabled: false, provider_name: '', login_url: '' },
        });
      }
      return jsonResponse({}, 404);
    });

    const user = userEvent.setup();
    renderWithProviders(<SystemPage />);

    await user.click(screen.getByRole('tab', { name: 'Users & Auth' }));

    expect(await screen.findByText('Primary Admin')).toBeInTheDocument();
    expect(screen.getByText('Last Admin')).toBeInTheDocument();

    const deleteButtons = screen.getAllByRole('button', { name: 'Delete' });
    expect(deleteButtons).toHaveLength(2);
    expect(deleteButtons[0]).toBeDisabled();
    expect(deleteButtons[1]).toBeEnabled();

    const editButtons = screen.getAllByRole('button', { name: 'Edit' });
    await user.click(editButtons[0]!);

    await waitFor(() => {
      expect(screen.getByLabelText('Disable Account')).toBeDisabled();
    });
  });

  it('recovers LiveStreamPlayer snapshot fallback after transient image error', async () => {
    renderWithProviders(
      <LiveStreamPlayer
        cameraId="cam-1"
        cameraName="Driveway"
        variant="main"
        streamToken="st_token_42"
        privacyActive={false}
        disabled={false}
      />,
    );

    const img = await screen.findByAltText('Driveway');
    fireEvent.error(img);
    expect(screen.getByText('Connecting to stream…')).toBeInTheDocument();
    // Image stays mounted in DOM so subsequent load clears the connecting overlay
    expect(screen.getByAltText('Driveway')).toBeInTheDocument();

    fireEvent.load(img);
    await waitFor(() => {
      expect(screen.queryByText('Connecting to stream…')).not.toBeInTheDocument();
    });
  });
});
