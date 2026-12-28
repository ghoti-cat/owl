import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Link as RouterLink, useNavigate } from 'react-router-dom';
import { useTheme } from '@mui/material/styles';
import useMediaQuery from '@mui/material/useMediaQuery';
import Alert from '@mui/material/Alert';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Card from '@mui/material/Card';
import Pagination from '@mui/material/Pagination';
import Stack from '@mui/material/Stack';
import ToggleButton from '@mui/material/ToggleButton';
import ToggleButtonGroup from '@mui/material/ToggleButtonGroup';
import Typography from '@mui/material/Typography';
import FullscreenExitIcon from '@mui/icons-material/FullscreenExit';
import FullscreenIcon from '@mui/icons-material/Fullscreen';
import GridViewIcon from '@mui/icons-material/GridView';
import RefreshIcon from '@mui/icons-material/Refresh';
import VideocamOutlinedIcon from '@mui/icons-material/VideocamOutlined';
import { api } from '../api/client';
import type { Camera } from '../api/types';
import { useAuth } from '../auth/context';
import { CameraSelector } from '../components/CameraSelector';
import { CameraControlDrawer } from '../components/CameraControlDrawer';
import { EmptyState, LoadingSpinner } from '../components/common/AsyncTableContainer';
import { useNotify } from '../components/common/notificationContext';
import { LiveCameraTile } from '../components/LiveCameraTile';
import { PageHeader } from '../components/PageHeader';
import { useI18n } from '../i18n/context';
import { MONO_FONT_FAMILY } from '../theme/palette';
import { errorMessage, formatClock } from '../utils/format';
import { useCameraFilter } from '../utils/useCameraFilter';
import { usePollingQuery } from '../utils/usePollingQuery';
import { useScreenWakeLock } from '../utils/useScreenWakeLock';
import { stringIds, useViewPreferences } from '../utils/useViewPreferences';

type GridLayout = 'auto' | '1' | '2' | '4' | '8' | '9' | '16';

const LAYOUT_CAPACITIES: Record<GridLayout, number | null> = {
  auto: null,
  '1': 1,
  '2': 2,
  '4': 4,
  '8': 8,
  '9': 9,
  '16': 16,
};

const FULLSCREEN_HUD_LAYOUTS: readonly GridLayout[] = ['1', '4', '8', '9', '16'];
const HUD_IDLE_HIDE_MS = 3000;

interface LivePreferences {
  layout: GridLayout;
  page: number;
  primaryCameraId: string | null;
  soloCameraId: string | null;
  // null follows all current and future cameras. An empty list turns off the wall.
  cameraIds: string[] | null;
}

function parseLivePreferences(raw: Record<string, unknown>): LivePreferences {
  return {
    layout:
      typeof raw.layout === 'string' && Object.hasOwn(LAYOUT_CAPACITIES, raw.layout)
        ? (raw.layout as GridLayout)
        : 'auto',
    page:
      typeof raw.page === 'number' && Number.isSafeInteger(raw.page) && raw.page >= 0
        ? raw.page
        : 0,
    primaryCameraId: typeof raw.primaryCameraId === 'string' ? raw.primaryCameraId : null,
    soloCameraId: typeof raw.soloCameraId === 'string' ? raw.soloCameraId : null,
    cameraIds: Array.isArray(raw.cameraIds) ? stringIds(raw.cameraIds) : null,
  };
}

function pageCount(capacity: number | null, count: number): number {
  return capacity ? Math.max(1, Math.ceil(count / capacity)) : 1;
}

function gridColumnsForLayout(layout: GridLayout, count: number): Record<string, string> {
  if (layout === '1') return { xs: '1fr' };
  if (layout === '2') return { xs: 'repeat(2, minmax(0, 1fr))' };
  if (layout === '4') return { xs: '1fr', md: 'repeat(2, minmax(0, 1fr))' };
  if (layout === '8') return { xs: '1fr', md: 'repeat(4, minmax(0, 1fr))' };
  if (layout === '9') {
    return { xs: '1fr', md: 'repeat(2, minmax(0, 1fr))', lg: 'repeat(3, minmax(0, 1fr))' };
  }
  if (layout === '16') {
    return { xs: '1fr', sm: 'repeat(2, minmax(0, 1fr))', lg: 'repeat(4, minmax(0, 1fr))' };
  }
  if (count <= 1) return { xs: '1fr' };
  if (count <= 4) return { xs: '1fr', md: 'repeat(2, minmax(0, 1fr))' };
  if (count <= 9) {
    return { xs: '1fr', md: 'repeat(2, minmax(0, 1fr))', lg: 'repeat(3, minmax(0, 1fr))' };
  }
  return { xs: '1fr', sm: 'repeat(2, minmax(0, 1fr))', lg: 'repeat(4, minmax(0, 1fr))' };
}

