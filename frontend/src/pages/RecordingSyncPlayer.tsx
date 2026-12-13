import { useEffect, useMemo, useRef } from 'react';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Chip from '@mui/material/Chip';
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

const PLAYBACK_SPEEDS = [0.5, 1, 1.5, 2, 4, 8] as const;

export interface SyncCameraSlot {
  cameraId: string;
  cameraName: string;
  segment: RecordingSegment | null;
  seekSec: number;
}

interface RecordingSyncPlayerProps {
  slots: SyncCameraSlot[];
  playheadMs: number | null;
  seekNonce: number;
  isPlaying: boolean;
  speed: number;
  autoAdvance: boolean;
  streamToken: string;
  scrubbing: boolean;
  onTogglePlaying: () => void;
  onSpeedChange: (speed: number) => void;
  onAutoAdvanceChange: (enabled: boolean) => void;
  onAdvancePlayhead: (tsMs: number) => void;
  onSegmentEnded: (segment: RecordingSegment) => void;
}

function SyncVideoTile({
  slot,
  slotIndex,
  multiMode,
  playheadMs,
  seekNonce,
  isPlaying,
  speed,
  streamToken,
  isPrimaryDriver,
  scrubbing,
  onAdvancePlayhead,
  onSegmentEnded,
}: {
  slot: SyncCameraSlot;
  slotIndex: number;
  multiMode: boolean;
  playheadMs: number | null;
  seekNonce: number;
  isPlaying: boolean;
  speed: number;
  streamToken: string;
  isPrimaryDriver: boolean;
  scrubbing: boolean;
  onAdvancePlayhead: (tsMs: number) => void;
  onSegmentEnded: (segment: RecordingSegment) => void;
}) {
  const { t } = useI18n();
  const videoRef = useRef<HTMLVideoElement | null>(null);
  const tokenRef = useRef(streamToken);
  tokenRef.current = streamToken;

  const segId = slot.segment?.id ?? '';
  const hasToken = Boolean(streamToken);
  const seekSecRef = useRef(slot.seekSec);
  seekSecRef.current = slot.seekSec;

  const videoSrc = useMemo(() => {
    if (!segId) return '';
    return buildRecordingStreamUrl(segId, hasToken ? tokenRef.current : '');
  }, [segId, hasToken]);

  useEffect(() => {
    const el = videoRef.current;
    if (!el) return;
    el.playbackRate = speed;
  }, [speed, segId]);

  useEffect(() => {
    const el = videoRef.current;
    if (!el || !segId) return;
    try {
      el.currentTime = seekSecRef.current;
    } catch {
      // Video metadata not yet loaded; applied in onLoadedMetadata
    }
  }, [seekNonce, segId]);

  useEffect(() => {
    const el = videoRef.current;
    if (!el || !segId) return;
    if (isPlaying) {
      const result: unknown = el.play?.();
      if (result instanceof Promise) {
        result.catch(() => undefined);
      }
    } else {
      el.pause?.();
    }
  }, [isPlaying, segId]);

  const timeLabel =
    playheadMs !== null && Number.isFinite(playheadMs) ? formatClock(playheadMs) : '—';

  return (
    <Box
      data-testid={`sync-player-tile-${slot.cameraId}`}
      sx={{
        position: 'relative',
        width: '100%',
        maxHeight: multiMode ? { xs: 220, md: 320 } : { xs: 280, sm: 400, md: 520 },
        aspectRatio: '16 / 9',
        bgcolor: '#050b0a',
        borderRadius: 1.5,
        overflow: 'hidden',
        border: 1,
        borderColor: 'divider',
      }}
    >
      {multiMode && (
        <Stack
          direction="row"
          spacing={0.75}
          alignItems="center"
          sx={{
            position: 'absolute',
            top: 8,
            left: 8,
            right: 8,
            zIndex: 2,
            justifyContent: 'space-between',
            pointerEvents: 'none',
          }}
        >
          <Stack direction="row" spacing={0.5} alignItems="center">
            <Box
              sx={{
                px: 0.6,
                py: 0.1,
                borderRadius: 0.75,
                bgcolor: '#00b894',
                color: '#041714',
                fontFamily: MONO_FONT_FAMILY,
                fontSize: '0.68rem',
                fontWeight: 800,
                lineHeight: 1.35,
              }}
            >
              {`#${slotIndex + 1}`}
            </Box>
            <Chip
              size="small"
              label={slot.cameraName}
              sx={{
                height: 22,
                fontWeight: 700,
                fontSize: '0.7rem',
                bgcolor: 'rgba(10, 18, 17, 0.78)',
                color: '#e2f1ee',
              }}
            />
          </Stack>
          {slot.segment && (
            <Tooltip title={t('recordings.downloadMp4')}>
              <IconButton
                size="small"
                component="a"
                href={buildRecordingStreamUrl(slot.segment.id, streamToken, true)}
                download
                aria-label={`${t('recordings.downloadMp4')} ${slot.cameraName}`}
                sx={{
                  pointerEvents: 'auto',
                  bgcolor: 'rgba(10, 18, 17, 0.72)',
                  color: '#e2f1ee',
                  '&:hover': { bgcolor: 'rgba(0, 184, 148, 0.45)' },
                }}
              >
                <DownloadIcon fontSize="small" />
              </IconButton>
            </Tooltip>
          )}
        </Stack>
      )}

      {slot.segment ? (
        <Box
          component="video"
          key={slot.segment.id}
          ref={videoRef}
          controls
          playsInline
          disableRemotePlayback={multiMode}
          autoPlay={isPlaying}
          muted={multiMode}
          src={videoSrc}
          onLoadedMetadata={() => {
            const el = videoRef.current;
            if (!el) return;
            el.playbackRate = speed;
            if (seekSecRef.current > 0) {
              el.currentTime = seekSecRef.current;
            }
          }}
          onTimeUpdate={() => {
            const el = videoRef.current;
            if (!el || !isPrimaryDriver || scrubbing || !slot.segment) return;
            const segStart = Date.parse(slot.segment.started_at);
            if (!Number.isNaN(segStart)) {
              onAdvancePlayhead(segStart + Math.floor(el.currentTime * 1000));
            }
          }}
          onEnded={() => {
            if (slot.segment) {
              onSegmentEnded(slot.segment);
            }
          }}
          sx={{ width: '100%', height: '100%', objectFit: 'contain', display: 'block' }}
        />
      ) : (
        <Stack
          alignItems="center"
          justifyContent="center"
          sx={{ width: '100%', height: '100%', px: 2, textAlign: 'center' }}
        >
          <Typography variant="body2" sx={{ color: '#94a3b8' }}>
            {t('recordings.noRecordingAt', { time: timeLabel })}
          </Typography>
        </Stack>
      )}
    </Box>
  );
}

