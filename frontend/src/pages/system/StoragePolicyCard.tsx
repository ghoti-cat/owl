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

type PolicyField = keyof SystemPolicySettings;

export function StoragePolicyCard({ settings, onSaved, onError }: StoragePolicyCardProps) {
  const { t } = useI18n();
  const [confirmed, setConfirmed] = useState(settings);
  const [draft, setDraft] = useState<Partial<Record<PolicyField, string>>>({});
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    setConfirmed(settings);
  }, [settings]);

  const defaults = {
    min_free_bytes: bytesToGibString(confirmed.min_free_bytes),
    min_free_percent: String(confirmed.min_free_percent),
    max_storage_bytes: bytesToGibString(confirmed.max_storage_bytes),
    default_retention_days: String(confirmed.default_retention_days),
    event_snapshot_min_interval_sec: String(confirmed.event_snapshot_min_interval_sec),
  };
  const values = { ...defaults, ...draft };
  const edited = Object.keys(draft) as PolicyField[];

  const edit = (field: PolicyField, value: string) => {
    setDraft((current) => {
      const next = { ...current, [field]: value };
      if (!saving && value === defaults[field]) delete next[field];
      return next;
    });
  };

  const parsedFreePct = Number.parseFloat(values.min_free_percent);
  const sliderFreePct = Number.isFinite(parsedFreePct)
    ? Math.min(95, Math.max(0, parsedFreePct))
    : 0;

  const handleSubmit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (saving || !edited.length) return;
    setSaving(true);
    try {
      const parsedRetention = Number.parseInt(values.default_retention_days, 10);
      const parsedInterval = Number.parseInt(values.event_snapshot_min_interval_sec, 10);
      const parsed = {
        min_free_bytes: gibStringToBytes(values.min_free_bytes),
        min_free_percent: sliderFreePct,
        max_storage_bytes: gibStringToBytes(values.max_storage_bytes),
        default_retention_days: Number.isFinite(parsedRetention) ? Math.max(1, parsedRetention) : 1,
        event_snapshot_min_interval_sec: Number.isFinite(parsedInterval)
          ? Math.max(0, parsedInterval)
          : 0,
      };
      const patch: Partial<SystemPolicySettings> = {};
      for (const field of edited) patch[field] = parsed[field];
      const updated = await api.updateSystemSettings(patch);
      setConfirmed(updated);
      // Edits made while the request was in flight still need to be saved.
      setDraft((current) => {
        const next = { ...current };
        for (const field of edited) {
          if (current[field] === draft[field]) delete next[field];
        }
        return next;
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
            disabled={!edited.length}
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
              value={values.min_free_bytes}
              onChange={(e) => edit('min_free_bytes', e.target.value)}
              slotProps={{ htmlInput: { min: 0, step: 0.5 } }}
              fullWidth
            />
            <Stack spacing={0.5}>
              <TextField
                size="small"
                type="number"
                label={t('storage.minFreePercent')}
                value={values.min_free_percent}
                onChange={(e) => edit('min_free_percent', e.target.value)}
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
                  edit('min_free_percent', String(num));
                }}
                sx={{ mx: 0.5 }}
              />
            </Stack>
            <TextField
              size="small"
              type="number"
              label={t('storage.maxStorageGib')}
              value={values.max_storage_bytes}
              onChange={(e) => edit('max_storage_bytes', e.target.value)}
              slotProps={{ htmlInput: { min: 0, step: 1 } }}
              fullWidth
            />
            <TextField
              size="small"
              type="number"
              label={t('storage.defaultRetentionDays')}
              value={values.default_retention_days}
              onChange={(e) => edit('default_retention_days', e.target.value)}
              slotProps={{ htmlInput: { min: 1, step: 1 } }}
              fullWidth
            />
            <TextField
              size="small"
              type="number"
              label={t('storage.eventSnapshotInterval')}
              value={values.event_snapshot_min_interval_sec}
              onChange={(e) => edit('event_snapshot_min_interval_sec', e.target.value)}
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
