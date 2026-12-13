import Alert from '@mui/material/Alert';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Dialog from '@mui/material/Dialog';
import DialogActions from '@mui/material/DialogActions';
import DialogContent from '@mui/material/DialogContent';
import DialogTitle from '@mui/material/DialogTitle';
import Divider from '@mui/material/Divider';
import IconButton from '@mui/material/IconButton';
import Stack from '@mui/material/Stack';
import Typography from '@mui/material/Typography';
import { useTheme } from '@mui/material/styles';
import useMediaQuery from '@mui/material/useMediaQuery';
import CloseIcon from '@mui/icons-material/Close';
import type { Camera } from '../../api/types';
import { MonoBadge } from '../../components/MonoBadge';
import { useI18n } from '../../i18n/context';
import { renderWithCode } from '../../utils/renderWithCode';
import { useLastTruthy } from '../../utils/usePollingQuery';

interface RelayUrlsDialogProps {
  camera: Camera | null;
  rtspEnabled: boolean;
  rtspListenAddr: string;
  onClose: () => void;
}

function deriveRtspHostPort(listenAddr: string): string {
  const host =
    typeof window !== 'undefined' ? window.location.hostname || 'localhost' : 'localhost';
  const portMatch = /:(\d+)$/.exec(listenAddr.trim());
  const port = portMatch ? portMatch[1] : '8554';
  return `${host}:${port}`;
}

function UrlRow({ label, url }: { label: string; url: string }) {
  return (
    <Box>
      <Typography variant="caption" color="text.secondary" display="block" sx={{ mb: 0.5 }}>
        {label}
      </Typography>
      <MonoBadge value={url} copyable tone="primary" />
    </Box>
  );
}

export function RelayUrlsDialog({
  camera,
  rtspEnabled,
  rtspListenAddr,
  onClose,
}: RelayUrlsDialogProps) {
  const { t } = useI18n();
  const theme = useTheme();
  const fullScreen = useMediaQuery(theme.breakpoints.down('sm'));
  const shown = useLastTruthy(camera);

  const origin = typeof window !== 'undefined' ? window.location.origin : '';
  const rtspHost = deriveRtspHostPort(rtspListenAddr);

  const slug = shown?.slug || shown?.id || '';
  const hasSubStream = Boolean(
    shown?.sub_stream_url || shown?.relay_urls?.rtsp_sub || shown?.relay_urls?.live_sub,
  );
  const rtspMain = shown?.relay_urls?.rtsp_main || `rtsp://${rtspHost}/${slug}/main`;
  const rtspSub = hasSubStream
    ? shown?.relay_urls?.rtsp_sub || `rtsp://${rtspHost}/${slug}/sub`
    : '';
  const httpMain =
    shown?.relay_urls?.live_main ||
    `${origin}/api/v1/cameras/${shown?.id ?? ''}/streams/main/live.mp4`;
  const httpSub = hasSubStream
    ? shown?.relay_urls?.live_sub ||
      `${origin}/api/v1/cameras/${shown?.id ?? ''}/streams/sub/live.mp4`
    : '';
  const snapshotUrl =
    shown?.relay_urls?.snapshot || `${origin}/api/v1/cameras/${shown?.id ?? ''}/snapshot.jpg`;

  const rtspApiKeyUrl = `rtsp://api:<API_KEY>@${rtspHost}/${slug}/main`;
  const snapshotApiCmd = `curl -H "X-API-Key: <API_KEY>" "${origin}/api/v1/cameras/${slug}/snapshot.jpg" -o snapshot.jpg`;
  const eventsApiCmd = `curl -H "X-API-Key: <API_KEY>" "${origin}/api/v1/events?camera_id=${slug}&has_snapshot=true"`;

  return (
    <Dialog
      open={Boolean(camera)}
      onClose={onClose}
      maxWidth="md"
      fullWidth
      fullScreen={fullScreen}
    >
      <DialogTitle
        sx={
          fullScreen
            ? {
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'space-between',
                gap: 1,
                pr: 1.5,
                pt: 'calc(16px + env(safe-area-inset-top, 0px))',
              }
            : undefined
        }
      >
        <span>{t('relay.title', { name: shown?.name ?? '' })}</span>
        {fullScreen && (
          <IconButton
            size="small"
            aria-label={t('common.close')}
            onClick={onClose}
            sx={{ width: 44, height: 44 }}
          >
            <CloseIcon fontSize="small" />
          </IconButton>
        )}
      </DialogTitle>
      <DialogContent dividers>
        <Stack spacing={2}>
          <Typography variant="body2" color="text.secondary">
            {t('relay.subtitle')}
          </Typography>

          {rtspEnabled ? (
            <>
              <UrlRow label={t('relay.rtspMain')} url={rtspMain} />
              {rtspSub && <UrlRow label={t('relay.rtspSub')} url={rtspSub} />}
            </>
          ) : (
            <Alert severity="info" variant="outlined">
              {t('relay.rtspDisabled')}
            </Alert>
          )}

          <UrlRow label={t('relay.httpLiveMain')} url={httpMain} />
          {httpSub && <UrlRow label={t('relay.httpLiveSub')} url={httpSub} />}
          <UrlRow label={t('relay.snapshot')} url={snapshotUrl} />

          <Divider />

          <Typography variant="subtitle2">{t('relay.apiExamplesTitle')}</Typography>
          {rtspEnabled && <UrlRow label={t('relay.rtspApiKey')} url={rtspApiKeyUrl} />}
          <UrlRow label={t('relay.snapshotApiExample')} url={snapshotApiCmd} />
          <UrlRow label={t('relay.eventsApiExample')} url={eventsApiCmd} />

          <Alert severity="info" variant="outlined">
            <Typography variant="caption">
              {renderWithCode(t('relay.authNote'), { header: 'X-API-Key', param: '?token=' })}
            </Typography>
          </Alert>
        </Stack>
      </DialogContent>
      {!fullScreen && (
        <DialogActions>
          <Button onClick={onClose}>{t('common.close')}</Button>
        </DialogActions>
      )}
    </Dialog>
  );
}
