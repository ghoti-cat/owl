import type {} from '@mui/material/themeCssVarsAugmentation';
import { enUS, zhCN } from '@mui/material/locale';
import { alpha, createTheme, type PaletteMode, type Theme } from '@mui/material/styles';
import type { Locale } from '../i18n/context';

const UI_FONT_FAMILY =
  "'Inter', 'SF Pro Text', -apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', 'Noto Sans SC', 'Noto Sans', 'Microsoft YaHei', sans-serif";

export const MONO_FONT_FAMILY =
  "'JetBrains Mono', 'SF Mono', 'Cascadia Mono', 'Fira Code', 'Noto Sans Mono', ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace";

interface OwlSurfaces {
  canvas: string;
  chrome: string;
  paper: string;
  elevated: string;
  recessed: string;
  tableHead: string;
  overlay: string;
  border: string;
  borderStrong: string;
  floatingShadow: string;
}

export const DARK_SURFACES: OwlSurfaces = {
  canvas: '#0a0d12',
  chrome: '#0e1219',
  paper: '#121721',
  elevated: '#171d29',
  recessed: '#0c1017',
  tableHead: '#161c28',
  overlay: '#1a2130',
  border: 'rgba(148, 163, 184, 0.14)',
  borderStrong: 'rgba(148, 163, 184, 0.24)',
  floatingShadow:
    '0 20px 44px -10px rgba(0, 0, 0, 0.68), 0 8px 18px -6px rgba(0, 0, 0, 0.48), 0 0 0 1px rgba(148, 163, 184, 0.14)',
};

export const LIGHT_SURFACES: OwlSurfaces = {
  canvas: '#f4f6f9',
  chrome: '#ffffff',
  paper: '#ffffff',
  elevated: '#f8fafc',
  recessed: '#f1f5f9',
  tableHead: '#f8fafc',
  overlay: '#ffffff',
  border: 'rgba(15, 23, 42, 0.09)',
  borderStrong: 'rgba(15, 23, 42, 0.18)',
  floatingShadow:
    '0 18px 38px -10px rgba(15, 23, 42, 0.14), 0 6px 14px -4px rgba(15, 23, 42, 0.08), 0 0 0 1px rgba(15, 23, 42, 0.06)',
};

export function getOwlSurfaces(modeOrTheme: PaletteMode | Theme): OwlSurfaces {
  const mode = typeof modeOrTheme === 'string' ? modeOrTheme : modeOrTheme.palette.mode;
  return mode === 'dark' ? DARK_SURFACES : LIGHT_SURFACES;
}

export type AccessibleTone = 'primary' | 'secondary' | 'info' | 'success' | 'warning' | 'error';

export function accessibleToneColor(theme: Theme, tone: AccessibleTone): string {
  const paletteTone = theme.palette[tone];
  return theme.palette.mode === 'light' ? paletteTone.dark : paletteTone.main;
}

function buildChipToneStyle(
  theme: Theme,
  lightMain: string,
  lightText: string,
  darkMain: string,
  darkText: string,
) {
  return {
    backgroundColor: alpha(lightMain, 0.08),
    borderColor: alpha(lightMain, 0.25),
    color: lightText,
    '& .MuiChip-icon': { color: 'inherit' },
    '&.MuiChip-clickable:hover': {
      backgroundColor: alpha(lightMain, 0.14),
    },
    ...theme.applyStyles('dark', {
      backgroundColor: alpha(darkMain, 0.13),
      borderColor: alpha(darkMain, 0.32),
      color: darkText,
      '&.MuiChip-clickable:hover': {
        backgroundColor: alpha(darkMain, 0.2),
      },
    }),
  };
}

