import { useState, type ReactNode } from 'react';
import { NavLink, useLocation } from 'react-router-dom';
import { alpha, useTheme } from '@mui/material/styles';
import useMediaQuery from '@mui/material/useMediaQuery';
import BottomNavigation from '@mui/material/BottomNavigation';
import BottomNavigationAction from '@mui/material/BottomNavigationAction';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Chip from '@mui/material/Chip';
import Divider from '@mui/material/Divider';
import Drawer from '@mui/material/Drawer';
import IconButton from '@mui/material/IconButton';
import List from '@mui/material/List';
import ListItemButton from '@mui/material/ListItemButton';
import ListItemIcon from '@mui/material/ListItemIcon';
import ListItemText from '@mui/material/ListItemText';
import Paper from '@mui/material/Paper';
import Stack from '@mui/material/Stack';
import Tooltip from '@mui/material/Tooltip';
import Typography from '@mui/material/Typography';
import DashboardOutlinedIcon from '@mui/icons-material/DashboardOutlined';
import DownloadOutlinedIcon from '@mui/icons-material/DownloadOutlined';
import GridViewOutlinedIcon from '@mui/icons-material/GridViewOutlined';
import LogoutIcon from '@mui/icons-material/Logout';
import MoreHorizIcon from '@mui/icons-material/MoreHoriz';
import NotificationsActiveOutlinedIcon from '@mui/icons-material/NotificationsActiveOutlined';
import PersonOutlineIcon from '@mui/icons-material/PersonOutline';
import SettingsOutlinedIcon from '@mui/icons-material/SettingsOutlined';
import VideoLibraryOutlinedIcon from '@mui/icons-material/VideoLibraryOutlined';
import VideocamOutlinedIcon from '@mui/icons-material/VideocamOutlined';
import { useAuth } from '../auth/context';
import { useI18n } from '../i18n/context';
import type { TranslationKey } from '../i18n/en';
import { PwaInstallDialog } from '../pwa/PwaInstallDialog';
import { usePwaInstall } from '../pwa/usePwaInstall';
import { getOwlSurfaces } from '../theme/palette';
import { formatRole } from '../utils/labels';
import { ThemeLangControls } from './ThemeLangControls';
import { TopBar } from './TopBar';

interface NavEntry {
  to: string;
  labelKey: TranslationKey;
  icon: ReactNode;
  adminOnly?: boolean;
  hideForRelay?: boolean;
}

const NAV_ENTRIES: NavEntry[] = [
  {
    to: '/',
    labelKey: 'nav.overview',
    icon: <DashboardOutlinedIcon sx={{ fontSize: 18 }} />,
    hideForRelay: true,
  },
  { to: '/live', labelKey: 'nav.live', icon: <GridViewOutlinedIcon sx={{ fontSize: 18 }} /> },
  {
    to: '/recordings',
    labelKey: 'nav.recordings',
    icon: <VideoLibraryOutlinedIcon sx={{ fontSize: 18 }} />,
    hideForRelay: true,
  },
  { to: '/cameras', labelKey: 'nav.cameras', icon: <VideocamOutlinedIcon sx={{ fontSize: 18 }} /> },
  {
    to: '/events',
    labelKey: 'nav.events',
    icon: <NotificationsActiveOutlinedIcon sx={{ fontSize: 18 }} />,
    hideForRelay: true,
  },
  {
    to: '/system',
    labelKey: 'nav.system',
    icon: <SettingsOutlinedIcon sx={{ fontSize: 18 }} />,
    adminOnly: true,
  },
];

const MORE_TAB_VALUE = '__more__';

function isRouteActive(pathname: string, to: string): boolean {
  if (to === '/') return pathname === '/';
  return pathname === to || pathname.startsWith(`${to}/`);
}

function getVisibleEntries(isAdmin: boolean, isRelay: boolean): NavEntry[] {
  return NAV_ENTRIES.filter(
    (item) => (!item.adminOnly || isAdmin) && (!item.hideForRelay || !isRelay),
  );
}

function getMobilePrimaryEntries(visible: NavEntry[], isRelay: boolean): NavEntry[] {
  const primaryPaths = isRelay ? ['/live', '/cameras'] : ['/', '/live', '/recordings', '/events'];
  return visible.filter((item) => primaryPaths.includes(item.to));
}

