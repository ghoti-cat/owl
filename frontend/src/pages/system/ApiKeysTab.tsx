import { useCallback, useEffect, useState, type FormEvent } from 'react';
import Alert from '@mui/material/Alert';
import AlertTitle from '@mui/material/AlertTitle';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Card from '@mui/material/Card';
import CardContent from '@mui/material/CardContent';
import Chip from '@mui/material/Chip';
import Divider from '@mui/material/Divider';
import FormControlLabel from '@mui/material/FormControlLabel';
import Radio from '@mui/material/Radio';
import RadioGroup from '@mui/material/RadioGroup';
import Stack from '@mui/material/Stack';
import TableBody from '@mui/material/TableBody';
import TableCell from '@mui/material/TableCell';
import TableHead from '@mui/material/TableHead';
import TableRow from '@mui/material/TableRow';
import TextField from '@mui/material/TextField';
import Typography from '@mui/material/Typography';
import { useTheme } from '@mui/material/styles';
import useMediaQuery from '@mui/material/useMediaQuery';
import AddIcon from '@mui/icons-material/Add';
import DeleteOutlineIcon from '@mui/icons-material/DeleteOutline';
import RefreshIcon from '@mui/icons-material/Refresh';
import { api } from '../../api/client';
import type { APIKey, CreateAPIKeyResponse, UserRole } from '../../api/types';
import { useAuth } from '../../auth/context';
import {
  AsyncTableContainer,
  EmptyState,
  LoadingSpinner,
} from '../../components/common/AsyncTableContainer';
import { FormDialog } from '../../components/common/FormDialog';
import { useNotify } from '../../components/common/notificationContext';
import { SectionCard } from '../../components/common/SectionCard';
import { ConfirmDialog } from '../../components/ConfirmDialog';
import { MonoBadge } from '../../components/MonoBadge';
import { useI18n } from '../../i18n/context';
import { errorMessage, formatDateTime } from '../../utils/format';
import { formatRole } from '../../utils/labels';
import { renderWithCode } from '../../utils/renderWithCode';
import { useConfirmAction, useQuery } from '../../utils/usePollingQuery';

function CreateKeyDialog({
  open,
  onClose,
  onCreated,
}: {
  open: boolean;
  onClose: () => void;
  onCreated: (res: CreateAPIKeyResponse) => void;
}) {
  const { t } = useI18n();
  const [name, setName] = useState('');
  const [role, setRole] = useState<UserRole>('viewer');
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!open) return;
    setName('');
    setRole('viewer');
    setError(null);
  }, [open]);

  const handleSubmit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (!name.trim()) return;
    setSubmitting(true);
    setError(null);
    try {
      const created = await api.createApiKey({ name: name.trim(), role });
      onCreated(created);
      onClose();
    } catch (err: unknown) {
      setError(errorMessage(err));
    } finally {
      setSubmitting(false);
    }
  };

  const roleChoices: { value: UserRole; desc: string }[] = [
    { value: 'admin', desc: t('keys.form.roleAdminDesc') },
    { value: 'viewer', desc: t('keys.form.roleViewerDesc') },
    { value: 'relay', desc: t('keys.form.roleRelayDesc') },
  ];

  return (
    <FormDialog
      open={open}
      title={t('keys.form.title')}
      maxWidth="sm"
      submitting={submitting}
      submitLabel={t('common.create')}
      submitDisabled={!name.trim()}
      error={error}
      onClose={onClose}
      onSubmit={(e) => void handleSubmit(e)}
    >
      <TextField
        size="small"
        label={t('keys.form.nameLabel')}
        value={name}
        onChange={(e) => setName(e.target.value)}
        required
        fullWidth
        disabled={submitting}
      />
      <Box>
        <Typography variant="subtitle2" sx={{ mb: 1 }}>
          {t('keys.form.roleLabel')}
        </Typography>
        <RadioGroup
          value={role}
          onChange={(e) => setRole(e.target.value as UserRole)}
          sx={{ gap: 1.25 }}
        >
          {roleChoices.map((choice) => (
            <FormControlLabel
              key={choice.value}
              value={choice.value}
              sx={{ alignItems: 'flex-start', m: 0 }}
              control={<Radio size="small" sx={{ py: 0.25, pl: 0, pr: 1 }} />}
              label={
                <Box>
                  <Typography variant="body2" sx={{ fontWeight: 600 }}>
                    {formatRole(t, choice.value)}
                  </Typography>
                  <Typography variant="caption" color="text.secondary" display="block">
                    {choice.desc}
                  </Typography>
                </Box>
              }
            />
          ))}
        </RadioGroup>
      </Box>
    </FormDialog>
  );
}

