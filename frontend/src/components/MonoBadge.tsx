import { alpha } from '@mui/material/styles';
import Box from '@mui/material/Box';
import {
  accessibleToneColor,
  getOwlSurfaces,
  MONO_FONT_FAMILY,
  type AccessibleTone,
} from '../theme/palette';
import { CopyIconButton } from './common/CopyIconButton';

type BadgeTone = 'neutral' | AccessibleTone;

interface MonoBadgeProps {
  value: string;
  display?: string;
  prefix?: string;
  copyable?: boolean;
  noWrap?: boolean;
  tone?: BadgeTone;
}

export function InlineCode({ value, padded = false }: { value: string; padded?: boolean }) {
  return (
    <Box
      component="code"
      sx={(theme) => ({
        fontFamily: MONO_FONT_FAMILY,
        fontSize: padded ? '0.86em' : '0.78125rem',
        fontVariantNumeric: 'tabular-nums',
        ...(padded && {
          px: 0.5,
          py: 0.125,
          mx: 0.25,
          borderRadius: '4px',
          border: '1px solid',
          borderColor: getOwlSurfaces(theme).border,
          bgcolor: getOwlSurfaces(theme).recessed,
        }),
        overflowWrap: 'anywhere',
        wordBreak: 'break-word',
      })}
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
  noWrap = false,
  tone = 'neutral',
}: MonoBadgeProps) {
  return (
    <Box
      component="span"
      sx={(theme) => {
        const surfaces = getOwlSurfaces(theme);
        const isNeutral = tone === 'neutral';
        const paletteTone = isNeutral ? null : theme.palette[tone];
        const fg = isNeutral ? theme.palette.text.primary : accessibleToneColor(theme, tone);
        return {
          display: 'inline-flex',
          alignItems: 'center',
          gap: 0.5,
          maxWidth: '100%',
          flexShrink: noWrap ? 0 : undefined,
          px: 0.75,
          py: 0.2,
          borderRadius: '5px',
          border: '1px solid',
          borderColor: paletteTone ? alpha(paletteTone.main, 0.32) : surfaces.borderStrong,
          bgcolor: paletteTone ? alpha(paletteTone.main, 0.1) : surfaces.recessed,
          color: fg,
          fontFamily: MONO_FONT_FAMILY,
          fontVariantNumeric: 'tabular-nums',
          fontSize: '0.75rem',
          fontWeight: 600,
          lineHeight: 1.4,
          whiteSpace: noWrap ? 'nowrap' : undefined,
          overflowWrap: noWrap ? 'normal' : 'anywhere',
          wordBreak: noWrap ? 'normal' : 'break-word',
        };
      }}
    >
      {prefix && (
        <Box component="span" sx={{ color: 'text.secondary', fontWeight: 600, flexShrink: 0 }}>
          {prefix}
        </Box>
      )}
      <span style={{ minWidth: 0, whiteSpace: noWrap ? 'nowrap' : undefined }}>
        {display ?? value}
      </span>
      {copyable && <CopyIconButton value={value} />}
    </Box>
  );
}
