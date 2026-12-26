import { useEffect, useRef, useState, type ReactNode, type RefObject } from 'react';
import FullscreenExitIcon from '@mui/icons-material/FullscreenExit';
import FullscreenIcon from '@mui/icons-material/Fullscreen';
import PauseIcon from '@mui/icons-material/Pause';
import PlayArrowIcon from '@mui/icons-material/PlayArrow';
import VolumeOffOutlinedIcon from '@mui/icons-material/VolumeOffOutlined';
import VolumeUpOutlinedIcon from '@mui/icons-material/VolumeUpOutlined';
import Box from '@mui/material/Box';
import IconButton from '@mui/material/IconButton';
import Stack from '@mui/material/Stack';
import Tooltip from '@mui/material/Tooltip';
import Typography from '@mui/material/Typography';
import { PinchZoomSurface } from '../../components/common/PinchZoomSurface';
import { useI18n } from '../../i18n/context';

interface RecordingVideoControlsProps {
  videoRef: RefObject<HTMLVideoElement | null>;
  cameraName: string;
  hasAudio?: boolean;
  muted: boolean;
  onToggleMute: () => void;
  isPlaying: boolean;
  onTogglePlaying: () => void;
  children: ReactNode;
}

export function RecordingVideoControls({
  videoRef,
  cameraName,
  hasAudio = true,
  muted,
  onToggleMute,
  isPlaying,
  onTogglePlaying,
  children,
}: RecordingVideoControlsProps) {
  const { t } = useI18n();
  const stageRef = useRef<HTMLDivElement>(null);
  const [mode, setMode] = useState<'inline' | 'native' | 'theater'>('inline');
  const fullscreen = mode !== 'inline';
  const audioLabel = muted ? t('live.unmuteTooltip') : t('live.muteTooltip');
  const fullscreenLabel = fullscreen
    ? t('live.exitFullscreenTooltip')
    : t('live.fullscreenTooltip');

  useEffect(() => {
    const stage = stageRef.current;
    if (!stage) return;
    const syncFullscreen = () =>
      setMode(document.fullscreenElement === stage ? 'native' : 'inline');
    stage.addEventListener('fullscreenchange', syncFullscreen);
    return () => stage.removeEventListener('fullscreenchange', syncFullscreen);
  }, []);

  useEffect(() => {
    if (mode !== 'theater') return;
    const onEscape = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return;
      event.stopPropagation();
      setMode('inline');
    };
    window.addEventListener('keydown', onEscape, true);
    return () => window.removeEventListener('keydown', onEscape, true);
  }, [mode]);

  const toggleFullscreen = () => {
    const stage = stageRef.current;
    if (!stage) return;
    if (mode === 'theater') {
      setMode('inline');
    } else if (document.fullscreenElement === stage) {
      document.exitFullscreen().catch(() => undefined);
    } else if (stage.requestFullscreen) {
      stage.requestFullscreen().catch(() => setMode('theater'));
    } else {
      setMode('theater');
    }
  };

  const toggleMute = () => {
    // Keep unmuting in the user gesture on browsers with autoplay restrictions.
    if (videoRef.current) videoRef.current.muted = !muted;
    onToggleMute();
  };

  return (
    <Box
      ref={stageRef}
      data-theater={mode === 'theater'}
      sx={{
        position: mode === 'theater' ? 'fixed' : 'absolute',
        inset: 0,
        zIndex: mode === 'theater' ? 'modal' : undefined,
        bgcolor: '#070a0f',
        overflow: 'hidden',
        '@media (hover: hover) and (min-width: 600px)': {
          '&:not(:hover):not(:focus-within) > [role="group"]': { opacity: fullscreen ? 1 : 0 },
        },
      }}
    >
      <PinchZoomSurface onUnzoomedDoubleClick={toggleFullscreen}>{children}</PinchZoomSurface>
      <Stack
        role="group"
        aria-label={cameraName}
        direction="row"
        spacing={0.25}
        alignItems="center"
        sx={{
          position: 'absolute',
          bottom: 8,
          left: 8,
          zIndex: 4,
          maxWidth: 'calc(100% - 16px)',
          py: 0.25,
          px: 0.75,
          borderRadius: 99,
          bgcolor: 'rgba(10, 14, 20, 0.82)',
          backdropFilter: 'blur(8px)',
          border: '1px solid rgba(148, 163, 184, 0.24)',
          color: '#f1f5f9',
          transition: 'opacity 180ms ease',
          '& .MuiIconButton-root': {
            minWidth: { xs: 44, sm: 32 },
            minHeight: { xs: 44, sm: 32 },
            '@media (pointer: coarse)': { minWidth: 44, minHeight: 44 },
            '&:hover': { bgcolor: 'rgba(148, 163, 184, 0.22)' },
          },
        }}
      >
        {fullscreen && (
          <>
            <Typography variant="caption" noWrap sx={{ px: 0.75, maxWidth: 160, fontWeight: 600 }}>
              {cameraName}
            </Typography>
            <IconButton
              size="small"
              color="inherit"
              onClick={onTogglePlaying}
              aria-label={t(isPlaying ? 'recordings.pausePlayback' : 'recordings.resumePlayback')}
            >
              {isPlaying ? <PauseIcon fontSize="small" /> : <PlayArrowIcon fontSize="small" />}
            </IconButton>
          </>
        )}
        {hasAudio && (
          <Tooltip title={audioLabel}>
            <IconButton
              size="small"
              onClick={toggleMute}
              aria-label={audioLabel}
              sx={{ color: muted ? 'inherit' : '#5eead4' }}
            >
              {muted ? (
                <VolumeOffOutlinedIcon fontSize="small" />
              ) : (
                <VolumeUpOutlinedIcon fontSize="small" />
              )}
            </IconButton>
          </Tooltip>
        )}
        <Tooltip title={fullscreenLabel}>
          <IconButton
            size="small"
            color="inherit"
            onClick={toggleFullscreen}
            aria-label={fullscreenLabel}
          >
            {fullscreen ? (
              <FullscreenExitIcon fontSize="small" />
            ) : (
              <FullscreenIcon fontSize="small" />
            )}
          </IconButton>
        </Tooltip>
      </Stack>
    </Box>
  );
}
