import { useCallback, useEffect, useRef, useState, type ReactElement } from 'react';
import { keyframes } from '@mui/material/styles';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Card from '@mui/material/Card';
import CardContent from '@mui/material/CardContent';
import Chip from '@mui/material/Chip';
import IconButton from '@mui/material/IconButton';
import Stack from '@mui/material/Stack';
import ToggleButton from '@mui/material/ToggleButton';
import ToggleButtonGroup from '@mui/material/ToggleButtonGroup';
import Tooltip from '@mui/material/Tooltip';
import Typography from '@mui/material/Typography';
import AddAPhotoOutlinedIcon from '@mui/icons-material/AddAPhotoOutlined';
import CameraAltOutlinedIcon from '@mui/icons-material/CameraAltOutlined';
import ControlCameraIcon from '@mui/icons-material/ControlCamera';
import FullscreenExitIcon from '@mui/icons-material/FullscreenExit';
import FullscreenIcon from '@mui/icons-material/Fullscreen';
import OpenInFullIcon from '@mui/icons-material/OpenInFull';
import ShieldOutlinedIcon from '@mui/icons-material/ShieldOutlined';
import TuneOutlinedIcon from '@mui/icons-material/TuneOutlined';
import VolumeOffOutlinedIcon from '@mui/icons-material/VolumeOffOutlined';
import VolumeUpOutlinedIcon from '@mui/icons-material/VolumeUpOutlined';
import { buildSnapshotUrl } from '../api/client';
import type { Camera, StreamVariant } from '../api/types';
import { useI18n } from '../i18n/context';
import { MONO_FONT_FAMILY } from '../theme/palette';
import { formatMediaSummary } from '../utils/format';
import { formatCameraState, formatTranscodeBadge } from '../utils/labels';
import { PinchZoomSurface } from './common/PinchZoomSurface';
import { InTilePtzOverlay } from './InTilePtzOverlay';
import { LiveStreamPlayer } from './LiveStreamPlayer';
import { MonoBadge } from './MonoBadge';

const pulse = keyframes`
  0% { opacity: 1; }
  50% { opacity: 0.35; }
  100% { opacity: 1; }
`;

const STAGE_ICON_BTN_SX = {
  color: '#e6f7f4',
  minWidth: { xs: 44, sm: 32 },
  minHeight: { xs: 44, sm: 32 },
  '@media (pointer: coarse)': { minWidth: 44, minHeight: 44 },
  '&:hover': { bgcolor: 'rgba(0, 184, 148, 0.28)' },
} as const;

function resolveStatusTone(camera: Camera): {
  key: string;
  color: 'error' | 'success' | 'warning' | 'default';
  recording: boolean;
  privacy: boolean;
} {
  if (camera.mode === 'disabled') {
    return { key: 'disabled', color: 'default', recording: false, privacy: false };
  }
  const rt = camera.runtime;
  if (rt?.privacy_active || rt?.state === 'privacy') {
    return { key: 'privacy', color: 'warning', recording: false, privacy: true };
  }
  const state = (rt?.state || 'offline').toLowerCase();
  if (state === 'recording') {
    return { key: 'recording', color: 'error', recording: true, privacy: false };
  }
  if (state === 'online' || state === 'streaming') {
    return { key: 'online', color: 'success', recording: false, privacy: false };
  }
  if (state === 'connecting' || state === 'reconnecting' || state === 'idle') {
    return { key: state, color: 'default', recording: false, privacy: false };
  }
  return { key: 'offline', color: 'default', recording: false, privacy: false };
}

function buildTelemetryText(camera: Camera): string {
  const rt = camera.runtime;
  if (!rt) return '';
  return formatMediaSummary({
    videoCodec: rt.video_codec,
    audioCodec: rt.audio_codec,
    width: rt.width,
    height: rt.height,
    bitrateBps: rt.bitrate_bps,
  });
}

