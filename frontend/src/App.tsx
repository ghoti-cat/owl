import Box from '@mui/material/Box';
import CircularProgress from '@mui/material/CircularProgress';
import { BrowserRouter, Navigate, Route, Routes } from 'react-router-dom';
import { AuthProvider } from './auth/AuthProvider';
import { useAuth } from './auth/context';
import { AppShell } from './components/AppShell';
import { NotificationProvider } from './components/common/NotificationProvider';
import { I18nProvider } from './i18n/I18nProvider';
import { CamerasPage } from './pages/CamerasPage';
import { EventsPage } from './pages/EventsPage';
import { LiveWallPage } from './pages/LiveWallPage';
import { LoginPage } from './pages/LoginPage';
import { OverviewPage } from './pages/OverviewPage';
import { RecordingsPage } from './pages/RecordingsPage';
import { SystemPage } from './pages/SystemPage';
import { RealtimeProvider } from './realtime/RealtimeProvider';
import { ThemeModeProvider } from './theme/ThemeModeProvider';

export function OwlRoutes() {
  const { me, loading, isAdmin } = useAuth();

  if (loading) {
    return (
      <Box
        sx={{
          minHeight: '100vh',
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'center',
        }}
      >
        <CircularProgress />
      </Box>
    );
  }

  if (!me) {
    return <LoginPage />;
  }

  const isRelay = me.role === 'relay';
  const defaultPath = isRelay ? '/live' : '/';

  return (
    <AppShell>
      <Routes>
        <Route path="/" element={isRelay ? <Navigate to="/live" replace /> : <OverviewPage />} />
        <Route path="/live" element={<LiveWallPage />} />
        <Route
          path="/recordings"
          element={isRelay ? <Navigate to="/live" replace /> : <RecordingsPage />}
        />
        <Route path="/cameras" element={<CamerasPage />} />
        <Route
          path="/events"
          element={isRelay ? <Navigate to="/live" replace /> : <EventsPage />}
        />
        <Route
          path="/system"
          element={isAdmin ? <SystemPage /> : <Navigate to={defaultPath} replace />}
        />
        <Route path="*" element={<Navigate to={defaultPath} replace />} />
      </Routes>
    </AppShell>
  );
}

export function App() {
  return (
    <I18nProvider>
      <ThemeModeProvider>
        <NotificationProvider>
          <AuthProvider>
            <RealtimeProvider>
              <BrowserRouter>
                <OwlRoutes />
              </BrowserRouter>
            </RealtimeProvider>
          </AuthProvider>
        </NotificationProvider>
      </ThemeModeProvider>
    </I18nProvider>
  );
}
