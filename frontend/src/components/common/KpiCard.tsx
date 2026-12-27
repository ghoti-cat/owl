import type { ReactNode } from 'react';
import Box from '@mui/material/Box';
import Card from '@mui/material/Card';
import CardContent from '@mui/material/CardContent';
import Stack from '@mui/material/Stack';
import Tooltip from '@mui/material/Tooltip';
import Typography from '@mui/material/Typography';
import { getOwlSurfaces } from '../../theme/palette';

interface KpiCardProps {
  label: string;
  value: ReactNode;
  footer: string;
  testId?: string;
  icon?: ReactNode;
  action?: ReactNode;
  bar?: ReactNode;
  tooltip?: ReactNode;
  valueVariant?: 'h4' | 'h5' | 'subtitle1';
  valueColor?: string;
  compact?: boolean;
}

export function KpiCard({
  label,
  value,
  footer,
  testId,
  icon,
  action,
  bar,
  tooltip,
  valueVariant = 'h4',
  valueColor = 'text.primary',
  compact = false,
}: KpiCardProps) {
  const card = (
    <Card
      variant="outlined"
      data-testid={testId}
      sx={{ height: '100%', minWidth: 0, containerType: 'inline-size' }}
    >
      <CardContent
        sx={{
          ...(compact ? { py: 1.5, px: 2, '&:last-child': { pb: 1.5 }, gap: 1 } : {}),
          height: '100%',
          display: 'flex',
          flexDirection: 'column',
          justifyContent: 'space-between',
        }}
      >
        {compact ? (
          <>
            <Stack direction="row" justifyContent="space-between" alignItems="center" spacing={1}>
              <Stack direction="row" spacing={0.75} alignItems="center" sx={{ minWidth: 0 }}>
                {icon && (
                  <Box sx={{ color: 'text.secondary', display: 'flex', alignItems: 'center' }}>
                    {icon}
                  </Box>
                )}
                <Typography
                  variant="caption"
                  color="text.secondary"
                  fontWeight={600}
                  sx={{
                    fontSize: '0.6875rem',
                    letterSpacing: '0.05em',
                    textTransform: 'uppercase',
                  }}
                  noWrap
                >
                  {label}
                </Typography>
              </Stack>
              <Typography
                variant={valueVariant}
                fontWeight={700}
                color={valueColor}
                sx={{ fontVariantNumeric: 'tabular-nums', flexShrink: 0 }}
              >
                {value}
              </Typography>
            </Stack>
            {bar}
            <Typography
              variant="caption"
              color="text.secondary"
              noWrap
              title={footer}
              sx={{ fontVariantNumeric: 'tabular-nums' }}
            >
              {footer}
            </Typography>
          </>
        ) : (
          <>
            <Box>
              <Stack
                direction="row"
                justifyContent="space-between"
                alignItems="flex-start"
                spacing={1}
                flexWrap="wrap"
                useFlexGap
              >
                <Box sx={{ minWidth: 0, flex: '1 1 80px' }}>
                  <Typography
                    variant="caption"
                    color="text.secondary"
                    fontWeight={600}
                    sx={{
                      fontSize: '0.6875rem',
                      textTransform: 'uppercase',
                      letterSpacing: '0.05em',
                    }}
                  >
                    {label}
                  </Typography>
                  <Typography
                    variant={valueVariant}
                    color={valueColor}
                    sx={{
                      mt: 0.75,
                      mb: valueVariant === 'h4' ? 1 : 0.5,
                      fontVariantNumeric: 'tabular-nums',
                    }}
                  >
                    {value}
                  </Typography>
                </Box>
                {(action ? (
                  <Box
                    sx={{
                      flexShrink: 0,
                      maxWidth: '100%',
                      '@container (max-width: 220px)': {
                        width: '100%',
                        mb: 0.75,
                        '& .MuiButton-root': { width: '100%' },
                      },
                    }}
                  >
                    {action}
                  </Box>
                ) : (
                  icon && (
                    <Box
                      sx={(theme) => ({
                        width: 34,
                        height: 34,
                        borderRadius: '7px',
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'center',
                        flexShrink: 0,
                        border: '1px solid',
                        borderColor: getOwlSurfaces(theme).border,
                        bgcolor: getOwlSurfaces(theme).recessed,
                        color: 'text.secondary',
                      })}
                    >
                      {icon}
                    </Box>
                  )
                )) || null}
              </Stack>
              {bar}
            </Box>
            <Typography
              variant="caption"
              color="text.secondary"
              sx={{ fontVariantNumeric: 'tabular-nums' }}
            >
              {footer}
            </Typography>
          </>
        )}
      </CardContent>
    </Card>
  );

  return tooltip ? (
    <Tooltip title={tooltip} arrow placement="top">
      {card}
    </Tooltip>
  ) : (
    card
  );
}