interface TileQuickBarProps {
  camera: Camera;
  hasPtz: boolean;
  hasAudio: boolean;
  muted: boolean;
  ptzOverlayOpen: boolean;
  isTileFullscreen: boolean;
  showInlineHeader: boolean;
  visible: boolean;
  onTogglePtz: () => void;
  onToggleMute: () => void;
  onSnapshot: () => void;
  onToggleFullscreen: () => void;
  onOpenControl: (cam: Camera) => void;
}

function TileQuickBar({
  camera,
  hasPtz,
  hasAudio,
  muted,
  ptzOverlayOpen,
  isTileFullscreen,
  showInlineHeader,
  visible,
  onTogglePtz,
  onToggleMute,
  onSnapshot,
  onToggleFullscreen,
  onOpenControl,
}: TileQuickBarProps) {
  const { t } = useI18n();
  const fsLabel = isTileFullscreen ? t('live.exitFullscreenTooltip') : t('live.fullscreenTooltip');

  return (
    <Stack
      direction="row"
      spacing={0.25}
      alignItems="center"
      data-testid={`live-tile-quickbar-${camera.id}`}
      onDoubleClick={(e) => e.stopPropagation()}
      onPointerDown={(e) => e.stopPropagation()}
      sx={{
        position: 'absolute',
        left: 8,
        bottom: 8,
        zIndex: 4,
        maxWidth: 'calc(100% - 16px)',
        px: 0.75,
        py: 0.25,
        borderRadius: 99,
        bgcolor: 'rgba(6, 14, 13, 0.8)',
        backdropFilter: 'blur(8px)',
        border: '1px solid rgba(94, 234, 212, 0.22)',
        opacity: { xs: 1, sm: visible ? 1 : 0 },
        transition: 'opacity 180ms ease',
        '&:focus-within, &:hover': { opacity: 1 },
      }}
    >
      {showInlineHeader && (
        <Typography
          variant="caption"
          noWrap
          sx={{
            color: '#e6f7f4',
            fontWeight: 600,
            px: 0.75,
            maxWidth: 160,
          }}
        >
          {camera.name}
        </Typography>
      )}

      {hasPtz && (
        <Tooltip title={t('live.ptzToggleTooltip')}>
          <IconButton
            size="small"
            aria-label={t('live.ptzToggleTooltip')}
            aria-pressed={ptzOverlayOpen}
            onClick={onTogglePtz}
            sx={{
              ...STAGE_ICON_BTN_SX,
              color: ptzOverlayOpen ? '#5eead4' : '#e6f7f4',
            }}
          >
            <ControlCameraIcon fontSize="small" />
          </IconButton>
        </Tooltip>
      )}

      {hasAudio && (
        <Tooltip title={muted ? t('live.unmuteTooltip') : t('live.muteTooltip')}>
          <IconButton
            size="small"
            aria-label={muted ? t('live.unmuteTooltip') : t('live.muteTooltip')}
            onClick={onToggleMute}
            sx={{
              ...STAGE_ICON_BTN_SX,
              color: muted ? '#e6f7f4' : '#5eead4',
            }}
          >
            {muted ? (
              <VolumeOffOutlinedIcon fontSize="small" />
            ) : (
              <VolumeUpOutlinedIcon fontSize="small" />
            )}
          </IconButton>
        </Tooltip>
      )}

      <Tooltip title={t('live.snapshotTooltip')}>
        <IconButton
          size="small"
          aria-label={t('live.snapshotTooltip')}
          onClick={onSnapshot}
          sx={STAGE_ICON_BTN_SX}
        >
          <CameraAltOutlinedIcon fontSize="small" />
        </IconButton>
      </Tooltip>

      <Tooltip title={fsLabel}>
        <IconButton
          size="small"
          aria-label={fsLabel}
          onClick={onToggleFullscreen}
          sx={STAGE_ICON_BTN_SX}
        >
          {isTileFullscreen ? (
            <FullscreenExitIcon fontSize="small" />
          ) : (
            <FullscreenIcon fontSize="small" />
          )}
        </IconButton>
      </Tooltip>

      {showInlineHeader && (
        <Button
          size="small"
          variant="outlined"
          startIcon={<TuneOutlinedIcon fontSize="small" />}
          onClick={() => onOpenControl(camera)}
          sx={{
            ml: 0.5,
            minHeight: { xs: 36, sm: 28 },
            py: 0.25,
            px: 1,
            color: '#5eead4',
            borderColor: 'rgba(94, 234, 212, 0.45)',
            '&:hover': {
              borderColor: '#5eead4',
              bgcolor: 'rgba(0, 184, 148, 0.22)',
            },
          }}
        >
          {t('live.controlButton')}
        </Button>
      )}
    </Stack>
  );
}