function ApiKeysMobileList({
  keys,
  loading,
  currentApiKeyId,
  onRevoke,
}: {
  keys: APIKey[];
  loading: boolean;
  currentApiKeyId?: string;
  onRevoke: (key: APIKey) => void;
}) {
  const { locale, t } = useI18n();
  if (loading && keys.length === 0) return <LoadingSpinner />;
  if (keys.length === 0) return <EmptyState message={t('keys.empty')} />;

  return (
    <Stack spacing={1.25} sx={{ p: 1.5 }}>
      {keys.map((key) => {
        const isCurrent = Boolean(currentApiKeyId) && key.id === currentApiKeyId;
        return (
          <Card key={key.id} variant="outlined">
            <CardContent sx={{ p: 1.5, '&:last-child': { pb: 1.5 } }}>
              <Stack spacing={1}>
                <Stack
                  direction="row"
                  spacing={1}
                  alignItems="center"
                  justifyContent="space-between"
                  flexWrap="wrap"
                  useFlexGap
                >
                  <Stack direction="row" spacing={0.75} alignItems="center" flexWrap="wrap">
                    <Typography variant="subtitle2">{key.name}</Typography>
                    {isCurrent && (
                      <Chip
                        size="small"
                        color="success"
                        variant="outlined"
                        label={t('keys.currentSession')}
                      />
                    )}
                  </Stack>
                  <Chip
                    size="small"
                    color={key.role === 'admin' ? 'primary' : 'default'}
                    label={formatRole(t, key.role)}
                  />
                </Stack>
                <Box>
                  <MonoBadge value={`${key.key_prefix}...`} />
                </Box>
                <Stack spacing={0.25}>
                  <Typography variant="caption" color="text.secondary">
                    {`${t('keys.col.lastUsed')}: ${formatDateTime(key.last_used_at, locale)}`}
                  </Typography>
                  <Typography variant="caption" color="text.secondary">
                    {`${t('common.createdAt')}: ${formatDateTime(key.created_at, locale)}`}
                  </Typography>
                </Stack>
                <Divider />
                <Box>
                  <Button
                    size="small"
                    color="error"
                    variant="outlined"
                    startIcon={<DeleteOutlineIcon fontSize="small" />}
                    disabled={isCurrent}
                    onClick={() => onRevoke(key)}
                    sx={{ minHeight: 40 }}
                  >
                    {t('keys.revoke')}
                  </Button>
                </Box>
              </Stack>
            </CardContent>
          </Card>
        );
      })}
    </Stack>
  );
}