function UserBadgeRow() {
  const { t } = useI18n();
  const { isAdmin, me } = useAuth();
  if (!me) return null;

  return (
    <Stack direction="row" spacing={1} alignItems="center" justifyContent="space-between">
      <Stack direction="row" spacing={0.5} alignItems="center" sx={{ minWidth: 0, flex: 1 }}>
        <PersonOutlineIcon fontSize="small" color="action" sx={{ flexShrink: 0 }} />
        <Typography variant="body2" fontWeight={600} noWrap title={me.display_name || me.username}>
          {me.display_name || me.username}
        </Typography>
      </Stack>
      <Chip
        size="small"
        color={isAdmin ? 'primary' : 'default'}
        variant="outlined"
        label={formatRole(t, me.role)}
        sx={{ flexShrink: 0 }}
      />
    </Stack>
  );
}

function SidebarNav() {
  const { t } = useI18n();
  const { isAdmin, me } = useAuth();
  const location = useLocation();
  const visibleEntries = getVisibleEntries(isAdmin, me?.role === 'relay');

  return (
    <Box
      sx={(theme) => ({
        display: 'flex',
        flexDirection: 'column',
        height: '100%',
        width: 240,
        bgcolor: getOwlSurfaces(theme).chrome,
      })}
    >
      <List sx={{ px: 1.25, py: 1.25, flex: 1, overflowY: 'auto' }}>
        {visibleEntries.map((item) => {
          const active = isRouteActive(location.pathname, item.to);
          return (
            <ListItemButton
              key={item.to}
              component={NavLink}
              to={item.to}
              selected={active}
              sx={(theme) => ({
                position: 'relative',
                borderRadius: '6px',
                minHeight: 36,
                py: 0.625,
                px: 1.25,
                mb: 0.375,
                color: 'text.secondary',
                '& .MuiListItemIcon-root': { color: 'text.secondary' },
                '&.Mui-selected': {
                  bgcolor: alpha(
                    theme.palette.primary.main,
                    theme.palette.mode === 'dark' ? 0.14 : 0.09,
                  ),
                  color: theme.palette.mode === 'dark' ? '#f8fafc' : theme.palette.primary.dark,
                  '& .MuiListItemIcon-root': { color: theme.palette.primary.main },
                  '&::before': {
                    content: '""',
                    position: 'absolute',
                    left: 0,
                    top: 7,
                    bottom: 7,
                    width: 3,
                    borderRadius: '0 2px 2px 0',
                    bgcolor: theme.palette.primary.main,
                  },
                  '&:hover': {
                    bgcolor: alpha(
                      theme.palette.primary.main,
                      theme.palette.mode === 'dark' ? 0.2 : 0.13,
                    ),
                  },
                },
              })}
            >
              <ListItemIcon sx={{ minWidth: 28 }}>{item.icon}</ListItemIcon>
              <ListItemText
                primary={t(item.labelKey)}
                primaryTypographyProps={{
                  fontSize: '0.84375rem',
                  fontWeight: active ? 600 : 500,
                }}
              />
            </ListItemButton>
          );
        })}
      </List>
      {me && (
        <Box
          sx={(theme) => ({
            px: 1.5,
            py: 1.25,
            borderTop: 1,
            borderColor: 'divider',
            bgcolor: getOwlSurfaces(theme).recessed,
          })}
        >
          <UserBadgeRow />
        </Box>
      )}
    </Box>
  );
}

