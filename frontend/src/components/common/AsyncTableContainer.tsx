import type { ReactNode } from 'react';
import Box from '@mui/material/Box';
import CircularProgress from '@mui/material/CircularProgress';
import Stack from '@mui/material/Stack';
import Table from '@mui/material/Table';
import TableContainer from '@mui/material/TableContainer';
import Typography from '@mui/material/Typography';

export function EmptyState({ message }: { message: string }) {
  return (
    <Box sx={{ py: 5, px: 2, textAlign: 'center' }}>
      <Typography variant="body2" color="text.secondary">
        {message}
      </Typography>
    </Box>
  );
}

export function LoadingSpinner() {
  return (
    <Stack alignItems="center" sx={{ py: 5 }}>
      <CircularProgress size={24} />
    </Stack>
  );
}

interface AsyncTableContainerProps {
  loading: boolean;
  empty: boolean;
  emptyMessage: string;
  children: ReactNode;
}

export function AsyncTableContainer({
  loading,
  empty,
  emptyMessage,
  children,
}: AsyncTableContainerProps) {
  if (loading) {
    return <LoadingSpinner />;
  }
  if (empty) {
    return <EmptyState message={emptyMessage} />;
  }
  return (
    <TableContainer sx={{ overflowX: 'auto' }}>
      <Table size="small">{children}</Table>
    </TableContainer>
  );
}
