import { useCallback, useState } from 'react';
import Alert from '@mui/material/Alert';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Card from '@mui/material/Card';
import CardContent from '@mui/material/CardContent';
import Chip, { type ChipProps } from '@mui/material/Chip';
import Divider from '@mui/material/Divider';
import Stack from '@mui/material/Stack';
import Switch from '@mui/material/Switch';
import TableBody from '@mui/material/TableBody';
import TableCell from '@mui/material/TableCell';
import TableHead from '@mui/material/TableHead';
import TableRow from '@mui/material/TableRow';
import Typography from '@mui/material/Typography';
import { useTheme } from '@mui/material/styles';
import useMediaQuery from '@mui/material/useMediaQuery';
import AddIcon from '@mui/icons-material/Add';
import DeleteOutlineIcon from '@mui/icons-material/DeleteOutline';
import EditOutlinedIcon from '@mui/icons-material/EditOutlined';
import NetworkCheckIcon from '@mui/icons-material/NetworkCheck';
import RefreshIcon from '@mui/icons-material/Refresh';
import ReplayIcon from '@mui/icons-material/Replay';
import { api } from '../../api/client';
import type {
  BackupJobStatus,
  BackupQueueSummary,
  BackupTarget,
  BackupTargetType,
  RecordingBackupJob,
} from '../../api/types';
import {
  AsyncTableContainer,
  EmptyState,
  LoadingSpinner,
} from '../../components/common/AsyncTableContainer';
import { KpiCard } from '../../components/common/KpiCard';
import { KpiGrid } from '../../components/common/KpiGrid';
import { useNotify } from '../../components/common/notificationContext';
import { SectionCard } from '../../components/common/SectionCard';
import { ConfirmDialog } from '../../components/ConfirmDialog';
import { MonoBadge } from '../../components/MonoBadge';
import { useI18n } from '../../i18n/context';
import { errorMessage, formatBytes, formatDateTime } from '../../utils/format';
import { renderWithCode } from '../../utils/renderWithCode';
import { useConfirmAction, usePollingQuery } from '../../utils/usePollingQuery';
import { BackupTargetDialog } from './BackupTargetDialog';

const JOB_STATUS_COLORS: Record<BackupJobStatus, ChipProps['color']> = {
  succeeded: 'success',
  uploading: 'info',
  pending: 'default',
  failed: 'error',
};

function TargetTypeBadge({ type }: { type: BackupTargetType }) {
  const { t } = useI18n();
  return (
    <Chip
      size="small"
      color={type === 'octopus' ? 'primary' : 'secondary'}
      variant="outlined"
      label={t(`backup.type.${type}`)}
    />
  );
}

function formatDestinationSummary(target: BackupTarget): string {
  const container = target.type === 's3' ? target.s3_bucket : target.octopus_pool;
  const parts = [container, target.prefix].filter(Boolean);
  return parts.length > 0 ? parts.join(' / ') : '—';
}

function SummaryStrip({
  summary,
  retrying,
  onRetryFailed,
}: {
  summary: BackupQueueSummary;
  retrying: boolean;
  onRetryFailed: () => void;
}) {
  const { t } = useI18n();
  return (
    <KpiGrid>
      <KpiCard
        label={t('backup.kpi.targets')}
        value={`${summary.targets_enabled}/${summary.targets_total}`}
        valueVariant="h5"
        footer={t('backup.kpi.targetsDetail', {
          enabled: summary.targets_enabled,
          total: summary.targets_total,
        })}
      />
      <KpiCard
        label={t('backup.kpi.uploaded')}
        value={summary.succeeded}
        valueVariant="h5"
        footer={t('backup.kpi.uploadedDetail', { bytes: formatBytes(summary.uploaded_bytes) })}
      />
      <KpiCard
        label={t('backup.kpi.queue')}
        value={summary.pending + summary.uploading}
        valueVariant="h5"
        footer={t('backup.kpi.queueDetail', {
          pending: summary.pending,
          uploading: summary.uploading,
        })}
      />
      <KpiCard
        label={t('backup.kpi.failed')}
        value={summary.failed}
        valueVariant="h5"
        valueColor={summary.failed > 0 ? 'error.main' : 'text.primary'}
        footer={t('backup.kpi.failedDetail')}
        action={
          <Button
            size="small"
            variant="outlined"
            color={summary.failed > 0 ? 'warning' : 'inherit'}
            startIcon={<ReplayIcon fontSize="small" />}
            loading={retrying}
            loadingPosition="start"
            disabled={summary.failed === 0}
            onClick={onRetryFailed}
          >
            {t('backup.retryFailed')}
          </Button>
        }
      />
    </KpiGrid>
  );
}

