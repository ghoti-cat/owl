import type { ReactNode } from 'react';
import Chip from '@mui/material/Chip';
import ToggleButton from '@mui/material/ToggleButton';
import ToggleButtonGroup from '@mui/material/ToggleButtonGroup';
import CropSquareIcon from '@mui/icons-material/CropSquare';
import GridViewIcon from '@mui/icons-material/GridView';
import type { Camera } from '../../api/types';
import { CameraSelector } from '../../components/CameraSelector';
import { useI18n } from '../../i18n/context';
import { MONO_FONT_FAMILY } from '../../theme/palette';
import { useCameraFilter } from '../../utils/useCameraFilter';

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
}: RecordingCameraSelectorProps) {
  const { t } = useI18n();
  const { filter, setFilter, matches } = useCameraFilter(cameras);
  const multi = syncMode === 'multi';
  return (
    <CameraSelector
      source="recording"
      cameras={matches}
      selectedCameraIds={selectedCameraIds}
      streamToken={streamToken}
      searchQuery={filter}
      onSearch={setFilter}
      afterSearch={dateControls}
      slotLimit={multi ? maxSyncCameras : undefined}
      onSelect={multi ? onToggleMulti : onSelectSingle}
      onQuickAdd={multi || cameras.length < 2 ? undefined : onToggleMulti}
      controls={
        <>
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
              '@container (max-width: 480px)': {
                flex: '1 1 auto',
                '& .MuiToggleButton-root': { flex: 1 },
              },
              '& .MuiToggleButton-root': {
                height: 40,
                px: 1.75,
                fontSize: '0.875rem',
                whiteSpace: 'nowrap',
                '@container (max-width: 760px)': {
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
        </>
      }
    />
  );
}
