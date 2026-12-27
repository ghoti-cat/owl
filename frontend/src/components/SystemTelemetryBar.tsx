import { useState, type ReactNode } from 'react';
import { useTheme } from '@mui/material/styles';
import useMediaQuery from '@mui/material/useMediaQuery';
import Box from '@mui/material/Box';
import ButtonBase from '@mui/material/ButtonBase';
import Card from '@mui/material/Card';
import Collapse from '@mui/material/Collapse';
import LinearProgress from '@mui/material/LinearProgress';
import Stack from '@mui/material/Stack';
import Typography from '@mui/material/Typography';
import ComputerOutlinedIcon from '@mui/icons-material/ComputerOutlined';
import ExpandLessIcon from '@mui/icons-material/ExpandLess';
import ExpandMoreIcon from '@mui/icons-material/ExpandMore';
import MemoryOutlinedIcon from '@mui/icons-material/MemoryOutlined';
import SpeedOutlinedIcon from '@mui/icons-material/SpeedOutlined';
import StorageOutlinedIcon from '@mui/icons-material/StorageOutlined';
import type { SystemDiskMetrics, SystemTelemetry } from '../api/types';
import { useI18n } from '../i18n/context';
import { clampPercent, formatBytes, usageSeverityColor } from '../utils/format';
import { KpiCard } from './common/KpiCard';
import { KpiGrid } from './common/KpiGrid';

function formatDiskTooltip(disks: SystemDiskMetrics[]): ReactNode {
  return (
    <Stack spacing={0.5} sx={{ py: 0.25 }}>
      {disks.map((d) => (
        <Typography
          key={d.path}
          variant="caption"
          display="block"
          sx={{ fontVariantNumeric: 'tabular-nums' }}
        >
          {`${d.label || d.path}: ${formatBytes(d.used_bytes)} / ${formatBytes(d.total_bytes)} (${clampPercent(d.usage_percent)}%)`}
        </Typography>
      ))}
    </Stack>
  );
}

interface TelemetryGaugeCardProps {
  testId: string;
  icon: ReactNode;
  label: string;
  valueText: string;
  percent: number | null;
  footer: string;
  tooltip?: ReactNode;
}

function TelemetryGaugeCard({
  testId,
  icon,
  label,
  valueText,
  percent,
  footer,
  tooltip,
}: TelemetryGaugeCardProps) {
  const clamped = percent === null ? 0 : clampPercent(percent);
  const color = percent === null ? 'inherit' : usageSeverityColor(clamped);

  return (
    <KpiCard
      compact
      testId={testId}
      icon={icon}
      label={label}
      value={valueText}
      valueVariant="subtitle1"
      valueColor={percent !== null && clamped >= 90 ? 'error.main' : 'text.primary'}
      footer={footer}
      tooltip={tooltip}
      bar={
        <LinearProgress
          variant="determinate"
          value={clamped}
          color={color}
          sx={{
            height: 6,
            borderRadius: 99,
            bgcolor: 'action.hover',
            opacity: percent === null ? 0.45 : 1,
          }}
        />
      }
    />
  );
}