function TargetRowActions({
  target,
  testing,
  touchSized = false,
  onTest,
  onEdit,
  onDelete,
}: {
  target: BackupTarget;
  testing: boolean;
  touchSized?: boolean;
  onTest: (target: BackupTarget) => void;
  onEdit: (target: BackupTarget) => void;
  onDelete: (target: BackupTarget) => void;
}) {
  const { t } = useI18n();
  const btnSx = touchSized ? { minHeight: 40 } : undefined;
  return (
    <Stack direction="row" spacing={0.75} justifyContent="flex-start" flexWrap="wrap" useFlexGap>
      <Button
        size="small"
        variant="outlined"
        startIcon={<NetworkCheckIcon fontSize="small" />}
        loading={testing}
        loadingPosition="start"
        onClick={() => onTest(target)}
        sx={btnSx}
      >
        {t('backup.testButton')}
      </Button>
      <Button
        size="small"
        variant="outlined"
        startIcon={<EditOutlinedIcon fontSize="small" />}
        onClick={() => onEdit(target)}
        sx={btnSx}
      >
        {t('common.edit')}
      </Button>
      <Button
        size="small"
        color="error"
        variant="outlined"
        startIcon={<DeleteOutlineIcon fontSize="small" />}
        onClick={() => onDelete(target)}
        sx={btnSx}
      >
        {t('common.delete')}
      </Button>
    </Stack>
  );
}

function TargetsMobileList({
  targets,
  testingId,
  togglingId,
  onToggle,
  onTest,
  onEdit,
  onDelete,
}: {
  targets: BackupTarget[];
  testingId: string | null;
  togglingId: string | null;
  onToggle: (target: BackupTarget, checked: boolean) => void;
  onTest: (target: BackupTarget) => void;
  onEdit: (target: BackupTarget) => void;
  onDelete: (target: BackupTarget) => void;
}) {
  const { t } = useI18n();
  if (targets.length === 0) return <EmptyState message={t('backup.emptyTargets')} />;

  return (
    <Stack spacing={1.25} sx={{ p: 1.5 }}>
      {targets.map((target) => (
        <Card key={target.id} variant="outlined">
          <CardContent sx={{ p: 1.5, '&:last-child': { pb: 1.5 } }}>
            <Stack spacing={1}>
              <Stack direction="row" spacing={1} alignItems="center" justifyContent="space-between">
                <Stack
                  direction="row"
                  spacing={0.75}
                  alignItems="center"
                  flexWrap="wrap"
                  useFlexGap
                >
                  <Typography variant="subtitle2">{target.name}</Typography>
                  <TargetTypeBadge type={target.type} />
                </Stack>
                <Switch
                  size="small"
                  checked={target.enabled}
                  disabled={togglingId === target.id}
                  inputProps={{ 'aria-label': `${target.name} ${t('common.enabled')}` }}
                  onChange={(_, checked) => onToggle(target, checked)}
                />
              </Stack>
              <Box>
                <Typography variant="body2" sx={{ wordBreak: 'break-all' }}>
                  {target.endpoint}
                </Typography>
                <Typography variant="caption" color="text.secondary" display="block">
                  {formatDestinationSummary(target)}
                </Typography>
              </Box>
              <Typography variant="caption" color="text.secondary">
                {`${t('backup.col.uploaded')}: ${target.uploaded_count} · ${formatBytes(target.uploaded_bytes)}`}
              </Typography>
              <Divider />
              <TargetRowActions
                target={target}
                testing={testingId === target.id}
                touchSized
                onTest={onTest}
                onEdit={onEdit}
                onDelete={onDelete}
              />
            </Stack>
          </CardContent>
        </Card>
      ))}
    </Stack>
  );
}

