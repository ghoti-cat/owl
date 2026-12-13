import type { ReactNode } from 'react';
import Box from '@mui/material/Box';

interface KpiGridProps {
  testId?: string;
  children: ReactNode;
}

export function KpiGrid({ testId, children }: KpiGridProps) {
  return (
    <Box
      data-testid={testId}
      sx={{
        display: 'grid',
        gap: { xs: 1.25, sm: 2 },
        gridTemplateColumns: {
          xs: 'repeat(2, minmax(0, 1fr))',
          sm: 'repeat(2, minmax(0, 1fr))',
          lg: 'repeat(4, minmax(0, 1fr))',
        },
        gridAutoRows: '1fr',
      }}
    >
      {children}
    </Box>
  );
}
