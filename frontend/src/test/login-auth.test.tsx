import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import { OwlRoutes } from '../App';
import { jsonResponse, renderWithProviders } from './testUtils';

function renderApp() {
  return renderWithProviders(<OwlRoutes />, { useRealAuth: true });
}

describe('authentication and login flows', () => {
  it('supports local username/password sign-in and shows OAuth2 button when enabled', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/auth/me') {
        return jsonResponse({ error: { code: 'unauthorized', message: 'Unauthorized' } }, 401);
      }
      if (url === '/api/v1/auth/providers') {
        return jsonResponse({
          local_enabled: true,
          oauth2: {
            enabled: true,
            provider_name: 'Authelia',
            login_url: '/api/v1/auth/oauth2/login',
          },
        });
      }
      if (url === '/api/v1/auth/login' && init?.method === 'POST') {
        return jsonResponse({
          token: 'owl_sess_abc123',
          expires_at: '2026-12-30T00:00:00Z',
          principal: {
            kind: 'user',
            id: 'usr-1',
            username: 'admin',
            display_name: 'Administrator',
            role: 'admin',
            auth_provider: 'local',
          },
        });
      }
      if (url === '/api/v1/auth/stream-token') {
        return jsonResponse({ token: 'st_xyz', expires_at: '2026-12-30T00:00:00Z' });
      }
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
      if (url === '/api/v1/cameras') {
        return jsonResponse({ cameras: [] });
      }
      return jsonResponse({}, 404);
    });

    const user = userEvent.setup();
    renderApp();

    expect(await screen.findByText('Sign in to Owl')).toBeInTheDocument();
    const loginHeader = screen.getByRole('banner');
    expect(loginHeader.tagName).toBe('HEADER');
    expect(loginHeader.querySelector('img[src="/favicon.svg"]')).toBeInTheDocument();
    expect(within(loginHeader).getByText('Owl')).toBeInTheDocument();
    expect(within(loginHeader).queryByRole('button', { name: 'Sign Out' })).not.toBeInTheDocument();

    const oauthLink = await screen.findByRole('link', { name: 'Sign in with Authelia' });
    expect(oauthLink).toHaveAttribute('href', '/api/v1/auth/oauth2/login');

    await user.type(screen.getByLabelText(/Username/i), 'admin');
    await user.type(screen.getByLabelText(/Password/i), 'supersecret');
    await user.click(screen.getByRole('button', { name: 'Sign In' }));

    expect(await screen.findByRole('heading', { name: 'Overview' })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Overview' })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Live Wall' })).toBeInTheDocument();
    const appHeader = screen.getByRole('banner');
    expect(appHeader.tagName).toBe('HEADER');
    expect(appHeader.querySelector('img[src="/favicon.svg"]')).toBeInTheDocument();
    expect(within(appHeader).getByText('Owl')).toBeInTheDocument();
    expect(within(appHeader).getByRole('button', { name: 'Sign Out' })).toBeInTheDocument();
    expect(window.localStorage.getItem('owl.sessionToken')).toBe('owl_sess_abc123');
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/v1/auth/login',
      expect.objectContaining({ method: 'POST', credentials: 'same-origin' }),
    );

    await user.click(screen.getByRole('link', { name: 'Live Wall' }));
    expect(await screen.findByRole('heading', { name: 'Live Wall' })).toBeInTheDocument();
  });

  it('supports API Key sign-in tab and hides OAuth2 button when disabled', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const headers = (init?.headers ?? {}) as Record<string, string>;
      if (url === '/api/v1/auth/me') {
        if (headers['X-API-Key'] === 'owl_testkey123') {
          return jsonResponse({
            kind: 'api_key',
            id: 'key-1',
            username: 'automation',
            display_name: 'Automation Key',
            role: 'viewer',
            auth_provider: 'api_key',
          });
        }
        return jsonResponse({ error: { code: 'unauthorized', message: 'Unauthorized' } }, 401);
      }
      if (url === '/api/v1/auth/providers') {
        return jsonResponse({
          local_enabled: true,
          oauth2: { enabled: false, provider_name: '', login_url: '' },
        });
      }
      if (url === '/api/v1/auth/stream-token') {
        return jsonResponse({ token: 'st_key', expires_at: '2026-12-30T00:00:00Z' });
      }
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
          rtsp_relay: { enabled: false, listen_addr: '' },
        });
      }
      if (url === '/api/v1/cameras') {
        return jsonResponse({ cameras: [] });
      }
      return jsonResponse({}, 404);
    });

    const user = userEvent.setup();
    renderApp();

    expect(await screen.findByText('Sign in to Owl')).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.queryByRole('link', { name: /Sign in with/i })).not.toBeInTheDocument();
    });

    await user.click(screen.getByRole('tab', { name: 'API Key' }));
    await user.type(screen.getByLabelText(/API Key/i), 'owl_testkey123');
    await user.click(screen.getByRole('button', { name: 'Sign In' }));

    expect(await screen.findByRole('heading', { name: 'Overview' })).toBeInTheDocument();
    expect(window.localStorage.getItem('owl.apiKey')).toBe('owl_testkey123');
    // Viewer role does not see System nav entry
    expect(screen.queryByRole('link', { name: 'System' })).not.toBeInTheDocument();
  });

  it('bootstraps cookie-only OAuth2 sessions when localStorage is empty and recovers from stale tokens', async () => {
    window.localStorage.setItem('owl.sessionToken', 'owl_sess_stale');
    let meCalls = 0;

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const headers = (init?.headers ?? {}) as Record<string, string>;
      if (url === '/api/v1/auth/me') {
        meCalls += 1;
        if (headers.Authorization === 'Bearer owl_sess_stale') {
          return jsonResponse({ error: { code: 'unauthorized', message: 'Expired' } }, 401);
        }
        return jsonResponse({
          kind: 'user',
          id: 'usr-oauth',
          username: 'oauth-alice',
          display_name: 'Alice OAuth',
          role: 'relay',
          auth_provider: 'oauth2',
        });
      }
      if (url === '/api/v1/auth/stream-token') {
        return jsonResponse({ token: 'st_oauth_1', expires_at: '2026-12-30T00:00:00Z' });
      }
      if (url === '/api/v1/overview') {
        return jsonResponse({ error: { code: 'forbidden', message: 'Forbidden' } }, 403);
      }
      if (url === '/api/v1/cameras') {
        return jsonResponse({ cameras: [] });
      }
      return jsonResponse({}, 404);
    });

    renderApp();

    expect(await screen.findByRole('heading', { name: 'Live Wall' })).toBeInTheDocument();
    expect(meCalls).toBe(2);
    expect(window.localStorage.getItem('owl.sessionToken')).toBeNull();
    // Relay role redirects to Live Wall and hides Overview, Recordings, Events, and System links
    expect(screen.queryByRole('link', { name: 'Overview' })).not.toBeInTheDocument();
    expect(screen.queryByRole('link', { name: 'Recordings' })).not.toBeInTheDocument();
    expect(screen.queryByRole('link', { name: 'Events' })).not.toBeInTheDocument();
    expect(screen.queryByRole('link', { name: 'System' })).not.toBeInTheDocument();
  });
});