function RecentJobsMobileList({ jobs }: { jobs: RecordingBackupJob[] }) {
  const { locale, t } = useI18n();
  if (jobs.length === 0) return <EmptyState message={t('backup.jobsEmpty')} />;

  return (
    <Stack spacing={1.25} sx={{ p: 1.5 }}>
      {jobs.map((job) => (
        <Card key={job.id} variant="outlined">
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
                <Typography variant="subtitle2">{job.camera_name || job.recording_id}</Typography>
                <Chip
                  size="small"
                  color={JOB_STATUS_COLORS[job.status] ?? 'default'}
                  label={t(`backup.jobStatus.${job.status}`)}
                />
              </Stack>
              <Stack direction="row" spacing={0.75} alignItems="center" flexWrap="wrap">
                <Typography variant="body2">{job.target_name}</Typography>
                <TargetTypeBadge type={job.target_type} />
              </Stack>
              <Box>
                <MonoBadge value={job.remote_key} />
              </Box>
              <Typography variant="caption" color="text.secondary">
                {`${formatBytes(job.size_bytes)} · ${formatDateTime(job.uploaded_at ?? job.updated_at, locale)}`}
              </Typography>
              {job.last_error && (
                <Typography variant="caption" color="error">
                  {job.last_error}
                </Typography>
              )}
            </Stack>
          </CardContent>
        </Card>
      ))}
    </Stack>
  );
}

