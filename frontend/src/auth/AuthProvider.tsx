import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react';
import { api, setClientApiKey, setClientSessionToken } from '../api/client';
import type { AuthPrincipal } from '../api/types';
import { readLocalStorage, writeLocalStorage } from '../utils/storage';
import { API_KEY_STORAGE_KEY, AuthContext, SESSION_TOKEN_STORAGE_KEY } from './context';

async function fetchStreamTokenSafe(): Promise<string> {
  try {
    const res = await api.createStreamToken();
    return res.token;
  } catch {
    return '';
  }
}

export function AuthProvider({ children }: { children: ReactNode }) {
  const [me, setMe] = useState<AuthPrincipal | null>(null);
  const [loading, setLoading] = useState(true);
  const [streamToken, setStreamToken] = useState('');

  const refreshStreamToken = useCallback(async (): Promise<string> => {
    const token = await fetchStreamTokenSafe();
    if (token) {
      setStreamToken(token);
    }
    return token;
  }, []);

  useEffect(() => {
    let active = true;

    const bootstrap = async () => {
      const savedSession = readLocalStorage(SESSION_TOKEN_STORAGE_KEY);
      const savedKey = readLocalStorage(API_KEY_STORAGE_KEY);
      setClientSessionToken(savedSession);
      setClientApiKey(savedKey);

      const clearStoredCredentials = () => {
        setClientSessionToken('');
        setClientApiKey('');
        writeLocalStorage(SESSION_TOKEN_STORAGE_KEY, '');
        writeLocalStorage(API_KEY_STORAGE_KEY, '');
      };

      let principal: AuthPrincipal | null = null;
      try {
        principal = await api.getAuthMe();
      } catch {
        // If stored token/key was stale, clear it and retry once so an active OAuth2 cookie session succeeds.
        if (savedSession || savedKey) {
          clearStoredCredentials();
          try {
            principal = await api.getAuthMe();
          } catch {
            principal = null;
          }
        }
      }

      if (!active) return;

      if (!principal) {
        clearStoredCredentials();
        setMe(null);
        setStreamToken('');
        setLoading(false);
        return;
      }

      const token = await fetchStreamTokenSafe();
      if (!active) return;
      setStreamToken(token);
      setMe(principal);
      setLoading(false);
    };

    void bootstrap();

    return () => {
      active = false;
    };
  }, []);

  // Periodically renew the short-lived stream token while authenticated.
  useEffect(() => {
    if (!me) return undefined;
    const timer = window.setInterval(
      () => {
        void refreshStreamToken();
      },
      10 * 60 * 1000,
    );
    return () => window.clearInterval(timer);
  }, [me, refreshStreamToken]);

  const signInLocal = useCallback(async (username: string, password: string) => {
    const res = await api.login(username.trim(), password);
    setClientApiKey('');
    writeLocalStorage(API_KEY_STORAGE_KEY, '');
    setClientSessionToken(res.token);
    writeLocalStorage(SESSION_TOKEN_STORAGE_KEY, res.token);
    const token = await fetchStreamTokenSafe();
    setStreamToken(token);
    setMe(res.principal);
  }, []);

  const signInApiKey = useCallback(async (rawKey: string) => {
    const trimmed = rawKey.trim();
    const principal = await api.getAuthMe({ apiKey: trimmed, sessionToken: '' });
    setClientSessionToken('');
    writeLocalStorage(SESSION_TOKEN_STORAGE_KEY, '');
    setClientApiKey(trimmed);
    writeLocalStorage(API_KEY_STORAGE_KEY, trimmed);
    const token = await fetchStreamTokenSafe();
    setStreamToken(token);
    setMe(principal);
  }, []);

  const signOut = useCallback(async () => {
    try {
      await api.logout();
    } catch {
      // Ignore logout network/status errors when clearing local state
    }
    setClientSessionToken('');
    setClientApiKey('');
    writeLocalStorage(SESSION_TOKEN_STORAGE_KEY, '');
    writeLocalStorage(API_KEY_STORAGE_KEY, '');
    setMe(null);
    setStreamToken('');
  }, []);

  const isAdmin = me?.role === 'admin';

  const value = useMemo(
    () => ({
      me,
      loading,
      isAdmin,
      streamToken,
      refreshStreamToken,
      signInLocal,
      signInApiKey,
      signOut,
    }),
    [me, loading, isAdmin, streamToken, refreshStreamToken, signInLocal, signInApiKey, signOut],
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}
