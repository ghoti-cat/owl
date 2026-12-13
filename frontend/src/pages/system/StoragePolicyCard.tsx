import { useEffect, useState, type FormEvent } from 'react';
import Alert from '@mui/material/Alert';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Slider from '@mui/material/Slider';
import Stack from '@mui/material/Stack';
import TextField from '@mui/material/TextField';
import Typography from '@mui/material/Typography';
import SaveOutlinedIcon from '@mui/icons-material/SaveOutlined';
import TuneOutlinedIcon from '@mui/icons-material/TuneOutlined';
import { api } from '../../api/client';
import type { SystemPolicySettings } from '../../api/types';
import { SectionCard } from '../../components/common/SectionCard';
import { useI18n } from '../../i18n/context';
import { bytesToGibString, errorMessage, gibStringToBytes } from '../../utils/format';

interface StoragePolicyCardProps {
  settings: SystemPolicySettings;
  onSaved: (updated: SystemPolicySettings) => void;
  onError: (msg: string) => void;
}

export function StoragePolicyCard({ settings, onSaved, onError }: StoragePolicyCardProps) {
  const { t } = useI18n();
  const [minFreeGib, setMinFreeGib] = useState(() => bytesToGibString(settings.min_free_bytes));
  const [minFreePercent, setMinFreePercent] = useState(() => String(settings.min_free_percent));
  const [maxStorageGib, setMaxStorageGib] = useState(() =>
    bytesToGibString(settings.max_storage_bytes),
  );
  const [retentionDays, setRetentionDays] = useState(() => String(settings.default_retention_days));
  const [snapshotInterval, setSnapshotInterval] = useState(() =>
    String(settings.event_snapshot_min_interval_sec),
  );
  const [saving, setSaving] = useState(false);

  const settingsKey = [
    settings.min_free_bytes,
    settings.min_free_percent,
    settings.max_storage_bytes,
    settings.default_retention_days,
    settings.event_snapshot_min_interval_sec,
  ].join(':');

  useEffect(() => {
    setMinFreeGib(bytesToGibString(settings.min_free_bytes));
    setMinFreePercent(String(settings.min_free_percent));
    setMaxStorageGib(bytesToGibString(settings.max_storage_bytes));
    setRetentionDays(String(settings.default_retention_days));
    setSnapshotInterval(String(settings.event_snapshot_min_interval_sec));
  }, [settingsKey, settings]);

  const parsedFreePct = Number.parseFloat(minFreePercent);
  const sliderFreePct = Number.isFinite(parsedFreePct)
    ? Math.min(95, Math.max(0, parsedFreePct))
    : 0;

  const handleSubmit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    setSaving(true);
    try {
      const parsedPct = Number.parseFloat(minFreePercent);
      const parsedRetention = Number.parseInt(retentionDays, 10);
      const parsedInterval = Number.parseInt(snapshotInterval, 10);
      const updated = await api.updateSystemSettings({
        min_free_bytes: gibStringToBytes(minFreeGib),
        min_free_percent: Number.isFinite(parsedPct) ? Math.min(95, Math.max(0, parsedPct)) : 0,
        max_storage_bytes: gibStringToBytes(maxStorageGib),
        default_retention_days: Number.isFinite(parsedRetention) ? Math.max(1, parsedRetention) : 1,
        event_snapshot_min_interval_sec: Number.isFinite(parsedInterval)
          ? Math.max(0, parsedInterval)
          : 0,
      });
      onSaved(updated);
    } catch (err: unknown) {
      onError(errorMessage(err));
    } finally {
      setSaving(false);
    }
  };

  return (
    <form onSubmit={(e) => void handleSubmit(e)}>
      <SectionCard
        testId="storage-policy-card"
        icon={<TuneOutlinedIcon fontSize="small" color="primary" />}
        title={t('storage.policyTitle')}
        actions={
          <Button
            type="submit"
            size="small"
            variant="contained"
            startIcon={<SaveOutlinedIcon />}
            loading={saving}
            loadingPosition="start"
          >
            {t('storage.savePolicy')}
          </Button>
        }
      >
        <Stack spacing={2}>
          <Box
            sx={{
              display: 'grid',
              gap: 2,
              gridTemplateColumns: {
                xs: '1fr',
                sm: 'repeat(2, minmax(0, 1fr))',
                lg: 'repeat(3, minmax(0, 1fr))',
              },
              alignItems: 'start',
            }}
          >
            <TextField
              size="small"
              type="number"
              label={t('storage.minFreeGib')}
              value={minFreeGib}
              onChange={(e) => setMinFreeGib(e.target.value)}
              slotProps={{ htmlInput: { min: 0, step: 0.5 } }}
              fullWidth
            />
            <Stack spacing={0.5}>
              <TextField
                size="small"
                type="number"
                label={t('storage.minFreePercent')}
                value={minFreePercent}
                onChange={(e) => setMinFreePercent(e.target.value)}
                slotProps={{ htmlInput: { min: 0, max: 95, step: 1 } }}
                fullWidth
              />
              <Slider
                size="small"
                aria-label={t('storage.minFreePercentSliderAria')}
                min={0}
                max={95}
                step={1}
                value={sliderFreePct}
                onChange={(_, val) => {
                  const num = Array.isArray(val) ? (val[0] ?? 0) : val;
                  setMinFreePercent(String(num));
                }}
                sx={{ mx: 0.5 }}
              />
            </Stack>
            <TextField
              size="small"
              type="number"
              label={t('storage.maxStorageGib')}
              value={maxStorageGib}
              onChange={(e) => setMaxStorageGib(e.target.value)}
              slotProps={{ htmlInput: { min: 0, step: 1 } }}
              fullWidth
            />
            <TextField
              size="small"
              type="number"
              label={t('storage.defaultRetentionDays')}
              value={retentionDays}
              onChange={(e) => setRetentionDays(e.target.value)}
              slotProps={{ htmlInput: { min: 1, step: 1 } }}
              fullWidth
            />
            <TextField
              size="small"
              type="number"
              label={t('storage.eventSnapshotInterval')}
              value={snapshotInterval}
              onChange={(e) => setSnapshotInterval(e.target.value)}
              slotProps={{ htmlInput: { min: 0, step: 1 } }}
              fullWidth
            />
          </Box>

          <Typography variant="caption" color="text.secondary">
            {t('storage.minFreeHelper')}
          </Typography>

          <Alert severity="info" variant="outlined">
            <Typography variant="caption">{t('storage.policyNote')}</Typography>
          </Alert>
        </Stack>
      </SectionCard>
    </form>
  );
}
