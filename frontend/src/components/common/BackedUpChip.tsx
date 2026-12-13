import Chip from '@mui/material/Chip';
import CloudDoneOutlinedIcon from '@mui/icons-material/CloudDoneOutlined';
import { useI18n } from '../../i18n/context';

interface BackedUpChipProps {
  count?: number;
}

export function BackedUpChip({ count }: BackedUpChipProps) {
  const { t } = useI18n();
  if (!count || count <= 0) {
    return null;
  }
  const label = count > 1 ? t('recordings.backedUpCount', { count }) : t('recordings.backedUp');
  return (
    <Chip
      size="small"
      variant="outlined"
      color="success"
      icon={<CloudDoneOutlinedIcon sx={{ fontSize: 14 }} />}
      label={label}
    />
  );
}