function wallFullscreenGridTracks(
  layout: GridLayout,
  count: number,
  isSolo: boolean,
): {
  columns: string | Record<string, string>;
  rows: string | Record<string, string>;
} {
  if (isSolo || layout === '1') {
    return { columns: '1fr', rows: '1fr' };
  }
  if (layout === '2') {
    return {
      columns: { xs: '1fr', sm: 'repeat(2, minmax(0, 1fr))' },
      rows: { xs: 'repeat(2, minmax(0, 1fr))', sm: '1fr' },
    };
  }
  if (layout === '4') {
    return { columns: 'repeat(2, minmax(0, 1fr))', rows: 'repeat(2, minmax(0, 1fr))' };
  }
  if (layout === '8') {
    return {
      columns: { xs: 'repeat(2, minmax(0, 1fr))', md: 'repeat(4, minmax(0, 1fr))' },
      rows: 'repeat(4, minmax(0, 1fr))',
    };
  }
  if (layout === '9') {
    return { columns: 'repeat(3, minmax(0, 1fr))', rows: 'repeat(3, minmax(0, 1fr))' };
  }
  if (layout === '16') {
    return { columns: 'repeat(4, minmax(0, 1fr))', rows: 'repeat(4, minmax(0, 1fr))' };
  }
  if (count <= 1) return { columns: '1fr', rows: '1fr' };
  if (count === 2) {
    return {
      columns: { xs: '1fr', sm: 'repeat(2, minmax(0, 1fr))' },
      rows: { xs: 'repeat(2, minmax(0, 1fr))', sm: '1fr' },
    };
  }
  if (count <= 4) {
    return { columns: 'repeat(2, minmax(0, 1fr))', rows: 'repeat(2, minmax(0, 1fr))' };
  }
  if (count <= 9) {
    return { columns: 'repeat(3, minmax(0, 1fr))', rows: 'repeat(3, minmax(0, 1fr))' };
  }
  return { columns: 'repeat(4, minmax(0, 1fr))', rows: 'repeat(4, minmax(0, 1fr))' };
}

function applyPrimarySpotlight(cameras: Camera[], primaryId: string | null): Camera[] {
  if (!primaryId) return cameras;
  const idx = cameras.findIndex((c) => c.id === primaryId);
  if (idx <= 0) return cameras;
  const picked = cameras[idx];
  if (!picked) return cameras;
  return [picked, ...cameras.slice(0, idx), ...cameras.slice(idx + 1)];
}

function isEditableElement(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  const tag = target.tagName;
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || target.isContentEditable;
}

interface WallFullscreenHudProps {
  visible: boolean;
  layout: GridLayout;
  totalPages: number;
  safePage: number;
  isSolo: boolean;
  onLayoutChange: (next: GridLayout) => void;
  onPageChange: (nextPage: number) => void;
  onExitSolo: () => void;
  onExitFullscreen: () => void;
}

