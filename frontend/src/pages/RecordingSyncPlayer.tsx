import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import FormControlLabel from '@mui/material/FormControlLabel';
import IconButton from '@mui/material/IconButton';
import Stack from '@mui/material/Stack';
import Switch from '@mui/material/Switch';
import ToggleButton from '@mui/material/ToggleButton';
import ToggleButtonGroup from '@mui/material/ToggleButtonGroup';
import Tooltip from '@mui/material/Tooltip';
import Typography from '@mui/material/Typography';
import DownloadIcon from '@mui/icons-material/Download';
import PauseIcon from '@mui/icons-material/Pause';
import PlayArrowIcon from '@mui/icons-material/PlayArrow';
import { buildRecordingStreamUrl } from '../api/client';
import type { RecordingSegment } from '../api/types';
import { BackedUpChip } from '../components/common/BackedUpChip';
import { MonoBadge } from '../components/MonoBadge';
import { useI18n } from '../i18n/context';
import { MONO_FONT_FAMILY } from '../theme/palette';
import { formatBytes, formatClock, formatDateTime, formatDurationMs } from '../utils/format';
import { getMseConstructor, playVideo } from '../utils/playVideo';
import { startGrowingPlayback } from './recordings/growingPlayback';
import { RecordingVideoControls } from './recordings/RecordingVideoControls';
import {
  PLAYBACK_SPEEDS,
  type SyncCameraSlot,
  type useRecordingPlayback,
} from './recordings/useRecordingPlayback';

type RecordingSyncPlayerProps = ReturnType<typeof useRecordingPlayback>['player'] & {
  streamToken: string;
  onRefresh: () => void;
};

function RecordingTileHeader({
  slot: { segment, cameraName },
  number,
  streamToken,
}: {
  slot: SyncCameraSlot;
  number?: number;
  streamToken: string;
}) {
  const { locale, t } = useI18n();
  const downloadLabel = t('recordings.downloadMp4');
  return (
    <Stack
      direction="row"
      alignItems="center"
      justifyContent="space-between"
      spacing={1}
      sx={{ minHeight: 32, containerType: 'inline-size' }}
    >
      <Stack
        direction="row"
        alignItems="center"
        flexWrap="wrap"
        useFlexGap
        sx={{
          minWidth: 0,
          columnGap: 1.5,
          '@container (max-width: 420px)': { columnGap: 0.875 },
          rowGap: 0.25,
          color: 'text.secondary',
          fontSize: '0.8125rem',
          fontWeight: 500,
          fontVariantNumeric: 'tabular-nums',
          whiteSpace: 'nowrap',
        }}
      >
        {(number || !segment) && (
          <Typography variant="subtitle2" noWrap sx={{ maxWidth: '100%', color: 'text.primary' }}>
            {number && (
              <Box component="span" sx={{ mr: 0.75, color: 'primary.main' }}>
                #{number}
              </Box>
            )}
            {cameraName}
          </Typography>
        )}
        {segment && (
          <>
            <Box
              component="time"
              dateTime={segment.started_at}
              sx={{ color: 'text.primary', fontWeight: 600 }}
            >
              {formatDateTime(segment.started_at, locale)}
            </Box>
            {(segment.duration_ms > 0 || segment.size_bytes > 0) && (
              <Box component="span" sx={{ display: 'inline-flex', columnGap: 'inherit' }}>
                {segment.duration_ms > 0 && <span>{formatDurationMs(segment.duration_ms)}</span>}
                {segment.size_bytes > 0 && <span>{formatBytes(segment.size_bytes)}</span>}
              </Box>
            )}
            {segment.status === 'recording' && (
              <Box component="span" sx={{ color: 'error.main' }}>
                {t('recordings.status.recording')}
              </Box>
            )}
            <BackedUpChip count={segment.backed_up_count} />
          </>
        )}
      </Stack>
      {segment && (
        <Tooltip title={downloadLabel}>
          <Button
            variant="outlined"
            size="small"
            component="a"
            href={buildRecordingStreamUrl(segment.id, streamToken, true)}
            download
            aria-label={number ? `${downloadLabel} ${cameraName}` : downloadLabel}
            sx={{ flexShrink: 0, minWidth: 34, height: 32, px: 0.875 }}
          >
            <DownloadIcon fontSize="small" />
            <Box
              component="span"
              sx={{ '@container (max-width: 420px)': { display: 'none' }, ml: 0.5 }}
            >
              {downloadLabel}
            </Box>
          </Button>
        </Tooltip>
      )}
    </Stack>
  );
}

interface RecordingVideoProps {
  segment: RecordingSegment;
  cameraName: string;
  seekSec: number;
  isDriver: boolean;
  playback: RecordingSyncPlayerProps;
}

