import { useEffect, useRef, useState } from 'react';
import Box from '@mui/material/Box';
import CircularProgress from '@mui/material/CircularProgress';
import Stack from '@mui/material/Stack';
import Typography from '@mui/material/Typography';
import LockOutlinedIcon from '@mui/icons-material/LockOutlined';
import VideocamOffOutlinedIcon from '@mui/icons-material/VideocamOffOutlined';
import { buildLiveSocketUrl, buildSnapshotUrl } from '../api/client';
import type { StreamVariant } from '../api/types';
import { useAuth } from '../auth/context';
import { useI18n } from '../i18n/context';

interface LiveStreamPlayerProps {
  cameraId: string;
  cameraName: string;
  variant: StreamVariant;
  streamToken: string;
  privacyActive: boolean;
  disabled: boolean;
  isOnline?: boolean;
  muted?: boolean;
  onModeChange?: (mode: 'mse' | 'snapshot' | 'idle') => void;
  onCodecUnsupported?: () => void;
}

const MIN_PLAYOUT_CUSHION_SEC = 0.45;
const HARD_SEEK_LATENCY_SEC = 5.0;
const HARD_SEEK_TARGET_OFFSET_SEC = 0.9;
const HARD_SEEK_COOLDOWN_MS = 3000;
const CATCHUP_ENTER_LATENCY_SEC = 2.4;
const CATCHUP_EXIT_LATENCY_SEC = 1.1;
const CATCHUP_PLAYBACK_RATE = 1.05;
const RANGE_EPSILON_SEC = 0.05;
const BUFFER_KEEP_SEC = 12;
const MAX_QUEUED_BYTES = 16 * 1024 * 1024;
const BUFFER_TRIM_DELTA_SEC = 8;
const SNAPSHOT_POLL_MS = 2000;
const MSE_RETRY_MS = 8000;
const HIDDEN_SUSPEND_MS = 10_000;
const MSE_FAST_RECONNECT_DELAY_MS = 400;
const MSE_FAILURE_WINDOW_MS = 12_000;
const MAX_MSE_FAILURES_IN_WINDOW = 2;
const WATCHDOG_INTERVAL_MS = 2000;
const CHUNK_STARVATION_MS = 10_000;
const RECENT_CHUNK_WINDOW_MS = 3000;
const FROZEN_DECODER_MS = 7000;
const FROZEN_TIME_EPSILON_SEC = 0.05;

interface PlayoutState {
  lastHardSeekAt: number;
  waitingForCushion: boolean;
}

interface WatchdogState {
  lastChunkAt: number;
  lastVideoTime: number;
  stuckSince: number | null;
}

interface MseSessionHandle {
  cleanup: () => void;
  onTabVisible: () => void;
}

interface AttachMseOptions {
  url: string;
  onUnsupportedCodec: () => void;
  mseCtor: typeof MediaSource;
  video: HTMLVideoElement;
  signal: AbortSignal;
  refreshUrl: () => Promise<string | null>;
  onFailure: () => void;
  onWatchdogReconnect: () => void;
}

interface ManagedMediaSourceWindow extends Window {
  ManagedMediaSource?: typeof MediaSource;
}

function getMseConstructor(): typeof MediaSource | null {
  const win = window as ManagedMediaSourceWindow;
  if (typeof win.ManagedMediaSource === 'function') {
    return win.ManagedMediaSource;
  }
  if (typeof window.MediaSource === 'function') {
    return window.MediaSource;
  }
  return null;
}

interface BufferedWindow {
  start: number;
  end: number;
  latestStart: number;
  latestEnd: number;
}

function bumpAttempt(prev: number): number {
  return prev + 1;
}

async function refreshTokenSafely(
  refreshFn: () => Promise<string>,
  tokenRef: { current: string },
): Promise<string> {
  try {
    const fresh = await refreshFn();
    if (fresh) {
      tokenRef.current = fresh;
    }
    return fresh;
  } catch {
    return '';
  }
}

function isQuotaExceededError(err: unknown): boolean {
  return err instanceof DOMException && err.name === 'QuotaExceededError';
}

function drainQueue(queue: Uint8Array[]): Uint8Array | null {
  if (queue.length === 0) return null;
  if (queue.length === 1) return queue.shift() ?? null;
  let totalBytes = 0;
  for (const chunk of queue) {
    totalBytes += chunk.byteLength;
  }
  const merged = new Uint8Array(totalBytes);
  let offset = 0;
  for (const chunk of queue) {
    merged.set(chunk, offset);
    offset += chunk.byteLength;
  }
  queue.length = 0;
  return merged;
}

