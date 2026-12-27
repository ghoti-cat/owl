import { useEffect, useState } from 'react';
import Alert from '@mui/material/Alert';
import Button from '@mui/material/Button';
import Card from '@mui/material/Card';
import CardContent from '@mui/material/CardContent';
import Dialog from '@mui/material/Dialog';
import DialogContent from '@mui/material/DialogContent';
import DialogTitle from '@mui/material/DialogTitle';
import IconButton from '@mui/material/IconButton';
import Stack from '@mui/material/Stack';
import TableBody from '@mui/material/TableBody';
import TableCell from '@mui/material/TableCell';
import TableHead from '@mui/material/TableHead';
import TableRow from '@mui/material/TableRow';
import Typography from '@mui/material/Typography';
import { useTheme } from '@mui/material/styles';
import useMediaQuery from '@mui/material/useMediaQuery';
import CloseIcon from '@mui/icons-material/Close';
import RadarIcon from '@mui/icons-material/Radar';
import { api } from '../../api/client';
import type { DiscoveredOnvifDevice } from '../../api/types';
import {
  AsyncTableContainer,
  EmptyState,
  LoadingSpinner,
} from '../../components/common/AsyncTableContainer';
import { InlineCode, MonoBadge } from '../../components/MonoBadge';
import { useI18n } from '../../i18n/context';
import { errorMessage } from '../../utils/format';

interface DiscoverOnvifDialogProps {
  open: boolean;
  onClose: () => void;
  onSelectDevice: (device: DiscoveredOnvifDevice) => void;
}

function inferredDeviceType(dev: DiscoveredOnvifDevice): 'tapo' | 'onvif' {
  return dev.port === 2020 ? 'tapo' : 'onvif';
}

function DiscoveredDevicesMobileList({
  devices,
  scanning,
  scannedOnce,
  onSelectDevice,
}: {
  devices: DiscoveredOnvifDevice[];
  scanning: boolean;
  scannedOnce: boolean;
  onSelectDevice: (device: DiscoveredOnvifDevice) => void;
}) {
  const { t } = useI18n();
  if (scanning) return <LoadingSpinner />;
  if (devices.length === 0 && scannedOnce) return <EmptyState message={t('discover.empty')} />;

  return (
    <Stack spacing={1.25}>
      {devices.map((dev) => {
        const typeKey = inferredDeviceType(dev);
        return (
          <Card key={dev.endpoint || `${dev.host}:${dev.port}`} variant="outlined">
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
                  <Stack direction="row" spacing={0.75} alignItems="center">
                    <Typography variant="subtitle2">{dev.name || dev.host}</Typography>
                    <MonoBadge value={t(`protocol.${typeKey}`)} />
                  </Stack>
                  <MonoBadge value={`${dev.host}:${dev.port}`} />
                </Stack>
                <InlineCode value={dev.endpoint} />
                <Button
                  variant="contained"
                  size="small"
                  fullWidth
                  sx={{ minHeight: 40 }}
                  onClick={() => onSelectDevice(dev)}
                >
                  {t('discover.useDevice')}
                </Button>
              </Stack>
            </CardContent>
          </Card>
        );
      })}
    </Stack>
  );
}

export function DiscoverOnvifDialog({ open, onClose, onSelectDevice }: DiscoverOnvifDialogProps) {
  const { t } = useI18n();
  const theme = useTheme();
  const fullScreen = useMediaQuery(theme.breakpoints.down('sm'));
  const isMobile = useMediaQuery(theme.breakpoints.down('md'));
  const [devices, setDevices] = useState<DiscoveredOnvifDevice[]>([]);
  const [scanning, setScanning] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [scannedOnce, setScannedOnce] = useState(false);

  const runScan = async () => {
    setScanning(true);
    setError(null);
    try {
      const list = await api.discoverCameras(3000);
      setDevices(list);
      setScannedOnce(true);
    } catch (err: unknown) {
      setError(errorMessage(err));
    } finally {
      setScanning(false);
    }
  };

  useEffect(() => {
    if (!open) return;
    setDevices([]);
    setError(null);
    setScannedOnce(false);
    void runScan();
  }, [open]);

  return (
    <Dialog
      open={open}
      onClose={scanning ? undefined : onClose}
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
        <span>{t('discover.title')}</span>
        <IconButton
          size="small"
          aria-label={t('common.close')}
          disabled={scanning}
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
          <Stack
            direction={{ xs: 'column', sm: 'row' }}
            justifyContent="space-between"
            alignItems={{ sm: 'center' }}
            spacing={1.5}
          >
            <Typography variant="body2" color="text.secondary">
              {t('discover.subtitle')}
            </Typography>
            <Button
              size="small"
              variant="outlined"
              startIcon={<RadarIcon />}
              loading={scanning}
              loadingPosition="start"
              onClick={() => void runScan()}
              sx={isMobile ? { minHeight: 40, alignSelf: 'flex-start' } : undefined}
            >
              {t('discover.scanButton')}
            </Button>
          </Stack>

          {error && <Alert severity="error">{error}</Alert>}

          {isMobile ? (
            <DiscoveredDevicesMobileList
              devices={devices}
              scanning={scanning}
              scannedOnce={scannedOnce}
              onSelectDevice={onSelectDevice}
            />
          ) : (
            <AsyncTableContainer
              loading={scanning}
              empty={devices.length === 0 && scannedOnce}
              emptyMessage={t('discover.empty')}
            >
              <TableHead>
                <TableRow>
                  <TableCell>{t('discover.col.name')}</TableCell>
                  <TableCell>{t('discover.col.protocol')}</TableCell>
                  <TableCell>{t('discover.col.address')}</TableCell>
                  <TableCell>{t('discover.col.endpoint')}</TableCell>
                  <TableCell>{t('common.actions')}</TableCell>
                </TableRow>
              </TableHead>
              <TableBody>
                {devices.map((dev) => {
                  const typeKey = inferredDeviceType(dev);
                  return (
                    <TableRow key={dev.endpoint || `${dev.host}:${dev.port}`} hover>
                      <TableCell sx={{ fontWeight: 600 }}>{dev.name || dev.host}</TableCell>
                      <TableCell sx={{ whiteSpace: 'nowrap' }}>
                        <MonoBadge value={t(`protocol.${typeKey}`)} />
                      </TableCell>
                      <TableCell sx={{ whiteSpace: 'nowrap' }}>
                        <MonoBadge value={`${dev.host}:${dev.port}`} />
                      </TableCell>
                      <TableCell>
                        <InlineCode value={dev.endpoint} />
                      </TableCell>
                      <TableCell sx={{ whiteSpace: 'nowrap' }}>
                        <Button
                          size="small"
                          variant="contained"
                          onClick={() => onSelectDevice(dev)}
                        >
                          {t('discover.useDevice')}
                        </Button>
                      </TableCell>
                    </TableRow>
                  );
                })}
              </TableBody>
            </AsyncTableContainer>
          )}
        </Stack>
      </DialogContent>
    </Dialog>
  );
}
