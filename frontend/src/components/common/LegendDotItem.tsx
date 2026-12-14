import Box from '@mui/material/Box';
import Stack from '@mui/material/Stack';
import Typography from '@mui/material/Typography';

interface LegendDotItemProps {
  color: string;
  label: string;
  shape?: 'circle' | 'diamond';
  dotSize?: number;
  tabularNums?: boolean;
}

export function LegendDotItem({
  color,
  label,
  shape = 'circle',
  dotSize = 8,
  tabularNums = false,
}: LegendDotItemProps) {
  return (
    <Stack direction="row" spacing={0.5} alignItems="center">
      <Box
        component="span"
        sx={{
          display: 'inline-block',
          width: dotSize,
          height: dotSize,
          borderRadius: shape === 'circle' ? '50%' : 0,
          transform: shape === 'diamond' ? 'rotate(45deg)' : undefined,
          bgcolor: color,
          flexShrink: 0,
        }}
      />
      <Typography
        variant="caption"
        color="text.secondary"
        sx={{
          lineHeight: 1.2,
          ...(tabularNums && { fontVariantNumeric: 'tabular-nums' }),
        }}
      >
        {label}
      </Typography>
    </Stack>
  );
}
