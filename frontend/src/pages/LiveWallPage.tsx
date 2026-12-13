import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Link as RouterLink, useNavigate } from 'react-router-dom';
import { useTheme } from '@mui/material/styles';
import useMediaQuery from '@mui/material/useMediaQuery';
import Alert from '@mui/material/Alert';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Card from '@mui/material/Card';
import CardContent from '@mui/material/CardContent';
import Pagination from '@mui/material/Pagination';
import Stack from '@mui/material/Stack';
import TextField from '@mui/material/TextField';
import ToggleButton from '@mui/material/ToggleButton';
import ToggleButtonGroup from '@mui/material/ToggleButtonGroup';
import Typography from '@mui/material/Typography';
import FullscreenExitIcon from '@mui/icons-material/FullscreenExit';
import FullscreenIcon from '@mui/icons-material/Fullscreen';
import GridViewIcon from '@mui/icons-material/GridView';
import RefreshIcon from '@mui/icons-material/Refresh';
import { api } from '../api/client';
import type { Camera } from '../api/types';
import { useAuth } from '../auth/context';
import { CameraControlDrawer } from '../components/CameraControlDrawer';
import { EmptyState, LoadingSpinner } from '../components/common/AsyncTableContainer';
import { useNotify } from '../components/common/notificationContext';
import { LiveCameraTile } from '../components/LiveCameraTile';
import { PageHeader } from '../components/PageHeader';
import { useI18n } from '../i18n/context';
import { MONO_FONT_FAMILY } from '../theme/palette';
import { errorMessage, formatClock } from '../utils/format';
import { usePollingQuery } from '../utils/usePollingQuery';
import { useScreenWakeLock } from '../utils/useScreenWakeLock';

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
        top: 12,
        right: 12,
        zIndex: 20,
        maxWidth: 'calc(100vw - 24px)',
        px: 1.25,
        py: 0.5,
        borderRadius: 99,
        bgcolor: 'rgba(5, 12, 11, 0.86)',
        backdropFilter: 'blur(10px)',
        border: '1px solid rgba(94, 234, 212, 0.28)',
        color: '#e6f7f4',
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
          '& .MuiToggleButton-root': {
            color: '#cbd5e1',
            borderColor: 'rgba(94, 234, 212, 0.28)',
            py: 0.25,
            px: 1,
            minHeight: 30,
            '&.Mui-selected': {
              bgcolor: 'rgba(0, 184, 148, 0.3)',
              color: '#5eead4',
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
            color: '#5eead4',
            borderColor: 'rgba(94, 234, 212, 0.45)',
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
            '& .MuiPaginationItem-root': { color: '#e6f7f4' },
            '& .Mui-selected': { bgcolor: 'rgba(0, 184, 148, 0.35) !important' },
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
  filter: string;
  layout: GridLayout;
  totalPages: number;
  safePage: number;
  isSolo: boolean;
  onFilterChange: (next: string) => void;
  onLayoutChange: (next: GridLayout) => void;
  onPageChange: (nextPage: number) => void;
  onExitSolo: () => void;
  onEnterWallFullscreen: () => void;
}

function LiveWallToolbar({
  filter,
  layout,
  totalPages,
  safePage,
  isSolo,
  onFilterChange,
  onLayoutChange,
  onPageChange,
  onExitSolo,
  onEnterWallFullscreen,
}: LiveWallToolbarProps) {
  const { t } = useI18n();

  return (
    <Stack
      direction={{ xs: 'column', sm: 'row' }}
      spacing={1.25}
      justifyContent="space-between"
      alignItems={{ xs: 'stretch', sm: 'center' }}
      flexWrap="wrap"
      useFlexGap
    >
      <TextField
        size="small"
        placeholder={t('live.filterPlaceholder')}
        slotProps={{ htmlInput: { 'aria-label': t('live.filterAria') } }}
        value={filter}
        onChange={(e) => onFilterChange(e.target.value)}
        sx={{ minWidth: { sm: 220 } }}
      />

      <Stack
        direction="row"
        spacing={1}
        alignItems="center"
        justifyContent="flex-end"
        flexWrap="wrap"
        useFlexGap
      >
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
          sx={{ maxWidth: '100%', overflowX: 'auto' }}
        >
          <ToggleButton value="auto">{t('live.layout.auto')}</ToggleButton>
          <ToggleButton value="1">{t('live.layout.1')}</ToggleButton>
          <ToggleButton value="2">{t('live.layout.2')}</ToggleButton>
          <ToggleButton value="4">{t('live.layout.4')}</ToggleButton>
          <ToggleButton value="8">{t('live.layout.8')}</ToggleButton>
          <ToggleButton value="9">{t('live.layout.9')}</ToggleButton>
          <ToggleButton value="16">{t('live.layout.16')}</ToggleButton>
        </ToggleButtonGroup>

        <Button
          size="small"
          variant="contained"
          startIcon={<FullscreenIcon />}
          onClick={onEnterWallFullscreen}
          sx={{ minHeight: { xs: 36, sm: 34 } }}
        >
          {t('live.wallFullscreen')}
        </Button>
      </Stack>
    </Stack>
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

  const [layout, setLayout] = useState<GridLayout>('auto');
  const [page, setPage] = useState(0);
  const [primaryCameraId, setPrimaryCameraId] = useState<string | null>(null);
  const [soloCameraId, setSoloCameraId] = useState<string | null>(null);
  const [filter, setFilter] = useState('');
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

  useScreenWakeLock(Boolean(cameras && cameras.length > 0));

  const filteredCameras = useMemo(() => {
    const list = cameras ?? [];
    const q = filter.trim().toLowerCase();
    const matched = q
      ? list.filter(
          (cam) =>
            cam.name.toLowerCase().includes(q) ||
            cam.slug.toLowerCase().includes(q) ||
            cam.protocol.toLowerCase().includes(q),
        )
      : list;
    return layout === '8' ? applyPrimarySpotlight(matched, primaryCameraId) : matched;
  }, [cameras, filter, layout, primaryCameraId]);

  const capacity = LAYOUT_CAPACITIES[layout];
  const totalPages = capacity ? Math.max(1, Math.ceil(filteredCameras.length / capacity)) : 1;
  const safePage = Math.min(page, totalPages - 1);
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

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        if (wallFallbackFullscreen) {
          setWallFallbackFullscreen(false);
          return;
        }
        if (soloCameraId) {
          setSoloCameraId(null);
        }
        return;
      }
      if (
        (e.key === 'f' || e.key === 'F') &&
        !e.ctrlKey &&
        !e.metaKey &&
        !e.altKey &&
        !isEditableElement(e.target) &&
        cameras &&
        cameras.length > 0
      ) {
        e.preventDefault();
        toggleWallFullscreen();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => {
      window.removeEventListener('keydown', onKeyDown);
    };
  }, [wallFallbackFullscreen, soloCameraId, cameras, toggleWallFullscreen]);

  const handleLayoutChange = useCallback((next: GridLayout) => {
    setLayout(next);
    setPage(0);
    setSoloCameraId(null);
  }, []);

  const handleToggleSolo = useCallback(
    (cameraId: string) => {
      setSoloCameraId((prev) => {
        if (prev === cameraId) return null;
        if (layout === '1' || filteredCameras.length <= 1) return null;
        return cameraId;
      });
    },
    [layout, filteredCameras.length],
  );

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
    setPrimaryCameraId(cameraId);
    setPage(0);
  };

  const renderCameraGrid = () => {
    if (!cameras || cameras.length === 0) {
      return (
        <Card>
          <CardContent>
            <EmptyState message={t('live.empty')} />
            <Stack alignItems="center" sx={{ pb: 2 }}>
              <Button component={RouterLink} to="/cameras" variant="contained">
                {t('live.manageCameras')}
              </Button>
            </Stack>
          </CardContent>
        </Card>
      );
    }
    if (filteredCameras.length === 0) {
      return (
        <Card>
          <EmptyState message={t('live.emptyFiltered')} />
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
                p: 0.75,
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
            onPageChange={setPage}
            onExitSolo={() => setSoloCameraId(null)}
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
            <Button
              variant="outlined"
              size={isMobile ? 'small' : 'medium'}
              startIcon={<RefreshIcon />}
              onClick={reload}
              disabled={loading}
            >
              {t('common.refresh')}
            </Button>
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
          {!isWallFullscreen && (
            <LiveWallToolbar
              filter={filter}
              layout={layout}
              totalPages={totalPages}
              safePage={safePage}
              isSolo={isSolo}
              onFilterChange={(next) => {
                setFilter(next);
                setPage(0);
              }}
              onLayoutChange={handleLayoutChange}
              onPageChange={setPage}
              onExitSolo={() => setSoloCameraId(null)}
              onEnterWallFullscreen={toggleWallFullscreen}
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
