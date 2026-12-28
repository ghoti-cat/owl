import { useCallback, useEffect, useState, type FormEvent } from 'react';
import Alert from '@mui/material/Alert';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Card from '@mui/material/Card';
import CardContent from '@mui/material/CardContent';
import Chip from '@mui/material/Chip';
import Divider from '@mui/material/Divider';
import FormControl from '@mui/material/FormControl';
import FormControlLabel from '@mui/material/FormControlLabel';
import InputLabel from '@mui/material/InputLabel';
import MenuItem from '@mui/material/MenuItem';
import Select from '@mui/material/Select';
import Stack from '@mui/material/Stack';
import Switch from '@mui/material/Switch';
import TableBody from '@mui/material/TableBody';
import TableCell from '@mui/material/TableCell';
import TableHead from '@mui/material/TableHead';
import TableRow from '@mui/material/TableRow';
import TextField from '@mui/material/TextField';
import Tooltip from '@mui/material/Tooltip';
import Typography from '@mui/material/Typography';
import { useTheme } from '@mui/material/styles';
import useMediaQuery from '@mui/material/useMediaQuery';
import DeleteOutlineIcon from '@mui/icons-material/DeleteOutline';
import EditOutlinedIcon from '@mui/icons-material/EditOutlined';
import PersonAddOutlinedIcon from '@mui/icons-material/PersonAddOutlined';
import RefreshIcon from '@mui/icons-material/Refresh';
import ShieldOutlinedIcon from '@mui/icons-material/ShieldOutlined';
import { api } from '../../api/client';
import type { AuthProvidersResponse, UserAccount, UserRole } from '../../api/types';
import { useAuth } from '../../auth/context';
import {
  AsyncTableContainer,
  EmptyState,
  LoadingSpinner,
} from '../../components/common/AsyncTableContainer';
import { FormDialog } from '../../components/common/FormDialog';
import { useNotify } from '../../components/common/notificationContext';
import { SecretTextField } from '../../components/common/SecretTextField';
import { SectionCard } from '../../components/common/SectionCard';
import { ConfirmDialog } from '../../components/ConfirmDialog';
import { useI18n } from '../../i18n/context';
import { errorMessage, formatDateTime } from '../../utils/format';
import { formatRole } from '../../utils/labels';
import { renderWithCode } from '../../utils/renderWithCode';
import { useConfirmAction, useQuery } from '../../utils/usePollingQuery';

const USER_ROLES: UserRole[] = ['admin', 'viewer', 'relay'];

interface UsersTabData {
  users: UserAccount[];
  providers: AuthProvidersResponse | null;
}

