import { useCallback, useState } from 'react';
import Alert from '@mui/material/Alert';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Card from '@mui/material/Card';
import CardContent from '@mui/material/CardContent';
import Chip, { type ChipProps } from '@mui/material/Chip';
import FormControl from '@mui/material/FormControl';
import InputLabel from '@mui/material/InputLabel';
import MenuItem from '@mui/material/MenuItem';
import Select from '@mui/material/Select';
import Stack from '@mui/material/Stack';
import TableBody from '@mui/material/TableBody';
import TableCell from '@mui/material/TableCell';
import TableHead from '@mui/material/TableHead';
import TableRow from '@mui/material/TableRow';
import TextField from '@mui/material/TextField';
import Tooltip from '@mui/material/Tooltip';
import Typography from '@mui/material/Typography';
import { useTheme } from '@mui/material/styles';
import useMediaQuery from '@mui/material/useMediaQuery';
import RefreshIcon from '@mui/icons-material/Refresh';
import { api } from '../../api/client';
import type { OperationLog } from '../../api/types';
import {
  AsyncTableContainer,
  EmptyState,
  LoadingSpinner,
} from '../../components/common/AsyncTableContainer';
import { InlineCode } from '../../components/MonoBadge';
import { useI18n } from '../../i18n/context';
import { formatDateTime } from '../../utils/format';
import { formatLogAction } from '../../utils/labels';
import { usePollingQuery } from '../../utils/usePollingQuery';

type LogStatus = 'succeeded' | 'failed';

const LOG_STATUSES: LogStatus[] = ['succeeded', 'failed'];

const LOG_STATUS_COLORS: Record<string, ChipProps['color']> = {
  succeeded: 'success',
  failed: 'error',
};

function AuditLogsMobileList({
  logs,
  formatStatus,
}: {
  logs: OperationLog[] | null;
  formatStatus: (status: string) => string;
}) {
  const { locale, t } = useI18n();
  if (logs === null) {
    return (
      <Card>
        <LoadingSpinner />
      </Card>
    );
  }
  if (logs.length === 0) {
    return (
      <Card>
        <EmptyState message={t('logs.empty')} />
      </Card>
    );
  }

  return (
    <Stack spacing={1.25}>
      {logs.map((entry) => {
        const actorLabel =
          entry.actor_name === 'system' ? t('logs.actorSystem') : entry.actor_name || '—';
        return (
          <Card key={entry.id}>
            <CardContent sx={{ p: 1.5, '&:last-child': { pb: 1.5 } }}>
              <Stack spacing={0.75}>
                <Stack
                  direction="row"
                  spacing={0.75}
                  alignItems="center"
                  justifyContent="space-between"
                  flexWrap="wrap"
                  useFlexGap
                >
                  <Chip size="small" variant="outlined" label={formatLogAction(t, entry.action)} />
                  <Chip
                    size="small"
                    color={LOG_STATUS_COLORS[entry.status] ?? 'default'}
                    label={formatStatus(entry.status)}
                  />
                </Stack>
                <Stack direction="row" spacing={1} alignItems="center" flexWrap="wrap" useFlexGap>
                  <Typography variant="body2" fontWeight={600}>
                    {actorLabel}
                  </Typography>
                  <Typography variant="caption" color="text.secondary">
                    {formatDateTime(entry.created_at, locale)}
                  </Typography>
                </Stack>
                {entry.target_id && (
                  <Box>
                    <InlineCode value={entry.target_id} />
                  </Box>
                )}
                {entry.detail && (
                  <Typography variant="caption" color="text.secondary">
                    {entry.detail}
                  </Typography>
                )}
              </Stack>
            </CardContent>
          </Card>
        );
      })}
    </Stack>
  );
}

