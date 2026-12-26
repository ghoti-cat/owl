import { useState } from 'react';
import Autocomplete from '@mui/material/Autocomplete';
import Box from '@mui/material/Box';
import Checkbox from '@mui/material/Checkbox';
import FormControl from '@mui/material/FormControl';
import FormControlLabel from '@mui/material/FormControlLabel';
import InputLabel from '@mui/material/InputLabel';
import MenuItem from '@mui/material/MenuItem';
import Select from '@mui/material/Select';
import Slider from '@mui/material/Slider';
import Stack from '@mui/material/Stack';
import TextField from '@mui/material/TextField';
import Typography from '@mui/material/Typography';
import type { BackupOverrideMode, BackupTarget, SnapshotOverrideMode } from '../../api/types';
import { useI18n } from '../../i18n/context';
import { AI_QUICK_LABELS } from '../../utils/labels';

function normalizeLabels(items: readonly string[]): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const item of items) {
    for (const part of item.split(/[,，]/)) {
      const clean = part.trim().toLowerCase();
      if (clean && !seen.has(clean)) {
        seen.add(clean);
        out.push(clean);
      }
    }
  }
  return out;
}

interface AiDetectionFiltersBoxProps {
  aiMinConfidence: string;
  aiLabels: string[];
  onAiMinConfidenceChange: (val: string) => void;
  onAiLabelsChange: (val: string[]) => void;
}

export function AiDetectionFiltersBox({
  aiMinConfidence,
  aiLabels,
  onAiMinConfidenceChange,
  onAiLabelsChange,
}: AiDetectionFiltersBoxProps) {
  const { t } = useI18n();
  const [labelInput, setLabelInput] = useState('');

  const parsedConfidence = Number.parseFloat(aiMinConfidence);
  const sliderConfidence =
    Number.isFinite(parsedConfidence) && parsedConfidence >= 0
      ? Math.min(0.99, parsedConfidence)
      : 0;

  const commitPendingInput = (raw: string) => {
    const trimmed = raw.trim();
    if (!trimmed) return;
    onAiLabelsChange(normalizeLabels([...aiLabels, trimmed]));
    setLabelInput('');
  };

  return (
    <Stack
      spacing={1.5}
      sx={{
        p: 1.5,
        border: 1,
        borderColor: 'divider',
        borderRadius: 1.5,
        bgcolor: 'action.hover',
      }}
    >
      <Typography variant="caption" color="text.secondary" fontWeight={700}>
        {t('cameraForm.aiOverridesTitle')}
      </Typography>
      <Box
        sx={{
          display: 'grid',
          gap: 2,
          gridTemplateColumns: { xs: '1fr', sm: '1fr 1.6fr' },
          alignItems: 'start',
        }}
      >
        <Stack spacing={0.5}>
          <TextField
            size="small"
            type="number"
            label={t('cameraForm.aiMinConfidenceLabel')}
            helperText={t('cameraForm.aiMinConfidenceHelper')}
            value={aiMinConfidence}
            onChange={(e) => onAiMinConfidenceChange(e.target.value)}
            slotProps={{ htmlInput: { min: 0, max: 0.99, step: 0.05 } }}
            fullWidth
          />
          <Slider
            size="small"
            aria-label={t('cameraForm.aiMinConfidenceSliderAria')}
            min={0}
            max={0.99}
            step={0.05}
            value={sliderConfidence}
            onChange={(_, val) => {
              const num = Array.isArray(val) ? (val[0] ?? 0) : val;
              onAiMinConfidenceChange(num === 0 ? '0' : num.toFixed(2));
            }}
            sx={{ mx: 0.5 }}
          />
        </Stack>
        <Autocomplete
          multiple
          freeSolo
          size="small"
          options={[...AI_QUICK_LABELS]}
          value={aiLabels}
          inputValue={labelInput}
          onChange={(_, next) => {
            onAiLabelsChange(normalizeLabels(next));
          }}
          onInputChange={(_, nextInput, reason) => {
            if (reason === 'input' && /[,，]/.test(nextInput)) {
              const segments = nextInput.split(/[,，]/);
              const trailing = segments.pop() ?? '';
              const committed = normalizeLabels([...aiLabels, ...segments]);
              onAiLabelsChange(committed);
              setLabelInput(trailing.trimStart());
              return;
            }
            setLabelInput(nextInput);
          }}
          onBlur={() => commitPendingInput(labelInput)}
          renderInput={(params) => (
            <TextField
              {...params}
              label={t('cameraForm.aiLabelsLabel')}
              helperText={t('cameraForm.aiLabelsHelper')}
              placeholder={aiLabels.length === 0 ? t('cameraForm.aiLabelsPlaceholder') : ''}
            />
          )}
        />
      </Box>
    </Stack>
  );
}

interface BackupPolicyBoxProps {
  backupMode: BackupOverrideMode;
  backupTargetIds: string[];
  backupTargets: BackupTarget[];
  onBackupModeChange: (mode: BackupOverrideMode) => void;
  onToggleBackupTarget: (targetId: string) => void;
}

