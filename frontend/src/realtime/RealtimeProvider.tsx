import { useCallback, useEffect, useMemo, useRef, type ReactNode } from 'react';
import { useAuth } from '../auth/context';
import { RealtimeContext, type UpdateTopic } from './realtimeContext';

type TopicListener = (topic: UpdateTopic) => void;

const VALID_TOPICS: ReadonlySet<string> = new Set<UpdateTopic>([
  'ready',
  'cameras',
  'overview',
  'events',
  'recordings',
  'storage',
  'backups',
  'settings',
  'users',
  'keys',
  'logs',
]);

const ERROR_TOKEN_REFRESH_DEBOUNCE_MS = 3000;

export function RealtimeProvider({ children }: { children: ReactNode }) {
  const { me, streamToken, refreshStreamToken } = useAuth();
  const listenersRef = useRef<Map<UpdateTopic, Set<TopicListener>>>(new Map());
  const isAuthenticated = Boolean(me && streamToken);

  const subscribe = useCallback((topics: readonly UpdateTopic[], listener: TopicListener) => {
    const map = listenersRef.current;
    for (const topic of topics) {
      let set = map.get(topic);
      if (!set) {
        set = new Set<TopicListener>();
        map.set(topic, set);
      }
      set.add(listener);
    }
    return () => {
      for (const topic of topics) {
        const set = map.get(topic);
        if (!set) continue;
        set.delete(listener);
        if (set.size === 0) {
          map.delete(topic);
        }
      }
    };
  }, []);

  useEffect(() => {
    if (!isAuthenticated || typeof window.EventSource === 'undefined') {
      return undefined;
    }

    let disposed = false;
    let errorRefreshTimer: number | null = null;
    const url = `/api/v1/updates?token=${encodeURIComponent(streamToken)}`;
    const es = new window.EventSource(url);

    es.onmessage = (event: MessageEvent<string>) => {
      if (disposed || typeof event.data !== 'string') return;
      try {
        const parsed = JSON.parse(event.data) as { topic?: unknown };
        if (typeof parsed.topic !== 'string' || !VALID_TOPICS.has(parsed.topic)) {
          return;
        }
        const topic = parsed.topic as UpdateTopic;
        const listeners = listenersRef.current.get(topic);
        if (!listeners || listeners.size === 0) return;
        for (const listener of [...listeners]) {
          listener(topic);
        }
      } catch {
        // Ignore malformed SSE payloads
      }
    };

    es.onerror = () => {
      if (disposed || errorRefreshTimer !== null) return;
      errorRefreshTimer = window.setTimeout(() => {
        errorRefreshTimer = null;
        if (!disposed) {
          void refreshStreamToken();
        }
      }, ERROR_TOKEN_REFRESH_DEBOUNCE_MS);
    };

    return () => {
      disposed = true;
      if (errorRefreshTimer !== null) {
        window.clearTimeout(errorRefreshTimer);
      }
      es.close();
    };
  }, [isAuthenticated, streamToken, refreshStreamToken]);

  const value = useMemo(() => ({ subscribe }), [subscribe]);

  return <RealtimeContext.Provider value={value}>{children}</RealtimeContext.Provider>;
}
