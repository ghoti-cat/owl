import { createContext, useContext, useEffect, useRef } from 'react';

export type UpdateTopic =
  | 'ready'
  | 'cameras'
  | 'overview'
  | 'events'
  | 'recordings'
  | 'storage'
  | 'backups'
  | 'settings'
  | 'users'
  | 'keys'
  | 'logs';

type TopicListener = (topic: UpdateTopic) => void;

interface RealtimeContextValue {
  subscribe: (topics: readonly UpdateTopic[], listener: TopicListener) => () => void;
}

export const RealtimeContext = createContext<RealtimeContextValue>({
  subscribe: () => () => undefined,
});

export function useRealtimeTopics(
  topics: readonly UpdateTopic[] | undefined,
  onTopic: TopicListener,
): void {
  const { subscribe } = useContext(RealtimeContext);
  const callbackRef = useRef(onTopic);
  callbackRef.current = onTopic;
  const topicKey = topics && topics.length > 0 ? topics.join(',') : '';

  useEffect(() => {
    if (!topicKey) return undefined;
    const list = topicKey.split(',') as UpdateTopic[];
    return subscribe(list, (topic) => {
      callbackRef.current(topic);
    });
  }, [subscribe, topicKey]);
}