interface TileStatusBadgesProps {
  status: ReturnType<typeof resolveStatusTone>;
  playerMode: 'mse' | 'snapshot' | 'idle';
  transcodeBadge: string | null;
  telemetry: string;
}

function TileStatusBadges({
  status,
  playerMode,
  transcodeBadge,
  telemetry,
}: TileStatusBadgesProps) {
  const { t } = useI18n();

  let statusIcon: ReactElement | undefined;
  if (status.recording) {
    statusIcon = (
      <Box
        component="span"
        sx={{
          width: 8,
          height: 8,
          borderRadius: '50%',
          bgcolor: '#ffffff',
          animation: `${pulse} 1.4s ease-in-out infinite`,
        }}
      />
    );
  } else if (status.privacy) {
    statusIcon = <ShieldOutlinedIcon sx={{ fontSize: 14 }} />;
  }

  return (
    <>
      <Stack
        direction="row"
        spacing={0.75}
        alignItems="center"
        sx={{ position: 'absolute', top: 10, left: 10, zIndex: 2, pointerEvents: 'none' }}
      >
        <Chip
          size="small"
          color={status.color}
          icon={statusIcon}
          label={formatCameraState(t, status.key).toUpperCase()}
          sx={{
            fontWeight: 700,
            fontSize: '0.68rem',
            height: 22,
            bgcolor: status.color === 'default' ? 'rgba(10, 18, 17, 0.78)' : undefined,
            color: status.color === 'default' ? '#e2f1ee' : undefined,
          }}
        />
        {playerMode !== 'idle' && (
          <Chip
            size="small"
            label={playerMode === 'mse' ? t('live.liveBadge') : t('live.snapshotFallbackBadge')}
            sx={{
              height: 22,
              fontSize: '0.66rem',
              fontWeight: 700,
              bgcolor: 'rgba(10, 18, 17, 0.72)',
              color: playerMode === 'mse' ? '#5eead4' : '#cbd5e1',
            }}
          />
        )}
        {transcodeBadge && (
          <Chip
            size="small"
            label={transcodeBadge}
            sx={{
              height: 22,
              fontSize: '0.66rem',
              fontWeight: 700,
              bgcolor: 'rgba(10, 18, 17, 0.72)',
              color: '#fcd34d',
            }}
          />
        )}
      </Stack>

      {telemetry && (
        <Box sx={{ position: 'absolute', top: 10, right: 10, zIndex: 2, pointerEvents: 'none' }}>
          <Box
            sx={{
              bgcolor: 'rgba(10, 18, 17, 0.76)',
              borderRadius: 1,
              px: 0.75,
              py: 0.25,
              color: '#d9f2ec',
              fontSize: '0.7rem',
              fontFamily: MONO_FONT_FAMILY,
            }}
          >
            {telemetry}
          </Box>
        </Box>
      )}
    </>
  );
}

interface TileFooterProps {
  camera: Camera;
  effectiveVariant: StreamVariant;
  hasSub: boolean;
  canPromotePrimary: boolean;
  isAdmin: boolean;
  capturingSnapshot: boolean;
  isTileFullscreen: boolean;
  onVariantChange: (next: StreamVariant) => void;
  onPromotePrimary?: (cameraId: string) => void;
  onCaptureEventSnapshot?: (camera: Camera) => void;
  onOpenControl: (cam: Camera) => void;
}