export function RecordingSyncPlayer({
  slots,
  playheadMs,
  seekNonce,
  isPlaying,
  speed,
  autoAdvance,
  streamToken,
  scrubbing,
  onTogglePlaying,
  onSpeedChange,
  onAutoAdvanceChange,
  onAdvancePlayhead,
  onSegmentEnded,
}: RecordingSyncPlayerProps) {
  const { locale, t } = useI18n();
  const multiMode = slots.length > 1;
  const primarySlot = slots.find((s) => s.segment !== null) ?? slots[0] ?? null;
  const singleSegment = !multiMode ? (slots[0]?.segment ?? null) : null;

  return (
    <Stack spacing={1.25}>
      <Box
        data-testid="recording-sync-grid"
        data-count={slots.length}
        sx={{
          display: 'grid',
          gap: { xs: 1, sm: 1.5 },
          gridTemplateColumns: multiMode ? { xs: '1fr', md: 'repeat(2, minmax(0, 1fr))' } : '1fr',
        }}
      >
        {slots.map((slot, idx) => (
          <SyncVideoTile
            key={slot.cameraId}
            slot={slot}
            slotIndex={idx}
            multiMode={multiMode}
            playheadMs={playheadMs}
            seekNonce={seekNonce}
            isPlaying={isPlaying}
            speed={speed}
            streamToken={streamToken}
            isPrimaryDriver={primarySlot?.cameraId === slot.cameraId}
            scrubbing={scrubbing}
            onAdvancePlayhead={onAdvancePlayhead}
            onSegmentEnded={onSegmentEnded}
          />
        ))}
      </Box>

      <Stack
        direction={{ xs: 'column', md: 'row' }}
        justifyContent="space-between"
        alignItems={{ xs: 'stretch', md: 'center' }}
        spacing={1.25}
      >
        <Stack direction="row" spacing={1} alignItems="center" flexWrap="wrap" useFlexGap>
          <Button
            size="small"
            variant="contained"
            startIcon={
              isPlaying ? <PauseIcon fontSize="small" /> : <PlayArrowIcon fontSize="small" />
            }
            onClick={onTogglePlaying}
            sx={{ minHeight: { xs: 36, sm: 32 } }}
          >
            {isPlaying ? t('recordings.pauseAll') : t('recordings.playAll')}
          </Button>

          {playheadMs !== null && Number.isFinite(playheadMs) && (
            <MonoBadge value={formatClock(playheadMs)} tone="primary" />
          )}

          {singleSegment && (
            <>
              <Typography variant="subtitle2" sx={{ fontSize: { xs: '0.8rem', sm: '0.875rem' } }}>
                {formatDateTime(singleSegment.started_at, locale)}
              </Typography>
              <MonoBadge value={formatDurationMs(singleSegment.duration_ms)} />
              <MonoBadge value={formatBytes(singleSegment.size_bytes)} />
              <BackedUpChip count={singleSegment.backed_up_count} />
            </>
          )}
        </Stack>

        <Stack
          direction="row"
          spacing={1}
          alignItems="center"
          justifyContent={{ xs: 'space-between', md: 'flex-end' }}
          flexWrap="wrap"
          useFlexGap
          sx={{ minWidth: 0 }}
        >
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

          {singleSegment && (
            <Button
              size="small"
              variant="outlined"
              component="a"
              href={buildRecordingStreamUrl(singleSegment.id, streamToken, true)}
              download
              startIcon={<DownloadIcon fontSize="small" />}
              sx={{ minHeight: { xs: 36, sm: 32 } }}
            >
              {t('recordings.downloadMp4')}
            </Button>
          )}
        </Stack>
      </Stack>
    </Stack>
  );
}