function resumePlayback(video: HTMLVideoElement): void {
  try {
    const result = video.play();
    if (result && typeof result.catch === 'function') {
      result.catch(() => undefined);
    }
  } catch {
    // Ignore autoplay or detached-element play rejections.
  }
}

function getActiveBufferedRange(video: HTMLVideoElement): BufferedWindow | null {
  const buffered = video.buffered;
  if (buffered.length === 0) return null;

  const firstStart = buffered.start(0);
  if (video.currentTime + RANGE_EPSILON_SEC < firstStart) {
    video.currentTime = firstStart;
  }

  const lastIndex = buffered.length - 1;
  const latestStart = buffered.start(lastIndex);
  const latestEnd = buffered.end(lastIndex);

  for (let i = 0; i < buffered.length; i += 1) {
    const start = buffered.start(i);
    const end = buffered.end(i);
    if (
      video.currentTime + RANGE_EPSILON_SEC >= start &&
      video.currentTime <= end + RANGE_EPSILON_SEC
    ) {
      if (i < lastIndex && end - video.currentTime <= RANGE_EPSILON_SEC) {
        const nextStart = buffered.start(i + 1);
        const nextEnd = buffered.end(i + 1);
        video.currentTime = nextStart;
        return { start: nextStart, end: nextEnd, latestStart, latestEnd };
      }
      return { start, end, latestStart, latestEnd };
    }
  }

  if (video.currentTime + RANGE_EPSILON_SEC < latestStart) {
    video.currentTime = latestStart;
  }
  return { start: latestStart, end: latestEnd, latestStart, latestEnd };
}

function applyPlaybackRate(video: HTMLVideoElement, latency: number): void {
  if (latency > CATCHUP_ENTER_LATENCY_SEC) {
    if (video.playbackRate !== CATCHUP_PLAYBACK_RATE) {
      video.playbackRate = CATCHUP_PLAYBACK_RATE;
    }
    return;
  }
  if (latency < CATCHUP_EXIT_LATENCY_SEC && video.playbackRate !== 1) {
    video.playbackRate = 1.0;
  }
}

function snapToLiveEdge(video: HTMLVideoElement, state: PlayoutState): void {
  const bufferedWindow = getActiveBufferedRange(video);
  if (!bufferedWindow) return;
  video.currentTime = Math.max(
    bufferedWindow.latestStart,
    bufferedWindow.latestEnd - HARD_SEEK_TARGET_OFFSET_SEC,
  );
  video.playbackRate = 1.0;
  state.lastHardSeekAt = Date.now();
  if (!state.waitingForCushion && video.paused) {
    resumePlayback(video);
  }
}

function applyPlayoutControl(video: HTMLVideoElement, state: PlayoutState): void {
  const bufferedWindow = getActiveBufferedRange(video);
  if (!bufferedWindow) return;

  let cushion = bufferedWindow.end - video.currentTime;
  let liveLatency = bufferedWindow.latestEnd - video.currentTime;
  const now = Date.now();

  // After a gap, a paused player cannot advance to the next playable range.
  if (
    state.waitingForCushion &&
    cushion < MIN_PLAYOUT_CUSHION_SEC &&
    bufferedWindow.latestStart > bufferedWindow.end &&
    bufferedWindow.latestEnd - bufferedWindow.latestStart >= MIN_PLAYOUT_CUSHION_SEC
  ) {
    video.currentTime = bufferedWindow.latestStart;
    cushion = bufferedWindow.latestEnd - video.currentTime;
    liveLatency = cushion;
  }

  if (liveLatency > HARD_SEEK_LATENCY_SEC) {
    if (now - state.lastHardSeekAt >= HARD_SEEK_COOLDOWN_MS) {
      video.currentTime = Math.max(
        bufferedWindow.latestStart,
        bufferedWindow.latestEnd - HARD_SEEK_TARGET_OFFSET_SEC,
      );
      video.playbackRate = 1.0;
      state.lastHardSeekAt = now;
      cushion = bufferedWindow.latestEnd - video.currentTime;
      liveLatency = cushion;
    } else if (!state.waitingForCushion) {
      if (video.paused) {
        resumePlayback(video);
      }
      return;
    }
  }

  if (state.waitingForCushion) {
    if (cushion < MIN_PLAYOUT_CUSHION_SEC) {
      if (video.playbackRate !== 1) {
        video.playbackRate = 1.0;
      }
      return;
    }
    state.waitingForCushion = false;
    applyPlaybackRate(video, liveLatency);
    resumePlayback(video);
    return;
  }

  applyPlaybackRate(video, liveLatency);
  if (video.paused) {
    resumePlayback(video);
  }
}

