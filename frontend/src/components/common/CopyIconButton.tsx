import IconButton from '@mui/material/IconButton';
import Tooltip from '@mui/material/Tooltip';
import CheckIcon from '@mui/icons-material/Check';
import ContentCopyIcon from '@mui/icons-material/ContentCopy';
import { useI18n } from '../../i18n/context';
import { useCopyToClipboard } from '../../utils/usePollingQuery';

interface CopyIconButtonProps {
  value: string;
  iconSize?: number;
}

export function CopyIconButton({ value, iconSize = 13 }: CopyIconButtonProps) {
  const { t } = useI18n();
  const { copied, copy } = useCopyToClipboard();

  return (
    <Tooltip title={copied ? t('common.copied') : t('common.copy')}>
      <IconButton
        size="small"
        onClick={() => copy(value)}
        aria-label={t('common.copy')}
        sx={{
          p: 0.2,
          ml: 0.25,
          flexShrink: 0,
          '@media (pointer: coarse)': {
            minWidth: 36,
            minHeight: 36,
            p: 1,
          },
        }}
      >
        {copied ? (
          <CheckIcon sx={{ fontSize: iconSize }} color="success" />
        ) : (
          <ContentCopyIcon sx={{ fontSize: iconSize }} />
        )}
      </IconButton>
    </Tooltip>
  );
}
