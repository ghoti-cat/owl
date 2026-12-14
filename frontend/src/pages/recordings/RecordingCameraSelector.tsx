import { type ReactNode, useMemo, useState } from 'react';
import Box from '@mui/material/Box';
import Chip from '@mui/material/Chip';
import IconButton from '@mui/material/IconButton';
import InputAdornment from '@mui/material/InputAdornment';
import Stack from '@mui/material/Stack';
import TextField from '@mui/material/TextField';
import ToggleButton from '@mui/material/ToggleButton';
import ToggleButtonGroup from '@mui/material/ToggleButtonGroup';
import Tooltip from '@mui/material/Tooltip';
import Typography from '@mui/material/Typography';
import AddIcon from '@mui/icons-material/Add';
import CheckCircleIcon from '@mui/icons-material/CheckCircle';
import ClearIcon from '@mui/icons-material/Clear';
import CropSquareIcon from '@mui/icons-material/CropSquare';
import GridViewIcon from '@mui/icons-material/GridView';
import SearchIcon from '@mui/icons-material/Search';
import VideocamOffOutlinedIcon from '@mui/icons-material/VideocamOffOutlined';
import VideocamOutlinedIcon from '@mui/icons-material/VideocamOutlined';
import { buildSnapshotUrl } from '../../api/client';
import type { Camera } from '../../api/types';
import { useI18n } from '../../i18n/context';
import { MONO_FONT_FAMILY } from '../../theme/palette';
import { cameraStatus, formatCameraProtocol, formatCameraState } from '../../utils/labels';

export type RecordingSyncMode = 'single' | 'multi';

interface RecordingCameraSelectorProps {
  dateControls: ReactNode;
  cameras: Camera[];
  selectedCameraIds: string[];
  syncMode: RecordingSyncMode;
  streamToken: string;
  maxSyncCameras: number;
  onSyncModeChange: (mode: RecordingSyncMode) => void;
  onSelectSingle: (cameraId: string) => void;
  onToggleMulti: (cameraId: string) => void;
  onAddToSync: (cameraId: string) => void;
}

const DOT_COLORS = {
  success: '#10b981',
  warning: '#f59e0b',
  error: '#f87171',
  default: '#94a3b8',
};

function CameraThumbnail({
  showFallback,
  isOffline,
  snapshotUrl,
  onError,
}: {
  showFallback: boolean;
  isOffline: boolean;
  snapshotUrl: string;
  onError: () => void;
}) {
  if (!showFallback) {
    return (
      <Box
        component="img"
        src={snapshotUrl}
        alt=""
        loading="lazy"
        onError={onError}
        sx={{
          width: '100%',
          height: '100%',
          objectFit: 'cover',
          display: 'block',
        }}
      />
    );
  }
  const Icon = isOffline ? VideocamOffOutlinedIcon : VideocamOutlinedIcon;
  return <Icon sx={{ fontSize: 24, color: 'rgba(148, 163, 184, 0.65)' }} />;
}

