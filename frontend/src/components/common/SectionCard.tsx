import type { ReactNode } from 'react';
import Box from '@mui/material/Box';
import Card from '@mui/material/Card';
import CardContent from '@mui/material/CardContent';
import Stack from '@mui/material/Stack';
import Typography from '@mui/material/Typography';
import type { SxProps, Theme } from '@mui/material/styles';

interface SectionCardProps {
  title: ReactNode;
  subtitle?: ReactNode;
  icon?: ReactNode;
  actions?: ReactNode;
  testId?: string;
  flush?: boolean;
  sx?: SxProps<Theme>;
  children: ReactNode;
}

export function SectionCard({
  title,
  subtitle,
  icon,
  actions,
  testId,
  flush = false,
  sx,
  children,
}: SectionCardProps) {
  const header = (
    <Stack
      direction={{ xs: 'column', sm: 'row' }}
      justifyContent="space-between"
      alignItems={{ xs: 'flex-start', sm: 'center' }}
      spacing={1}
      flexWrap="wrap"
      useFlexGap
    >
      <Box sx={{ minWidth: 0 }}>
        <Stack direction="row" spacing={1} alignItems="center">
          {icon}
          <Typography variant="subtitle1">{title}</Typography>
        </Stack>
        {subtitle && (
          <Typography variant="caption" color="text.secondary" display="block" sx={{ mt: 0.25 }}>
            {subtitle}
          </Typography>
        )}
      </Box>
      {actions && (
        <Stack direction="row" spacing={1} alignItems="center" flexWrap="wrap" useFlexGap>
          {actions}
        </Stack>
      )}
    </Stack>
  );

  if (flush) {
    return (
      <Card data-testid={testId} sx={sx}>
        <CardContent sx={{ pb: 1.5 }}>{header}</CardContent>
        {children}
      </Card>
    );
  }

  return (
    <Card data-testid={testId} sx={sx}>
      <CardContent>
        <Box sx={{ mb: 2 }}>{header}</Box>
        {children}
      </CardContent>
    </Card>
  );
}
