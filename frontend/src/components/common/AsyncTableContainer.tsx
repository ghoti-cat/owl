import type { ReactNode } from 'react';
import { alpha } from '@mui/material/styles';
import Box from '@mui/material/Box';
import CircularProgress from '@mui/material/CircularProgress';
import Stack from '@mui/material/Stack';
import Table from '@mui/material/Table';
import TableContainer from '@mui/material/TableContainer';
import Typography from '@mui/material/Typography';

interface EmptyStateProps {
  message: string;
  description?: string;
  icon?: ReactNode;
  action?: ReactNode;
}

export function EmptyState({ message, description, icon, action }: EmptyStateProps) {
  return (
    <Stack alignItems="center" spacing={1.25} sx={{ py: 5.5, px: 3, textAlign: 'center' }}>
      {icon && (
        <Box
          sx={(theme) => ({
            width: 44,
            height: 44,
            borderRadius: 2.5,
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'center',
            color: theme.palette.primary.main,
            bgcolor: alpha(theme.palette.primary.main, 0.1),
            mb: 0.5,
          })}
        >
          {icon}
        </Box>
      )}
      <Typography
        variant="body2"
        fontWeight={description || icon ? 600 : 400}
        color={description || icon ? 'text.primary' : 'text.secondary'}
      >
        {message}
      </Typography>
      {description && (
        <Typography
          variant="caption"
          color="text.secondary"
          sx={{ maxWidth: 420, lineHeight: 1.5 }}
        >
          {description}
        </Typography>
      )}
      {action && <Box sx={{ pt: 0.75 }}>{action}</Box>}
    </Stack>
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
