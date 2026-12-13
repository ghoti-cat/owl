import Chip, { type ChipProps } from '@mui/material/Chip';
import type { CameraEvent } from '../../api/types';
import { useI18n } from '../../i18n/context';
import { formatEventSource, formatEventType } from '../../utils/labels';

function eventColor(type: string): ChipProps['color'] {
  switch (type.toLowerCase()) {
    case 'online':
      return 'success';
    case 'offline':
    case 'error':
      return 'error';
    case 'intrusion':
    case 'tamper':
    case 'line_cross':
    case 'smart':
      return 'warning';
    default:
      return 'default';
  }
}

export function EventBadges({ event }: { event: CameraEvent }) {
  const { t } = useI18n();
  return (
    <>
      <Chip size="small" color={eventColor(event.type)} label={formatEventType(t, event.type)} />
      <Chip size="small" variant="outlined" label={formatEventSource(t, event.source)} />
    </>
  );
}