function isBuffered(ranges: TimeRanges, seconds: number) {
  for (let i = 0; i < ranges.length; i++) {
    if (ranges.start(i) <= seconds && seconds < ranges.end(i)) return true;
  }
  return false;
}

function holdFrame(video: HTMLVideoElement, canvas: HTMLCanvasElement | null) {
  if (!canvas || !video.videoWidth || video.readyState < 2) return;
  canvas.width = video.videoWidth;
  canvas.height = video.videoHeight;
  const ctx = canvas.getContext('2d');
  if (ctx) {
    ctx.drawImage(video, 0, 0);
    canvas.hidden = false;
  }
}

function RecordingVideo({ segment, cameraName, seekSec, isDriver, playback }: RecordingVideoProps) {
  const {
    speed,
    streamToken,
    seekNonce,
    isPlaying,
    scrubbing,
    onTimeUpdate,
    onDuration,
    onSegmentEnded,
    onFailure,
  } = playback;
  const videoRef = useRef<HTMLVideoElement>(null);
  const [autoplayMuted, setAutoplayMuted] = useState(false);
  const muted = autoplayMuted || playback.audibleCamera !== segment.camera_id;
  const seekSecRef = useRef(seekSec);
  seekSecRef.current = seekSec;

  // Pin the current MP4 response across token renewals and progress polls.
  const latest = useRef({ streamToken, segment, playback });
  latest.current = { streamToken, segment, playback };
  const [reloadSize, setReloadSize] = useState(0);
  const hasToken = Boolean(streamToken);
  const { id } = segment;
  const [nativeId, setNativeId] = useState<string | null>(null);
  const mseCtor = nativeId === id ? null : getMseConstructor();
  const waitingForMedia = segment.status === 'recording' && !segment.duration_ms && !mseCtor;
  const file = useMemo(() => {
    if (waitingForMedia) return;
    const { streamToken, segment } = latest.current;
    const url = buildRecordingStreamUrl(id, hasToken ? streamToken : '');
    const version = (reloadSize || segment.status === 'recording') && segment.size_bytes;
    const separator = hasToken ? '&' : '?';
    const src = version ? `${url}${separator}size=${version}` : url;
    return { src, segment };
  }, [id, hasToken, waitingForMedia, reloadSize]);
  const src = file?.src;
  const grew = file?.segment.status === 'recording' && segment.size_bytes > file.segment.size_bytes;
  const shouldPlay = isPlaying && !scrubbing;
  const [waitingAt, setWaitingAt] = useState<{ id: string; ms: number } | null>(null);
  const [peerSeekNonce, setPeerSeekNonce] = useState(0);
  const heldFrame = useRef<HTMLCanvasElement>(null);
  const dispose = useRef<(() => void) | null>(null);
  const releaseFrame = useCallback(() => {
    const canvas = heldFrame.current;
    if (!canvas || canvas.hidden) return;
    canvas.hidden = true;
    canvas.width = 0;
  }, []);
  useEffect(releaseFrame, [releaseFrame, seekNonce]);

  useEffect(
    () => () => {
      dispose.current?.();
      dispose.current = null;
    },
    [id, mseCtor],
  );

  useEffect(() => {
    const el = videoRef.current;
    if (!el || !mseCtor) return;
    const target = seekSecRef.current;
    if (dispose.current && isBuffered(el.buffered, target)) {
      el.currentTime = target;
      return;
    }
    dispose.current?.();
    dispose.current = startGrowingPlayback(el, {
      mseCtor,
      id,
      startSec: target,
      getUrl: () => buildRecordingStreamUrl(id, latest.current.streamToken),
      onProgress: (rec) => latest.current.playback.onRecordingProgress(rec),
      onComplete: () => latest.current.playback.onRefresh(),
      onFallback: () => setNativeId(id),
    });
  }, [id, mseCtor, seekNonce, peerSeekNonce]);

  // The decoder can drain before the catalog refresh that lists the next
  // file. Keep the last frame until we know whether to reopen or advance.
  useEffect(() => {
    if (waitingAt?.id !== segment.id) return;
    if (!mseCtor && grew && segment.duration_ms > waitingAt.ms) {
      if (videoRef.current) holdFrame(videoRef.current, heldFrame.current);
      setWaitingAt(null);
      setReloadSize(segment.size_bytes);
    } else if (segment.status !== 'recording') {
      setWaitingAt(null);
      onSegmentEnded(segment);
    }
  }, [waitingAt, grew, segment, onSegmentEnded, mseCtor]);

  useEffect(() => {
    const el = videoRef.current;
    if (el) el.playbackRate = speed;
  }, [speed, src]);

  useEffect(() => {
    const el = videoRef.current;
    if (!el || !file || mseCtor) return;
    setWaitingAt(null);
    const { segment } = latest.current;
    if (
      file.segment.status === 'recording' &&
      segment.size_bytes > file.segment.size_bytes &&
      seekSecRef.current >= el.duration
    ) {
      setReloadSize(segment.size_bytes);
      return;
    }
    el.currentTime = seekSecRef.current;
  }, [seekNonce, file, mseCtor]);

  useEffect(() => {
    const el = videoRef.current;
    if (!el || !src) return;
    if (shouldPlay) {
      playVideo(el).catch((err: Error) => {
        if (err.name === 'AbortError' || el !== videoRef.current) return;
        if (mseCtor) setNativeId(id);
        else onFailure(id);
      });
    } else {
      el.pause();
    }
  }, [shouldPlay, src, id, onFailure, mseCtor, seekNonce]);

  // A slow peer can fall behind while it buffers. Never re-seek the clock
  // source on its own timeupdate, or turn normal event jitter into seeks.
  const alignPeer = useCallback(() => {
    const el = videoRef.current;
    if (!el || isDriver || scrubbing || el.seeking || el.readyState < 2 || el.ended) return;
    const tolerance = shouldPlay ? Math.max(0.5, speed * 0.5) : 0.05;
    if (Math.abs(el.currentTime - seekSec) <= tolerance) return;
    if (!mseCtor || isBuffered(el.buffered, seekSec)) {
      el.currentTime = seekSec;
      return;
    }
    const ranges = el.buffered;
    const behindBuffer = ranges.length > 0 && seekSec < ranges.start(0);
    const farAhead = ranges.length > 0 && seekSec > ranges.end(ranges.length - 1) + 15;
    if (behindBuffer || farAhead) {
      setPeerSeekNonce((n) => n + 1);
    }
  }, [isDriver, mseCtor, seekSec, scrubbing, shouldPlay, speed]);
  useEffect(alignPeer, [alignPeer]);

  return (
    <RecordingVideoControls
      videoRef={videoRef}
      cameraName={cameraName}
      hasAudio={Boolean(segment.audio_codec)}
      muted={muted}
      onToggleMute={() => {
        setAutoplayMuted(false);
        playback.onAudioChange(muted ? segment.camera_id : null);
      }}
      isPlaying={isPlaying}
      onTogglePlaying={playback.onTogglePlaying}
    >
      <Box
        component="video"
        key={id}
        ref={videoRef}
        playsInline
        disableRemotePlayback
        muted={muted}
        onVolumeChange={({ currentTarget }) => {
          if (currentTarget.muted && !muted) setAutoplayMuted(true);
        }}
        src={mseCtor ? undefined : src}
        onLoadedMetadata={({ currentTarget: el }) => {
          el.playbackRate = speed;
          if (file && !mseCtor) onDuration(file.segment, el.duration);
          if (seekSecRef.current > 0) el.currentTime = seekSecRef.current;
        }}
        onDurationChange={({ currentTarget }) => {
          // MSE learns the actual end of a short file at endOfStream.
          if (mseCtor && segment.status === 'completed')
            onDuration(segment, currentTarget.duration);
        }}
        onLoadedData={releaseFrame}
        onTimeUpdate={(event) => onTimeUpdate(segment, event.currentTarget)}
        onWaiting={() => playback.onBuffering(segment, true)}
        onPlaying={() => {
          alignPeer();
          playback.onBuffering(segment, false);
        }}
        onEnded={({ currentTarget: el }) => {
          if (mseCtor && playback.autoAdvance) holdFrame(el, heldFrame.current);
          if (
            segment.status === 'recording' ||
            (!mseCtor && grew && el.duration * 1000 < segment.duration_ms)
          ) {
            playback.onBuffering(segment, true);
            setWaitingAt({ id, ms: el.duration * 1000 });
            if (!mseCtor && !grew) playback.onRefresh();
            return;
          }
          onSegmentEnded(segment);
        }}
        onError={() => (mseCtor ? setNativeId(id) : onFailure(id))}
        sx={{ width: '100%', height: '100%', objectFit: 'contain', display: 'block' }}
      />
      <canvas
        ref={heldFrame}
        aria-hidden
        hidden
        style={{
          position: 'absolute',
          inset: 0,
          width: '100%',
          height: '100%',
          objectFit: 'contain',
          pointerEvents: 'none',
        }}
      />
    </RecordingVideoControls>
  );
}

