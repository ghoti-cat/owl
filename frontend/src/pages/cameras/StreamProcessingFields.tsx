import Alert from '@mui/material/Alert';
import Box from '@mui/material/Box';
import FormControl from '@mui/material/FormControl';
import FormControlLabel from '@mui/material/FormControlLabel';
import InputLabel from '@mui/material/InputLabel';
import MenuItem from '@mui/material/MenuItem';
import Select from '@mui/material/Select';
import Stack from '@mui/material/Stack';
import Switch from '@mui/material/Switch';
import TextField from '@mui/material/TextField';
import Typography from '@mui/material/Typography';
import type { AudioTranscodeMode, CameraStreamInfo, VideoTranscodeMode } from '../../api/types';
import { MonoBadge } from '../../components/MonoBadge';
import { useI18n } from '../../i18n/context';
import { formatMediaSummary } from '../../utils/format';

type ResolutionPreset = 'original' | '1080p' | '720p' | '360p';

function presetFromWidth(width: number): ResolutionPreset {
  if (width >= 1920) return '1080p';
  if (width >= 1280) return '720p';
  if (width > 0) return '360p';
  return 'original';
}

function widthForPreset(preset: ResolutionPreset): number {
  if (preset === '1080p') return 1920;
  if (preset === '720p') return 1280;
  if (preset === '360p') return 640;
  return 0;
}

function formatVideoSummary(info: CameraStreamInfo): string {
  return formatMediaSummary({
    videoCodec: info.video_codec,
    videoProfile: info.video_profile,
    width: info.width,
    height: info.height,
    fps: info.fps,
    bitrateBps: info.bitrate_bps,
  });
}

function formatAudioSummary(info: CameraStreamInfo, noAudioLabel: string): string {
  if (!info.audio_codec) {
    return noAudioLabel;
  }
  const parts: string[] = [info.audio_codec.toUpperCase()];
  if (info.audio_sample_rate && info.audio_sample_rate > 0) {
    parts.push(`${info.audio_sample_rate} Hz`);
  }
  if (info.audio_channels && info.audio_channels > 0) {
    parts.push(`${info.audio_channels} ch`);
  }
  return parts.join(' · ');
}

interface DetectedStreamInfoBannerProps {
  streamInfo?: CameraStreamInfo;
  subStreamInfo?: CameraStreamInfo;
  videoTranscode: VideoTranscodeMode;
  audioTranscode: AudioTranscodeMode;
}

export function DetectedStreamInfoBanner({
  streamInfo,
  subStreamInfo,
  videoTranscode,
  audioTranscode,
}: DetectedStreamInfoBannerProps) {
  const { t } = useI18n();
  if (!streamInfo && !subStreamInfo) {
    return null;
  }

  const primary = streamInfo ?? subStreamInfo;
  if (!primary) return null;

  const videoText = formatVideoSummary(primary);
  const audioText = formatAudioSummary(primary, t('cameraForm.streamInfoNoAudio'));
  const showAudioTip = Boolean(primary.needs_audio_transcode && audioTranscode === 'copy');
  const showVideoTip = Boolean(primary.needs_video_transcode && videoTranscode === 'copy');

  return (
    <Stack spacing={1.25}>
      <Box
        data-testid="detected-stream-info"
        sx={{
          p: 1.5,
          border: 1,
          borderColor: 'divider',
          borderRadius: 1.5,
          bgcolor: 'action.hover',
        }}
      >
        <Typography variant="caption" color="text.secondary" fontWeight={700} display="block">
          {t('cameraForm.streamInfoTitle')}
        </Typography>
        <Stack direction="row" spacing={1} flexWrap="wrap" useFlexGap sx={{ mt: 0.75 }}>
          {videoText && (
            <MonoBadge prefix={`${t('cameraForm.streamInfoVideo')}:`} value={videoText} />
          )}
          <MonoBadge
            prefix={`${t('cameraForm.streamInfoAudio')}:`}
            value={audioText}
            tone={showAudioTip ? 'warning' : 'neutral'}
          />
        </Stack>
        {streamInfo && subStreamInfo && (
          <Stack direction="row" spacing={1} flexWrap="wrap" useFlexGap sx={{ mt: 0.75 }}>
            <MonoBadge
              prefix={`${t('cameraForm.streamInfoSub')}:`}
              value={formatVideoSummary(subStreamInfo) || '—'}
            />
          </Stack>
        )}
      </Box>

      {showAudioTip && (
        <Alert severity="info">
          {t('cameraForm.audioTranscodeTip', {
            codec: (primary.audio_codec || 'PCM').toUpperCase(),
          })}
        </Alert>
      )}
      {showVideoTip && (
        <Alert severity="info">
          {t('cameraForm.videoTranscodeTip', {
            codec: (primary.video_codec || 'HEVC').toUpperCase(),
          })}
        </Alert>
      )}
    </Stack>
  );
}

interface StreamProcessingSectionProps {
  videoTranscode: VideoTranscodeMode;
  audioTranscode: AudioTranscodeMode;
  targetWidth: number;
  targetBitrateKbps: string;
  nativeEventsEnabled: boolean;
  aiDetectEnabled: boolean;
  backupEnabled: boolean;
  onVideoTranscodeChange: (mode: VideoTranscodeMode) => void;
  onAudioTranscodeChange: (mode: AudioTranscodeMode) => void;
  onTargetWidthChange: (width: number) => void;
  onTargetBitrateChange: (kbps: string) => void;
  onNativeEventsChange: (enabled: boolean) => void;
  onAiDetectChange: (enabled: boolean) => void;
  onBackupEnabledChange: (enabled: boolean) => void;
}

