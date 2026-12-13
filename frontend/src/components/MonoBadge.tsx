import { alpha } from '@mui/material/styles';
import Box from '@mui/material/Box';
import { MONO_FONT_FAMILY } from '../theme/palette';
import { CopyIconButton } from './common/CopyIconButton';

interface MonoBadgeProps {
  value: string;
  display?: string;
  prefix?: string;
  copyable?: boolean;
  tone?: 'neutral' | 'primary' | 'success' | 'warning' | 'error';
}

export function InlineCode({ value, padded = false }: { value: string; padded?: boolean }) {
  return (
    <Box
      component="code"
      sx={{
        fontFamily: MONO_FONT_FAMILY,
        fontSize: padded ? '0.88em' : '0.8125rem',
        ...(padded && {
          px: 0.5,
          py: 0.125,
          mx: 0.25,
          borderRadius: 0.75,
          bgcolor: 'action.hover',
        }),
        overflowWrap: 'anywhere',
        wordBreak: 'break-word',
      }}
    >
      {value}
    </Box>
  );
}

export function MonoBadge({
  value,
  display,
  prefix,
  copyable = false,
  tone = 'neutral',
}: MonoBadgeProps) {
  return (
    <Box
      component="span"
      sx={(theme) => {
        const isNeutral = tone === 'neutral';
        const paletteTone = isNeutral ? null : theme.palette[tone];
        let fg = theme.palette.text.primary;
        if (paletteTone) {
          fg = theme.palette.mode === 'light' ? paletteTone.dark : paletteTone.main;
        }
        return {
          display: 'inline-flex',
          alignItems: 'center',
          gap: 0.5,
          maxWidth: '100%',
          px: 0.9,
          py: 0.25,
          borderRadius: 1,
          border: 1,
          borderColor: paletteTone ? alpha(paletteTone.main, 0.35) : theme.palette.divider,
          bgcolor: paletteTone ? alpha(paletteTone.main, 0.12) : theme.palette.action.hover,
          color: fg,
          fontFamily: MONO_FONT_FAMILY,
          fontSize: '0.78rem',
          fontWeight: 600,
          lineHeight: 1.4,
          overflowWrap: 'anywhere',
          wordBreak: 'break-all',
        };
      }}
    >
      {prefix && (
        <Box component="span" sx={{ fontWeight: 700, flexShrink: 0 }}>
          {prefix}
        </Box>
      )}
      <span style={{ minWidth: 0 }}>{display ?? value}</span>
      {copyable && <CopyIconButton value={value} />}
    </Box>
  );
}
