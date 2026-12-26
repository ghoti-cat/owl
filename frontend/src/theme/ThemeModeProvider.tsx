import { useEffect, useMemo, type ReactNode } from 'react';
import CssBaseline from '@mui/material/CssBaseline';
import { ThemeProvider } from '@mui/material/styles';
import { useI18n } from '../i18n/context';
import { THEME_STORAGE_KEY, useThemeMode } from './context';
import { createOwlTheme, DARK_SURFACES, LIGHT_SURFACES } from './palette';

function ThemeColorSync() {
  const { resolvedMode } = useThemeMode();

  useEffect(() => {
    if (typeof document === 'undefined') return;
    const color = resolvedMode === 'dark' ? DARK_SURFACES.chrome : LIGHT_SURFACES.chrome;
    const existing = document.querySelectorAll<HTMLMetaElement>('meta[name="theme-color"]');
    if (existing.length === 0) {
      const meta = document.createElement('meta');
      meta.name = 'theme-color';
      meta.content = color;
      document.head.appendChild(meta);
      return;
    }
    existing.forEach((meta) => {
      meta.content = color;
    });
  }, [resolvedMode]);

  return null;
}

export function ThemeModeProvider({ children }: { children: ReactNode }) {
  const { locale } = useI18n();
  const theme = useMemo(() => createOwlTheme(locale), [locale]);

  return (
    <ThemeProvider theme={theme} defaultMode="system" modeStorageKey={THEME_STORAGE_KEY} noSsr>
      <CssBaseline />
      <ThemeColorSync />
      {children}
    </ThemeProvider>
  );
}