function TileFooter({
  camera,
  effectiveVariant,
  hasSub,
  canPromotePrimary,
  isAdmin,
  capturingSnapshot,
  isTileFullscreen,
  onVariantChange,
  onPromotePrimary,
  onCaptureEventSnapshot,
  onOpenControl,
}: TileFooterProps) {
  const { t } = useI18n();

  return (
    <CardContent sx={{ py: 1, px: 1.5, '&:last-child': { pb: 1 } }}>
      <Stack
        direction="row"
        alignItems="center"
        justifyContent="space-between"
        spacing={1}
        flexWrap="wrap"
        useFlexGap
      >
        <Stack direction="row" spacing={0.75} alignItems="center" sx={{ minWidth: 0, flex: 1 }}>
          <Typography variant="subtitle2" noWrap title={camera.name}>
            {camera.name}
          </Typography>
          <MonoBadge value={camera.protocol.toUpperCase()} />
        </Stack>

        <Stack direction="row" spacing={0.5} alignItems="center" sx={{ flexShrink: 0 }}>
          <ToggleButtonGroup
            size="small"
            exclusive
            aria-label={t('live.streamVariantAria')}
            value={effectiveVariant}
            onChange={(_, next: StreamVariant | null) => {
              if (next) onVariantChange(next);
            }}
          >
            <ToggleButton
              value="main"
              sx={{ py: 0.25, px: 0.75, minHeight: { xs: 36, sm: 28 }, fontSize: '0.7rem' }}
            >
              {t('live.stream.main')}
            </ToggleButton>
            <ToggleButton
              value="sub"
              disabled={!hasSub}
              sx={{ py: 0.25, px: 0.75, minHeight: { xs: 36, sm: 28 }, fontSize: '0.7rem' }}
            >
              {t('live.stream.sub')}
            </ToggleButton>
          </ToggleButtonGroup>

          {canPromotePrimary && onPromotePrimary && (
            <Tooltip title={t('live.setPrimary')}>
              <IconButton
                size="small"
                aria-label={`${t('live.setPrimary')} ${camera.name}`}
                onClick={() => onPromotePrimary(camera.id)}
                sx={{ minWidth: { xs: 44, sm: 32 }, minHeight: { xs: 44, sm: 32 } }}
              >
                <OpenInFullIcon fontSize="small" />
              </IconButton>
            </Tooltip>
          )}

          {isAdmin && onCaptureEventSnapshot && (
            <Tooltip title={t('live.captureEventSnapshotTooltip')}>
              <span>
                <IconButton
                  size="small"
                  aria-label={t('live.captureEventSnapshotTooltip')}
                  disabled={capturingSnapshot}
                  onClick={() => onCaptureEventSnapshot(camera)}
                  sx={{ minWidth: { xs: 44, sm: 32 }, minHeight: { xs: 44, sm: 32 } }}
                >
                  <AddAPhotoOutlinedIcon fontSize="small" />
                </IconButton>
              </span>
            </Tooltip>
          )}

          {!isTileFullscreen && (
            <Button
              size="small"
              variant="outlined"
              startIcon={<TuneOutlinedIcon fontSize="small" />}
              onClick={() => onOpenControl(camera)}
              sx={{ minHeight: { xs: 36, sm: 30 } }}
            >
              {t('live.controlButton')}
            </Button>
          )}
        </Stack>
      </Stack>
    </CardContent>
  );
}

interface LiveCameraTileProps {
  camera: Camera;
  streamToken: string;
  isAdmin: boolean;
  isPrimarySpotlight?: boolean;
  canPromotePrimary?: boolean;
  capturingSnapshot?: boolean;
  fillContainer?: boolean;
  compactWall?: boolean;
  onPromotePrimary?: (cameraId: string) => void;
  onCaptureEventSnapshot?: (camera: Camera) => void;
  onToggleSolo?: (cameraId: string) => void;
  onOpenControl: (cam: Camera) => void;
}