function MobileBottomNav({
  primaryEntries,
  onOpenMore,
}: {
  primaryEntries: NavEntry[];
  onOpenMore: () => void;
}) {
  const { t } = useI18n();
  const location = useLocation();
  const activeEntry = primaryEntries.find((item) => isRouteActive(location.pathname, item.to));
  const value = activeEntry ? activeEntry.to : MORE_TAB_VALUE;

  return (
    <Paper
      component="nav"
      aria-label={t('nav.openMenu')}
      elevation={3}
      sx={(theme) => ({
        position: 'fixed',
        bottom: 0,
        left: 0,
        right: 0,
        zIndex: theme.zIndex.appBar,
        borderTop: 1,
        borderColor: 'divider',
        pb: 'env(safe-area-inset-bottom, 0px)',
      })}
    >
      <BottomNavigation
        showLabels
        value={value}
        sx={{
          height: 56,
          bgcolor: 'background.paper',
          '& .MuiBottomNavigationAction-root': {
            minWidth: 0,
            px: 0.5,
            py: 0.75,
            '@media (max-width: 359px)': {
              px: 0.25,
            },
          },
          '& .MuiBottomNavigationAction-label': {
            fontSize: '0.7rem',
            lineHeight: 1.2,
            whiteSpace: 'nowrap',
            overflow: 'hidden',
            textOverflow: 'ellipsis',
            maxWidth: '100%',
            '&.Mui-selected': {
              fontSize: '0.7rem',
              fontWeight: 600,
            },
            '@media (max-width: 359px)': {
              fontSize: '0.65rem',
              '&.Mui-selected': {
                fontSize: '0.65rem',
              },
            },
          },
        }}
      >
        {primaryEntries.map((item) => (
          <BottomNavigationAction
            key={item.to}
            value={item.to}
            label={t(item.labelKey)}
            icon={item.icon}
            component={NavLink}
            to={item.to}
          />
        ))}
        <BottomNavigationAction
          value={MORE_TAB_VALUE}
          label={t('nav.more')}
          icon={<MoreHorizIcon fontSize="small" />}
          onClick={onOpenMore}
        />
      </BottomNavigation>
    </Paper>
  );
}

function MobileMoreSheet({
  open,
  secondaryEntries,
  canInstall,
  onClose,
  onInstall,
  onSignOut,
}: {
  open: boolean;
  secondaryEntries: NavEntry[];
  canInstall: boolean;
  onClose: () => void;
  onInstall: () => void;
  onSignOut: () => void;
}) {
  const { t } = useI18n();
  const location = useLocation();

  return (
    <Drawer
      anchor="bottom"
      open={open}
      onClose={onClose}
      slotProps={{
        paper: {
          sx: {
            borderTopLeftRadius: 16,
            borderTopRightRadius: 16,
            pb: 'calc(16px + env(safe-area-inset-bottom, 0px))',
            maxHeight: '85dvh',
          },
        },
      }}
    >
      <Box sx={{ display: 'flex', justifyContent: 'center', pt: 1.25, pb: 0.5 }}>
        <Box sx={{ width: 36, height: 4, borderRadius: 2, bgcolor: 'divider' }} />
      </Box>

      {(secondaryEntries.length > 0 || canInstall) && (
        <List sx={{ px: 1.25, py: 0.5 }}>
          {secondaryEntries.map((item) => {
            const active = isRouteActive(location.pathname, item.to);
            return (
              <ListItemButton
                key={item.to}
                component={NavLink}
                to={item.to}
                selected={active}
                onClick={onClose}
                sx={{ borderRadius: 1.5, minHeight: 48, mb: 0.25 }}
              >
                <ListItemIcon sx={{ minWidth: 36 }}>{item.icon}</ListItemIcon>
                <ListItemText
                  primary={t(item.labelKey)}
                  primaryTypographyProps={{ variant: 'body2', fontWeight: active ? 600 : 500 }}
                />
              </ListItemButton>
            );
          })}
          {canInstall && (
            <ListItemButton
              onClick={() => {
                onClose();
                onInstall();
              }}
              sx={{ borderRadius: 1.5, minHeight: 48 }}
            >
              <ListItemIcon sx={{ minWidth: 36 }}>
                <DownloadOutlinedIcon fontSize="small" color="primary" />
              </ListItemIcon>
              <ListItemText
                primary={t('pwa.install')}
                primaryTypographyProps={{ variant: 'body2', fontWeight: 600 }}
              />
            </ListItemButton>
          )}
        </List>
      )}

      <Divider sx={{ my: 1 }} />

      <Stack spacing={1.5} sx={{ px: 2, pt: 0.5 }}>
        <Stack direction="row" justifyContent="space-between" alignItems="center" spacing={1}>
          <ThemeLangControls />
        </Stack>
        <Divider />
        <UserBadgeRow />
        <Button
          variant="outlined"
          color="inherit"
          fullWidth
          startIcon={<LogoutIcon fontSize="small" />}
          onClick={() => {
            onClose();
            onSignOut();
          }}
          sx={{ minHeight: 44 }}
        >
          {t('auth.signOut')}
        </Button>
      </Stack>
    </Drawer>
  );
}