export function createOwlTheme(locale: Locale = 'en') {
  return createTheme(
    {
      colorSchemes: {
        light: {
          palette: {
            primary: {
              main: '#007a62',
              light: '#00b894',
              dark: '#005f4c',
              contrastText: '#ffffff',
            },
            secondary: {
              main: '#64748b',
              light: '#94a3b8',
              dark: '#475569',
            },
            info: {
              main: '#0284c7',
              light: '#0ea5e9',
              dark: '#0369a1',
            },
            warning: {
              main: '#b45309',
              light: '#f59e0b',
              dark: '#92400e',
              contrastText: '#ffffff',
            },
            error: {
              main: '#dc2626',
              light: '#ef4444',
              dark: '#b91c1c',
            },
            success: {
              main: '#047857',
              light: '#10b981',
              dark: '#065f46',
              contrastText: '#ffffff',
            },
            text: {
              primary: '#0f172a',
              secondary: '#475569',
              disabled: '#94a3b8',
            },
            action: {
              hover: 'rgba(15, 23, 42, 0.035)',
              selected: 'rgba(15, 23, 42, 0.06)',
            },
            background: {
              default: LIGHT_SURFACES.canvas,
              paper: LIGHT_SURFACES.paper,
            },
            divider: LIGHT_SURFACES.border,
          },
        },
        dark: {
          palette: {
            primary: {
              main: '#26d0ae',
              light: '#5eead4',
              dark: '#00b894',
              contrastText: '#06201b',
            },
            secondary: {
              main: '#94a3b8',
              light: '#cbd5e1',
              dark: '#94a3b8',
            },
            info: {
              main: '#38bdf8',
              light: '#7dd3fc',
              dark: '#0284c7',
            },
            warning: {
              main: '#fbbf24',
              light: '#fcd34d',
              dark: '#f59e0b',
              contrastText: '#06201b',
            },
            error: {
              main: '#f87171',
              light: '#fca5a5',
              dark: '#ef4444',
            },
            success: {
              main: '#34d399',
              light: '#6ee7b7',
              dark: '#10b981',
              contrastText: '#06201b',
            },
            text: {
              primary: '#f1f5f9',
              secondary: '#94a3b8',
              disabled: '#64748b',
            },
            action: {
              hover: 'rgba(148, 163, 184, 0.06)',
              selected: 'rgba(148, 163, 184, 0.11)',
            },
            background: {
              default: DARK_SURFACES.canvas,
              paper: DARK_SURFACES.paper,
            },
            divider: DARK_SURFACES.border,
          },
        },
      },
      shape: {
        borderRadius: 6,
      },
      typography: {
        fontFamily: UI_FONT_FAMILY,
        h4: { fontWeight: 700, letterSpacing: '-0.025em', lineHeight: 1.2 },
        h5: { fontWeight: 700, letterSpacing: '-0.02em', lineHeight: 1.25 },
        h6: { fontWeight: 600, letterSpacing: '-0.015em', lineHeight: 1.3 },
        subtitle1: { fontWeight: 600, letterSpacing: '-0.01em' },
        subtitle2: { fontWeight: 600, letterSpacing: '-0.005em' },
        body2: { fontSize: '0.84375rem', lineHeight: 1.48 },
        caption: { fontSize: '0.75rem', lineHeight: 1.4 },
        button: { textTransform: 'none', fontWeight: 600, letterSpacing: '-0.005em' },
      },
      components: {
        MuiCssBaseline: {
          styleOverrides: {
            'html, body': {
              textAutospace: 'normal',
            },
            body: {
              fontFeatureSettings: "'cv02', 'cv03', 'cv04', 'cv11'",
              WebkitFontSmoothing: 'antialiased',
              MozOsxFontSmoothing: 'grayscale',
            },
          },
        },
        MuiPaper: {
          defaultProps: { elevation: 0 },
          styleOverrides: {
            root: {
              backgroundImage: 'none',
            },
            outlined: ({ theme }) => ({
              borderColor: LIGHT_SURFACES.border,
              ...theme.applyStyles('dark', {
                borderColor: DARK_SURFACES.border,
              }),
            }),
          },
        },
        MuiBackdrop: {
          styleOverrides: {
            root: {
              '&:not(.MuiBackdrop-invisible)': {
                backgroundColor: 'rgba(6, 10, 16, 0.58)',
                backdropFilter: 'blur(3px)',
              },
            },
          },
        },
        MuiCard: {
          defaultProps: { variant: 'outlined' },
          styleOverrides: {
            root: ({ theme }) => ({
              borderRadius: 8,
              borderColor: LIGHT_SURFACES.border,
              ...theme.applyStyles('dark', {
                borderColor: DARK_SURFACES.border,
              }),
            }),
          },
        },
        MuiCardContent: {
          styleOverrides: {
            root: {
              padding: 16,
              '&:last-child': {
                paddingBottom: 16,
              },
            },
          },
        },
        MuiDialog: {
          styleOverrides: {
            paper: ({ theme }) => ({
              borderRadius: 8,
              backgroundColor: LIGHT_SURFACES.overlay,
              border: `1px solid ${LIGHT_SURFACES.border}`,
              boxShadow: LIGHT_SURFACES.floatingShadow,
              ...theme.applyStyles('dark', {
                backgroundColor: DARK_SURFACES.overlay,
                border: `1px solid ${DARK_SURFACES.border}`,
                boxShadow: DARK_SURFACES.floatingShadow,
              }),
            }),
            paperFullScreen: {
              borderRadius: 0,
              border: 'none',
            },
          },
        },
        MuiPopover: {
          styleOverrides: {
            paper: ({ theme }) => ({
              borderRadius: 6,
              backgroundColor: LIGHT_SURFACES.overlay,
              border: `1px solid ${LIGHT_SURFACES.border}`,
              boxShadow: LIGHT_SURFACES.floatingShadow,
              ...theme.applyStyles('dark', {
                backgroundColor: DARK_SURFACES.overlay,
                border: `1px solid ${DARK_SURFACES.border}`,
                boxShadow: DARK_SURFACES.floatingShadow,
              }),
            }),
          },
        },
        MuiDrawer: {
          styleOverrides: {
            paper: ({ theme }) => ({
              backgroundColor: LIGHT_SURFACES.overlay,
              borderColor: LIGHT_SURFACES.border,
              boxShadow: LIGHT_SURFACES.floatingShadow,
              ...theme.applyStyles('dark', {
                backgroundColor: DARK_SURFACES.overlay,
                borderColor: DARK_SURFACES.border,
                boxShadow: DARK_SURFACES.floatingShadow,
              }),
            }),
          },
        },
        MuiOutlinedInput: {
          styleOverrides: {
            root: ({ theme }) => ({
              borderRadius: 6,
              backgroundColor: LIGHT_SURFACES.paper,
              transition: 'background-color 150ms ease, box-shadow 150ms ease',
              '& .MuiOutlinedInput-notchedOutline': {
                borderColor: LIGHT_SURFACES.borderStrong,
              },
              '&:hover .MuiOutlinedInput-notchedOutline': {
                borderColor: 'rgba(15, 23, 42, 0.3)',
              },
              '&.Mui-focused': {
                backgroundColor: '#ffffff',
                boxShadow: '0 0 0 3px rgba(0, 122, 98, 0.12)',
              },
              ...theme.applyStyles('dark', {
                backgroundColor: DARK_SURFACES.recessed,
                '& .MuiOutlinedInput-notchedOutline': {
                  borderColor: DARK_SURFACES.borderStrong,
                },
                '&:hover .MuiOutlinedInput-notchedOutline': {
                  borderColor: 'rgba(148, 163, 184, 0.38)',
                },
                '&.Mui-focused': {
                  backgroundColor: DARK_SURFACES.paper,
                  boxShadow: '0 0 0 3px rgba(38, 208, 174, 0.16)',
                },
              }),
            }),
          },
        },
        MuiFormHelperText: {
          styleOverrides: {
            root: {
              marginLeft: 2,
              marginRight: 2,
              marginTop: 5,
              lineHeight: 1.45,
            },
          },
        },
        MuiAlert: {
          styleOverrides: {
            root: ({ theme }) => ({
              borderRadius: 6,
              alignItems: 'flex-start',
              border: `1px solid ${LIGHT_SURFACES.border}`,
              ...theme.applyStyles('dark', {
                border: `1px solid ${DARK_SURFACES.border}`,
              }),
            }),
            standardInfo: ({ theme }) => ({
              borderColor: 'rgba(2, 132, 199, 0.22)',
              ...theme.applyStyles('dark', {
                backgroundColor: 'rgba(14, 116, 144, 0.13)',
                borderColor: 'rgba(56, 189, 248, 0.26)',
              }),
            }),
            standardSuccess: ({ theme }) => ({
              borderColor: 'rgba(4, 120, 87, 0.22)',
              ...theme.applyStyles('dark', {
                backgroundColor: 'rgba(16, 185, 129, 0.12)',
                borderColor: 'rgba(52, 211, 153, 0.26)',
              }),
            }),
            standardWarning: ({ theme }) => ({
              borderColor: 'rgba(180, 83, 9, 0.24)',
              ...theme.applyStyles('dark', {
                backgroundColor: 'rgba(245, 158, 11, 0.12)',
                borderColor: 'rgba(251, 191, 36, 0.28)',
              }),
            }),
            standardError: ({ theme }) => ({
              borderColor: 'rgba(220, 38, 38, 0.24)',
              ...theme.applyStyles('dark', {
                backgroundColor: 'rgba(239, 68, 68, 0.13)',
                borderColor: 'rgba(248, 113, 113, 0.28)',
              }),
            }),
          },
        },
        MuiTableCell: {
          styleOverrides: {
            sizeSmall: {
              paddingLeft: 12,
              paddingRight: 12,
            },
            head: ({ theme }) => ({
              fontWeight: 600,
              fontSize: '0.6875rem',
              textTransform: 'uppercase',
              letterSpacing: locale === 'zh' ? '0.02em' : '0.05em',
              whiteSpace: 'nowrap',
              color: '#475569',
              backgroundColor: LIGHT_SURFACES.tableHead,
              borderBottom: `1px solid ${LIGHT_SURFACES.border}`,
              paddingTop: 9,
              paddingBottom: 9,
              ...theme.applyStyles('dark', {
                color: '#94a3b8',
                backgroundColor: DARK_SURFACES.tableHead,
                borderBottom: `1px solid ${DARK_SURFACES.border}`,
              }),
            }),
            body: ({ theme }) => ({
              verticalAlign: 'middle',
              fontSize: '0.8125rem',
              paddingTop: 11,
              paddingBottom: 11,
              borderBottomColor: LIGHT_SURFACES.border,
              ...theme.applyStyles('dark', {
                borderBottomColor: DARK_SURFACES.border,
              }),
            }),
          },
        },
        MuiTableRow: {
          styleOverrides: {
            root: ({ theme }) => ({
              '&.MuiTableRow-hover:hover': {
                backgroundColor: 'rgba(15, 23, 42, 0.024)',
              },
              '&.Mui-selected': {
                backgroundColor: alpha('#007a62', 0.06),
                '&:hover': {
                  backgroundColor: alpha('#007a62', 0.09),
                },
              },
              ...theme.applyStyles('dark', {
                '&.MuiTableRow-hover:hover': {
                  backgroundColor: 'rgba(148, 163, 184, 0.045)',
                },
                '&.Mui-selected': {
                  backgroundColor: alpha('#26d0ae', 0.11),
                  '&:hover': {
                    backgroundColor: alpha('#26d0ae', 0.15),
                  },
                },
              }),
            }),
          },
        },
        MuiButton: {
          defaultProps: { disableElevation: true },
          styleOverrides: {
            root: {
              borderRadius: 6,
              whiteSpace: 'nowrap',
            },
            outlined: ({ theme }) => ({
              borderColor: LIGHT_SURFACES.borderStrong,
              '&:hover': {
                borderColor: 'rgba(15, 23, 42, 0.28)',
              },
              ...theme.applyStyles('dark', {
                borderColor: DARK_SURFACES.borderStrong,
                '&:hover': {
                  borderColor: 'rgba(148, 163, 184, 0.38)',
                },
              }),
            }),
            outlinedPrimary: ({ theme }) => ({
              color: '#0f172a',
              borderColor: LIGHT_SURFACES.borderStrong,
              '&:hover': {
                borderColor: 'rgba(15, 23, 42, 0.28)',
                backgroundColor: 'rgba(15, 23, 42, 0.035)',
              },
              ...theme.applyStyles('dark', {
                color: '#f1f5f9',
                borderColor: DARK_SURFACES.borderStrong,
                '&:hover': {
                  borderColor: 'rgba(148, 163, 184, 0.38)',
                  backgroundColor: 'rgba(148, 163, 184, 0.06)',
                },
              }),
            }),
            sizeSmall: {
              fontSize: '0.78125rem',
              paddingTop: 3,
              paddingBottom: 3,
            },
            startIcon: {
              marginRight: 5,
              marginLeft: -2,
              '&.MuiButton-iconSizeSmall': {
                marginRight: 4,
              },
            },
            endIcon: {
              marginLeft: 5,
              marginRight: -2,
            },
            iconSizeSmall: {
              '& > *:first-of-type': {
                fontSize: 16,
              },
            },
          },
        },
        MuiToggleButtonGroup: {
          styleOverrides: {
            root: ({ theme }) => ({
              backgroundColor: LIGHT_SURFACES.recessed,
              borderRadius: 6,
              ...theme.applyStyles('dark', {
                backgroundColor: DARK_SURFACES.recessed,
              }),
            }),
            grouped: ({ theme }) => ({
              borderColor: LIGHT_SURFACES.border,
              ...theme.applyStyles('dark', {
                borderColor: DARK_SURFACES.border,
              }),
            }),
          },
        },
        MuiToggleButton: {
          styleOverrides: {
            root: ({ theme }) => ({
              textTransform: 'none',
              fontWeight: 600,
              fontSize: '0.78125rem',
              color: '#475569',
              '&.Mui-selected': {
                color: '#0f172a',
                backgroundColor: LIGHT_SURFACES.paper,
                '&:hover': {
                  backgroundColor: '#f8fafc',
                },
              },
              ...theme.applyStyles('dark', {
                color: '#94a3b8',
                '&.Mui-selected': {
                  color: '#f8fafc',
                  backgroundColor: DARK_SURFACES.elevated,
                  '&:hover': {
                    backgroundColor: '#1e2636',
                  },
                },
              }),
            }),
          },
        },
        MuiLinearProgress: {
          styleOverrides: {
            root: ({ theme }) => ({
              backgroundColor: 'rgba(15, 23, 42, 0.08)',
              borderRadius: 3,
              ...theme.applyStyles('dark', {
                backgroundColor: 'rgba(148, 163, 184, 0.16)',
              }),
            }),
            bar: {
              borderRadius: 3,
            },
          },
        },
        MuiTabs: {
          styleOverrides: {
            root: { minHeight: 42 },
            indicator: { height: 2 },
          },
        },
        MuiTab: {
          styleOverrides: {
            root: {
              minHeight: 42,
              textTransform: 'none',
              fontWeight: 600,
              fontSize: '0.84375rem',
              '& .MuiTab-iconWrapper': {
                marginRight: 5,
              },
            },
          },
        },
        MuiChip: {
          styleOverrides: {
            root: {
              fontWeight: 600,
              whiteSpace: 'nowrap',
              borderRadius: 6,
              border: '1px solid transparent',
            },
            sizeSmall: {
              height: 22,
              fontSize: '0.72rem',
            },
            iconSmall: {
              marginLeft: '6px',
              marginRight: '-3px',
            },
            colorDefault: ({ theme }) => ({
              backgroundColor: LIGHT_SURFACES.recessed,
              borderColor: LIGHT_SURFACES.borderStrong,
              color: '#475569',
              '& .MuiChip-icon': { color: 'inherit' },
              ...theme.applyStyles('dark', {
                backgroundColor: DARK_SURFACES.recessed,
                borderColor: DARK_SURFACES.borderStrong,
                color: '#94a3b8',
              }),
            }),
            colorPrimary: ({ theme }) =>
              buildChipToneStyle(theme, '#007a62', '#005f4c', '#26d0ae', '#26d0ae'),
            colorSecondary: ({ theme }) =>
              buildChipToneStyle(theme, '#64748b', '#475569', '#94a3b8', '#cbd5e1'),
            colorInfo: ({ theme }) =>
              buildChipToneStyle(theme, '#0284c7', '#0369a1', '#38bdf8', '#38bdf8'),
            colorSuccess: ({ theme }) =>
              buildChipToneStyle(theme, '#047857', '#065f46', '#34d399', '#34d399'),
            colorWarning: ({ theme }) =>
              buildChipToneStyle(theme, '#b45309', '#92400e', '#fbbf24', '#fbbf24'),
            colorError: ({ theme }) =>
              buildChipToneStyle(theme, '#dc2626', '#b91c1c', '#f87171', '#f87171'),
          },
        },
        MuiDialogTitle: {
          styleOverrides: {
            root: {
              padding: '16px 22px',
              fontSize: '1.05rem',
              fontWeight: 600,
              overflowWrap: 'anywhere',
              wordBreak: 'break-word',
            },
          },
        },
        MuiDialogContent: {
          styleOverrides: {
            root: {
              padding: '18px 22px',
              overflowWrap: 'anywhere',
              wordBreak: 'break-word',
            },
          },
        },
        MuiDialogActions: {
          styleOverrides: {
            root: {
              padding: '12px 22px',
              gap: 4,
            },
          },
        },
      },
    },
    locale === 'zh' ? zhCN : enUS,
  );
}