export function StreamProcessingSection({
  videoTranscode,
  audioTranscode,
  targetWidth,
  targetBitrateKbps,
  nativeEventsEnabled,
  aiDetectEnabled,
  backupEnabled,
  onVideoTranscodeChange,
  onAudioTranscodeChange,
  onTargetWidthChange,
  onTargetBitrateChange,
  onNativeEventsChange,
  onAiDetectChange,
  onBackupEnabledChange,
}: StreamProcessingSectionProps) {
  const { t } = useI18n();
  const resolutionPreset = presetFromWidth(targetWidth);

  return (
    <Stack spacing={2} sx={{ p: 2, border: 1, borderColor: 'divider', borderRadius: 1.5 }}>
      <Typography variant="subtitle2">{t('cameraForm.processingTitle')}</Typography>

      <Box
        sx={{
          display: 'grid',
          gap: 2,
          gridTemplateColumns: { xs: '1fr', sm: 'repeat(2, minmax(0, 1fr))' },
        }}
      >
        <FormControl size="small" fullWidth>
          <InputLabel id="cam-video-mode-label">{t('cameraForm.videoModeLabel')}</InputLabel>
          <Select
            labelId="cam-video-mode-label"
            label={t('cameraForm.videoModeLabel')}
            value={videoTranscode}
            onChange={(e) => onVideoTranscodeChange(e.target.value as VideoTranscodeMode)}
          >
            <MenuItem value="copy">{t('cameraForm.videoMode.copy')}</MenuItem>
            <MenuItem value="h264">{t('cameraForm.videoMode.h264')}</MenuItem>
          </Select>
        </FormControl>

        <FormControl size="small" fullWidth>
          <InputLabel id="cam-audio-mode-label">{t('cameraForm.audioModeLabel')}</InputLabel>
          <Select
            labelId="cam-audio-mode-label"
            label={t('cameraForm.audioModeLabel')}
            value={audioTranscode}
            onChange={(e) => onAudioTranscodeChange(e.target.value as AudioTranscodeMode)}
          >
            <MenuItem value="copy">{t('cameraForm.audioMode.copy')}</MenuItem>
            <MenuItem value="aac">{t('cameraForm.audioMode.aac')}</MenuItem>
            <MenuItem value="none">{t('cameraForm.audioMode.none')}</MenuItem>
          </Select>
        </FormControl>
      </Box>

      {videoTranscode === 'h264' && (
        <Box
          sx={{
            display: 'grid',
            gap: 2,
            gridTemplateColumns: { xs: '1fr', sm: 'repeat(2, minmax(0, 1fr))' },
          }}
        >
          <FormControl size="small" fullWidth>
            <InputLabel id="cam-resolution-label">
              {t('cameraForm.resolutionPresetLabel')}
            </InputLabel>
            <Select
              labelId="cam-resolution-label"
              label={t('cameraForm.resolutionPresetLabel')}
              value={resolutionPreset}
              onChange={(e) =>
                onTargetWidthChange(widthForPreset(e.target.value as ResolutionPreset))
              }
            >
              <MenuItem value="original">{t('cameraForm.resolution.original')}</MenuItem>
              <MenuItem value="1080p">{t('cameraForm.resolution.1080p')}</MenuItem>
              <MenuItem value="720p">{t('cameraForm.resolution.720p')}</MenuItem>
              <MenuItem value="360p">{t('cameraForm.resolution.360p')}</MenuItem>
            </Select>
          </FormControl>

          <TextField
            size="small"
            type="number"
            label={t('cameraForm.targetBitrateLabel')}
            value={targetBitrateKbps}
            onChange={(e) => onTargetBitrateChange(e.target.value)}
            slotProps={{ htmlInput: { min: 0, step: 100 } }}
            fullWidth
          />
        </Box>
      )}

      <Box>
        <Typography variant="caption" color="text.secondary" fontWeight={700} display="block">
          {t('cameraForm.featuresTitle')}
        </Typography>
        <Stack direction={{ xs: 'column', sm: 'row' }} spacing={1.5} flexWrap="wrap" useFlexGap>
          <FormControlLabel
            control={
              <Switch
                size="small"
                checked={nativeEventsEnabled}
                onChange={(_, checked) => onNativeEventsChange(checked)}
              />
            }
            label={<Typography variant="body2">{t('cameraForm.nativeEventsLabel')}</Typography>}
          />
          <FormControlLabel
            control={
              <Switch
                size="small"
                checked={aiDetectEnabled}
                onChange={(_, checked) => onAiDetectChange(checked)}
              />
            }
            label={<Typography variant="body2">{t('cameraForm.aiDetectLabel')}</Typography>}
          />
          <FormControlLabel
            control={
              <Switch
                size="small"
                checked={backupEnabled}
                onChange={(_, checked) => onBackupEnabledChange(checked)}
              />
            }
            label={<Typography variant="body2">{t('cameraForm.backupEnabledLabel')}</Typography>}
          />
        </Stack>
      </Box>
    </Stack>
  );
}