export function BackupPolicyBox({
  backupMode,
  backupTargetIds,
  backupTargets,
  onBackupModeChange,
  onToggleBackupTarget,
}: BackupPolicyBoxProps) {
  const { t } = useI18n();

  return (
    <Stack
      spacing={1.25}
      sx={{
        p: 1.5,
        border: 1,
        borderColor: 'divider',
        borderRadius: 1.5,
        bgcolor: 'action.hover',
      }}
    >
      <FormControl size="small" fullWidth>
        <InputLabel id="cam-backup-mode-label">{t('cameraForm.backupModeLabel')}</InputLabel>
        <Select
          labelId="cam-backup-mode-label"
          label={t('cameraForm.backupModeLabel')}
          value={backupMode}
          onChange={(e) => onBackupModeChange(e.target.value as BackupOverrideMode)}
        >
          <MenuItem value="inherit">{t('cameraForm.backupMode.inherit')}</MenuItem>
          <MenuItem value="custom">{t('cameraForm.backupMode.custom')}</MenuItem>
          <MenuItem value="disabled">{t('cameraForm.backupMode.disabled')}</MenuItem>
        </Select>
      </FormControl>

      {backupMode === 'custom' && (
        <Box>
          <Typography variant="caption" color="text.secondary" fontWeight={700} display="block">
            {t('cameraForm.backupTargetsLabel')}
          </Typography>
          {backupTargets.length === 0 ? (
            <Typography variant="caption" color="text.secondary" display="block" sx={{ mt: 0.5 }}>
              {t('cameraForm.backupTargetsEmpty')}
            </Typography>
          ) : (
            <Stack direction="row" spacing={1.5} flexWrap="wrap" useFlexGap sx={{ mt: 0.5 }}>
              {backupTargets.map((target) => (
                <FormControlLabel
                  key={target.id}
                  control={
                    <Checkbox
                      size="small"
                      checked={backupTargetIds.includes(target.id)}
                      onChange={() => onToggleBackupTarget(target.id)}
                    />
                  }
                  label={
                    <Typography variant="body2">
                      {target.name} ({t(`backup.type.${target.type}`)})
                    </Typography>
                  }
                />
              ))}
            </Stack>
          )}
        </Box>
      )}
    </Stack>
  );
}

interface CameraOverridesFieldsProps {
  storagePath: string;
  maxStorageGib: string;
  eventSnapshotMode: SnapshotOverrideMode;
  eventSnapshotIntervalSec: string;
  onStoragePathChange: (val: string) => void;
  onMaxStorageGibChange: (val: string) => void;
  onEventSnapshotModeChange: (mode: SnapshotOverrideMode) => void;
  onEventSnapshotIntervalChange: (val: string) => void;
}

export function CameraOverridesFields({
  storagePath,
  maxStorageGib,
  eventSnapshotMode,
  eventSnapshotIntervalSec,
  onStoragePathChange,
  onMaxStorageGibChange,
  onEventSnapshotModeChange,
  onEventSnapshotIntervalChange,
}: CameraOverridesFieldsProps) {
  const { t } = useI18n();

  return (
    <Stack data-testid="camera-overrides-section" spacing={1.75}>
      <Typography variant="caption" color="text.secondary" fontWeight={700}>
        {t('cameraForm.overridesTitle')}
      </Typography>

      <Box
        sx={{
          display: 'grid',
          gap: 2,
          gridTemplateColumns: { xs: '1fr', sm: '1.6fr 1fr' },
          alignItems: 'start',
        }}
      >
        <TextField
          size="small"
          label={t('cameraForm.storagePathLabel')}
          helperText={t('cameraForm.storagePathHelper')}
          placeholder={t('cameraForm.storagePathPlaceholder')}
          value={storagePath}
          onChange={(e) => onStoragePathChange(e.target.value)}
          fullWidth
        />
        <TextField
          size="small"
          type="number"
          label={t('cameraForm.maxStorageGibLabel')}
          helperText={t('cameraForm.maxStorageGibHelper')}
          value={maxStorageGib}
          onChange={(e) => onMaxStorageGibChange(e.target.value)}
          slotProps={{ htmlInput: { min: 0, step: 1 } }}
          fullWidth
        />
      </Box>

      <Box
        sx={{
          display: 'grid',
          gap: 2,
          gridTemplateColumns: { xs: '1fr', sm: 'repeat(2, minmax(0, 1fr))' },
          alignItems: 'start',
        }}
      >
        <FormControl size="small" fullWidth>
          <InputLabel id="cam-event-snapshot-label">
            {t('cameraForm.eventSnapshotModeLabel')}
          </InputLabel>
          <Select
            labelId="cam-event-snapshot-label"
            label={t('cameraForm.eventSnapshotModeLabel')}
            value={eventSnapshotMode}
            onChange={(e) => onEventSnapshotModeChange(e.target.value as SnapshotOverrideMode)}
          >
            <MenuItem value="inherit">{t('cameraForm.eventSnapshotMode.inherit')}</MenuItem>
            <MenuItem value="on">{t('cameraForm.eventSnapshotMode.on')}</MenuItem>
            <MenuItem value="off">{t('cameraForm.eventSnapshotMode.off')}</MenuItem>
          </Select>
        </FormControl>

        <TextField
          size="small"
          type="number"
          label={t('cameraForm.eventSnapshotIntervalLabel')}
          helperText={t('cameraForm.eventSnapshotIntervalHelper')}
          value={eventSnapshotIntervalSec}
          onChange={(e) => onEventSnapshotIntervalChange(e.target.value)}
          slotProps={{ htmlInput: { min: 0, step: 1 } }}
          fullWidth
        />
      </Box>
    </Stack>
  );
}
