import Box from '@mui/material/Box';
import LinearProgress from '@mui/material/LinearProgress';
import Stack from '@mui/material/Stack';
import Tooltip from '@mui/material/Tooltip';
import { useI18n } from '../i18n/context';
import { formatBytes } from '../utils/format';
import { LegendDotItem } from './common/LegendDotItem';

interface CapacityBarProps {
  recordingsBytes: number;
  diskFreeBytes: number;
  diskTotalBytes: number;
  quotaBytes?: number;
  compact?: boolean;
}

export function CapacityBar({
  recordingsBytes,
  diskFreeBytes,
  diskTotalBytes,
  quotaBytes = 0,
  compact = false,
}: CapacityBarProps) {
  const { t } = useI18n();
  const useQuotaScale = quotaBytes > 0;
  const total = useQuotaScale ? quotaBytes : Math.max(diskTotalBytes, recordingsBytes);
  const otherUsedBytes = useQuotaScale
    ? 0
    : Math.max(0, diskTotalBytes - diskFreeBytes - recordingsBytes);
  const freeBytes = useQuotaScale ? Math.max(0, quotaBytes - recordingsBytes) : diskFreeBytes;

  const recordingsPct = total > 0 ? Math.min(100, (recordingsBytes / total) * 100) : 0;
  const otherPct = total > 0 ? Math.min(100 - recordingsPct, (otherUsedBytes / total) * 100) : 0;
  const recordingsLabel = t('storage.bar.recordings', { value: formatBytes(recordingsBytes) });
  const otherLabel = t('storage.bar.other', { value: formatBytes(otherUsedBytes) });
  const freeLabel = t('storage.bar.free', { value: formatBytes(freeBytes) });
  const tooltipTitle = [recordingsLabel, otherUsedBytes > 0 ? otherLabel : '', freeLabel]
    .filter(Boolean)
    .join(' · ');

  return (
    <Box
      sx={{
        display: 'flex',
        flexDirection: 'column',
        justifyContent: 'center',
        gap: 0.625,
        pt: compact ? '2px' : 0,
        minWidth: compact ? 160 : 200,
        width: '100%',
      }}
    >
      <Tooltip title={tooltipTitle}>
        <LinearProgress
          data-testid="capacity-bar-track"
          aria-label={tooltipTitle}
          variant={useQuotaScale ? 'determinate' : 'buffer'}
          value={recordingsPct}
          valueBuffer={useQuotaScale ? undefined : recordingsPct + otherPct}
          sx={{
            height: compact ? 8 : 10,
            borderRadius: 99,
            bgcolor: 'action.hover',
            border: 1,
            borderColor: 'divider',
            '& .MuiLinearProgress-dashed': {
              display: 'none',
            },
            '& .MuiLinearProgress-bar1Buffer, & .MuiLinearProgress-bar1Determinate': {
              bgcolor: 'primary.main',
            },
            '& .MuiLinearProgress-bar2Buffer': {
              bgcolor: 'warning.main',
            },
          }}
        />
      </Tooltip>

      <Stack
        direction="row"
        spacing={1.5}
        sx={{ flexWrap: 'wrap', alignItems: 'center' }}
        useFlexGap
      >
        <LegendDotItem color="primary.main" label={recordingsLabel} dotSize={7} tabularNums />
        {otherUsedBytes > 0 && (
          <LegendDotItem color="warning.main" label={otherLabel} dotSize={7} tabularNums />
        )}
        <LegendDotItem color="text.disabled" label={freeLabel} dotSize={7} tabularNums />
      </Stack>
    </Box>
  );
}
