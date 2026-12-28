import { useColorScheme } from '@mui/material/styles';
import Stack from '@mui/material/Stack';
import ToggleButton, { type ToggleButtonProps } from '@mui/material/ToggleButton';
import ToggleButtonGroup from '@mui/material/ToggleButtonGroup';
import Tooltip from '@mui/material/Tooltip';
import DarkModeOutlinedIcon from '@mui/icons-material/DarkModeOutlined';
import LightModeOutlinedIcon from '@mui/icons-material/LightModeOutlined';
import SettingsBrightnessOutlinedIcon from '@mui/icons-material/SettingsBrightnessOutlined';
import { useI18n, type Locale } from '../i18n/context';
import type { ThemeMode } from '../theme/context';

function TooltipToggleButton({ tooltip, ...props }: ToggleButtonProps & { tooltip: string }) {
  return (
    <Tooltip title={tooltip}>
      <ToggleButton {...props} />
    </Tooltip>
  );
}

const CONTROL_BTN_SX = {
  height: 28,
  minWidth: { xs: 26, sm: 28 },
  py: 0,
  px: { xs: 0.5, sm: 0.75 },
  fontSize: '0.72rem',
  whiteSpace: 'nowrap',
  flexShrink: 0,
} as const;

export function ThemeLangControls() {
  const { locale, setLocale, t } = useI18n();
  const { mode, setMode } = useColorScheme();

  const onThemeChange = (_: unknown, next: ThemeMode | null) => {
    if (next) {
      setMode(next);
    }
  };

  const onLocaleChange = (_: unknown, next: Locale | null) => {
    if (next) {
      setLocale(next);
    }
  };

  return (
    <Stack
      direction="row"
      spacing={{ xs: 0.5, sm: 0.75 }}
      alignItems="center"
      sx={{ flexShrink: 0 }}
    >
      <ToggleButtonGroup
        size="small"
        exclusive
        value={mode ?? 'system'}
        onChange={onThemeChange}
        aria-label={t('theme.label')}
      >
        <TooltipToggleButton
          value="light"
          aria-label={t('theme.light')}
          tooltip={t('theme.light')}
          sx={CONTROL_BTN_SX}
        >
          <LightModeOutlinedIcon sx={{ fontSize: 15 }} />
        </TooltipToggleButton>
        <TooltipToggleButton
          value="system"
          aria-label={t('theme.system')}
          tooltip={t('theme.system')}
          sx={CONTROL_BTN_SX}
        >
          <SettingsBrightnessOutlinedIcon sx={{ fontSize: 15 }} />
        </TooltipToggleButton>
        <TooltipToggleButton
          value="dark"
          aria-label={t('theme.dark')}
          tooltip={t('theme.dark')}
          sx={CONTROL_BTN_SX}
        >
          <DarkModeOutlinedIcon sx={{ fontSize: 15 }} />
        </TooltipToggleButton>
      </ToggleButtonGroup>

      <ToggleButtonGroup
        size="small"
        exclusive
        value={locale}
        onChange={onLocaleChange}
        aria-label={t('lang.label')}
      >
        <ToggleButton
          value="en"
          aria-label={t('lang.en')}
          sx={{ ...CONTROL_BTN_SX, px: { xs: 0.75, sm: 0.95 } }}
        >
          {t('lang.shortEn')}
        </ToggleButton>
        <ToggleButton
          value="zh"
          aria-label={t('lang.zh')}
          sx={{ ...CONTROL_BTN_SX, px: { xs: 0.75, sm: 0.95 } }}
        >
          {t('lang.shortZh')}
        </ToggleButton>
      </ToggleButtonGroup>
    </Stack>
  );
}