export function ApiKeysTab() {
  const { locale, t } = useI18n();
  const { me } = useAuth();
  const notify = useNotify();
  const theme = useTheme();
  const isMobile = useMediaQuery(theme.breakpoints.down('md'));
  const [createOpen, setCreateOpen] = useState(false);
  const [newRawKey, setNewRawKey] = useState<string | null>(null);

  const fetcher = useCallback((signal: AbortSignal) => api.listApiKeys(signal), []);
  const { data, loading, error, clearError, reload } = useQuery(fetcher, ['keys']);
  const keys = data ?? [];
  const currentApiKeyId = me?.kind === 'api_key' ? me.id : undefined;

  const revokeAction = useConfirmAction<APIKey>(
    useCallback(
      async (target) => {
        await api.deleteApiKey(target.id);
        reload();
      },
      [reload],
    ),
    useCallback((err: unknown) => notify.error(errorMessage(err)), [notify]),
  );

  return (
    <Stack spacing={2.5}>
      {error && (
        <Alert severity="error" onClose={clearError}>
          {error}
        </Alert>
      )}

      {newRawKey && (
        <Alert severity="success" onClose={() => setNewRawKey(null)}>
          <AlertTitle>{t('keys.newKeyAlertTitle')}</AlertTitle>
          <Typography variant="body2" sx={{ mb: 1 }}>
            {t('keys.newKeyAlertBody')}
          </Typography>
          <MonoBadge value={newRawKey} copyable tone="primary" />
        </Alert>
      )}

      <SectionCard
        title={t('keys.title')}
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
              onClick={() => setCreateOpen(true)}
            >
              {t('keys.createButton')}
            </Button>
          </>
        }
      >
        {isMobile ? (
          <ApiKeysMobileList
            keys={keys}
            loading={loading}
            currentApiKeyId={currentApiKeyId}
            onRevoke={revokeAction.request}
          />
        ) : (
          <AsyncTableContainer
            loading={loading && keys.length === 0}
            empty={keys.length === 0}
            emptyMessage={t('keys.empty')}
          >
            <TableHead>
              <TableRow>
                <TableCell>{t('keys.col.name')}</TableCell>
                <TableCell>{t('keys.col.prefix')}</TableCell>
                <TableCell>{t('keys.col.role')}</TableCell>
                <TableCell>{t('keys.col.lastUsed')}</TableCell>
                <TableCell>{t('common.createdAt')}</TableCell>
                <TableCell>{t('common.actions')}</TableCell>
              </TableRow>
            </TableHead>
            <TableBody>
              {keys.map((key) => {
                const isCurrent = Boolean(currentApiKeyId) && key.id === currentApiKeyId;
                return (
                  <TableRow key={key.id} hover>
                    <TableCell sx={{ fontWeight: 600, whiteSpace: 'nowrap' }}>
                      <Stack direction="row" spacing={1} alignItems="center">
                        <span>{key.name}</span>
                        {isCurrent && (
                          <Chip
                            size="small"
                            color="success"
                            variant="outlined"
                            label={t('keys.currentSession')}
                          />
                        )}
                      </Stack>
                    </TableCell>
                    <TableCell sx={{ whiteSpace: 'nowrap' }}>
                      <MonoBadge value={`${key.key_prefix}...`} />
                    </TableCell>
                    <TableCell sx={{ whiteSpace: 'nowrap' }}>
                      <Chip
                        size="small"
                        color={key.role === 'admin' ? 'primary' : 'default'}
                        label={formatRole(t, key.role)}
                      />
                    </TableCell>
                    <TableCell sx={{ whiteSpace: 'nowrap' }}>
                      {formatDateTime(key.last_used_at, locale)}
                    </TableCell>
                    <TableCell sx={{ whiteSpace: 'nowrap' }}>
                      {formatDateTime(key.created_at, locale)}
                    </TableCell>
                    <TableCell sx={{ whiteSpace: 'nowrap' }}>
                      <Button
                        size="small"
                        color="error"
                        variant="outlined"
                        startIcon={<DeleteOutlineIcon fontSize="small" />}
                        disabled={isCurrent}
                        onClick={() => revokeAction.request(key)}
                      >
                        {t('keys.revoke')}
                      </Button>
                    </TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </AsyncTableContainer>
        )}
      </SectionCard>

      <CreateKeyDialog
        open={createOpen}
        onClose={() => setCreateOpen(false)}
        onCreated={(res) => {
          setNewRawKey(res.raw_key);
          reload();
        }}
      />

      <ConfirmDialog
        open={revokeAction.open}
        title={renderWithCode(t('keys.revokeTitle'), { name: revokeAction.target?.name ?? '' })}
        description={renderWithCode(t('keys.revokeConfirm'), {
          name: revokeAction.target?.name ?? '',
        })}
        confirmLabel={t('keys.revoke')}
        loading={revokeAction.busy}
        onCancel={revokeAction.cancel}
        onConfirm={revokeAction.confirm}
      />
    </Stack>
  );
}
