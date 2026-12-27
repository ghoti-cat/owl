import Alert from '@mui/material/Alert';
import Box from '@mui/material/Box';
import Dialog from '@mui/material/Dialog';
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

function ensureRtspAuthPlaceholder(url: string): string {
  if (!url) return '';
  return /^rtsp:\/\/[^@/]+@/i.test(url) ? url : url.replace(/^rtsp:\/\//i, 'rtsp://api:<API_KEY>@');
}

function withTokenPlaceholder(url: string): string {
  if (!url) return '';
  if (url.includes('token=') || url.includes('api_key=')) {
    return url;
  }
  const sep = url.includes('?') ? '&' : '?';
  return `${url}${sep}token=<API_KEY>`;
}

function withBasicAuthPlaceholder(url: string): string {
  if (!url) return '';
  return /^https?:\/\/[^@/]+@/i.test(url)
    ? url
    : url.replace(/^(https?:\/\/)/i, '$1api:<API_KEY>@');
}

function UrlRow({ label, url }: { label: string; url: string }) {
  return (
    <Box>
      <Typography variant="caption" color="text.secondary" display="block" sx={{ mb: 0.5 }}>
        {label}
      </Typography>
      <MonoBadge value={url} copyable />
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

  const rtspMain = ensureRtspAuthPlaceholder(
    shown?.relay_urls?.rtsp_main || `rtsp://api:<API_KEY>@${rtspHost}/${slug}/main`,
  );
  const rtspSub = hasSubStream
    ? ensureRtspAuthPlaceholder(
        shown?.relay_urls?.rtsp_sub || `rtsp://api:<API_KEY>@${rtspHost}/${slug}/sub`,
      )
    : '';

  const baseHttpMain = `${origin}/api/v1/cameras/${slug}/streams/main/live.mp4`;
  const baseHttpSub = `${origin}/api/v1/cameras/${slug}/streams/sub/live.mp4`;
  const baseSnapshotUrl = `${origin}/api/v1/cameras/${slug}/snapshot.jpg`;

  const httpMain = withTokenPlaceholder(baseHttpMain);
  const httpSub = hasSubStream ? withTokenPlaceholder(baseHttpSub) : '';
  const snapshotTokenUrl = withTokenPlaceholder(baseSnapshotUrl);
  const snapshotBasicUrl = withBasicAuthPlaceholder(baseSnapshotUrl);

  const snapshotApiCmd = `curl -H "X-API-Key: <API_KEY>" "${baseSnapshotUrl}" -o snapshot.jpg`;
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
        sx={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: 1.5,
          pr: 2,
          ...(fullScreen ? { pt: 'calc(16px + env(safe-area-inset-top, 0px))' } : {}),
        }}
      >
        <span>{t('relay.title', { name: shown?.name ?? '' })}</span>
        <IconButton
          size="small"
          aria-label={t('common.close')}
          onClick={onClose}
          sx={fullScreen ? { width: 44, height: 44 } : { color: 'text.secondary' }}
        >
          <CloseIcon fontSize="small" />
        </IconButton>
      </DialogTitle>
      <DialogContent
        dividers
        sx={fullScreen ? { pb: 'calc(18px + env(safe-area-inset-bottom, 0px))' } : undefined}
      >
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
          <UrlRow label={t('relay.snapshot')} url={snapshotTokenUrl} />
          <UrlRow label={t('relay.snapshotBasic')} url={snapshotBasicUrl} />

          <Divider />

          <Typography variant="subtitle2">{t('relay.apiExamplesTitle')}</Typography>
          <UrlRow label={t('relay.snapshotApiExample')} url={snapshotApiCmd} />
          <UrlRow label={t('relay.eventsApiExample')} url={eventsApiCmd} />

          <Alert severity="info" variant="outlined">
            <Typography variant="caption">
              {renderWithCode(t('relay.authNote'), {
                placeholder: '<API_KEY>',
                basic: 'api:<API_KEY>',
                param: '?token=<API_KEY>',
                header: 'X-API-Key',
              })}
            </Typography>
          </Alert>
        </Stack>
      </DialogContent>
    </Dialog>
  );
}