export function AppShell({ children }: { children: ReactNode }) {
  const { t } = useI18n();
  const { isAdmin, me, signOut } = useAuth();
  const theme = useTheme();
  const isMobile = useMediaQuery(theme.breakpoints.down('md'));
  const [moreOpen, setMoreOpen] = useState(false);
  const { canInstall, iosDialogOpen, closeIosDialog, triggerInstall } = usePwaInstall();

  const isRelay = me?.role === 'relay';
  const visibleEntries = getVisibleEntries(isAdmin, isRelay);
  const mobilePrimary = getMobilePrimaryEntries(visibleEntries, isRelay);
  const mobilePrimaryPaths = new Set(mobilePrimary.map((item) => item.to));
  const mobileSecondary = visibleEntries.filter((item) => !mobilePrimaryPaths.has(item.to));

  const desktopTrailing = (
    <>
      {canInstall && (
        <Tooltip title={t('pwa.install')}>
          <IconButton
            size="small"
            onClick={() => void triggerInstall()}
            aria-label={t('pwa.install')}
            color="primary"
            sx={{ width: 32, height: 32 }}
          >
            <DownloadOutlinedIcon fontSize="small" />
          </IconButton>
        </Tooltip>
      )}
      <Tooltip title={t('auth.signOut')}>
        <IconButton
          size="small"
          onClick={() => void signOut()}
          aria-label={t('auth.signOut')}
          color="inherit"
          sx={(tTheme) => ({
            width: 28,
            height: 28,
            borderRadius: '6px',
            border: '1px solid',
            borderColor: getOwlSurfaces(tTheme).border,
          })}
        >
          <LogoutIcon sx={{ fontSize: 16 }} />
        </IconButton>
      </Tooltip>
    </>
  );

  const mobileTrailing = (
    <>
      {canInstall && (
        <Button
          size="small"
          variant="outlined"
          startIcon={<DownloadOutlinedIcon fontSize="small" />}
          onClick={() => void triggerInstall()}
          sx={{ minHeight: 40, px: 1.25 }}
        >
          {t('pwa.install')}
        </Button>
      )}
      <IconButton
        aria-label={t('nav.openMenu')}
        onClick={() => setMoreOpen(true)}
        color="inherit"
        sx={{ width: 44, height: 44 }}
      >
        <MoreHorizIcon />
      </IconButton>
    </>
  );

  return (
    <Box
      sx={{
        display: 'flex',
        flexDirection: 'column',
        minHeight: '100dvh',
        bgcolor: 'background.default',
      }}
    >
      <TopBar
        hasSidebar={!isMobile}
        hideControls={isMobile}
        trailing={isMobile ? mobileTrailing : desktopTrailing}
      />

      <Box sx={{ display: 'flex', flex: 1, minWidth: 0 }}>
        {!isMobile && (
          <Paper
            square
            sx={(tTheme) => ({
              borderRight: 1,
              borderColor: 'divider',
              bgcolor: getOwlSurfaces(tTheme).chrome,
              flexShrink: 0,
            })}
          >
            <Box sx={{ position: 'sticky', top: 56, height: 'calc(100dvh - 56px)' }}>
              <SidebarNav />
            </Box>
          </Paper>
        )}

        <Box
          component="main"
          sx={{
            pt: { xs: 2, md: 3 },
            px: { xs: 2, md: 3 },
            pb: {
              xs: 'calc(80px + env(safe-area-inset-bottom, 0px))',
              md: 3,
            },
            flex: 1,
            minWidth: 0,
            maxWidth: 1440,
            width: '100%',
            mx: 'auto',
          }}
        >
          {children}
        </Box>
      </Box>

      {isMobile && (
        <>
          <MobileBottomNav primaryEntries={mobilePrimary} onOpenMore={() => setMoreOpen(true)} />
          <MobileMoreSheet
            open={moreOpen}
            secondaryEntries={mobileSecondary}
            canInstall={canInstall}
            onClose={() => setMoreOpen(false)}
            onInstall={() => void triggerInstall()}
            onSignOut={() => void signOut()}
          />
        </>
      )}

      <PwaInstallDialog open={iosDialogOpen} onClose={closeIosDialog} />
    </Box>
  );
}