export function LiveCameraTile({
  camera,
  streamToken,
  isAdmin,
  isPrimarySpotlight = false,
  canPromotePrimary = false,
  capturingSnapshot = false,
  fillContainer = false,
  compactWall = false,
  onPromotePrimary,
  onCaptureEventSnapshot,
  onToggleSolo,
  onOpenControl,
}: LiveCameraTileProps) {
  const { t } = useI18n();
  const stageRef = useRef<HTMLDivElement | null>(null);
  const hasSub = Boolean(camera.sub_stream_url);
  const [variant, setVariant] = useState<StreamVariant>(hasSub ? 'sub' : 'main');
  const effectiveVariant: StreamVariant = hasSub ? variant : 'main';
  const [playerMode, setPlayerMode] = useState<'mse' | 'snapshot' | 'idle'>('idle');
  const [muted, setMuted] = useState(true);
  const [ptzOverlayOpen, setPtzOverlayOpen] = useState(false);
  const [theaterMode, setTheaterMode] = useState(false);
  const [nativeFullscreen, setNativeFullscreen] = useState(false);
  const [stageHovered, setStageHovered] = useState(false);

  const isTileFullscreen = theaterMode || nativeFullscreen;
  const status = resolveStatusTone(camera);
  const telemetry = buildTelemetryText(camera);
  const transcodeBadge = formatTranscodeBadge(t, camera.runtime);
  const hasAudio = Boolean(camera.runtime?.audio_codec);
  const hasPtz = Boolean(camera.capabilities.ptz);
  const isOnline = status.key === 'online' || status.key === 'recording';

  useEffect(() => {
    const onFullscreenChange = () => {
      setNativeFullscreen(
        Boolean(stageRef.current && document.fullscreenElement === stageRef.current),
      );
    };
    document.addEventListener('fullscreenchange', onFullscreenChange);
    return () => {
      document.removeEventListener('fullscreenchange', onFullscreenChange);
    };
  }, []);

  useEffect(() => {
    if (!theaterMode) return undefined;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation();
        setTheaterMode(false);
      }
    };
    window.addEventListener('keydown', onKeyDown, { capture: true });
    return () => {
      window.removeEventListener('keydown', onKeyDown, { capture: true });
    };
  }, [theaterMode]);

  const handleCodecUnsupported = useCallback(() => {
    if (effectiveVariant === 'main' && hasSub) {
      setVariant('sub');
    }
  }, [effectiveVariant, hasSub]);

  const handleSnapshot = () => {
    const url = buildSnapshotUrl(camera.id, streamToken, Date.now());
    const anchor = document.createElement('a');
    anchor.href = url;
    anchor.download = `${camera.slug || camera.id}-snapshot.jpg`;
    anchor.rel = 'noopener';
    document.body.appendChild(anchor);
    anchor.click();
    anchor.remove();
  };

  const handleFullscreen = () => {
    const el = stageRef.current;
    if (!el) return;
    if (document.fullscreenElement === el) {
      document.exitFullscreen?.().catch(() => undefined);
      return;
    }
    if (theaterMode) {
      setTheaterMode(false);
      return;
    }
    if (typeof el.requestFullscreen === 'function') {
      el.requestFullscreen().catch(() => {
        setTheaterMode(true);
      });
    } else {
      setTheaterMode(true);
    }
  };

  const handleStageDoubleClick = () => {
    if (onToggleSolo) {
      onToggleSolo(camera.id);
      return;
    }
    if (canPromotePrimary && onPromotePrimary) {
      onPromotePrimary(camera.id);
    }
  };

  const showInlineHeader = compactWall || isTileFullscreen;
  const stageStretch = theaterMode || fillContainer || isPrimarySpotlight;
  let stageMinHeight: number | undefined;
  if (fillContainer) {
    stageMinHeight = 0;
  } else if (isPrimarySpotlight) {
    stageMinHeight = 240;
  }

  return (
    <Card
      data-testid={`live-camera-tile-${camera.id}`}
      data-primary={isPrimarySpotlight ? 'true' : 'false'}
      sx={{
        overflow: 'hidden',
        display: 'flex',
        flexDirection: 'column',
        minWidth: 0,
        minHeight: fillContainer ? 0 : undefined,
        height: fillContainer || isPrimarySpotlight ? '100%' : undefined,
        ...(compactWall
          ? {
              borderRadius: 1,
              bgcolor: '#050b0a',
              borderColor: 'rgba(94, 234, 212, 0.16)',
            }
          : {}),
        ...(isPrimarySpotlight
          ? {
              gridColumn: { md: '1 / span 3' },
              gridRow: { md: '1 / span 3' },
            }
          : {}),
      }}
    >
      <Box
        ref={stageRef}
        data-testid={`live-camera-stage-${camera.id}`}
        data-theater={theaterMode ? 'true' : 'false'}
        onMouseEnter={() => setStageHovered(true)}
        onMouseLeave={() => setStageHovered(false)}
        sx={{
          position: theaterMode ? 'fixed' : 'relative',
          ...(theaterMode
            ? {
                inset: 0,
                width: '100vw',
                height: '100dvh',
                zIndex: 1300,
              }
            : {
                width: '100%',
                aspectRatio: stageStretch ? 'unset' : '16 / 9',
                minHeight: stageMinHeight,
                flex: stageStretch ? 1 : undefined,
              }),
          bgcolor: '#050b0a',
          overflow: 'hidden',
        }}
      >
        <PinchZoomSurface
          disabled={camera.mode === 'disabled' || status.privacy}
          onUnzoomedDoubleClick={handleStageDoubleClick}
        >
          <LiveStreamPlayer
            cameraId={camera.id}
            cameraName={camera.name}
            variant={effectiveVariant}
            streamToken={streamToken}
            privacyActive={status.privacy}
            disabled={camera.mode === 'disabled'}
            isOnline={isOnline}
            muted={muted}
            onModeChange={setPlayerMode}
            onCodecUnsupported={handleCodecUnsupported}
          />
        </PinchZoomSurface>

        <TileStatusBadges
          status={status}
          playerMode={playerMode}
          transcodeBadge={transcodeBadge}
          telemetry={telemetry}
        />

        <TileQuickBar
          camera={camera}
          hasPtz={hasPtz}
          hasAudio={hasAudio}
          muted={muted}
          ptzOverlayOpen={ptzOverlayOpen}
          isTileFullscreen={isTileFullscreen}
          showInlineHeader={showInlineHeader}
          visible={stageHovered || isTileFullscreen || compactWall || ptzOverlayOpen}
          onTogglePtz={() => setPtzOverlayOpen((prev) => !prev)}
          onToggleMute={() => setMuted((prev) => !prev)}
          onSnapshot={handleSnapshot}
          onToggleFullscreen={handleFullscreen}
          onOpenControl={onOpenControl}
        />

        {hasPtz && ptzOverlayOpen && <InTilePtzOverlay cameraId={camera.id} disabled={!isAdmin} />}
      </Box>

      {!compactWall && (
        <TileFooter
          camera={camera}
          effectiveVariant={effectiveVariant}
          hasSub={hasSub}
          canPromotePrimary={canPromotePrimary}
          isAdmin={isAdmin}
          capturingSnapshot={capturingSnapshot}
          isTileFullscreen={isTileFullscreen}
          onVariantChange={setVariant}
          onPromotePrimary={onPromotePrimary}
          onCaptureEventSnapshot={onCaptureEventSnapshot}
          onOpenControl={onOpenControl}
        />
      )}
    </Card>
  );
}
