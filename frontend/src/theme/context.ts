import { useColorScheme, type PaletteMode } from '@mui/material/styles';

export type ThemeMode = 'light' | 'dark' | 'system';

export const THEME_STORAGE_KEY = 'owl.theme';

export function useThemeMode(): {
  mode: ThemeMode;
  resolvedMode: PaletteMode;
  setMode: (next: ThemeMode) => void;
} {
  const { mode, systemMode, setMode } = useColorScheme();
  const effectiveMode: ThemeMode = mode ?? 'system';
  const resolvedMode: PaletteMode =
    effectiveMode === 'system' ? (systemMode ?? 'light') : effectiveMode;
  return { mode: effectiveMode, resolvedMode, setMode };
}
