import { useCallback, useEffect, useRef, type KeyboardEvent, type ReactNode } from 'react';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import IconButton from '@mui/material/IconButton';
import Stack from '@mui/material/Stack';
import Tooltip from '@mui/material/Tooltip';
import KeyboardArrowDownIcon from '@mui/icons-material/KeyboardArrowDown';
import KeyboardArrowLeftIcon from '@mui/icons-material/KeyboardArrowLeft';
import KeyboardArrowRightIcon from '@mui/icons-material/KeyboardArrowRight';
import KeyboardArrowUpIcon from '@mui/icons-material/KeyboardArrowUp';
import StopCircleOutlinedIcon from '@mui/icons-material/StopCircleOutlined';
import SyncIcon from '@mui/icons-material/Sync';
import ZoomInIcon from '@mui/icons-material/ZoomIn';
import ZoomOutIcon from '@mui/icons-material/ZoomOut';
import { useI18n } from '../../i18n/context';

interface PtzDirectionPadProps {
  mode: 'click' | 'hold';
  variant?: 'panel' | 'overlay';
  compact?: boolean;
  disabled: boolean;
  onMove: (pan: number, tilt: number, zoom: number) => void;
  onStop: () => void;
  showCalibrate?: boolean;
  onCalibrate?: () => void;
}

const COMPACT_OVERLAY_BTN_QUERY = {
  '@container (max-width: 440px)': { width: 30, height: 30, p: 0.25 },
} as const;

const OVERLAY_BTN_SX = {
  width: { xs: 44, sm: 36 },
  height: { xs: 44, sm: 36 },
  '@media (pointer: coarse)': { width: 44, height: 44 },
  color: '#f1f5f9',
  bgcolor: 'rgba(15, 21, 30, 0.76)',
  border: '1px solid rgba(148, 163, 184, 0.26)',
  '&:hover': { bgcolor: 'rgba(148, 163, 184, 0.24)' },
  '&.Mui-disabled': { color: 'rgba(255,255,255,0.35)' },
} as const;

const OVERLAY_STOP_SX = {
  width: { xs: 44, sm: 36 },
  height: { xs: 44, sm: 36 },
  '@media (pointer: coarse)': { width: 44, height: 44 },
  color: '#5eead4',
  bgcolor: 'rgba(0, 184, 148, 0.2)',
  border: '1px solid rgba(94, 234, 212, 0.5)',
  '&:hover': { bgcolor: 'rgba(0, 184, 148, 0.4)' },
} as const;

const PANEL_BTN_SX = {
  width: 48,
  height: 48,
  minWidth: 44,
  minHeight: 44,
  border: 1,
  borderColor: 'divider',
} as const;

const PANEL_STOP_SX = {
  width: 48,
  height: 48,
  minWidth: 44,
  minHeight: 44,
  border: 1,
  borderColor: 'primary.main',
} as const;

function buildHoldHandlers(isHold: boolean, onTrigger: () => void, onRelease: () => void) {
  if (!isHold) {
    return { onClick: onTrigger };
  }
  return {
    onPointerDown: (e: React.PointerEvent) => {
      e.stopPropagation();
      onTrigger();
    },
    onPointerUp: (e: React.PointerEvent) => {
      e.stopPropagation();
      onRelease();
    },
    onPointerCancel: (e: React.PointerEvent) => {
      e.stopPropagation();
      onRelease();
    },
    onPointerLeave: onRelease,
    onKeyDown: (e: KeyboardEvent) => {
      if (!e.repeat && (e.key === 'Enter' || e.key === ' ')) {
        e.preventDefault();
        onTrigger();
      }
    },
    onKeyUp: (e: KeyboardEvent) => {
      if (e.key === 'Enter' || e.key === ' ') {
        e.preventDefault();
        onRelease();
      }
    },
  };
}

function PadActionButton({
  isHold,
  isOverlay,
  compact,
  label,
  icon,
  disabled,
  onTrigger,
  onRelease,
}: {
  isHold: boolean;
  isOverlay: boolean;
  compact: boolean;
  label: string;
  icon: ReactNode;
  disabled: boolean;
  onTrigger: () => void;
  onRelease: () => void;
}) {
  const handlers = buildHoldHandlers(isHold, onTrigger, onRelease);
  const overlaySx = compact ? { ...OVERLAY_BTN_SX, ...COMPACT_OVERLAY_BTN_QUERY } : OVERLAY_BTN_SX;
  return (
    <Tooltip title={label}>
      <span>
        <IconButton
          size={isOverlay ? 'small' : 'medium'}
          aria-label={label}
          disabled={disabled}
          {...handlers}
          sx={isOverlay ? overlaySx : PANEL_BTN_SX}
        >
          {icon}
        </IconButton>
      </span>
    </Tooltip>
  );
}