function WallFullscreenHud({
  visible,
  layout,
  totalPages,
  safePage,
  isSolo,
  onLayoutChange,
  onPageChange,
  onExitSolo,
  onExitFullscreen,
}: WallFullscreenHudProps) {
  const { t } = useI18n();
  const [clockText, setClockText] = useState(() => formatClock(new Date()));

  useEffect(() => {
    const timer = window.setInterval(() => {
      setClockText(formatClock(new Date()));
    }, 1000);
    return () => {
      window.clearInterval(timer);
    };
  }, []);

  return (
    <Stack
      direction="row"
      spacing={1}
      alignItems="center"
      flexWrap="wrap"
      useFlexGap
      data-testid="wall-fullscreen-hud"
      data-visible={visible ? 'true' : 'false'}
      onPointerDown={(e) => e.stopPropagation()}
      onDoubleClick={(e) => e.stopPropagation()}
      sx={{
        position: 'absolute',
        top: 'calc(12px + env(safe-area-inset-top, 0px))',
        right: 'calc(12px + env(safe-area-inset-right, 0px))',
        zIndex: 20,
        maxWidth: 'calc(100vw - 24px)',
        px: 1.25,
        py: 0.5,
        borderRadius: { xs: 2, sm: 99 },
        bgcolor: 'rgba(10, 14, 20, 0.88)',
        backdropFilter: 'blur(10px)',
        border: '1px solid rgba(148, 163, 184, 0.26)',
        color: '#f1f5f9',
        opacity: visible ? 1 : 0,
        pointerEvents: visible ? 'auto' : 'none',
        transition: 'opacity 220ms ease',
      }}
    >
      <ToggleButtonGroup
        size="small"
        exclusive
        value={isSolo ? null : layout}
        aria-label={t('live.layoutLabel')}
        onChange={(_, next: GridLayout | null) => {
          if (next) onLayoutChange(next);
        }}
        sx={{
          bgcolor: 'rgba(15, 23, 42, 0.72)',
          '& .MuiToggleButton-root': {
            bgcolor: 'transparent',
            color: '#cbd5e1',
            borderColor: 'rgba(148, 163, 184, 0.24)',
            py: 0.25,
            px: { xs: 0.75, sm: 1 },
            minHeight: 30,
            '&:hover': {
              bgcolor: 'rgba(148, 163, 184, 0.16)',
            },
            '&.Mui-selected': {
              bgcolor: 'rgba(38, 208, 174, 0.22)',
              color: '#5eead4',
              '&:hover': {
                bgcolor: 'rgba(38, 208, 174, 0.3)',
              },
            },
          },
        }}
      >
        {FULLSCREEN_HUD_LAYOUTS.map((val) => (
          <ToggleButton key={val} value={val}>
            {t(`live.layout.${val}` as const)}
          </ToggleButton>
        ))}
      </ToggleButtonGroup>

      {isSolo && (
        <Button
          size="small"
          variant="outlined"
          startIcon={<GridViewIcon fontSize="small" />}
          onClick={onExitSolo}
          sx={{
            color: '#f1f5f9',
            borderColor: 'rgba(148, 163, 184, 0.34)',
            minHeight: 30,
          }}
        >
          {t('live.soloExit')}
        </Button>
      )}

      {!isSolo && totalPages > 1 && (
        <Pagination
          size="small"
          shape="rounded"
          count={totalPages}
          page={safePage + 1}
          onChange={(_, p) => onPageChange(p - 1)}
          sx={{
            '& .MuiPaginationItem-root': { color: '#f1f5f9' },
            '& .Mui-selected': { bgcolor: 'rgba(38, 208, 174, 0.32) !important' },
          }}
        />
      )}

      <Typography
        variant="caption"
        data-testid="wall-fullscreen-clock"
        sx={{
          fontFamily: MONO_FONT_FAMILY,
          fontVariantNumeric: 'tabular-nums',
          color: '#94b8b0',
          px: 0.5,
        }}
      >
        {clockText}
      </Typography>

      <Button
        size="small"
        variant="contained"
        startIcon={<FullscreenExitIcon fontSize="small" />}
        onClick={onExitFullscreen}
        sx={{ minHeight: 30 }}
      >
        {t('live.exitWallFullscreen')}
      </Button>
    </Stack>
  );
}

interface LiveWallToolbarProps {
  layout: GridLayout;
  totalPages: number;
  safePage: number;
  isSolo: boolean;
  onLayoutChange: (next: GridLayout) => void;
  onPageChange: (nextPage: number) => void;
  onExitSolo: () => void;
}