function CameraPreviewCard({
  camera,
  selected,
  slotIndex,
  syncMode,
  atLimit,
  canQuickAdd,
  streamToken,
  onSelect,
  onQuickAdd,
}: {
  camera: Camera;
  selected: boolean;
  slotIndex: number;
  syncMode: RecordingSyncMode;
  atLimit: boolean;
  canQuickAdd: boolean;
  streamToken: string;
  onSelect: () => void;
  onQuickAdd: () => void;
}) {
  const { t } = useI18n();
  const [imgFailed, setImgFailed] = useState(false);

  const { key: state, color } = cameraStatus(camera);
  const isOffline = state === 'disabled' || state === 'offline' || state === 'error';
  const showFallback = imgFailed || isOffline || state === 'privacy';
  const snapshotUrl = buildSnapshotUrl(camera.id, streamToken);
  const dotColor = state === 'recording' ? '#ef4444' : DOT_COLORS[color];
  const protocolLabel = formatCameraProtocol(t, camera.protocol);

  return (
    <Box
      data-testid={`recording-camera-card-${camera.id}`}
      sx={{
        position: 'relative',
        width: { xs: 148, sm: 168 },
        flexShrink: 0,
        scrollSnapAlign: 'start',
      }}
    >
      <Box
        component="button"
        type="button"
        aria-pressed={selected}
        aria-label={camera.name}
        disabled={atLimit}
        onClick={onSelect}
        sx={{
          width: '100%',
          p: 0,
          display: 'flex',
          flexDirection: 'column',
          textAlign: 'left',
          borderRadius: 2,
          overflow: 'hidden',
          border: '2px solid',
          borderColor: selected ? 'primary.main' : 'divider',
          bgcolor: 'background.paper',
          boxShadow: selected ? '0 0 0 2px rgba(0, 184, 148, 0.22)' : 'none',
          cursor: atLimit ? 'not-allowed' : 'pointer',
          opacity: atLimit ? 0.48 : 1,
          transition: 'border-color 140ms ease, box-shadow 140ms ease, transform 140ms ease',
          '&:hover': atLimit
            ? undefined
            : {
                borderColor: selected ? 'primary.main' : 'primary.light',
              },
          '&:focus-visible': {
            outline: '2px solid',
            outlineColor: 'primary.main',
            outlineOffset: 2,
          },
        }}
      >
        <Box
          sx={{
            position: 'relative',
            width: '100%',
            aspectRatio: '16 / 9',
            bgcolor: '#0b1413',
            overflow: 'hidden',
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'center',
          }}
        >
          <CameraThumbnail
            showFallback={showFallback}
            isOffline={isOffline}
            snapshotUrl={snapshotUrl}
            onError={() => setImgFailed(true)}
          />

          <Box
            sx={{
              position: 'absolute',
              inset: 0,
              background:
                'linear-gradient(180deg, rgba(5,11,10,0.45) 0%, rgba(5,11,10,0) 45%, rgba(5,11,10,0.72) 100%)',
              pointerEvents: 'none',
            }}
          />

          <Box
            title={formatCameraState(t, state)}
            sx={{
              position: 'absolute',
              top: 6,
              left: 6,
              width: 8,
              height: 8,
              borderRadius: '50%',
              bgcolor: color === 'error' ? '#0b1413' : dotColor,
              border: `2px solid ${dotColor}`,
              boxShadow: `0 0 0 2px rgba(5, 11, 10, 0.72), 0 0 6px ${dotColor}`,
            }}
          />

          {syncMode === 'multi' && slotIndex >= 0 && (
            <Box
              data-testid={`recording-camera-slot-${camera.id}`}
              sx={{
                position: 'absolute',
                top: 5,
                right: 5,
                px: 0.6,
                py: 0.1,
                borderRadius: 0.75,
                bgcolor: '#00b894',
                color: '#041714',
                fontFamily: MONO_FONT_FAMILY,
                fontSize: '0.68rem',
                fontWeight: 800,
                lineHeight: 1.3,
                boxShadow: '0 1px 4px rgba(0, 0, 0, 0.45)',
              }}
            >
              {`#${slotIndex + 1}`}
            </Box>
          )}

          <Box
            sx={{
              position: 'absolute',
              bottom: 5,
              left: 6,
              px: 0.55,
              py: 0.1,
              borderRadius: 0.75,
              bgcolor: 'rgba(8, 16, 15, 0.78)',
              border: '1px solid rgba(255, 255, 255, 0.12)',
              color: '#cfe8e2',
              fontFamily: MONO_FONT_FAMILY,
              fontSize: '0.6rem',
              fontWeight: 700,
              letterSpacing: '0.03em',
              lineHeight: 1.3,
            }}
          >
            {protocolLabel}
          </Box>
        </Box>

        <Stack
          direction="row"
          spacing={0.5}
          alignItems="center"
          justifyContent="space-between"
          sx={{
            width: '100%',
            px: 1,
            py: 0.65,
            bgcolor: selected ? 'rgba(0, 184, 148, 0.10)' : 'transparent',
          }}
        >
          <Typography
            variant="caption"
            noWrap
            sx={{
              fontWeight: selected ? 700 : 600,
              color: selected ? 'primary.main' : 'text.primary',
              minWidth: 0,
            }}
          >
            {camera.name}
          </Typography>
          {selected && (
            <CheckCircleIcon sx={{ fontSize: 14, color: 'primary.main', flexShrink: 0 }} />
          )}
        </Stack>
      </Box>

      {canQuickAdd && (
        <Tooltip title={t('recordings.addToSync', { name: camera.name })}>
          <IconButton
            size="small"
            aria-label={t('recordings.addToSync', { name: camera.name })}
            onClick={onQuickAdd}
            sx={{
              position: 'absolute',
              top: 5,
              right: 5,
              zIndex: 2,
              width: 24,
              height: 24,
              bgcolor: 'rgba(8, 16, 15, 0.78)',
              border: '1px solid rgba(255, 255, 255, 0.18)',
              color: '#e2f1ee',
              '&:hover': {
                bgcolor: '#00b894',
                color: '#041714',
              },
            }}
          >
            <AddIcon sx={{ fontSize: 14 }} />
          </IconButton>
        </Tooltip>
      )}
    </Box>
  );
}

