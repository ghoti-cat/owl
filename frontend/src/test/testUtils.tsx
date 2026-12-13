import type { ReactElement, ReactNode } from 'react';
import { render, type RenderResult } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { vi } from 'vitest';
import { AuthProvider } from '../auth/AuthProvider';
import { AuthContext } from '../auth/context';
import { NotificationProvider } from '../components/common/NotificationProvider';
import { I18nProvider } from '../i18n/I18nProvider';
import { RealtimeProvider } from '../realtime/RealtimeProvider';
import { ThemeModeProvider } from '../theme/ThemeModeProvider';

export function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

interface RenderWithProvidersOptions {
  initialEntry?: string;
  streamToken?: string;
  isAdmin?: boolean;
  useRealAuth?: boolean;
  browserLanguage?: string | null;
}

export function renderWithProviders(
  element: ReactElement,
  options: RenderWithProvidersOptions | string = {},
): RenderResult {
  const opts: RenderWithProvidersOptions =
    typeof options === 'string' ? { initialEntry: options } : options;
  const {
    initialEntry = '/',
    streamToken = 'st_test_tok',
    isAdmin = true,
    useRealAuth = false,
    browserLanguage = 'en-US',
  } = opts;

  if (browserLanguage !== null) {
    vi.spyOn(window.navigator, 'language', 'get').mockReturnValue(browserLanguage);
  }

  function Wrapper({ children }: { children: ReactNode }) {
    const inner = (
      <RealtimeProvider>
        <MemoryRouter initialEntries={[initialEntry]}>{children}</MemoryRouter>
      </RealtimeProvider>
    );
    const withAuth = useRealAuth ? (
      <AuthProvider>{inner}</AuthProvider>
    ) : (
      <AuthContext.Provider
        value={{
          me: {
            kind: 'user',
            id: 'usr-admin',
            username: 'admin',
            display_name: 'Admin',
            role: isAdmin ? 'admin' : 'viewer',
            auth_provider: 'local',
          },
          loading: false,
          isAdmin,
          streamToken,
          refreshStreamToken: async () => streamToken,
          signInLocal: async () => undefined,
          signInApiKey: async () => undefined,
          signOut: async () => undefined,
        }}
      >
        {inner}
      </AuthContext.Provider>
    );

    return (
      <I18nProvider>
        <ThemeModeProvider>
          <NotificationProvider>{withAuth}</NotificationProvider>
        </ThemeModeProvider>
      </I18nProvider>
    );
  }

  return render(element, { wrapper: Wrapper });
}
