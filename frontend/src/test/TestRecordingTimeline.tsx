import type { ComponentProps } from 'react';
import { useTimelineView } from '../pages/recordings/timeline';
import { RecordingTimeline } from '../pages/RecordingTimeline';

type Props = Omit<ComponentProps<typeof RecordingTimeline>, 'timeline'> & { dayStartMs: number };

export function TestRecordingTimeline({ dayStartMs, ...props }: Props) {
  const timeline = useTimelineView(dayStartMs);
  return <RecordingTimeline timeline={timeline} {...props} />;
}
