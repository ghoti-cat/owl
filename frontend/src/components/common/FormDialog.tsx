import type { FormEvent, ReactNode } from 'react';
import Alert from '@mui/material/Alert';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Dialog, { type DialogProps } from '@mui/material/Dialog';
import DialogActions from '@mui/material/DialogActions';
import DialogContent from '@mui/material/DialogContent';
import DialogTitle from '@mui/material/DialogTitle';
import IconButton from '@mui/material/IconButton';
import Stack from '@mui/material/Stack';
import Typography from '@mui/material/Typography';
import { useTheme } from '@mui/material/styles';
import useMediaQuery from '@mui/material/useMediaQuery';
import CloseIcon from '@mui/icons-material/Close';
import { useI18n } from '../../i18n/context';
import { useLastTruthy } from '../../utils/usePollingQuery';

const TITLE_SX = {
  display: 'flex',
  alignItems: 'flex-start',
  justifyContent: 'space-between',
  gap: 1.5,
  pr: 2,
} as const;

const FULLSCREEN_TITLE_SX = {
  ...TITLE_SX,
  pt: 'calc(16px + env(safe-area-inset-top, 0px))',
} as const;

const FULLSCREEN_CLOSE_SX = { width: 44, height: 44, mt: -0.5, mr: -0.5 } as const;
const DESKTOP_CLOSE_SX = { mt: -0.25, mr: -0.5, color: 'text.secondary' } as const;

const FULLSCREEN_FORM_STYLE = {
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  minHeight: 0,
} as const;

const FULLSCREEN_CONTENT_SX = { flex: 1, overflowY: 'auto' } as const;

const FULLSCREEN_ACTIONS_SX = {
  px: 2,
  py: 1.5,
  pb: 'calc(12px + env(safe-area-inset-bottom, 0px))',
  '& .MuiButton-root': { minHeight: 44 },
} as const;

interface FormDialogProps {
  open: boolean;
  title: ReactNode;
  subtitle?: ReactNode;
  maxWidth?: DialogProps['maxWidth'];
  submitting?: boolean;
  submitLabel: string;
  submitDisabled?: boolean;
  cancelLabel?: string;
  error?: string | null;
  onClearError?: () => void;
  onClose: () => void;
  onSubmit: (e: FormEvent<HTMLFormElement>) => void;
  children: ReactNode;
}

export function FormDialog({
  open,
  title,
  subtitle,
  maxWidth = 'sm',
  submitting = false,
  submitLabel,
  submitDisabled = false,
  cancelLabel,
  error,
  onClearError,
  onClose,
  onSubmit,
  children,
}: FormDialogProps) {
  const { t } = useI18n();
  const theme = useTheme();
  const fullScreen = useMediaQuery(theme.breakpoints.down('sm'), { noSsr: true });
  const current = { title, subtitle, submitLabel, cancelLabel };
  const snapshot = useLastTruthy(open ? current : null);
  const shown = open ? current : (snapshot ?? current);

  return (
    <Dialog
      open={open}
      onClose={submitting ? undefined : onClose}
      maxWidth={maxWidth}
      fullWidth
      fullScreen={fullScreen}
    >
      <DialogTitle sx={fullScreen ? FULLSCREEN_TITLE_SX : TITLE_SX}>
        <Box sx={{ minWidth: 0 }}>
          <Box component="span" sx={{ display: 'block' }}>
            {shown.title}
          </Box>
          {shown.subtitle && (
            <Typography
              variant="body2"
              color="text.secondary"
              fontWeight={400}
              sx={{ mt: 0.35, lineHeight: 1.45 }}
            >
              {shown.subtitle}
            </Typography>
          )}
        </Box>
        <IconButton
          size="small"
          aria-label={t('common.close')}
          disabled={submitting}
          onClick={onClose}
          sx={fullScreen ? FULLSCREEN_CLOSE_SX : DESKTOP_CLOSE_SX}
        >
          <CloseIcon fontSize="small" />
        </IconButton>
      </DialogTitle>
      <form onSubmit={onSubmit} style={fullScreen ? FULLSCREEN_FORM_STYLE : undefined}>
        <DialogContent dividers sx={fullScreen ? FULLSCREEN_CONTENT_SX : undefined}>
          <Stack spacing={2.25}>
            {error && (
              <Alert severity="error" onClose={onClearError}>
                {error}
              </Alert>
            )}
            {children}
          </Stack>
        </DialogContent>
        <DialogActions sx={fullScreen ? FULLSCREEN_ACTIONS_SX : undefined}>
          <Button onClick={onClose} disabled={submitting} color="inherit">
            {shown.cancelLabel ?? t('common.cancel')}
          </Button>
          <Button
            type="submit"
            variant="contained"
            loading={submitting}
            disabled={submitDisabled}
            sx={{ minWidth: 96 }}
          >
            {shown.submitLabel}
          </Button>
        </DialogActions>
      </form>
    </Dialog>
  );
}
