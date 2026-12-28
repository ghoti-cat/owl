import { useCallback, useState, type FormEvent } from 'react';
import { alpha } from '@mui/material/styles';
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
import InfoOutlinedIcon from '@mui/icons-material/InfoOutlined';
import KeyOutlinedIcon from '@mui/icons-material/KeyOutlined';
import LockOutlinedIcon from '@mui/icons-material/LockOutlined';
import LoginIcon from '@mui/icons-material/Login';
import PersonOutlineIcon from '@mui/icons-material/PersonOutline';
import { api } from '../api/client';
import { useAuth } from '../auth/context';
import { SecretTextField } from '../components/common/SecretTextField';
import { TopBar } from '../components/TopBar';
import { useI18n } from '../i18n/context';
import { getOwlSurfaces, MONO_FONT_FAMILY } from '../theme/palette';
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
      sx={(theme) => {
        const isDark = theme.palette.mode === 'dark';
        const gridLine = isDark ? 'rgba(148, 163, 184, 0.045)' : 'rgba(15, 23, 42, 0.035)';
        return {
          minHeight: '100dvh',
          bgcolor: 'background.default',
          backgroundImage: `radial-gradient(circle at 50% 0%, ${alpha(
            theme.palette.primary.main,
            isDark ? 0.1 : 0.06,
          )}, transparent 52%), linear-gradient(${gridLine} 1px, transparent 1px), linear-gradient(90deg, ${gridLine} 1px, transparent 1px)`,
          backgroundSize: '100% 100%, 32px 32px, 32px 32px',
          display: 'flex',
          flexDirection: 'column',
        };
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
        <Card
          sx={(theme) => ({
            position: 'relative',
            overflow: 'hidden',
            width: '100%',
            maxWidth: 448,
            boxShadow: getOwlSurfaces(theme).floatingShadow,
            '&::before': {
              content: '""',
              position: 'absolute',
              top: 0,
              left: 0,
              right: 0,
              height: 2,
              background: `linear-gradient(90deg, ${theme.palette.primary.main}, ${theme.palette.info.main})`,
            },
          })}
        >
          <CardContent
            sx={{ p: { xs: 2.5, sm: 3.5 }, '&:last-child': { pb: { xs: 2.5, sm: 3.5 } } }}
          >
            <Stack spacing={2.5}>
              <Stack direction="row" spacing={1.5} alignItems="center">
                <Box
                  sx={(theme) => ({
                    width: 40,
                    height: 40,
                    borderRadius: '8px',
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'center',
                    flexShrink: 0,
                    border: '1px solid',
                    borderColor: alpha(theme.palette.primary.main, 0.3),
                    bgcolor: alpha(theme.palette.primary.main, 0.1),
                    color: 'primary.main',
                  })}
                >
                  <LockOutlinedIcon fontSize="small" />
                </Box>
                <Box sx={{ minWidth: 0 }}>
                  <Typography variant="h5">{t('auth.title')}</Typography>
                  <Typography variant="body2" color="text.secondary" sx={{ mt: 0.25 }}>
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
                      sx={{
                        '& .MuiInputBase-input': {
                          fontFamily: MONO_FONT_FAMILY,
                          fontSize: '0.875rem',
                        },
                      }}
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

              <Box
                sx={(theme) => ({
                  p: 1.5,
                  borderRadius: '6px',
                  border: '1px solid',
                  borderColor: getOwlSurfaces(theme).border,
                  bgcolor: getOwlSurfaces(theme).recessed,
                })}
              >
                <Stack direction="row" spacing={1} alignItems="flex-start">
                  <InfoOutlinedIcon
                    sx={{ fontSize: 16, color: 'info.main', mt: '2px', flexShrink: 0 }}
                  />
                  <Typography variant="caption" color="text.secondary" sx={{ lineHeight: 1.45 }}>
                    {t('auth.firstBootHint')}
                  </Typography>
                </Stack>
              </Box>
            </Stack>
          </CardContent>
        </Card>
      </Box>
    </Box>
  );
}
