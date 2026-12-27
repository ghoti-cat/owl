import { useCallback } from 'react';
import Box from '@mui/material/Box';
import { api } from '../api/client';
import { PtzDirectionPad } from './common/PtzDirectionPad';

interface InTilePtzOverlayProps {
  cameraId: string;
  disabled?: boolean;
  compact?: boolean;
}

export function InTilePtzOverlay({
  cameraId,
  disabled = false,
  compact = false,
}: InTilePtzOverlayProps) {
  const handleMove = useCallback(
    (pan: number, tilt: number, zoom: number) => {
      api.cameraPTZ(cameraId, { action: 'move', pan, tilt, zoom }).catch(() => undefined);
    },
    [cameraId],
  );

  const handleStop = useCallback(() => {
    api.cameraPTZ(cameraId, { action: 'stop' }).catch(() => undefined);
  }, [cameraId]);

  return (
    <Box
      data-testid={`in-tile-ptz-${cameraId}`}
      onDoubleClick={(e) => e.stopPropagation()}
      sx={{
        position: 'absolute',
        right: 10,
        bottom: 10,
        zIndex: 3,
        p: 0.75,
        borderRadius: 1.5,
        bgcolor: 'rgba(10, 14, 20, 0.8)',
        backdropFilter: 'blur(6px)',
        border: '1px solid rgba(148, 163, 184, 0.24)',
        ...(compact
          ? {
              '@container (max-width: 440px)': {
                right: 6,
                bottom: 6,
                p: 0.5,
              },
            }
          : {}),
      }}
    >
      <PtzDirectionPad
        mode="hold"
        variant="overlay"
        compact={compact}
        disabled={disabled}
        onMove={handleMove}
        onStop={handleStop}
      />
    </Box>
  );
}