function UserFormDialog({
  open,
  user,
  onClose,
  onSaved,
}: {
  open: boolean;
  user: UserAccount | null;
  onClose: () => void;
  onSaved: (username: string) => void;
}) {
  const { t } = useI18n();
  const isEdit = Boolean(user);
  const isProtected = Boolean(user?.is_last_admin);

  const [username, setUsername] = useState('');
  const [displayName, setDisplayName] = useState('');
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [role, setRole] = useState<UserRole>('viewer');
  const [disabled, setDisabled] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const userId = user?.id ?? null;

  useEffect(() => {
    if (!open) return;
    setUsername(user?.username ?? '');
    setDisplayName(user?.display_name ?? '');
    setEmail(user?.email ?? '');
    setPassword('');
    setRole(user?.role ?? 'viewer');
    setDisabled(Boolean(user?.disabled));
    setError(null);
    // Re-initialize only when the dialog opens or switches to a different user.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, userId]);

  const canSubmit = isEdit
    ? password === '' || password.length >= 8
    : Boolean(username.trim()) && password.length >= 8;

  const handleSubmit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (!canSubmit) return;
    setSubmitting(true);
    setError(null);
    try {
      if (user) {
        await api.updateUser(user.id, {
          display_name: displayName.trim(),
          email: email.trim(),
          role: isProtected ? user.role : role,
          disabled: isProtected ? false : disabled,
          password: password || undefined,
        });
        onSaved(user.username);
      } else {
        const created = await api.createUser({
          username: username.trim(),
          display_name: displayName.trim() || undefined,
          email: email.trim() || undefined,
          password,
          role,
        });
        onSaved(created.username);
      }
      onClose();
    } catch (err: unknown) {
      setError(errorMessage(err));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <FormDialog
      open={open}
      title={
        user
          ? renderWithCode(t('users.form.editTitle'), { username: user.username })
          : t('users.form.createTitle')
      }
      maxWidth="xs"
      submitting={submitting}
      submitLabel={isEdit ? t('common.save') : t('common.create')}
      submitDisabled={!canSubmit}
      error={error}
      onClose={onClose}
      onSubmit={(e) => void handleSubmit(e)}
    >
      {isProtected && <Alert severity="info">{t('users.lastAdminTooltip')}</Alert>}
      {!isEdit && (
        <TextField
          size="small"
          label={t('users.form.usernameLabel')}
          value={username}
          onChange={(e) => setUsername(e.target.value)}
          required
          fullWidth
        />
      )}
      <TextField
        size="small"
        label={t('users.form.displayNameLabel')}
        value={displayName}
        onChange={(e) => setDisplayName(e.target.value)}
        fullWidth
      />
      <TextField
        size="small"
        type="email"
        label={t('users.form.emailLabel')}
        value={email}
        onChange={(e) => setEmail(e.target.value)}
        fullWidth
      />
      {(!isEdit || user?.auth_provider === 'local') && (
        <SecretTextField
          size="small"
          label={isEdit ? t('users.form.resetPasswordLabel') : t('users.form.passwordLabel')}
          helperText={t('users.form.passwordHelper')}
          value={password}
          onChange={(e) => setPassword(e.target.value)}
          required={!isEdit}
          fullWidth
        />
      )}
      <Tooltip title={isProtected ? t('users.lastAdminTooltip') : ''}>
        <FormControl size="small" fullWidth disabled={isProtected}>
          <InputLabel id="user-role-label">{t('users.form.roleLabel')}</InputLabel>
          <Select
            labelId="user-role-label"
            label={t('users.form.roleLabel')}
            value={role}
            onChange={(e) => setRole(e.target.value as UserRole)}
          >
            {USER_ROLES.map((r) => (
              <MenuItem key={r} value={r}>
                {formatRole(t, r)}
              </MenuItem>
            ))}
          </Select>
        </FormControl>
      </Tooltip>
      {isEdit && (
        <Tooltip title={isProtected ? t('users.lastAdminTooltip') : ''}>
          <span>
            <FormControlLabel
              control={
                <Switch
                  checked={disabled}
                  disabled={isProtected}
                  onChange={(_, checked) => setDisabled(checked)}
                />
              }
              label={t('users.form.disabledLabel')}
            />
          </span>
        </Tooltip>
      )}
    </FormDialog>
  );
}

function UserIdentityHeader({ user, isCurrent }: { user: UserAccount; isCurrent: boolean }) {
  const { t } = useI18n();
  return (
    <Stack direction="row" spacing={0.75} alignItems="center" flexWrap="wrap" useFlexGap>
      <Typography variant="body2" fontWeight={600}>
        {user.display_name || user.username}
      </Typography>
      <Typography variant="caption" color="text.secondary">
        ({user.username})
      </Typography>
      {isCurrent && (
        <Chip size="small" color="success" variant="outlined" label={t('users.currentUser')} />
      )}
      {user.is_last_admin && (
        <Tooltip title={t('users.lastAdminTooltip')}>
          <Chip
            size="small"
            color="warning"
            variant="outlined"
            icon={<ShieldOutlinedIcon fontSize="small" />}
            label={t('users.lastAdminBadge')}
          />
        </Tooltip>
      )}
    </Stack>
  );
}

function UserRowActions({
  user,
  touchSized = false,
  onEdit,
  onDelete,
}: {
  user: UserAccount;
  touchSized?: boolean;
  onEdit: (u: UserAccount) => void;
  onDelete: (u: UserAccount) => void;
}) {
  const { t } = useI18n();
  const btnSx = touchSized ? { minHeight: 40 } : undefined;
  return (
    <Stack direction="row" spacing={0.75} justifyContent="flex-start" flexWrap="wrap" useFlexGap>
      <Button
        size="small"
        variant="outlined"
        startIcon={<EditOutlinedIcon fontSize="small" />}
        onClick={() => onEdit(user)}
        sx={btnSx}
      >
        {t('common.edit')}
      </Button>
      <Tooltip title={user.is_last_admin ? t('users.lastAdminTooltip') : ''}>
        <span>
          <Button
            size="small"
            color="error"
            variant="outlined"
            startIcon={<DeleteOutlineIcon fontSize="small" />}
            disabled={user.is_last_admin}
            onClick={() => onDelete(user)}
            sx={btnSx}
          >
            {t('common.delete')}
          </Button>
        </span>
      </Tooltip>
    </Stack>
  );
}

function UsersMobileList({
  users,
  loading,
  currentUserId,
  onEdit,
  onDelete,
}: {
  users: UserAccount[];
  loading: boolean;
  currentUserId?: string;
  onEdit: (u: UserAccount) => void;
  onDelete: (u: UserAccount) => void;
}) {
  const { locale, t } = useI18n();
  if (loading && users.length === 0) return <LoadingSpinner />;
  if (users.length === 0) return <EmptyState message={t('users.empty')} />;

  return (
    <Stack spacing={1.25} sx={{ p: 1.5 }}>
      {users.map((u) => (
        <Card key={u.id} variant="outlined">
          <CardContent sx={{ p: 1.5, '&:last-child': { pb: 1.5 } }}>
            <Stack spacing={1}>
              <UserIdentityHeader user={u} isCurrent={u.id === currentUserId} />
              <Stack direction="row" spacing={0.75} alignItems="center" flexWrap="wrap" useFlexGap>
                <Chip
                  size="small"
                  variant="outlined"
                  label={t(`auth.provider.${u.auth_provider}`)}
                />
                <Chip
                  size="small"
                  color={u.role === 'admin' ? 'primary' : 'default'}
                  label={formatRole(t, u.role)}
                />
                <Chip
                  size="small"
                  color={u.disabled ? 'default' : 'success'}
                  variant="outlined"
                  label={u.disabled ? t('users.statusDisabled') : t('users.statusActive')}
                />
              </Stack>
              <Typography variant="caption" color="text.secondary">
                {`${t('users.col.lastLogin')}: ${formatDateTime(u.last_login_at, locale)}`}
              </Typography>
              <Divider />
              <Box>
                <UserRowActions user={u} touchSized onEdit={onEdit} onDelete={onDelete} />
              </Box>
            </Stack>
          </CardContent>
        </Card>
      ))}
    </Stack>
  );
}

export function UsersTab() {
  const { locale, t } = useI18n();
  const { me } = useAuth();
  const notify = useNotify();
  const theme = useTheme();
  const isMobile = useMediaQuery(theme.breakpoints.down('md'));
  const [dialogOpen, setDialogOpen] = useState(false);
  const [editingUser, setEditingUser] = useState<UserAccount | null>(null);

  const fetcher = useCallback(async (signal: AbortSignal): Promise<UsersTabData> => {
    const [users, providers] = await Promise.all([
      api.listUsers(signal),
      api.getAuthProviders(signal).catch(() => null),
    ]);
    return { users, providers };
  }, []);

  const { data, loading, error, clearError, reload } = useQuery(fetcher, ['users']);
  const users = data?.users ?? [];
  const providers = data?.providers ?? null;

  const deleteAction = useConfirmAction<UserAccount>(
    useCallback(
      async (target) => {
        await api.deleteUser(target.id);
        notify.success(t('users.deleted', { username: target.username }));
        reload();
      },
      [notify, reload, t],
    ),
    useCallback((err: unknown) => notify.error(errorMessage(err)), [notify]),
  );

  const handleOpenEdit = (u: UserAccount) => {
    setEditingUser(u);
    setDialogOpen(true);
  };

  return (
    <Stack spacing={2.5}>
      {error && (
        <Alert severity="error" onClose={clearError}>
          {error}
        </Alert>
      )}

      <Card>
        <CardContent>
          <Stack
            direction={{ xs: 'column', sm: 'row' }}
            justifyContent="space-between"
            alignItems={{ xs: 'flex-start', sm: 'center' }}
            spacing={1}
          >
            <Stack spacing={0.5}>
              <Stack direction="row" spacing={1} alignItems="center" flexWrap="wrap" useFlexGap>
                <Typography variant="subtitle2">{t('users.oauthTitle')}</Typography>
                <Chip
                  size="small"
                  color={providers?.oauth2.enabled ? 'success' : 'default'}
                  label={
                    providers?.oauth2.enabled
                      ? t('users.oauthEnabled', {
                          provider: providers.oauth2.provider_name || t('auth.provider.oauth2'),
                        })
                      : t('users.oauthDisabled')
                  }
                />
              </Stack>
              <Typography variant="caption" color="text.secondary">
                {t('users.oauthNote')}
              </Typography>
            </Stack>
          </Stack>
        </CardContent>
      </Card>

      <SectionCard
        title={t('users.title')}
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
              startIcon={<PersonAddOutlinedIcon />}
              onClick={() => {
                setEditingUser(null);
                setDialogOpen(true);
              }}
            >
              {t('users.createButton')}
            </Button>
          </>
        }
      >
        {isMobile ? (
          <UsersMobileList
            users={users}
            loading={loading}
            currentUserId={me?.id}
            onEdit={handleOpenEdit}
            onDelete={deleteAction.request}
          />
        ) : (
          <AsyncTableContainer
            loading={loading && users.length === 0}
            empty={users.length === 0}
            emptyMessage={t('users.empty')}
          >
            <TableHead>
              <TableRow>
                <TableCell>{t('users.col.user')}</TableCell>
                <TableCell>{t('users.col.provider')}</TableCell>
                <TableCell>{t('users.col.role')}</TableCell>
                <TableCell>{t('users.col.status')}</TableCell>
                <TableCell>{t('users.col.lastLogin')}</TableCell>
                <TableCell>{t('common.actions')}</TableCell>
              </TableRow>
            </TableHead>
            <TableBody>
              {users.map((u) => (
                <TableRow key={u.id} hover>
                  <TableCell>
                    <UserIdentityHeader user={u} isCurrent={u.id === me?.id} />
                  </TableCell>
                  <TableCell sx={{ whiteSpace: 'nowrap' }}>
                    <Chip
                      size="small"
                      variant="outlined"
                      label={t(`auth.provider.${u.auth_provider}`)}
                    />
                  </TableCell>
                  <TableCell sx={{ whiteSpace: 'nowrap' }}>
                    <Chip
                      size="small"
                      color={u.role === 'admin' ? 'primary' : 'default'}
                      label={formatRole(t, u.role)}
                    />
                  </TableCell>
                  <TableCell sx={{ whiteSpace: 'nowrap' }}>
                    <Chip
                      size="small"
                      color={u.disabled ? 'default' : 'success'}
                      variant="outlined"
                      label={u.disabled ? t('users.statusDisabled') : t('users.statusActive')}
                    />
                  </TableCell>
                  <TableCell sx={{ whiteSpace: 'nowrap' }}>
                    {formatDateTime(u.last_login_at, locale)}
                  </TableCell>
                  <TableCell sx={{ whiteSpace: 'nowrap' }}>
                    <UserRowActions
                      user={u}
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

      <UserFormDialog
        open={dialogOpen}
        user={editingUser}
        onClose={() => setDialogOpen(false)}
        onSaved={(uname) => {
          notify.success(t('users.saved', { username: uname }));
          reload();
        }}
      />

      <ConfirmDialog
        open={deleteAction.open}
        title={renderWithCode(t('users.deleteTitle'), {
          username: deleteAction.target?.username ?? '',
        })}
        description={renderWithCode(t('users.deleteConfirm'), {
          username: deleteAction.target?.username ?? '',
        })}
        confirmLabel={t('common.delete')}
        loading={deleteAction.busy}
        onCancel={deleteAction.cancel}
        onConfirm={deleteAction.confirm}
      />
    </Stack>
  );
}