export function AuditLogsTab() {
  const { locale, t } = useI18n();
  const theme = useTheme();
  const isMobile = useMediaQuery(theme.breakpoints.down('md'));
  const [statusFilter, setStatusFilter] = useState('');
  const [query, setQuery] = useState('');

  const fetchLogs = useCallback(
    (signal: AbortSignal) =>
      api.listLogs(
        {
          status: statusFilter || undefined,
          q: query.trim() || undefined,
          limit: 200,
        },
        signal,
      ),
    [statusFilter, query],
  );

  const {
    data: logs,
    loading,
    error,
    clearError,
    reload,
  } = usePollingQuery(fetchLogs, 10000, ['logs']);

  const formatLogStatus = (status: string): string => {
    if (status === 'succeeded') return t('logs.status.succeeded');
    if (status === 'failed') return t('logs.status.failed');
    return status;
  };

  return (
    <Stack spacing={2}>
      {error && (
        <Alert severity="error" onClose={clearError}>
          {error}
        </Alert>
      )}

      <Stack
        direction={{ xs: 'column', sm: 'row' }}
        spacing={1.5}
        alignItems={{ xs: 'stretch', sm: 'center' }}
        justifyContent="space-between"
      >
        <Stack
          direction={{ xs: 'column', sm: 'row' }}
          spacing={1.5}
          alignItems={{ xs: 'stretch', sm: 'center' }}
          sx={{ flex: 1 }}
        >
          <TextField
            size="small"
            placeholder={t('logs.searchPlaceholder')}
            slotProps={{ htmlInput: { 'aria-label': t('logs.searchAria') } }}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            sx={{ minWidth: { xs: 0, sm: 260 }, width: { xs: '100%', sm: 'auto' } }}
          />
          <FormControl
            size="small"
            sx={{ minWidth: { xs: 0, sm: 150 }, width: { xs: '100%', sm: 'auto' } }}
          >
            <InputLabel id="audit-log-status">{t('logs.filterStatus')}</InputLabel>
            <Select
              labelId="audit-log-status"
              label={t('logs.filterStatus')}
              value={statusFilter}
              onChange={(e) => setStatusFilter(e.target.value)}
            >
              <MenuItem value="">{t('common.all')}</MenuItem>
              {LOG_STATUSES.map((st) => (
                <MenuItem key={st} value={st}>
                  {t(`logs.status.${st}`)}
                </MenuItem>
              ))}
            </Select>
          </FormControl>
        </Stack>

        <Button
          size="small"
          variant="outlined"
          startIcon={<RefreshIcon />}
          onClick={reload}
          disabled={loading}
          sx={{ alignSelf: { xs: 'flex-start', sm: 'center' }, minHeight: { xs: 40, sm: 'auto' } }}
        >
          {t('common.refresh')}
        </Button>
      </Stack>

      {isMobile ? (
        <AuditLogsMobileList logs={logs} formatStatus={formatLogStatus} />
      ) : (
        <Card>
          <AsyncTableContainer
            loading={logs === null}
            empty={(logs?.length ?? 0) === 0}
            emptyMessage={t('logs.empty')}
          >
            <TableHead>
              <TableRow>
                <TableCell>{t('logs.col.time')}</TableCell>
                <TableCell>{t('logs.col.actor')}</TableCell>
                <TableCell>{t('logs.col.action')}</TableCell>
                <TableCell>{t('logs.col.target')}</TableCell>
                <TableCell>{t('logs.col.status')}</TableCell>
                <TableCell>{t('logs.col.detail')}</TableCell>
              </TableRow>
            </TableHead>
            <TableBody>
              {(logs ?? []).map((entry) => {
                const actorLabel =
                  entry.actor_name === 'system' ? t('logs.actorSystem') : entry.actor_name || '—';
                return (
                  <TableRow key={entry.id} hover>
                    <TableCell sx={{ whiteSpace: 'nowrap' }}>
                      {formatDateTime(entry.created_at, locale)}
                    </TableCell>
                    <TableCell sx={{ whiteSpace: 'nowrap' }}>
                      <Typography variant="body2" fontWeight={600}>
                        {actorLabel}
                      </Typography>
                    </TableCell>
                    <TableCell sx={{ whiteSpace: 'nowrap' }}>
                      <Chip
                        size="small"
                        variant="outlined"
                        label={formatLogAction(t, entry.action)}
                      />
                    </TableCell>
                    <TableCell sx={{ maxWidth: 260 }}>
                      {entry.target_id ? <InlineCode value={entry.target_id} /> : '—'}
                    </TableCell>
                    <TableCell sx={{ whiteSpace: 'nowrap' }}>
                      <Chip
                        size="small"
                        color={LOG_STATUS_COLORS[entry.status] ?? 'default'}
                        label={formatLogStatus(entry.status)}
                      />
                    </TableCell>
                    <TableCell sx={{ maxWidth: 320 }}>
                      {entry.detail ? (
                        <Tooltip title={entry.detail}>
                          <Typography
                            variant="caption"
                            color="text.secondary"
                            noWrap
                            display="block"
                          >
                            {entry.detail}
                          </Typography>
                        </Tooltip>
                      ) : (
                        '—'
                      )}
                    </TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </AsyncTableContainer>
        </Card>
      )}
    </Stack>
  );
}