function tryTrimAndCatchUp(
  video: HTMLVideoElement,
  sourceBuffer: SourceBuffer,
  aggressive: boolean,
  playoutState: PlayoutState,
): boolean {
  applyPlayoutControl(video, playoutState);
  if (sourceBuffer.updating || sourceBuffer.buffered.length === 0) return false;
  const start = sourceBuffer.buffered.start(0);
  const end = sourceBuffer.buffered.end(sourceBuffer.buffered.length - 1);
  const keepSec = aggressive ? 1.5 : BUFFER_KEEP_SEC;
  const minDelta = aggressive ? 0.25 : BUFFER_TRIM_DELTA_SEC;
  const trimTo = end - keepSec;
  if (trimTo > start + minDelta) {
    try {
      sourceBuffer.remove(start, trimTo);
      return true;
    } catch {
      return false;
    }
  }
  return false;
}

function evaluateWatchdog(
  video: HTMLVideoElement,
  playoutState: PlayoutState,
  watchdog: WatchdogState,
  now: number,
): boolean {
  if (document.visibilityState === 'hidden') {
    watchdog.stuckSince = null;
    watchdog.lastVideoTime = video.currentTime;
    return false;
  }
  if (now - watchdog.lastChunkAt > CHUNK_STARVATION_MS) {
    return true;
  }
  const chunksRecent = now - watchdog.lastChunkAt < RECENT_CHUNK_WINDOW_MS;
  if (!chunksRecent || playoutState.waitingForCushion) {
    watchdog.stuckSince = null;
    watchdog.lastVideoTime = video.currentTime;
    return false;
  }
  if (Math.abs(video.currentTime - watchdog.lastVideoTime) >= FROZEN_TIME_EPSILON_SEC) {
    watchdog.lastVideoTime = video.currentTime;
    watchdog.stuckSince = now;
    return false;
  }
  if (watchdog.stuckSince === null) {
    watchdog.stuckSince = now;
    return false;
  }
  return now - watchdog.stuckSince > FROZEN_DECODER_MS;
}

type ChunkHandler = (chunk: Uint8Array) => void;

function connectLiveSocket(
  { url, signal, refreshUrl, onFailure }: AttachMseOptions,
  onCodecs: (codecs: string) => ChunkHandler | undefined,
): void {
  const connect = (address: string, canRefresh: boolean) => {
    if (signal.aborted) return;
    let socket: WebSocket;
    try {
      socket = new WebSocket(address);
    } catch {
      onFailure();
      return;
    }
    socket.binaryType = 'arraybuffer';
    const close = () => socket.close();
    signal.addEventListener('abort', close, { once: true });
    let opened = false;
    let onChunk: ChunkHandler | undefined;
    socket.addEventListener('open', () => {
      opened = true;
    });
    socket.addEventListener('message', ({ data }: MessageEvent<unknown>) => {
      if (signal.aborted) return;
      // The first message describes the following binary fMP4 stream.
      if (!onChunk && typeof data === 'string' && data.trim()) {
        onChunk = onCodecs(data.trim());
        return;
      }
      if (!onChunk || !(data instanceof ArrayBuffer)) {
        onFailure();
        return;
      }
      if (data.byteLength) onChunk(new Uint8Array(data));
    });
    socket.addEventListener('close', () => {
      signal.removeEventListener('abort', close);
      if (signal.aborted) return;
      // Browsers hide the HTTP status of a rejected WebSocket handshake.
      if (!opened && canRefresh) {
        refreshUrl().then((fresh) => {
          if (signal.aborted) return;
          if (fresh) connect(fresh, false);
          else onFailure();
        });
        return;
      }
      onFailure();
    });
  };
  connect(url, true);
}

