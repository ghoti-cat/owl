import { useEffect, useMemo, useRef, useState } from 'react';
import { useAuth } from '../auth/context';
import { readLocalStorage, writeLocalStorage } from './storage';

export function stringIds(value: unknown): string[] {
  if (!Array.isArray(value)) return [];
  return [...new Set(value.filter((id): id is string => typeof id === 'string' && id.length > 0))];
}

function readPreferences(key: string): Record<string, unknown> {
  const raw = readLocalStorage(key);
  if (raw) {
    try {
      const parsed: unknown = JSON.parse(raw);
      if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
        return parsed as Record<string, unknown>;
      }
    } catch {
      // Unreadable preferences should behave like a first visit.
    }
  }
  return {};
}

export function useViewPreferences<T>(
  view: string,
  parse: (raw: Record<string, unknown>) => T,
  persist?: (value: T) => unknown,
) {
  const { me } = useAuth();
  const key = `owl.${me?.kind}.${me?.id}.${view}`;
  const [value, setValue] = useState(() => parse(readPreferences(key)));
  const serialized = useMemo(
    () => JSON.stringify(persist ? persist(value) : value),
    [value, persist],
  );
  const previous = useRef(serialized);

  useEffect(() => {
    if (previous.current === serialized) return;
    previous.current = serialized;
    writeLocalStorage(key, serialized);
  }, [key, serialized]);

  return [value, setValue] as const;
}
