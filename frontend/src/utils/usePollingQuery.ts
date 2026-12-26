import { useCallback, useEffect, useRef, useState } from 'react';
import { useRealtimeTopics, type UpdateTopic } from '../realtime/realtimeContext';
import { errorMessage } from './format';

const SSE_DEBOUNCE_MS = 150;

interface PollingQueryResult<T> {
  data: T | null;
  loading: boolean;
  error: string | null;
  clearError: () => void;
  reload: () => void;
}

/**
 * Polls an async fetcher sequentially so slow requests never overlap,
 * aborting in-flight requests on unmount, dependency change, or manual reload.
 * Supports optional SSE topic subscriptions and visibility-aware silent refresh.
 */
export function usePollingQuery<T>(
  fetcher: (signal: AbortSignal) => Promise<T>,
  intervalMs: number,
  topics?: readonly UpdateTopic[],
): PollingQueryResult<T> {
  const [data, setData] = useState<T | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const runRef = useRef<((manual: boolean) => void) | null>(null);
  const sseTimerRef = useRef<number | null>(null);
  const hasTopics = Boolean(topics && topics.length > 0);

  useEffect(() => {
    let disposed = false;
    let timerId: number | null = null;
    let controller: AbortController | null = null;

    const clearTimer = () => {
      if (timerId !== null) {
        window.clearTimeout(timerId);
        timerId = null;
      }
    };

    const scheduleNext = () => {
      if (intervalMs > 0 && document.visibilityState !== 'hidden') {
        timerId = window.setTimeout(poll, intervalMs);
      }
    };

    const run = async (manual: boolean) => {
      if (disposed) return;
      clearTimer();
      controller?.abort();
      const current = new AbortController();
      controller = current;
      if (manual) {
        setLoading(true);
      }
      try {
        const res = await fetcher(current.signal);
        if (!disposed && !current.signal.aborted) {
          setData(res);
          setError(null);
        }
      } catch (err: unknown) {
        if (!disposed && !current.signal.aborted) {
          setError(errorMessage(err));
        }
      } finally {
        if (!disposed && !current.signal.aborted) {
          setLoading(false);
          scheduleNext();
        }
      }
    };

    function poll() {
      if (document.visibilityState === 'hidden') return;
      void run(false);
    }

    const handleVisibilityChange = () => {
      if (document.visibilityState === 'visible') {
        void run(false);
      } else {
        clearTimer();
      }
    };

    runRef.current = (manual: boolean) => {
      void run(manual);
    };
    setLoading(true);
    void run(false);

    if (intervalMs > 0 || hasTopics) {
      document.addEventListener('visibilitychange', handleVisibilityChange);
    }

    return () => {
      disposed = true;
      runRef.current = null;
      clearTimer();
      controller?.abort();
      if (intervalMs > 0 || hasTopics) {
        document.removeEventListener('visibilitychange', handleVisibilityChange);
      }
    };
  }, [fetcher, intervalMs, hasTopics]);

  useEffect(
    () => () => {
      if (sseTimerRef.current !== null) {
        window.clearTimeout(sseTimerRef.current);
        sseTimerRef.current = null;
      }
    },
    [],
  );

  useRealtimeTopics(topics, () => {
    if (sseTimerRef.current !== null) {
      window.clearTimeout(sseTimerRef.current);
    }
    sseTimerRef.current = window.setTimeout(() => {
      sseTimerRef.current = null;
      runRef.current?.(false);
    }, SSE_DEBOUNCE_MS);
  });

  const reload = useCallback(() => {
    runRef.current?.(true);
  }, []);

  const clearError = useCallback(() => setError(null), []);

  return { data, loading, error, clearError, reload };
}

/** One-shot async query with AbortController cancellation, manual reload, and optional SSE refresh. */
export function useQuery<T>(
  fetcher: (signal: AbortSignal) => Promise<T>,
  topics?: readonly UpdateTopic[],
): PollingQueryResult<T> {
  return usePollingQuery(fetcher, 0, topics);
}

