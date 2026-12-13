import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Dialog from '@mui/material/Dialog';
import DialogActions from '@mui/material/DialogActions';
import DialogContent from '@mui/material/DialogContent';
import DialogTitle from '@mui/material/DialogTitle';
import IconButton from '@mui/material/IconButton';
import Stack from '@mui/material/Stack';
import Typography from '@mui/material/Typography';
import { alpha, useTheme } from '@mui/material/styles';
import useMediaQuery from '@mui/material/useMediaQuery';
import AddBoxOutlinedIcon from '@mui/icons-material/AddBoxOutlined';
import CheckCircleOutlineIcon from '@mui/icons-material/CheckCircleOutline';
import CloseIcon from '@mui/icons-material/Close';
import IosShareIcon from '@mui/icons-material/IosShare';
import { useI18n } from '../i18n/context';

interface PwaInstallDialogProps {
  open: boolean;
  onClose: () => void;
}

export function PwaInstallDialog({ open, onClose }: PwaInstallDialogProps) {
  const { t } = useI18n();
  const theme = useTheme();
  const fullScreen = useMediaQuery(theme.breakpoints.down('sm'));

  const steps = [
    { icon: <IosShareIcon color="primary" fontSize="small" />, text: t('pwa.iosStep1') },
    { icon: <AddBoxOutlinedIcon color="primary" fontSize="small" />, text: t('pwa.iosStep2') },
    {
      icon: <CheckCircleOutlineIcon color="primary" fontSize="small" />,
      text: t('pwa.iosStep3'),
    },
  ];

  return (
    <Dialog open={open} onClose={onClose} fullScreen={fullScreen} maxWidth="xs" fullWidth>
      <DialogTitle
        sx={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: 1,
          pr: 1.5,
          pt: fullScreen ? 'calc(16px + env(safe-area-inset-top, 0px))' : undefined,
        }}
      >
        <Stack direction="row" spacing={1.25} alignItems="center">
          <Box
            component="img"
            src="/favicon.svg"
            alt=""
            sx={{ width: 24, height: 24, flexShrink: 0 }}
          />
          <span>{t('pwa.iosTitle')}</span>
        </Stack>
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
            {t('pwa.iosSubtitle')}
          </Typography>
          <Stack spacing={1.25}>
            {steps.map((step, index) => (
              <Stack
                key={index}
                direction="row"
                spacing={1.5}
                alignItems="center"
                sx={{
                  p: 1.25,
                  borderRadius: 1.5,
                  border: 1,
                  borderColor: 'divider',
                  bgcolor: alpha(theme.palette.primary.main, 0.06),
                }}
              >
                <Box
                  sx={{
                    width: 32,
                    height: 32,
                    borderRadius: '50%',
                    display: 'grid',
                    placeItems: 'center',
                    bgcolor: 'background.paper',
                    flexShrink: 0,
                  }}
                >
                  {step.icon}
                </Box>
                <Typography variant="body2">{step.text}</Typography>
              </Stack>
            ))}
          </Stack>
        </Stack>
      </DialogContent>
      {!fullScreen && (
        <DialogActions>
          <Button variant="contained" onClick={onClose} sx={{ minHeight: 40 }}>
            {t('common.close')}
          </Button>
        </DialogActions>
      )}
    </Dialog>
  );
}