function LiveWallToolbar({
  layout,
  totalPages,
  safePage,
  isSolo,
  onLayoutChange,
  onPageChange,
  onExitSolo,
}: LiveWallToolbarProps) {
  const { t } = useI18n();

  return (
    <>
      {isSolo && (
        <Button
          size="small"
          variant="outlined"
          startIcon={<GridViewIcon fontSize="small" />}
          onClick={onExitSolo}
        >
          {t('live.soloExit')}
        </Button>
      )}

      {!isSolo && totalPages > 1 && (
        <Pagination
          size="small"
          shape="rounded"
          count={totalPages}
          page={safePage + 1}
          onChange={(_, p) => onPageChange(p - 1)}
        />
      )}

      <ToggleButtonGroup
        size="small"
        exclusive
        value={layout}
        aria-label={t('live.layoutLabel')}
        onChange={(_, next: GridLayout | null) => {
          if (next) onLayoutChange(next);
        }}
        color="primary"
        sx={{
          maxWidth: '100%',
          overflowX: 'auto',
          '& .MuiToggleButton-root': {
            height: 40,
            minWidth: 40,
            px: 1.25,
            fontSize: '0.875rem',
            whiteSpace: 'nowrap',
            '@container (max-width: 460px)': { minWidth: 32, px: 1, fontSize: '0.8125rem' },
          },
          '@container (max-width: 460px)': {
            width: '100%',
            '& .MuiToggleButton-root': { flexGrow: 1 },
          },
        }}
      >
        <ToggleButton value="auto">{t('live.layout.auto')}</ToggleButton>
        <ToggleButton value="1">{t('live.layout.1')}</ToggleButton>
        <ToggleButton value="2">{t('live.layout.2')}</ToggleButton>
        <ToggleButton value="4">{t('live.layout.4')}</ToggleButton>
        <ToggleButton value="8">{t('live.layout.8')}</ToggleButton>
        <ToggleButton value="9">{t('live.layout.9')}</ToggleButton>
        <ToggleButton value="16">{t('live.layout.16')}</ToggleButton>
      </ToggleButtonGroup>
    </>
  );
}

