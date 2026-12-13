import type {} from '@mui/material/themeCssVarsAugmentation';
import { enUS, zhCN } from '@mui/material/locale';
import { createTheme } from '@mui/material/styles';
import type { Locale } from '../i18n/context';

export const MONO_FONT_FAMILY =
  "'Noto Sans Mono', 'JetBrains Mono', ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace";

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
              main: '#0284c7',
            },
            warning: {
              main: '#b45309',
              dark: '#92400e',
              contrastText: '#ffffff',
            },
            error: {
              main: '#dc2626',
              dark: '#b91c1c',
            },
            success: {
              main: '#047857',
              dark: '#065f46',
              contrastText: '#ffffff',
            },
            background: {
              default: '#f3f8f7',
              paper: '#ffffff',
            },
            divider: 'rgba(13, 59, 51, 0.10)',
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
              main: '#38bdf8',
            },
            warning: {
              main: '#fbbf24',
              dark: '#f59e0b',
              contrastText: '#06201b',
            },
            error: {
              main: '#f87171',
              dark: '#ef4444',
            },
            success: {
              main: '#34d399',
              dark: '#10b981',
              contrastText: '#06201b',
            },
            background: {
              default: '#0a1211',
              paper: '#101c1a',
            },
            divider: 'rgba(94, 234, 212, 0.15)',
          },
        },
      },
      shape: {
        borderRadius: 10,
      },
      typography: {
        fontFamily:
          "'Noto Sans', 'Noto Sans SC', -apple-system, BlinkMacSystemFont, 'PingFang SC', 'Microsoft YaHei', sans-serif",
        h4: { fontWeight: 700, letterSpacing: '-0.02em' },
        h5: { fontWeight: 700, letterSpacing: '-0.015em' },
        h6: { fontWeight: 600, letterSpacing: '-0.01em' },
        subtitle1: { fontWeight: 600 },
        button: { textTransform: 'none', fontWeight: 600 },
      },
      components: {
        MuiCssBaseline: {
          styleOverrides: {
            'html, body': {
              textAutospace: 'normal',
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
              borderColor: 'rgba(13, 59, 51, 0.12)',
              ...theme.applyStyles('dark', {
                borderColor: 'rgba(94, 234, 212, 0.17)',
              }),
            }),
          },
        },
        MuiCard: {
          defaultProps: { variant: 'outlined' },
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
        MuiTableCell: {
          styleOverrides: {
            head: ({ theme }) => ({
              fontWeight: 600,
              fontSize: '0.75rem',
              textTransform: 'uppercase',
              letterSpacing: '0.04em',
              whiteSpace: 'nowrap',
              color: '#3d5a54',
              backgroundColor: '#ecf4f2',
              ...theme.applyStyles('dark', {
                color: '#94b8b0',
                backgroundColor: 'rgba(16, 28, 26, 0.76)',
              }),
            }),
            body: {
              verticalAlign: 'middle',
            },
          },
        },
        MuiButton: {
          styleOverrides: {
            root: { whiteSpace: 'nowrap' },
            startIcon: {
              marginRight: 4,
              marginLeft: -2,
              '&.MuiButton-iconSizeSmall': {
                marginRight: 3,
              },
            },
            endIcon: {
              marginLeft: 4,
              marginRight: -2,
            },
            iconSizeSmall: {
              '& > *:first-of-type': {
                fontSize: 16,
              },
            },
          },
        },
        MuiTab: {
          styleOverrides: {
            root: {
              textTransform: 'none',
              fontWeight: 600,
              '& .MuiTab-iconWrapper': {
                marginRight: 4,
              },
            },
          },
        },
        MuiChip: {
          styleOverrides: {
            root: { fontWeight: 500, whiteSpace: 'nowrap' },
            iconSmall: {
              marginLeft: '7px',
              marginRight: '-4px',
            },
          },
        },
        MuiDialogTitle: {
          styleOverrides: {
            root: { overflowWrap: 'anywhere', wordBreak: 'break-word' },
          },
        },
        MuiDialogContent: {
          styleOverrides: {
            root: { overflowWrap: 'anywhere', wordBreak: 'break-word' },
          },
        },
      },
    },
    locale === 'zh' ? zhCN : enUS,
  );
}