function attachMseStream(options: AttachMseOptions): MseSessionHandle {
  const { mseCtor, video, signal, onUnsupportedCodec, onFailure, onWatchdogReconnect } = options;
  const mediaSource = new mseCtor();
  const objectUrl = URL.createObjectURL(mediaSource);
  const playoutState: PlayoutState = {
    lastHardSeekAt: 0,
    waitingForCushion: true,
  };
  const watchdog: WatchdogState = {
    lastChunkAt: Date.now(),
    lastVideoTime: video.currentTime,
    stuckSince: null,
  };

  let cleaned = false;
  let removeSourceBufferListeners: (() => void) | null = null;

  const onWaiting = () => {
    if (signal.aborted || cleaned) return;
    video.playbackRate = 1.0;
    const bufferedWindow = getActiveBufferedRange(video);
    const cushion = bufferedWindow ? bufferedWindow.end - video.currentTime : 0;
    if (cushion < MIN_PLAYOUT_CUSHION_SEC) {
      playoutState.waitingForCushion = true;
      watchdog.stuckSince = null;
      if (!video.paused) {
        video.pause();
      }
    }
  };

  const onPlaying = () => {
    if (signal.aborted || cleaned) return;
    playoutState.waitingForCushion = false;
    watchdog.lastVideoTime = video.currentTime;
    watchdog.stuckSince = Date.now();
  };

  const onVideoError = () => {
    if (signal.aborted || cleaned) return;
    onFailure();
  };

  video.addEventListener('waiting', onWaiting);
  video.addEventListener('playing', onPlaying);
  video.addEventListener('error', onVideoError);
  // Required by iOS 17.1+ WebKit ManagedMediaSource before assigning video.src so sourceopen fires.
  video.disableRemotePlayback = true;
  video.src = objectUrl;

  const watchdogTimer = window.setInterval(() => {
    if (signal.aborted || cleaned) return;
    if (evaluateWatchdog(video, playoutState, watchdog, Date.now())) {
      onWatchdogReconnect();
    }
  }, WATCHDOG_INTERVAL_MS);

  const cleanup = () => {
    if (cleaned) return;
    cleaned = true;
    window.clearInterval(watchdogTimer);
    removeSourceBufferListeners?.();
    removeSourceBufferListeners = null;
    video.removeEventListener('waiting', onWaiting);
    video.removeEventListener('playing', onPlaying);
    video.removeEventListener('error', onVideoError);
    video.playbackRate = 1.0;
    if (video.src === objectUrl) {
      video.removeAttribute('src');
      video.load();
    }
    URL.revokeObjectURL(objectUrl);
  };

  const onTabVisible = () => {
    if (signal.aborted || cleaned) return;
    applyPlayoutControl(video, playoutState);
    if (video.paused && !playoutState.waitingForCushion) {
      resumePlayback(video);
    }
    watchdog.lastVideoTime = video.currentTime;
    watchdog.stuckSince = playoutState.waitingForCushion ? null : Date.now();
  };

  const initBuffer = (codecs: string): ChunkHandler | undefined => {
    const mimeCodec = `video/mp4; codecs="${codecs}"`;
    let sourceBuffer: SourceBuffer;
    try {
      if (!mseCtor.isTypeSupported(mimeCodec)) {
        onUnsupportedCodec();
        return;
      }
      sourceBuffer = mediaSource.addSourceBuffer(mimeCodec);
    } catch {
      onFailure();
      return;
    }

    const queue: Uint8Array[] = [];
    let queuedBytes = 0;
    let quotaRetries = 0;
    let snapLiveOnUpdateEnd = false;

    const onSourceBufferError = () => {
      if (signal.aborted || cleaned) return;
      onFailure();
    };

    const flushQueue = () => {
      if (signal.aborted || cleaned || sourceBuffer.updating) return;
      if (snapLiveOnUpdateEnd) {
        snapLiveOnUpdateEnd = false;
        snapToLiveEdge(video, playoutState);
      }
      const wasWaiting = playoutState.waitingForCushion;
      const trimmed = tryTrimAndCatchUp(video, sourceBuffer, false, playoutState);
      if (wasWaiting && !playoutState.waitingForCushion) {
        watchdog.lastVideoTime = video.currentTime;
        watchdog.stuckSince = Date.now();
      }
      if (trimmed) return;
      const batch = drainQueue(queue);
      if (!batch) return;
      queuedBytes = 0;
      try {
        sourceBuffer.appendBuffer(batch as BufferSource);
        quotaRetries = 0;
      } catch (err: unknown) {
        if (isQuotaExceededError(err) && quotaRetries < 3) {
          quotaRetries += 1;
          // Retain the complete fragment (including init/keyframe) across eviction.
          queue.push(batch);
          queuedBytes = batch.byteLength;
          snapLiveOnUpdateEnd = true;
          if (!tryTrimAndCatchUp(video, sourceBuffer, true, playoutState)) {
            onFailure();
          }
          return;
        }
        onFailure();
      }
    };

    sourceBuffer.addEventListener('updateend', flushQueue);
    sourceBuffer.addEventListener('error', onSourceBufferError);
    removeSourceBufferListeners = () => {
      if (typeof sourceBuffer.removeEventListener === 'function') {
        sourceBuffer.removeEventListener('updateend', flushQueue);
        sourceBuffer.removeEventListener('error', onSourceBufferError);
      }
    };

    return (chunk) => {
      watchdog.lastChunkAt = Date.now();
      // A stalled SourceBuffer cannot apply backpressure to a WebSocket.
      // Rejoin at the latest cached keyframe instead of dropping arbitrary bytes.
      queuedBytes += chunk.byteLength;
      if (queuedBytes > MAX_QUEUED_BYTES) {
        onFailure();
        return;
      }
      queue.push(chunk);
      flushQueue();
    };
  };

  mediaSource.addEventListener(
    'sourceopen',
    () => {
      if (!signal.aborted && !cleaned) connectLiveSocket(options, initBuffer);
    },
    { once: true },
  );

  return { cleanup, onTabVisible };
}