export function LiveWallPage() {
  const { t } = useI18n();
  const { isAdmin, streamToken } = useAuth();
  const notify = useNotify();
  const navigate = useNavigate();
  const theme = useTheme();
  const isMobile = useMediaQuery(theme.breakpoints.down('sm'));

  const wallStageRef = useRef<HTMLDivElement | null>(null);
  const hudTimerRef = useRef<number | null>(null);

  const [prefs, setPrefs] = useViewPreferences('live', parseLivePreferences);
  const { layout } = prefs;
  const [filterPage, setFilterPage] = useState(0);
  const [controlCameraId, setControlCameraId] = useState<string | null>(null);
  const [capturingCameraId, setCapturingCameraId] = useState<string | null>(null);
  const [wallNativeFullscreen, setWallNativeFullscreen] = useState(false);
  const [wallFallbackFullscreen, setWallFallbackFullscreen] = useState(false);
  const [hudVisible, setHudVisible] = useState(true);

  const isWallFullscreen = wallNativeFullscreen || wallFallbackFullscreen;

  const fetcher = useCallback((signal: AbortSignal) => api.listCameras(signal), []);

  const {
    data: cameras,
    loading,
    error,
    clearError,
    reload,
  } = usePollingQuery(fetcher, 4000, ['cameras', 'overview']);

  const { filter, setFilter, filtering, matches } = useCameraFilter(cameras);

  const { selected, cameraIds } = useMemo(() => {
    const available = new Set(cameras?.map((camera) => camera.id));
    const remaining = prefs.cameraIds?.filter((id) => available.has(id));
    if (!remaining || (!remaining.length && prefs.cameraIds?.length)) {
      return { selected: available, cameraIds: null };
    }
    return { selected: new Set(remaining), cameraIds: remaining };
  }, [cameras, prefs.cameraIds]);

  const capacity = LAYOUT_CAPACITIES[layout];
  const page = Math.min(prefs.page, pageCount(capacity, selected.size) - 1);
  const primaryCameraId =
    prefs.primaryCameraId && selected.has(prefs.primaryCameraId) ? prefs.primaryCameraId : null;
  const soloCameraId =
    layout !== '1' && selected.size > 1 && prefs.soloCameraId && selected.has(prefs.soloCameraId)
      ? prefs.soloCameraId
      : null;

  useEffect(() => {
    if (!cameras) return;
    if (
      prefs.cameraIds?.length !== cameraIds?.length ||
      prefs.page !== page ||
      prefs.primaryCameraId !== primaryCameraId ||
      prefs.soloCameraId !== soloCameraId
    ) {
      setPrefs({ layout, page, primaryCameraId, soloCameraId, cameraIds });
    }
  }, [cameras, cameraIds, prefs, layout, page, primaryCameraId, soloCameraId, setPrefs]);

  const filteredCameras = useMemo(() => {
    const visible = matches.filter((camera) => selected.has(camera.id));
    return layout === '8' ? applyPrimarySpotlight(visible, primaryCameraId) : visible;
  }, [matches, selected, layout, primaryCameraId]);
  useScreenWakeLock(filteredCameras.length > 0);

  const totalPages = pageCount(capacity, filteredCameras.length);
  const safePage = Math.min(filtering ? filterPage : page, totalPages - 1);
  const visibleCameras = useMemo(() => {
    if (!capacity) return filteredCameras;
    const start = safePage * capacity;
    return filteredCameras.slice(start, start + capacity);
  }, [filteredCameras, capacity, safePage]);

  const soloCamera = useMemo(
    () => (soloCameraId ? (filteredCameras.find((c) => c.id === soloCameraId) ?? null) : null),
    [filteredCameras, soloCameraId],
  );
  const isSolo = Boolean(soloCamera);
  const displayedCameras = soloCamera ? [soloCamera] : visibleCameras;

  const activeControlCamera = useMemo(
    () => (cameras ?? []).find((c) => c.id === controlCameraId) ?? null,
    [cameras, controlCameraId],
  );

  const bumpHudVisibility = useCallback(() => {
    setHudVisible(true);
    if (hudTimerRef.current !== null) {
      window.clearTimeout(hudTimerRef.current);
    }
    hudTimerRef.current = window.setTimeout(() => {
      hudTimerRef.current = null;
      setHudVisible(false);
    }, HUD_IDLE_HIDE_MS);
  }, []);

  useEffect(() => {
    if (!isWallFullscreen) {
      if (hudTimerRef.current !== null) {
        window.clearTimeout(hudTimerRef.current);
        hudTimerRef.current = null;
      }
      setHudVisible(true);
      return undefined;
    }
    bumpHudVisibility();
    return () => {
      if (hudTimerRef.current !== null) {
        window.clearTimeout(hudTimerRef.current);
        hudTimerRef.current = null;
      }
    };
  }, [isWallFullscreen, bumpHudVisibility]);

  useEffect(() => {
    const onFullscreenChange = () => {
      setWallNativeFullscreen(
        Boolean(wallStageRef.current && document.fullscreenElement === wallStageRef.current),
      );
    };
    document.addEventListener('fullscreenchange', onFullscreenChange);
    return () => {
      document.removeEventListener('fullscreenchange', onFullscreenChange);
    };
  }, []);

  const exitWallFullscreen = useCallback(() => {
    const el = wallStageRef.current;
    if (el && document.fullscreenElement === el) {
      document.exitFullscreen?.().catch(() => undefined);
    }
    setWallFallbackFullscreen(false);
  }, []);

  const toggleWallFullscreen = useCallback(() => {
    const el = wallStageRef.current;
    if (!el) return;
    if (document.fullscreenElement === el || wallFallbackFullscreen) {
      exitWallFullscreen();
      return;
    }
    if (typeof el.requestFullscreen === 'function') {
      el.requestFullscreen().catch(() => {
        setWallFallbackFullscreen(true);
      });
    } else {
      setWallFallbackFullscreen(true);
    }
  }, [wallFallbackFullscreen, exitWallFullscreen]);

  const exitSolo = useCallback(() => {
    setPrefs((prev) => ({ ...prev, soloCameraId: null }));
  }, [setPrefs]);

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        if (wallFallbackFullscreen) {
          setWallFallbackFullscreen(false);
          return;
        }
        if (isSolo) exitSolo();
        return;
      }
      if (
        (e.key === 'f' || e.key === 'F') &&
        !e.ctrlKey &&
        !e.metaKey &&
        !e.altKey &&
        !isEditableElement(e.target) &&
        filteredCameras.length > 0
      ) {
        e.preventDefault();
        toggleWallFullscreen();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => {
      window.removeEventListener('keydown', onKeyDown);
    };
  }, [wallFallbackFullscreen, isSolo, exitSolo, filteredCameras.length, toggleWallFullscreen]);

  const handleLayoutChange = (next: GridLayout) => {
    setPrefs((prev) => ({ ...prev, layout: next, page: 0, soloCameraId: null }));
    setFilterPage(0);
  };

  const selectVisible = (ids: string[]) => {
    const cameraIds = ids.length === cameras?.length ? null : ids;
    setPrefs((prev) => ({ ...prev, cameraIds, page: 0, soloCameraId: null }));
    setFilterPage(0);
  };

  const toggleCamera = (id: string) => {
    const next = new Set(selected);
    if (!next.delete(id)) next.add(id);
    selectVisible([...next]);
  };

  const selectedCount = filteredCameras.length;
  const allVisible = matches.length > 0 && selectedCount === matches.length;
  const toggleAll = () => {
    const next = new Set(selected);
    for (const camera of matches) {
      if (allVisible) next.delete(camera.id);
      else next.add(camera.id);
    }
    selectVisible([...next]);
  };

  const handlePageChange = (next: number) => {
    if (filtering) setFilterPage(next);
    else setPrefs((prev) => ({ ...prev, page: next }));
  };

  const handleToggleSolo = (cameraId: string) => {
    if (soloCameraId === cameraId) exitSolo();
    else if (layout !== '1' && filteredCameras.length > 1) {
      setPrefs((prev) => ({ ...prev, soloCameraId: cameraId }));
    }
  };

  const handleCaptureEventSnapshot = async (camera: Camera) => {
    setCapturingCameraId(camera.id);
    try {
      await api.triggerCameraEvent(camera.id, {
        type: 'system',
        source: 'system',
        summary: t('events.triggerSummaryDefault'),
        capture_snapshot: true,
      });
      notify.success(t('live.eventSnapshotSaved', { name: camera.name }));
    } catch (err: unknown) {
      notify.error(errorMessage(err));
    } finally {
      setCapturingCameraId(null);
    }
  };

  const handlePromotePrimary = (cameraId: string) => {
    setPrefs((prev) => ({ ...prev, primaryCameraId: cameraId, page: 0 }));
    setFilterPage(0);
  };

  const renderCameraGrid = () => {
    if (!cameras || cameras.length === 0) {
      return (
        <Card>
          <EmptyState
            icon={<VideocamOutlinedIcon />}
            message={t('live.empty')}
            action={
              <Button component={RouterLink} to="/cameras" variant="contained">
                {t('live.manageCameras')}
              </Button>
            }
          />
        </Card>
      );
    }
    if (matches.length === 0) return null;
    if (filteredCameras.length === 0) {
      return (
        <Card>
          <EmptyState message={t('live.noneSelected')} />
        </Card>
      );
    }

    const isEightSpotlight = layout === '8' && !isSolo;
    const wallTracks = wallFullscreenGridTracks(layout, displayedCameras.length, isSolo);
    const normalCols = isSolo
      ? { xs: '1fr' }
      : gridColumnsForLayout(layout, displayedCameras.length);
    let gridRows: string | Record<string, string> | undefined;
    if (isWallFullscreen) {
      gridRows = wallTracks.rows;
    } else if (isEightSpotlight) {
      gridRows = { md: 'repeat(4, minmax(0, 1fr))' };
    }

    return (
      <Box
        ref={wallStageRef}
        data-testid="live-wall-stage"
        data-wall-fullscreen={isWallFullscreen ? 'true' : 'false'}
        onMouseMove={isWallFullscreen ? bumpHudVisibility : undefined}
        onPointerMove={isWallFullscreen ? bumpHudVisibility : undefined}
        onTouchStart={isWallFullscreen ? bumpHudVisibility : undefined}
        sx={
          isWallFullscreen
            ? {
                position: wallFallbackFullscreen ? 'fixed' : 'relative',
                inset: 0,
                zIndex: 1300,
                width: '100vw',
                height: '100dvh',
                bgcolor: '#050a09',
                pt: 'max(6px, env(safe-area-inset-top, 0px))',
                pb: 'max(6px, env(safe-area-inset-bottom, 0px))',
                pl: 'max(6px, env(safe-area-inset-left, 0px))',
                pr: 'max(6px, env(safe-area-inset-right, 0px))',
                overflow: 'hidden',
                display: 'flex',
                flexDirection: 'column',
              }
            : { position: 'relative' }
        }
      >
        {isWallFullscreen && (
          <WallFullscreenHud
            visible={hudVisible}
            layout={layout}
            totalPages={totalPages}
            safePage={safePage}
            isSolo={isSolo}
            onLayoutChange={handleLayoutChange}
            onPageChange={handlePageChange}
            onExitSolo={exitSolo}
            onExitFullscreen={exitWallFullscreen}
          />
        )}

        <Box
          data-testid="live-camera-grid"
          data-layout={isSolo ? 'solo' : layout}
          sx={{
            display: 'grid',
            gap: isWallFullscreen ? 0.75 : { xs: 1.5, sm: 2 },
            flex: isWallFullscreen ? 1 : undefined,
            minHeight: isWallFullscreen ? 0 : undefined,
            gridTemplateColumns: isWallFullscreen ? wallTracks.columns : normalCols,
            gridTemplateRows: gridRows,
          }}
        >
          {displayedCameras.map((camera, idx) => {
            const isPrimarySlot = isEightSpotlight && idx === 0;
            const canPromote = isEightSpotlight && idx > 0;
            return (
              <LiveCameraTile
                key={camera.id}
                camera={camera}
                streamToken={streamToken}
                isAdmin={isAdmin}
                isPrimarySpotlight={isPrimarySlot}
                canPromotePrimary={canPromote}
                capturingSnapshot={capturingCameraId === camera.id}
                fillContainer={isWallFullscreen}
                compactWall={isWallFullscreen}
                onPromotePrimary={handlePromotePrimary}
                onCaptureEventSnapshot={(cam) => void handleCaptureEventSnapshot(cam)}
                onToggleSolo={handleToggleSolo}
                onOpenControl={(cam) => setControlCameraId(cam.id)}
              />
            );
          })}
        </Box>
      </Box>
    );
  };

  return (
    <Box>
      {!isWallFullscreen && (
        <PageHeader
          title={t('live.title')}
          subtitle={isMobile ? undefined : t('live.subtitle')}
          actions={
            <>
              <Button
                variant="contained"
                size={isMobile ? 'small' : 'medium'}
                startIcon={<FullscreenIcon />}
                onClick={toggleWallFullscreen}
                disabled={!displayedCameras.length}
              >
                {t('live.wallFullscreen')}
              </Button>
              <Button
                variant="outlined"
                size={isMobile ? 'small' : 'medium'}
                startIcon={<RefreshIcon />}
                onClick={reload}
                disabled={loading}
              >
                {t('common.refresh')}
              </Button>
            </>
          }
        />
      )}

      {error && !isWallFullscreen && (
        <Alert severity="error" onClose={clearError} sx={{ mb: 2 }}>
          {error}
        </Alert>
      )}

      {!cameras && loading && (
        <Card>
          <LoadingSpinner />
        </Card>
      )}

      {cameras && (
        <Stack spacing={isMobile ? 1.5 : 2}>
          {!isWallFullscreen && cameras.length > 0 && (
            <CameraSelector
              source="live"
              searchQuery={filter}
              onSearch={(next) => {
                setFilter(next);
                setFilterPage(0);
              }}
              cameras={matches}
              selectedCameraIds={[...selected]}
              streamToken={streamToken}
              onSelect={toggleCamera}
              afterSearch={
                <Button
                  size="small"
                  variant="outlined"
                  onClick={toggleAll}
                  disabled={!matches.length}
                  sx={{ height: 40, whiteSpace: 'nowrap', gap: 1 }}
                  aria-label={t(allVisible ? 'live.deselectAll' : 'live.selectAll')}
                >
                  {t(allVisible ? 'live.deselectAll' : 'live.selectAll')}
                  <Box
                    component="span"
                    sx={{ fontVariantNumeric: 'tabular-nums', color: 'text.secondary' }}
                  >
                    {selectedCount}/{matches.length}
                  </Box>
                </Button>
              }
              controls={
                <LiveWallToolbar
                  layout={layout}
                  totalPages={totalPages}
                  safePage={safePage}
                  isSolo={isSolo}
                  onLayoutChange={handleLayoutChange}
                  onPageChange={handlePageChange}
                  onExitSolo={exitSolo}
                />
              }
            />
          )}

          {renderCameraGrid()}
        </Stack>
      )}

      <CameraControlDrawer
        camera={activeControlCamera}
        onClose={() => setControlCameraId(null)}
        onChanged={reload}
        onEditCamera={
          isAdmin
            ? () => {
                setControlCameraId(null);
                navigate('/cameras');
              }
            : undefined
        }
      />
    </Box>
  );
}