export function RecordingCameraSelector({
  dateControls,
  cameras,
  selectedCameraIds,
  syncMode,
  streamToken,
  maxSyncCameras,
  onSyncModeChange,
  onSelectSingle,
  onToggleMulti,
  onAddToSync,
}: RecordingCameraSelectorProps) {
  const { t } = useI18n();
  const [searchQuery, setSearchQuery] = useState('');

  const showSearch = cameras.length > 5;
  const filteredCameras = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    if (!q) return cameras;
    return cameras.filter(
      (cam) =>
        cam.name.toLowerCase().includes(q) ||
        cam.protocol.toLowerCase().includes(q) ||
        cam.slug.toLowerCase().includes(q),
    );
  }, [cameras, searchQuery]);

  return (
    <Stack spacing={1.5} sx={{ width: '100%', minWidth: 0, containerType: 'inline-size' }}>
      <Stack
        direction="row"
        spacing={1}
        alignItems="center"
        justifyContent="space-between"
        flexWrap="wrap"
        useFlexGap
      >
        {dateControls}
        {showSearch && (
          <TextField
            size="small"
            value={searchQuery}
            onChange={(e) => setSearchQuery(e.target.value)}
            placeholder={t('recordings.searchCameras')}
            slotProps={{
              htmlInput: {
                'aria-label': t('recordings.searchCameras'),
              },
              input: {
                startAdornment: (
                  <InputAdornment position="start">
                    <SearchIcon sx={{ fontSize: 16, color: 'text.secondary' }} />
                  </InputAdornment>
                ),
                endAdornment: searchQuery ? (
                  <InputAdornment position="end">
                    <IconButton
                      size="small"
                      aria-label={t('common.close')}
                      onClick={() => setSearchQuery('')}
                      sx={{ p: 0.25 }}
                    >
                      <ClearIcon sx={{ fontSize: 14 }} />
                    </IconButton>
                  </InputAdornment>
                ) : undefined,
              },
            }}
            sx={{
              width: 210,
              ml: 'auto',
              '@container (max-width: 900px)': { width: '100%', order: 1 },
            }}
          />
        )}

        <Stack
          direction="row"
          alignItems="center"
          justifyContent="flex-end"
          flexWrap="wrap"
          spacing={1}
          useFlexGap
          sx={{ ml: showSearch ? 0 : 'auto', '@container (max-width: 900px)': { ml: 'auto' } }}
        >
          {syncMode === 'multi' && (
            <Chip
              size="small"
              color="primary"
              variant="outlined"
              label={`${selectedCameraIds.length}/${maxSyncCameras}`}
              title={t('recordings.selectedCount', {
                count: selectedCameraIds.length,
                max: maxSyncCameras,
              })}
              sx={{
                height: 22,
                fontFamily: MONO_FONT_FAMILY,
                fontSize: '0.68rem',
                fontWeight: 700,
              }}
            />
          )}
          <ToggleButtonGroup
            size="small"
            exclusive
            color="primary"
            value={syncMode}
            aria-label={t('recordings.modeLabel')}
            onChange={(_, next: RecordingSyncMode | null) => {
              if (next) onSyncModeChange(next);
            }}
            sx={{
              '& .MuiToggleButton-root': {
                height: 40,
                px: 1.75,
                fontSize: '0.875rem',
                whiteSpace: 'nowrap',
                '@container (max-width: 680px)': {
                  px: 1,
                  fontSize: '0.8125rem',
                  '& .MuiSvgIcon-root': { fontSize: 16, mr: 0.5 },
                },
              },
            }}
          >
            <ToggleButton value="single">
              <CropSquareIcon sx={{ fontSize: 18, mr: 0.75 }} />
              {t('recordings.modeSingle')}
            </ToggleButton>
            <ToggleButton value="multi" disabled={cameras.length < 2}>
              <GridViewIcon sx={{ fontSize: 18, mr: 0.75 }} />
              {t('recordings.modeMulti')}
            </ToggleButton>
          </ToggleButtonGroup>
        </Stack>
      </Stack>

      <Box
        data-testid="recording-camera-strip"
        sx={{
          display: 'flex',
          gap: 1.25,
          overflowX: 'auto',
          pb: 0.5,
          scrollSnapType: 'x proximity',
          WebkitOverflowScrolling: 'touch',
          '&::-webkit-scrollbar': { height: 6 },
          '&::-webkit-scrollbar-thumb': {
            borderRadius: 3,
            bgcolor: 'rgba(128, 128, 128, 0.35)',
          },
        }}
      >
        {filteredCameras.map((cam) => {
          const slotIndex = selectedCameraIds.indexOf(cam.id);
          const selected = slotIndex >= 0;
          const atLimit =
            syncMode === 'multi' && !selected && selectedCameraIds.length >= maxSyncCameras;
          const canQuickAdd =
            syncMode === 'single' &&
            !selected &&
            cameras.length > 1 &&
            selectedCameraIds.length < maxSyncCameras;

          return (
            <CameraPreviewCard
              key={cam.id}
              camera={cam}
              selected={selected}
              slotIndex={slotIndex}
              syncMode={syncMode}
              atLimit={atLimit}
              canQuickAdd={canQuickAdd}
              streamToken={streamToken}
              onSelect={() => {
                if (syncMode === 'multi') {
                  onToggleMulti(cam.id);
                } else {
                  onSelectSingle(cam.id);
                }
              }}
              onQuickAdd={() => onAddToSync(cam.id)}
            />
          );
        })}
      </Box>
    </Stack>
  );
}
