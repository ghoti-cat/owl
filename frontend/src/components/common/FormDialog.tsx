import type { FormEvent, ReactNode } from 'react';
import Alert from '@mui/material/Alert';
import Button from '@mui/material/Button';
import Dialog, { type DialogProps } from '@mui/material/Dialog';
import DialogActions from '@mui/material/DialogActions';
import DialogContent from '@mui/material/DialogContent';
import DialogTitle from '@mui/material/DialogTitle';
import IconButton from '@mui/material/IconButton';
import Stack from '@mui/material/Stack';
import { useTheme } from '@mui/material/styles';
import useMediaQuery from '@mui/material/useMediaQuery';
import CloseIcon from '@mui/icons-material/Close';
import { useI18n } from '../../i18n/context';
import { useLastTruthy } from '../../utils/usePollingQuery';

const TITLE_SX = {
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 1,
  pr: 1.5,
} as const;

const FULLSCREEN_TITLE_SX = {
  ...TITLE_SX,
  pt: 'calc(16px + env(safe-area-inset-top, 0px))',
} as const;

const FULLSCREEN_CLOSE_SX = { width: 44, height: 44 } as const;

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
  const current = { title, submitLabel, cancelLabel };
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
        <span>{shown.title}</span>
        {fullScreen && (
          <IconButton
            size="small"
            aria-label={t('common.close')}
            disabled={submitting}
            onClick={onClose}
            sx={FULLSCREEN_CLOSE_SX}
          >
            <CloseIcon fontSize="small" />
          </IconButton>
        )}
      </DialogTitle>
      <form onSubmit={onSubmit} style={fullScreen ? FULLSCREEN_FORM_STYLE : undefined}>
        <DialogContent dividers sx={fullScreen ? FULLSCREEN_CONTENT_SX : undefined}>
          <Stack spacing={2}>
            {error && (
              <Alert severity="error" onClose={onClearError}>
                {error}
              </Alert>
            )}
            {children}
          </Stack>
        </DialogContent>
        <DialogActions sx={fullScreen ? FULLSCREEN_ACTIONS_SX : undefined}>
          <Button onClick={onClose} disabled={submitting}>
            {shown.cancelLabel ?? t('common.cancel')}
          </Button>
          <Button type="submit" variant="contained" loading={submitting} disabled={submitDisabled}>
            {shown.submitLabel}
          </Button>
        </DialogActions>
      </form>
    </Dialog>
  );
}