/** Retains the last truthy value so closing dialogs do not flash empty content during exit transitions. */
export function useLastTruthy<T>(value: T): T {
  const ref = useRef<T>(value);
  if (value) {
    ref.current = value;
  }
  return value || ref.current;
}

function fallbackExecCopy(text: string): boolean {
  if (typeof document === 'undefined' || !document.body) {
    return false;
  }
  const prevActive = document.activeElement instanceof HTMLElement ? document.activeElement : null;
  const dialogContainer = prevActive?.closest('[role="dialog"]');
  const container = dialogContainer instanceof HTMLElement ? dialogContainer : document.body;

  const textarea = document.createElement('textarea');
  textarea.value = text;
  textarea.setAttribute('readonly', '');
  textarea.setAttribute('aria-hidden', 'true');
  textarea.tabIndex = -1;
  Object.assign(textarea.style, {
    position: 'fixed',
    top: '0',
    left: '-9999px',
    opacity: '0',
    pointerEvents: 'none',
  });

  container.appendChild(textarea);
  let copiedOk = false;
  try {
    textarea.focus({ preventScroll: true });
    textarea.select();
    textarea.setSelectionRange(0, text.length);
    copiedOk = typeof document.execCommand === 'function' && document.execCommand('copy');
  } catch {
    copiedOk = false;
  } finally {
    textarea.remove();
    prevActive?.focus({ preventScroll: true });
  }
  return copiedOk;
}

/** Copies text to the clipboard (with non-secure HTTP & Dialog focus-trap fallback) and exposes a transient `copied` indicator. */
export function useCopyToClipboard(timeoutMs = 1500): {
  copied: boolean;
  copy: (text: string) => void;
} {
  const [copied, setCopied] = useState(false);
  const timerRef = useRef<number | null>(null);

  useEffect(
    () => () => {
      if (timerRef.current !== null) {
        window.clearTimeout(timerRef.current);
      }
    },
    [],
  );

  const markCopied = useCallback(() => {
    setCopied(true);
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current);
    }
    timerRef.current = window.setTimeout(() => {
      timerRef.current = null;
      setCopied(false);
    }, timeoutMs);
  }, [timeoutMs]);

  const copy = useCallback(
    (text: string) => {
      if (
        typeof navigator !== 'undefined' &&
        typeof navigator.clipboard?.writeText === 'function'
      ) {
        navigator.clipboard.writeText(text).then(
          () => {
            markCopied();
          },
          () => {
            if (fallbackExecCopy(text)) {
              markCopied();
            }
          },
        );
        return;
      }
      if (fallbackExecCopy(text)) {
        markCopied();
      }
    },
    [markCopied],
  );

  return { copied, copy };
}

/** State machine for destructive or confirmed async actions paired with ConfirmDialog. */
export function useConfirmAction<T>(
  action: (target: T) => Promise<void>,
  onError?: (err: unknown) => void,
): {
  target: T | null;
  busy: boolean;
  open: boolean;
  request: (item: T) => void;
  cancel: () => void;
  confirm: () => void;
} {
  const [target, setTarget] = useState<T | null>(null);
  const [busy, setBusy] = useState(false);

  const request = useCallback((item: T) => {
    setTarget(item);
  }, []);

  const cancel = useCallback(() => {
    if (!busy) {
      setTarget(null);
    }
  }, [busy]);

  const confirm = useCallback(() => {
    if (!target || busy) return;
    const current = target;
    setBusy(true);
    action(current)
      .then(() => setTarget(null))
      .catch((err: unknown) => {
        onError?.(err);
      })
      .finally(() => {
        setBusy(false);
      });
  }, [target, busy, action, onError]);

  return {
    target,
    busy,
    open: Boolean(target),
    request,
    cancel,
    confirm,
  };
}