export function PtzDirectionPad({
  mode,
  variant,
  compact = false,
  disabled,
  onMove,
  onStop,
  showCalibrate = false,
  onCalibrate,
}: PtzDirectionPadProps) {
  const { t } = useI18n();
  const isHold = mode === 'hold';
  const isOverlay = (variant ?? (isHold ? 'overlay' : 'panel')) === 'overlay';
  const holdingRef = useRef(false);

  const sendReleaseStop = useCallback(() => {
    if (!holdingRef.current) return;
    holdingRef.current = false;
    onStop();
  }, [onStop]);

  useEffect(() => {
    if (!isHold) return undefined;
    if (disabled) {
      sendReleaseStop();
    }

    window.addEventListener('blur', sendReleaseStop);
    window.addEventListener('pointerup', sendReleaseStop);
    return () => {
      window.removeEventListener('blur', sendReleaseStop);
      window.removeEventListener('pointerup', sendReleaseStop);
      sendReleaseStop();
    };
  }, [isHold, disabled, sendReleaseStop]);

  const handleMove = (pan: number, tilt: number, zoom: number) => {
    if (disabled) return;
    if (isHold) {
      holdingRef.current = true;
    }
    onMove(pan, tilt, zoom);
  };

  const handleExplicitStop = () => {
    if (disabled) return;
    holdingRef.current = false;
    onStop();
  };

  const iconSize = isOverlay ? 'small' : 'medium';
  const overlayStopSx = compact
    ? { ...OVERLAY_STOP_SX, ...COMPACT_OVERLAY_BTN_QUERY }
    : OVERLAY_STOP_SX;

  return (
    <Box>
      <Box
        sx={{
          display: 'grid',
          gridTemplateColumns: isOverlay
            ? { xs: 'repeat(3, 44px)', sm: 'repeat(3, 36px)' }
            : 'repeat(3, 48px)',
          ...(isOverlay
            ? {
                '@media (pointer: coarse)': { gridTemplateColumns: 'repeat(3, 44px)' },
                ...(compact
                  ? {
                      '@container (max-width: 440px)': {
                        gridTemplateColumns: 'repeat(3, 30px)',
                        gap: 0.35,
                      },
                    }
                  : {}),
              }
            : {}),
          gap: isOverlay ? 0.5 : 1,
          justifyContent: 'center',
          justifyItems: 'center',
          alignItems: 'center',
          mb: isOverlay ? 0 : 1.5,
        }}
      >
        <Box />
        <PadActionButton
          isHold={isHold}
          isOverlay={isOverlay}
          compact={compact}
          label={t('control.ptzUp')}
          icon={<KeyboardArrowUpIcon fontSize={iconSize} />}
          disabled={disabled}
          onTrigger={() => handleMove(0, 0.5, 0)}
          onRelease={sendReleaseStop}
        />
        <Box />
        <PadActionButton
          isHold={isHold}
          isOverlay={isOverlay}
          compact={compact}
          label={t('control.ptzLeft')}
          icon={<KeyboardArrowLeftIcon fontSize={iconSize} />}
          disabled={disabled}
          onTrigger={() => handleMove(-0.5, 0, 0)}
          onRelease={sendReleaseStop}
        />
        <Tooltip title={t('control.ptzStop')}>
          <span>
            <IconButton
              size={isOverlay ? 'small' : 'medium'}
              aria-label={t('control.ptzStop')}
              disabled={disabled}
              color={isOverlay ? undefined : 'primary'}
              onClick={(e) => {
                if (isOverlay) e.stopPropagation();
                handleExplicitStop();
              }}
              sx={isOverlay ? overlayStopSx : PANEL_STOP_SX}
            >
              <StopCircleOutlinedIcon fontSize={iconSize} />
            </IconButton>
          </span>
        </Tooltip>
        <PadActionButton
          isHold={isHold}
          isOverlay={isOverlay}
          compact={compact}
          label={t('control.ptzRight')}
          icon={<KeyboardArrowRightIcon fontSize={iconSize} />}
          disabled={disabled}
          onTrigger={() => handleMove(0.5, 0, 0)}
          onRelease={sendReleaseStop}
        />
        <Box />
        <PadActionButton
          isHold={isHold}
          isOverlay={isOverlay}
          compact={compact}
          label={t('control.ptzDown')}
          icon={<KeyboardArrowDownIcon fontSize={iconSize} />}
          disabled={disabled}
          onTrigger={() => handleMove(0, -0.5, 0)}
          onRelease={sendReleaseStop}
        />
        <Box />
      </Box>

      {isOverlay ? (
        <Stack direction="row" spacing={0.5} justifyContent="center" sx={{ mt: 0.5 }}>
          <PadActionButton
            isHold={isHold}
            isOverlay
            compact={compact}
            label={t('control.zoomIn')}
            icon={<ZoomInIcon fontSize="small" />}
            disabled={disabled}
            onTrigger={() => handleMove(0, 0, 0.5)}
            onRelease={sendReleaseStop}
          />
          <PadActionButton
            isHold={isHold}
            isOverlay
            compact={compact}
            label={t('control.zoomOut')}
            icon={<ZoomOutIcon fontSize="small" />}
            disabled={disabled}
            onTrigger={() => handleMove(0, 0, -0.5)}
            onRelease={sendReleaseStop}
          />
        </Stack>
      ) : (
        <Stack direction="row" spacing={1} justifyContent="center" flexWrap="wrap" useFlexGap>
          <Button
            size="small"
            variant="outlined"
            startIcon={<ZoomInIcon />}
            disabled={disabled}
            sx={{ minHeight: 44 }}
            {...buildHoldHandlers(isHold, () => handleMove(0, 0, 0.5), sendReleaseStop)}
          >
            {t('control.zoomIn')}
          </Button>
          <Button
            size="small"
            variant="outlined"
            startIcon={<ZoomOutIcon />}
            disabled={disabled}
            sx={{ minHeight: 44 }}
            {...buildHoldHandlers(isHold, () => handleMove(0, 0, -0.5), sendReleaseStop)}
          >
            {t('control.zoomOut')}
          </Button>
          {showCalibrate && onCalibrate && (
            <Button
              size="small"
              variant="outlined"
              startIcon={<SyncIcon />}
              disabled={disabled}
              sx={{ minHeight: 44 }}
              onClick={onCalibrate}
            >
              {t('control.calibrate')}
            </Button>
          )}
        </Stack>
      )}
    </Box>
  );
}