export function RecordingSyncPlayer(playback: RecordingSyncPlayerProps) {
  const {
    slots,
    driver,
    playheadMs,
    isPlaying,
    canToggle,
    onTogglePlaying,
    speed,
    autoAdvance,
    onSpeedChange,
    onAutoAdvanceChange,
    streamToken,
    onRetry,
  } = playback;
  const { t } = useI18n();
  const multiMode = slots.length > 1;
  const playLabel = t(isPlaying ? 'recordings.pausePlayback' : 'recordings.resumePlayback');

  return (
    <Stack spacing={1.25}>
      <Box
        data-testid="recording-sync-grid"
        data-count={slots.length}
        sx={{
          display: 'grid',
          columnGap: 1.5,
          rowGap: 1,
          gridTemplateColumns: multiMode ? { xs: '1fr', md: 'repeat(2, minmax(0, 1fr))' } : '1fr',
        }}
      >
        {slots.map((slot, idx) => (
          <Box
            key={slot.cameraId}
            data-testid={`sync-player-tile-${slot.cameraId}`}
            sx={{
              display: 'grid',
              gridRow: 'span 2',
              gridTemplateRows: 'subgrid',
              minWidth: 0,
              rowGap: 1,
            }}
          >
            <RecordingTileHeader
              slot={slot}
              number={multiMode ? idx + 1 : undefined}
              streamToken={streamToken}
            />
            <Box
              data-testid={`recording-stage-${slot.cameraId}`}
              sx={{
                position: 'relative',
                width: '100%',
                maxHeight: multiMode ? { xs: 220, md: 320 } : { xs: 280, sm: 400, md: 520 },
                aspectRatio: '16 / 9',
                bgcolor: '#070a0f',
                borderRadius: 1.5,
                overflow: 'hidden',
                border: 1,
                borderColor: 'divider',
              }}
            >
              {slot.segment && !slot.failed ? (
                <RecordingVideo
                  segment={slot.segment}
                  cameraName={slot.cameraName}
                  seekSec={slot.seekSec}
                  isDriver={driver === slot}
                  playback={playback}
                />
              ) : (
                <Stack
                  alignItems="center"
                  justifyContent="center"
                  spacing={1}
                  sx={{ width: '100%', height: '100%', px: 2, textAlign: 'center' }}
                >
                  <Typography variant="body2" sx={{ color: '#94a3b8' }}>
                    {slot.failed
                      ? t('recordings.playbackFailed')
                      : t('recordings.noRecordingAt', { time: formatClock(playheadMs) })}
                  </Typography>
                  {slot.failed && (
                    <Button onClick={() => slot.segment && onRetry(slot.segment.id)} size="small">
                      {t('recordings.retryPlayback')}
                    </Button>
                  )}
                </Stack>
              )}
            </Box>
          </Box>
        ))}
      </Box>

      <Stack
        direction="row"
        alignItems="center"
        justifyContent="space-between"
        flexWrap="wrap"
        useFlexGap
        spacing={1}
      >
        <Stack direction="row" alignItems="center" spacing={1}>
          <Tooltip title={canToggle ? playLabel : ''}>
            <IconButton
              size="small"
              color="primary"
              disabled={!canToggle}
              aria-label={playLabel}
              onClick={onTogglePlaying}
              sx={{ width: 36, height: 36, bgcolor: 'action.selected' }}
            >
              {isPlaying ? <PauseIcon /> : <PlayArrowIcon />}
            </IconButton>
          </Tooltip>
          <MonoBadge value={formatClock(playheadMs)} noWrap />
        </Stack>
        <ToggleButtonGroup
          size="small"
          exclusive
          value={speed}
          aria-label={t('recordings.speedLabel')}
          onChange={(_, next: number | null) => {
            if (next) onSpeedChange(next);
          }}
          sx={{
            maxWidth: '100%',
            ml: 'auto',
            order: { xs: 1, sm: 0 },
            flex: { xs: '1 1 100%', sm: '0 0 auto' },
            '& .MuiToggleButton-root': {
              px: { xs: 0.65, sm: 1.05 },
              py: { xs: 0.5, sm: 0.35 },
              minHeight: { xs: 36, sm: 30 },
              minWidth: 0,
              flex: { xs: 1, sm: '0 0 auto' },
              fontSize: { xs: '0.72rem', sm: '0.78rem' },
              fontFamily: MONO_FONT_FAMILY,
            },
          }}
        >
          {PLAYBACK_SPEEDS.map((rate) => (
            <ToggleButton key={rate} value={rate}>
              {`${rate}×`}
            </ToggleButton>
          ))}
        </ToggleButtonGroup>

        <FormControlLabel
          control={
            <Switch
              size="small"
              checked={autoAdvance}
              onChange={(_, checked) => onAutoAdvanceChange(checked)}
            />
          }
          label={<Typography variant="caption">{t('recordings.autoAdvance')}</Typography>}
          sx={{ mr: 0 }}
        />
      </Stack>
    </Stack>
  );
}
