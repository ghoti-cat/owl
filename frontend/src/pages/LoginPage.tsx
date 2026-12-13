import { useCallback, useState, type FormEvent } from 'react';
import Alert from '@mui/material/Alert';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Card from '@mui/material/Card';
import CardContent from '@mui/material/CardContent';
import Divider from '@mui/material/Divider';
import Stack from '@mui/material/Stack';
import Tab from '@mui/material/Tab';
import Tabs from '@mui/material/Tabs';
import TextField from '@mui/material/TextField';
import Typography from '@mui/material/Typography';
import KeyOutlinedIcon from '@mui/icons-material/KeyOutlined';
import LockOutlinedIcon from '@mui/icons-material/LockOutlined';
import LoginIcon from '@mui/icons-material/Login';
import PersonOutlineIcon from '@mui/icons-material/PersonOutline';
import { api } from '../api/client';
import { useAuth } from '../auth/context';
import { SecretTextField } from '../components/common/SecretTextField';
import { TopBar } from '../components/TopBar';
import { useI18n } from '../i18n/context';
import { authErrorMessage } from '../utils/format';
import { useQuery } from '../utils/usePollingQuery';

type LoginTab = 'account' | 'api_key';

export function LoginPage() {
  const { signInLocal, signInApiKey } = useAuth();
  const { t } = useI18n();
  const [tab, setTab] = useState<LoginTab>('account');
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [apiKey, setApiKey] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const fetchProviders = useCallback(
    (signal: AbortSignal) => api.getAuthProviders(signal).catch(() => null),
    [],
  );
  const { data: providers } = useQuery(fetchProviders);

  const handleAccountSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!username.trim() || !password) return;
    setSubmitting(true);
    setError(null);
    try {
      await signInLocal(username, password);
    } catch (err: unknown) {
      setError(authErrorMessage(err, t('auth.invalidCredentials')));
    } finally {
      setSubmitting(false);
    }
  };

  const handleKeySubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!apiKey.trim()) return;
    setSubmitting(true);
    setError(null);
    try {
      await signInApiKey(apiKey);
    } catch (err: unknown) {
      setError(authErrorMessage(err, t('auth.invalidKey')));
    } finally {
      setSubmitting(false);
    }
  };

  const oauth2 = providers?.oauth2;

  return (
    <Box
      sx={{
        minHeight: '100vh',
        bgcolor: 'background.default',
        display: 'flex',
        flexDirection: 'column',
      }}
    >
      <TopBar />

      <Box
        sx={{
          flex: 1,
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'center',
          p: 2,
        }}
      >
        <Card sx={{ width: '100%', maxWidth: 448 }}>
          <CardContent sx={{ p: 3.5, '&:last-child': { pb: 3.5 } }}>
            <Stack spacing={2.5}>
              <Stack direction="row" spacing={1.25} alignItems="center">
                <LockOutlinedIcon color="primary" />
                <Box>
                  <Typography variant="h5">{t('auth.title')}</Typography>
                  <Typography variant="body2" color="text.secondary">
                    {t('auth.subtitle')}
                  </Typography>
                </Box>
              </Stack>

              <Tabs
                value={tab}
                onChange={(_, next: LoginTab) => {
                  setTab(next);
                  setError(null);
                }}
                variant="fullWidth"
                sx={{ borderBottom: 1, borderColor: 'divider' }}
              >
                <Tab
                  value="account"
                  icon={<PersonOutlineIcon fontSize="small" />}
                  iconPosition="start"
                  label={t('auth.tabAccount')}
                />
                <Tab
                  value="api_key"
                  icon={<KeyOutlinedIcon fontSize="small" />}
                  iconPosition="start"
                  label={t('auth.tabApiKey')}
                />
              </Tabs>

              {error && <Alert severity="error">{error}</Alert>}

              {tab === 'account' ? (
                <Stack spacing={2}>
                  <Box component="form" onSubmit={(e) => void handleAccountSubmit(e)}>
                    <Stack spacing={2}>
                      <TextField
                        label={t('auth.usernameLabel')}
                        value={username}
                        onChange={(e) => setUsername(e.target.value)}
                        autoComplete="username"
                        fullWidth
                        autoFocus
                        disabled={submitting}
                        required
                      />
                      <SecretTextField
                        key="account-password"
                        label={t('auth.passwordLabel')}
                        value={password}
                        onChange={(e) => setPassword(e.target.value)}
                        autoComplete="current-password"
                        fullWidth
                        disabled={submitting}
                        required
                      />
                      <Button
                        type="submit"
                        variant="contained"
                        size="large"
                        fullWidth
                        loading={submitting}
                        disabled={!username.trim() || !password}
                      >
                        {t('auth.signIn')}
                      </Button>
                    </Stack>
                  </Box>

                  {oauth2?.enabled && (
                    <>
                      <Divider>
                        <Typography variant="caption" color="text.secondary">
                          {t('auth.orContinueWith')}
                        </Typography>
                      </Divider>
                      <Button
                        component="a"
                        href={oauth2.login_url || '/api/v1/auth/oauth2/login'}
                        variant="outlined"
                        size="large"
                        fullWidth
                        startIcon={<LoginIcon />}
                      >
                        {t('auth.signInWithOAuth', {
                          provider: oauth2.provider_name || t('auth.provider.oauth2'),
                        })}
                      </Button>
                    </>
                  )}
                </Stack>
              ) : (
                <Box component="form" onSubmit={(e) => void handleKeySubmit(e)}>
                  <Stack spacing={2}>
                    <SecretTextField
                      key="api-key-secret"
                      label={t('auth.apiKeyLabel')}
                      placeholder={t('auth.apiKeyPlaceholder')}
                      value={apiKey}
                      onChange={(e) => setApiKey(e.target.value)}
                      fullWidth
                      autoFocus
                      disabled={submitting}
                      required
                    />
                    <Button
                      type="submit"
                      variant="contained"
                      size="large"
                      fullWidth
                      loading={submitting}
                      disabled={!apiKey.trim()}
                    >
                      {t('auth.signIn')}
                    </Button>
                  </Stack>
                </Box>
              )}

              <Alert severity="info" variant="outlined">
                <Typography variant="caption">{t('auth.firstBootHint')}</Typography>
              </Alert>
            </Stack>
          </CardContent>
        </Card>
      </Box>
    </Box>
  );
}
