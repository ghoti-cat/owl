import { createContext, useContext } from 'react';
import type { AuthPrincipal } from '../api/types';

export const SESSION_TOKEN_STORAGE_KEY = 'owl.sessionToken';
export const API_KEY_STORAGE_KEY = 'owl.apiKey';

interface AuthContextValue {
  me: AuthPrincipal | null;
  loading: boolean;
  isAdmin: boolean;
  streamToken: string;
  refreshStreamToken: () => Promise<string>;
  signInLocal: (username: string, password: string) => Promise<void>;
  signInApiKey: (rawKey: string) => Promise<void>;
  signOut: () => Promise<void>;
}

export const AuthContext = createContext<AuthContextValue | null>(null);

export function useAuth(): AuthContextValue {
  const ctx = useContext(AuthContext);
  if (!ctx) {
    throw new Error('useAuth must be used within AuthProvider');
  }
  return ctx;
}
