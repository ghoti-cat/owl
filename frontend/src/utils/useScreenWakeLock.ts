import { useEffect, useRef } from 'react';

interface WakeLockSentinelLike {
  released?: boolean;
  release: () => Promise<void>;
}

interface WakeLockApiLike {
  request?: (type: 'screen') => Promise<WakeLockSentinelLike>;
}

/**
 * Keeps the screen awake while viewing active live camera streams on mobile/tablet browsers,
 * automatically re-acquiring on visibility restore and releasing cleanly on unmount or disable.
 */
export function useScreenWakeLock(active: boolean): void {
  const sentinelRef = useRef<WakeLockSentinelLike | null>(null);

  useEffect(() => {
    const wakeLock = navigator.wakeLock as WakeLockApiLike | undefined;
    if (!active || typeof wakeLock?.request !== 'function') {
      return undefined;
    }

    let cancelled = false;

    const releaseCurrent = () => {
      const current = sentinelRef.current;
      sentinelRef.current = null;
      if (current && !current.released) {
        current.release().catch(() => undefined);
      }
    };

    const requestLock = async () => {
      if (cancelled || document.visibilityState === 'hidden') return;
      if (sentinelRef.current && !sentinelRef.current.released) return;
      try {
        const sentinel = await wakeLock.request?.('screen');
        if (!sentinel) return;
        if (cancelled) {
          sentinel.release().catch(() => undefined);
          return;
        }
        sentinelRef.current = sentinel;
      } catch {
        // Ignore wake lock rejections (e.g., low-power mode or unsupported context).
      }
    };

    const onVisibilityChange = () => {
      if (document.visibilityState === 'visible') {
        void requestLock();
      } else {
        releaseCurrent();
      }
    };

    void requestLock();
    document.addEventListener('visibilitychange', onVisibilityChange);
    return () => {
      cancelled = true;
      document.removeEventListener('visibilitychange', onVisibilityChange);
      releaseCurrent();
    };
  }, [active]);
}
