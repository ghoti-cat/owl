import type { ReactNode } from 'react';
import AppBar from '@mui/material/AppBar';
import Box from '@mui/material/Box';
import Stack from '@mui/material/Stack';
import Toolbar from '@mui/material/Toolbar';
import Typography from '@mui/material/Typography';
import { useI18n } from '../i18n/context';
import { getOwlSurfaces } from '../theme/palette';
import { ThemeLangControls } from './ThemeLangControls';

function BrandHeader({ compact = false }: { compact?: boolean }) {
  const { t } = useI18n();
  const iconSize = compact ? 22 : 24;
  return (
    <Stack direction="row" spacing={1} alignItems="center">
      <Box
        component="img"
        src="/favicon.svg"
        alt=""
        sx={{ width: iconSize, height: iconSize, flexShrink: 0, display: 'block' }}
      />
      <Typography
        variant={compact ? 'subtitle1' : 'h6'}
        color="text.primary"
        sx={{ fontWeight: 700, letterSpacing: '-0.025em', lineHeight: 1 }}
      >
        {t('app.name')}
      </Typography>
    </Stack>
  );
}

interface TopBarProps {
  leading?: ReactNode;
  trailing?: ReactNode;
  hideControls?: boolean;
  hasSidebar?: boolean;
}

export function TopBar({
  leading,
  trailing,
  hideControls = false,
  hasSidebar = false,
}: TopBarProps) {
  // Center the 26px logo on the sidebar icons, 39px from the left edge.
  const brandInset = hasSidebar ? 26 : 12;

  return (
    <AppBar
      position="sticky"
      color="inherit"
      elevation={0}
      sx={(theme) => ({
        bgcolor: getOwlSurfaces(theme).chrome,
        borderBottom: 1,
        borderColor: 'divider',
        flexShrink: 0,
        pt: 'env(safe-area-inset-top, 0px)',
      })}
    >
      <Toolbar
        variant="dense"
        disableGutters
        sx={{
          minHeight: 56,
          pl: `max(${brandInset}px, env(safe-area-inset-left, 0px))`,
          pr: {
            xs: 'max(12px, env(safe-area-inset-right, 0px))',
            md: 'max(20px, env(safe-area-inset-right, 0px))',
          },
          justifyContent: 'space-between',
          gap: 1,
        }}
      >
        <Stack direction="row" spacing={1} alignItems="center" sx={{ minWidth: 0 }}>
          {leading}
          <BrandHeader />
        </Stack>

        <Stack direction="row" spacing={1} alignItems="center" sx={{ flexShrink: 0 }}>
          {!hideControls && <ThemeLangControls />}
          {trailing}
        </Stack>
      </Toolbar>
    </AppBar>
  );
}