function RecentJobsCard({ jobs, isMobile }: { jobs: RecordingBackupJob[]; isMobile: boolean }) {
  const { locale, t } = useI18n();
  return (
    <SectionCard title={t('backup.jobsTitle')} flush>
      {isMobile ? (
        <RecentJobsMobileList jobs={jobs} />
      ) : (
        <AsyncTableContainer
          loading={false}
          empty={jobs.length === 0}
          emptyMessage={t('backup.jobsEmpty')}
        >
          <TableHead>
            <TableRow>
              <TableCell>{t('backup.jobs.col.camera')}</TableCell>
              <TableCell>{t('backup.jobs.col.target')}</TableCell>
              <TableCell>{t('backup.jobs.col.remoteKey')}</TableCell>
              <TableCell>{t('common.size')}</TableCell>
              <TableCell>{t('backup.jobs.col.status')}</TableCell>
              <TableCell>{t('backup.jobs.col.detail')}</TableCell>
              <TableCell>{t('backup.jobs.col.time')}</TableCell>
            </TableRow>
          </TableHead>
          <TableBody>
            {jobs.map((job) => (
              <TableRow key={job.id} hover>
                <TableCell sx={{ whiteSpace: 'nowrap' }}>
                  {job.camera_name || job.recording_id}
                </TableCell>
                <TableCell sx={{ whiteSpace: 'nowrap' }}>
                  <Stack direction="row" spacing={0.75} alignItems="center">
                    <Typography variant="body2">{job.target_name}</Typography>
                    <TargetTypeBadge type={job.target_type} />
                  </Stack>
                </TableCell>
                <TableCell>
                  <MonoBadge value={job.remote_key} />
                </TableCell>
                <TableCell sx={{ whiteSpace: 'nowrap', fontVariantNumeric: 'tabular-nums' }}>
                  {formatBytes(job.size_bytes)}
                </TableCell>
                <TableCell sx={{ whiteSpace: 'nowrap' }}>
                  <Chip
                    size="small"
                    color={JOB_STATUS_COLORS[job.status] ?? 'default'}
                    label={t(`backup.jobStatus.${job.status}`)}
                  />
                </TableCell>
                <TableCell>
                  {job.last_error ? (
                    <Typography
                      variant="caption"
                      color="error"
                      sx={{ display: 'block', maxWidth: 260 }}
                      noWrap
                      title={job.last_error}
                    >
                      {job.last_error}
                    </Typography>
                  ) : (
                    '—'
                  )}
                </TableCell>
                <TableCell sx={{ whiteSpace: 'nowrap' }}>
                  {formatDateTime(job.uploaded_at ?? job.updated_at, locale)}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </AsyncTableContainer>
      )}
    </SectionCard>
  );
}

export function BackupTab() {
  const { t } = useI18n();
  const notify = useNotify();
  const theme = useTheme();
  const isMobile = useMediaQuery(theme.breakpoints.down('md'));
  const [formOpen, setFormOpen] = useState(false);
  const [editingTarget, setEditingTarget] = useState<BackupTarget | null>(null);
  const [testingId, setTestingId] = useState<string | null>(null);
  const [togglingId, setTogglingId] = useState<string | null>(null);
  const [retrying, setRetrying] = useState(false);

  const fetcher = useCallback((signal: AbortSignal) => api.listBackupTargets(signal), []);
  const {
    data,
    loading,
    error: pollError,
    clearError,
    reload,
  } = usePollingQuery(fetcher, 5000, ['backups']);

  const deleteAction = useConfirmAction<BackupTarget>(
    useCallback(
      async (target) => {
        await api.deleteBackupTarget(target.id);
        notify.success(t('backup.deleted', { name: target.name }));
        reload();
      },
      [notify, reload, t],
    ),
    useCallback((err: unknown) => notify.error(errorMessage(err)), [notify]),
  );

  const handleToggleEnabled = async (target: BackupTarget, enabled: boolean) => {
    setTogglingId(target.id);
    try {
      await api.updateBackupTarget(target.id, { enabled });
      reload();
    } catch (err: unknown) {
      notify.error(errorMessage(err));
    } finally {
      setTogglingId(null);
    }
  };

  const handleTest = async (target: BackupTarget) => {
    setTestingId(target.id);
    try {
      const res = await api.testBackupTarget(target.id);
      if (res.ok) {
        notify.success(t('backup.testSuccess', { name: target.name, message: res.message }));
      } else {
        notify.error(t('backup.testFailed', { name: target.name, message: res.message }));
      }
    } catch (err: unknown) {
      notify.error(errorMessage(err));
    } finally {
      setTestingId(null);
    }
  };

  const handleRetryFailed = async () => {
    setRetrying(true);
    try {
      const res = await api.retryBackupJobs();
      notify.success(t('backup.retryResult', { count: res.requeued }));
      reload();
    } catch (err: unknown) {
      notify.error(errorMessage(err));
    } finally {
      setRetrying(false);
    }
  };

  const handleOpenEdit = (target: BackupTarget) => {
    setEditingTarget(target);
    setFormOpen(true);
  };

  if (!data && loading) {
    return (
      <Card>
        <LoadingSpinner />
      </Card>
    );
  }

  return (
    <Stack spacing={2.5}>
      {pollError && (
        <Alert severity="error" onClose={clearError}>
          {pollError}
        </Alert>
      )}

      {data && (
        <>
          <SummaryStrip
            summary={data.summary}
            retrying={retrying}
            onRetryFailed={() => void handleRetryFailed()}
          />

          <SectionCard
            title={t('backup.targetsTitle')}
            flush
            actions={
              <>
                <Button
                  size="small"
                  variant="outlined"
                  startIcon={<RefreshIcon />}
                  onClick={reload}
                  disabled={loading}
                >
                  {t('common.refresh')}
                </Button>
                <Button
                  size="small"
                  variant="contained"
                  startIcon={<AddIcon />}
                  onClick={() => {
                    setEditingTarget(null);
                    setFormOpen(true);
                  }}
                >
                  {t('backup.addTarget')}
                </Button>
              </>
            }
          >
            {isMobile ? (
              <TargetsMobileList
                targets={data.targets}
                testingId={testingId}
                togglingId={togglingId}
                onToggle={(target, checked) => void handleToggleEnabled(target, checked)}
                onTest={(target) => void handleTest(target)}
                onEdit={handleOpenEdit}
                onDelete={deleteAction.request}
              />
            ) : (
              <AsyncTableContainer
                loading={false}
                empty={data.targets.length === 0}
                emptyMessage={t('backup.emptyTargets')}
              >
                <TableHead>
                  <TableRow>
                    <TableCell>{t('backup.col.name')}</TableCell>
                    <TableCell>{t('backup.col.destination')}</TableCell>
                    <TableCell>{t('backup.col.uploaded')}</TableCell>
                    <TableCell>{t('backup.col.enabled')}</TableCell>
                    <TableCell>{t('common.actions')}</TableCell>
                  </TableRow>
                </TableHead>
                <TableBody>
                  {data.targets.map((target) => (
                    <TableRow key={target.id} hover>
                      <TableCell sx={{ whiteSpace: 'nowrap' }}>
                        <Stack direction="row" spacing={0.75} alignItems="center">
                          <Typography variant="body2" fontWeight={600}>
                            {target.name}
                          </Typography>
                          <TargetTypeBadge type={target.type} />
                        </Stack>
                      </TableCell>
                      <TableCell>
                        <Stack spacing={0.25}>
                          <Typography variant="body2">{target.endpoint}</Typography>
                          <Typography variant="caption" color="text.secondary">
                            {formatDestinationSummary(target)}
                          </Typography>
                        </Stack>
                      </TableCell>
                      <TableCell sx={{ whiteSpace: 'nowrap', fontVariantNumeric: 'tabular-nums' }}>
                        {`${target.uploaded_count} · ${formatBytes(target.uploaded_bytes)}`}
                      </TableCell>
                      <TableCell sx={{ whiteSpace: 'nowrap' }}>
                        <Switch
                          size="small"
                          checked={target.enabled}
                          disabled={togglingId === target.id}
                          inputProps={{ 'aria-label': `${target.name} ${t('common.enabled')}` }}
                          onChange={(_, checked) => void handleToggleEnabled(target, checked)}
                        />
                      </TableCell>
                      <TableCell sx={{ whiteSpace: 'nowrap' }}>
                        <TargetRowActions
                          target={target}
                          testing={testingId === target.id}
                          onTest={(tgt) => void handleTest(tgt)}
                          onEdit={handleOpenEdit}
                          onDelete={deleteAction.request}
                        />
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </AsyncTableContainer>
            )}
          </SectionCard>

          <RecentJobsCard jobs={data.recent_jobs} isMobile={isMobile} />
        </>
      )}

      <BackupTargetDialog
        open={formOpen}
        target={editingTarget}
        onClose={() => setFormOpen(false)}
        onSaved={(saved) => {
          notify.success(t('backup.saved', { name: saved.name }));
          reload();
        }}
      />

      <ConfirmDialog
        open={deleteAction.open}
        title={renderWithCode(t('backup.deleteTitle'), {
          name: deleteAction.target?.name ?? '',
        })}
        description={renderWithCode(t('backup.deleteConfirm'), {
          name: deleteAction.target?.name ?? '',
        })}
        confirmLabel={t('common.delete')}
        loading={deleteAction.busy}
        onCancel={deleteAction.cancel}
        onConfirm={deleteAction.confirm}
      />
    </Stack>
  );
}