export function SystemTelemetryBar({ telemetry }: { telemetry: SystemTelemetry }) {
  const { t } = useI18n();
  const theme = useTheme();
  const isMobile = useMediaQuery(theme.breakpoints.down('sm'));
  const [mobileExpanded, setMobileExpanded] = useState(false);

  const cpuPct = clampPercent(telemetry.cpu.usage_percent);
  const cpuFooterParts = [t('telemetry.cpuCores', { cores: telemetry.cpu.cores })];
  if (telemetry.cpu.model) {
    cpuFooterParts.push(telemetry.cpu.model);
  }

  const gpuAvailable = telemetry.gpu.available;
  const gpuPct = gpuAvailable ? clampPercent(telemetry.gpu.usage_percent) : null;
  const gpuValueText = gpuPct !== null ? `${gpuPct}%` : t('telemetry.gpuUnavailable');
  const gpuFooter = gpuAvailable
    ? telemetry.gpu.name || telemetry.gpu.driver || t('telemetry.gpu')
    : t('telemetry.gpuNotDetected');

  let gpuTooltip: ReactNode | undefined;
  if (gpuAvailable) {
    const lines: string[] = [];
    if (telemetry.gpu.render_percent !== undefined || telemetry.gpu.video_percent !== undefined) {
      lines.push(
        t('telemetry.gpuRenderVideo', {
          render: clampPercent(telemetry.gpu.render_percent ?? 0),
          video: clampPercent(telemetry.gpu.video_percent ?? 0),
        }),
      );
    }
    if ((telemetry.gpu.max_freq_mhz ?? 0) > 0) {
      lines.push(
        t('telemetry.gpuFreq', {
          freq: Math.round(telemetry.gpu.freq_mhz ?? 0),
          max: Math.round(telemetry.gpu.max_freq_mhz ?? 0),
        }),
      );
    }
    if (lines.length > 0) {
      gpuTooltip = lines.join(' · ');
    }
  }

  const memPct = clampPercent(telemetry.memory.usage_percent);
  const memFooter = t('telemetry.memoryDetail', {
    used: formatBytes(telemetry.memory.used_bytes),
    total: formatBytes(telemetry.memory.total_bytes),
  });

  const diskPct = clampPercent(telemetry.disk.usage_percent);
  const diskFooterBase = t('telemetry.diskDetail', {
    used: formatBytes(telemetry.disk.used_bytes),
    total: formatBytes(telemetry.disk.total_bytes),
    free: formatBytes(telemetry.disk.free_bytes),
  });
  const extraDisks = telemetry.disks.length > 1;
  const diskFooter = extraDisks
    ? `${diskFooterBase} · ${t('telemetry.disksCount', { count: telemetry.disks.length })}`
    : diskFooterBase;

  const cards = (
    <>
      <TelemetryGaugeCard
        testId="telemetry-cpu-card"
        icon={<SpeedOutlinedIcon fontSize="small" />}
        label={t('telemetry.cpu')}
        valueText={`${cpuPct}%`}
        percent={cpuPct}
        footer={cpuFooterParts.join(' · ')}
      />

      <TelemetryGaugeCard
        testId="telemetry-gpu-card"
        icon={<ComputerOutlinedIcon fontSize="small" />}
        label={t('telemetry.gpu')}
        valueText={gpuValueText}
        percent={gpuPct}
        footer={gpuFooter}
        tooltip={gpuTooltip}
      />

      <TelemetryGaugeCard
        testId="telemetry-memory-card"
        icon={<MemoryOutlinedIcon fontSize="small" />}
        label={t('telemetry.memory')}
        valueText={`${memPct}%`}
        percent={memPct}
        footer={memFooter}
      />

      <TelemetryGaugeCard
        testId="telemetry-disk-card"
        icon={<StorageOutlinedIcon fontSize="small" />}
        label={t('telemetry.disk')}
        valueText={`${diskPct}%`}
        percent={diskPct}
        footer={diskFooter}
        tooltip={extraDisks ? formatDiskTooltip(telemetry.disks) : undefined}
      />
    </>
  );

  if (!isMobile) {
    return <KpiGrid testId="system-telemetry-bar">{cards}</KpiGrid>;
  }

  const toggleLabel = mobileExpanded ? t('telemetry.collapse') : t('telemetry.expand');

  return (
    <Box data-testid="system-telemetry-bar">
      <Card variant="outlined" sx={{ borderRadius: 2 }}>
        <ButtonBase
          data-testid="telemetry-mobile-toggle"
          aria-expanded={mobileExpanded}
          aria-label={toggleLabel}
          onClick={() => setMobileExpanded((prev) => !prev)}
          sx={{
            width: '100%',
            minHeight: 44,
            px: 1.5,
            py: 0.75,
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'space-between',
            textAlign: 'left',
          }}
        >
          <Stack
            direction="row"
            alignItems="center"
            flexWrap="wrap"
            useFlexGap
            sx={{ minWidth: 0, flex: 1, columnGap: 1.25, rowGap: 0.25 }}
          >
            {[
              `${t('telemetry.cpu')} ${cpuPct}%`,
              `${t('telemetry.gpu')} ${gpuValueText}`,
              `${t('telemetry.memory')} ${memPct}%`,
              `${t('telemetry.disk')} ${diskPct}%`,
            ].map((item) => (
              <Typography
                key={item}
                variant="caption"
                sx={{ fontWeight: 600, fontVariantNumeric: 'tabular-nums', whiteSpace: 'nowrap' }}
              >
                {item}
              </Typography>
            ))}
          </Stack>
          {mobileExpanded ? (
            <ExpandLessIcon fontSize="small" sx={{ flexShrink: 0, ml: 0.5 }} />
          ) : (
            <ExpandMoreIcon fontSize="small" sx={{ flexShrink: 0, ml: 0.5 }} />
          )}
        </ButtonBase>
      </Card>

      <Collapse in={mobileExpanded} unmountOnExit>
        <Box sx={{ mt: 1.25 }}>
          <KpiGrid>{cards}</KpiGrid>
        </Box>
      </Collapse>
    </Box>
  );
}