export function LiveStreamPlayer({
  cameraId,
  cameraName,
  variant,
  streamToken,
  privacyActive,
  disabled,
  isOnline = false,
  muted = true,
  onModeChange,
  onCodecUnsupported,
}: LiveStreamPlayerProps) {
  const { t } = useI18n();
  const { refreshStreamToken } = useAuth();
  const videoRef = useRef<HTMLVideoElement | null>(null);
  const streamTokenRef = useRef(streamToken);
  streamTokenRef.current = streamToken;
  const refreshStreamTokenRef = useRef(refreshStreamToken);
  refreshStreamTokenRef.current = refreshStreamToken;
  const onCodecUnsupportedRef = useRef(onCodecUnsupported);
  onCodecUnsupportedRef.current = onCodecUnsupported;

  const unmountedRef = useRef(false);
  const mseControllerRef = useRef<AbortController | null>(null);
  const mseSessionRef = useRef<MseSessionHandle | null>(null);
  const suspendedWhileHiddenRef = useRef(false);
  const hiddenSuspendTimerRef = useRef<number | null>(null);
  const mseFailureTimestampsRef = useRef<number[]>([]);
  const prevStreamKeyRef = useRef(`${cameraId}:${variant}`);

  const [mode, setMode] = useState<'mse' | 'snapshot' | 'idle'>('idle');
  const [videoReady, setVideoReady] = useState(false);
  const [mseAttempt, setMseAttempt] = useState(0);
  const [snapTick, setSnapTick] = useState(0);
  const [snapFailed, setSnapFailed] = useState(false);

  const streamKey = `${cameraId}:${variant}`;
  if (prevStreamKeyRef.current !== streamKey) {
    prevStreamKeyRef.current = streamKey;
    mseFailureTimestampsRef.current = [];
  }

  useEffect(() => {
    unmountedRef.current = false;
    return () => {
      unmountedRef.current = true;
    };
  }, []);

  useEffect(() => {
    onModeChange?.(mode);
  }, [mode, onModeChange]);

  useEffect(() => {
    if (videoRef.current) {
      videoRef.current.muted = muted;
    }
  }, [muted, mode]);

  // Suspend the live socket when backgrounded > 10s, and cleanly resume/reconnect on visible.
  useEffect(() => {
    const clearSuspendTimer = () => {
      if (hiddenSuspendTimerRef.current !== null) {
        window.clearTimeout(hiddenSuspendTimerRef.current);
        hiddenSuspendTimerRef.current = null;
      }
    };

    if (disabled || privacyActive) {
      suspendedWhileHiddenRef.current = false;
      clearSuspendTimer();
      return undefined;
    }

    const scheduleSuspendIfHidden = () => {
      if (
        document.visibilityState !== 'hidden' ||
        suspendedWhileHiddenRef.current ||
        hiddenSuspendTimerRef.current !== null
      ) {
        return;
      }
      hiddenSuspendTimerRef.current = window.setTimeout(() => {
        hiddenSuspendTimerRef.current = null;
        if (document.visibilityState !== 'hidden' || unmountedRef.current) return;
        suspendedWhileHiddenRef.current = true;
        mseControllerRef.current?.abort();
        mseControllerRef.current = null;
        if (mseSessionRef.current) {
          mseSessionRef.current.cleanup();
          mseSessionRef.current = null;
        }
        setVideoReady(false);
      }, HIDDEN_SUSPEND_MS);
    };

    const onVisibilityChange = () => {
      if (document.visibilityState === 'hidden') {
        scheduleSuspendIfHidden();
        return;
      }

      clearSuspendTimer();

      if (suspendedWhileHiddenRef.current) {
        suspendedWhileHiddenRef.current = false;
        refreshTokenSafely(refreshStreamTokenRef.current, streamTokenRef).then(() => {
          if (!unmountedRef.current && document.visibilityState !== 'hidden') {
            setMseAttempt(bumpAttempt);
          }
        });
        return;
      }

      mseSessionRef.current?.onTabVisible();
    };

    scheduleSuspendIfHidden();
    document.addEventListener('visibilitychange', onVisibilityChange);
    return () => {
      clearSuspendTimer();
      document.removeEventListener('visibilitychange', onVisibilityChange);
    };
  }, [disabled, privacyActive]);

  // An online update often arrives while our first keyframe is still buffering.
  // Only accelerate a retry if the current attempt has already failed.
  const prevOnlineRef = useRef(isOnline);
  useEffect(() => {
    const becameOnline = isOnline && !prevOnlineRef.current;
    prevOnlineRef.current = isOnline;
    if (!becameOnline || disabled || privacyActive || suspendedWhileHiddenRef.current) return;
    if (mode === 'snapshot' || mseControllerRef.current?.signal.aborted) {
      setMseAttempt(bumpAttempt);
    }
  }, [isOnline, mode, disabled, privacyActive]);

  useEffect(() => {
    setVideoReady(false);
    if (disabled || privacyActive) {
      setMode('idle');
      return undefined;
    }
    if (suspendedWhileHiddenRef.current) {
      return undefined;
    }

    const controller = new AbortController();
    mseControllerRef.current = controller;
    let mseSession: MseSessionHandle | null = null;
    let reconnectTimer: number | null = null;
    let failureHandled = false;

    const clearReconnectTimer = () => {
      if (reconnectTimer !== null) {
        window.clearTimeout(reconnectTimer);
        reconnectTimer = null;
      }
    };

    const cleanupMse = () => {
      if (mseSession) {
        mseSession.cleanup();
        if (mseSessionRef.current === mseSession) {
          mseSessionRef.current = null;
        }
        mseSession = null;
      }
    };

    const switchToSnapshot = () => {
      if (controller.signal.aborted) return;
      controller.abort();
      cleanupMse();
      setMode('snapshot');
    };

    const handleMseFailure = () => {
      if (failureHandled || controller.signal.aborted || suspendedWhileHiddenRef.current) {
        return;
      }
      failureHandled = true;
      controller.abort();
      cleanupMse();

      const now = Date.now();
      const recent = mseFailureTimestampsRef.current.filter(
        (ts) => now - ts < MSE_FAILURE_WINDOW_MS,
      );
      recent.push(now);
      mseFailureTimestampsRef.current = recent;

      if (recent.length >= MAX_MSE_FAILURES_IN_WINDOW) {
        setMode('snapshot');
        return;
      }

      reconnectTimer = window.setTimeout(() => {
        reconnectTimer = null;
        if (!unmountedRef.current && !suspendedWhileHiddenRef.current) {
          setMseAttempt(bumpAttempt);
        }
      }, MSE_FAST_RECONNECT_DELAY_MS);
    };

    const handleWatchdogReconnect = () => {
      if (failureHandled || controller.signal.aborted || suspendedWhileHiddenRef.current) {
        return;
      }
      failureHandled = true;
      controller.abort();
      cleanupMse();
      if (!unmountedRef.current && !suspendedWhileHiddenRef.current) {
        setMseAttempt(bumpAttempt);
      }
    };

    const refreshLiveUrl = async (): Promise<string | null> => {
      const fresh = await refreshTokenSafely(refreshStreamTokenRef.current, streamTokenRef);
      if (!fresh) return null;
      return buildLiveSocketUrl(cameraId, variant, fresh);
    };

    const start = () => {
      const MseCtor = getMseConstructor();
      if (!MseCtor || !videoRef.current) {
        switchToSnapshot();
        return;
      }
      try {
        setMode('mse');
        const url = buildLiveSocketUrl(cameraId, variant, streamTokenRef.current);
        mseSession = attachMseStream({
          url,
          onUnsupportedCodec: () => {
            onCodecUnsupportedRef.current?.();
            switchToSnapshot();
          },
          mseCtor: MseCtor,
          video: videoRef.current,
          signal: controller.signal,
          refreshUrl: refreshLiveUrl,
          onFailure: handleMseFailure,
          onWatchdogReconnect: handleWatchdogReconnect,
        });
        mseSessionRef.current = mseSession;
      } catch {
        switchToSnapshot();
      }
    };

    start();

    return () => {
      clearReconnectTimer();
      controller.abort();
      if (mseControllerRef.current === controller) {
        mseControllerRef.current = null;
      }
      cleanupMse();
    };
  }, [cameraId, variant, privacyActive, disabled, mseAttempt]);

  // While in snapshot fallback, refresh snapshots periodically and retry MSE recovery.
  useEffect(() => {
    if (mode !== 'snapshot' || disabled || privacyActive) return undefined;
    const snapTimer = window.setInterval(() => {
      if (document.visibilityState === 'hidden') return;
      setSnapTick((prev) => prev + 1);
    }, SNAPSHOT_POLL_MS);
    const mseRetryTimer = window.setInterval(() => {
      if (document.visibilityState === 'hidden') return;
      if (getMseConstructor() !== null) {
        setMseAttempt((prev) => prev + 1);
      }
    }, MSE_RETRY_MS);
    return () => {
      window.clearInterval(snapTimer);
      window.clearInterval(mseRetryTimer);
    };
  }, [mode, disabled, privacyActive]);

  if (disabled) {
    return (
      <Stack
        alignItems="center"
        justifyContent="center"
        spacing={1}
        sx={{ position: 'absolute', inset: 0, bgcolor: '#070e0d', color: '#94b8b0', p: 2 }}
      >
        <VideocamOffOutlinedIcon fontSize="large" />
        <Typography variant="body2">{t('live.disabledOverlay')}</Typography>
      </Stack>
    );
  }

  if (privacyActive) {
    return (
      <Stack
        alignItems="center"
        justifyContent="center"
        spacing={1}
        sx={{
          position: 'absolute',
          inset: 0,
          bgcolor: '#0b1413',
          color: '#fbbf24',
          p: 2,
          textAlign: 'center',
        }}
      >
        <LockOutlinedIcon fontSize="large" />
        <Typography variant="subtitle2" color="inherit">
          {t('live.privacyOverlayTitle')}
        </Typography>
        <Typography variant="caption" sx={{ color: '#94b8b0', maxWidth: 280 }}>
          {t('live.privacyOverlayDesc')}
        </Typography>
      </Stack>
    );
  }

  const snapshotSrc = buildSnapshotUrl(cameraId, streamToken, snapTick);

  return (
    <Box sx={{ position: 'absolute', inset: 0, bgcolor: '#050b0a' }}>
      <Box
        component="video"
        ref={videoRef}
        muted={muted}
        playsInline
        disableRemotePlayback
        aria-label={cameraName}
        onLoadedData={() => setVideoReady(true)}
        onPlaying={() => setVideoReady(true)}
        sx={{
          width: '100%',
          height: '100%',
          objectFit: 'contain',
          display: mode === 'mse' ? 'block' : 'none',
        }}
      />
      {mode === 'snapshot' && (
        <Box
          component="img"
          src={snapshotSrc}
          alt={cameraName}
          onLoad={() => setSnapFailed(false)}
          onError={() => setSnapFailed(true)}
          sx={{
            width: '100%',
            height: '100%',
            objectFit: 'contain',
            display: snapFailed ? 'none' : 'block',
          }}
        />
      )}
      {(mode === 'idle' ||
        (mode === 'mse' && !videoReady) ||
        (mode === 'snapshot' && snapFailed)) && (
        <Stack
          alignItems="center"
          justifyContent="center"
          spacing={1}
          sx={{
            position: 'absolute',
            inset: 0,
            color: '#94b8b0',
            px: 2,
            pointerEvents: 'none',
          }}
        >
          <CircularProgress size={18} color="inherit" />
          <Typography variant="caption">{t('live.connectingOverlay')}</Typography>
        </Stack>
      )}
    </Box>
  );
}
