import { useEffect, useState, type FormEvent } from 'react';
import Box from '@mui/material/Box';
import FormControlLabel from '@mui/material/FormControlLabel';
import Switch from '@mui/material/Switch';
import Tab from '@mui/material/Tab';
import Tabs from '@mui/material/Tabs';
import TextField from '@mui/material/TextField';
import Typography from '@mui/material/Typography';
import { api } from '../../api/client';
import type { BackupTarget, BackupTargetType, BackupTargetUpsertRequest } from '../../api/types';
import { FormDialog } from '../../components/common/FormDialog';
import { SecretTextField } from '../../components/common/SecretTextField';
import { useI18n } from '../../i18n/context';
import { errorMessage } from '../../utils/format';

interface BackupTargetDialogProps {
  open: boolean;
  target: BackupTarget | null;
  onClose: () => void;
  onSaved: (target: BackupTarget) => void;
}

interface TargetFormState {
  type: BackupTargetType;
  name: string;
  enabled: boolean;
  endpoint: string;
  prefix: string;
  s3Region: string;
  s3Bucket: string;
  s3AccessKey: string;
  s3SecretKey: string;
  s3UsePathStyle: boolean;
  octopusPool: string;
  octopusApiKey: string;
}

function initialTargetState(target: BackupTarget | null): TargetFormState {
  if (target) {
    return {
      type: target.type,
      name: target.name,
      enabled: target.enabled,
      endpoint: target.endpoint,
      prefix: target.prefix || '',
      s3Region: target.s3_region || '',
      s3Bucket: target.s3_bucket || '',
      s3AccessKey: target.s3_access_key || '',
      s3SecretKey: '',
      s3UsePathStyle: Boolean(target.s3_use_path_style),
      octopusPool: target.octopus_pool || '',
      octopusApiKey: '',
    };
  }
  return {
    type: 's3',
    name: '',
    enabled: true,
    endpoint: '',
    prefix: '',
    s3Region: 'us-east-1',
    s3Bucket: '',
    s3AccessKey: '',
    s3SecretKey: '',
    s3UsePathStyle: true,
    octopusPool: '',
    octopusApiKey: '',
  };
}

function buildTargetFields(
  form: TargetFormState,
  isEdit: boolean,
): Omit<BackupTargetUpsertRequest, 'type'> {
  const payload: Omit<BackupTargetUpsertRequest, 'type'> = {
    name: form.name.trim(),
    enabled: form.enabled,
    endpoint: form.endpoint.trim(),
    prefix: form.prefix.trim(),
  };

  if (form.type === 's3') {
    payload.s3_region = isEdit ? form.s3Region.trim() : form.s3Region.trim() || undefined;
    payload.s3_bucket = form.s3Bucket.trim();
    payload.s3_access_key = form.s3AccessKey.trim() || undefined;
    payload.s3_use_path_style = form.s3UsePathStyle;
    if (form.s3SecretKey || !isEdit) {
      payload.s3_secret_key = form.s3SecretKey || undefined;
    }
  } else {
    payload.octopus_pool = form.octopusPool.trim();
    if (form.octopusApiKey || !isEdit) {
      payload.octopus_api_key = form.octopusApiKey || undefined;
    }
  }

  return payload;
}

export function BackupTargetDialog({ open, target, onClose, onSaved }: BackupTargetDialogProps) {
  const { t } = useI18n();
  const isEdit = Boolean(target);
  const [form, setForm] = useState<TargetFormState>(() => initialTargetState(target));
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const targetId = target?.id ?? null;

  useEffect(() => {
    if (!open) return;
    setForm(initialTargetState(target));
    setError(null);
    // Re-initialize only when the dialog opens or switches to a different target ID.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, targetId]);

  const updateField = <K extends keyof TargetFormState>(field: K, value: TargetFormState[K]) => {
    setForm((prev) => ({ ...prev, [field]: value }));
  };

  const isS3 = form.type === 's3';
  const isFormValid =
    Boolean(form.name.trim()) &&
    Boolean(form.endpoint.trim()) &&
    (isS3 ? Boolean(form.s3Bucket.trim()) : Boolean(form.octopusPool.trim()));

  const handleSubmit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (!isFormValid) return;
    setSubmitting(true);
    setError(null);
    try {
      const fields = buildTargetFields(form, isEdit);
      const saved = target
        ? await api.updateBackupTarget(target.id, fields)
        : await api.createBackupTarget({ ...fields, type: form.type });
      onSaved(saved);
      onClose();
    } catch (err: unknown) {
      setError(errorMessage(err));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <FormDialog
      open={open}
      title={isEdit ? t('backup.form.editTitle') : t('backup.form.createTitle')}
      maxWidth="sm"
      submitting={submitting}
      submitLabel={t('common.save')}
      submitDisabled={!isFormValid}
      error={error}
      onClose={onClose}
      onSubmit={(e) => void handleSubmit(e)}
    >
      <Tabs
        value={form.type}
        onChange={(_, next: BackupTargetType) => {
          if (!isEdit) updateField('type', next);
        }}
        sx={{ borderBottom: 1, borderColor: 'divider' }}
      >
        <Tab value="s3" label={t('backup.typeLabel.s3')} disabled={isEdit && form.type !== 's3'} />
        <Tab
          value="octopus"
          label={t('backup.typeLabel.octopus')}
          disabled={isEdit && form.type !== 'octopus'}
        />
      </Tabs>

      <TextField
        size="small"
        label={t('backup.form.nameLabel')}
        placeholder={t('backup.form.namePlaceholder')}
        value={form.name}
        onChange={(e) => updateField('name', e.target.value)}
        required
        fullWidth
      />

      <TextField
        size="small"
        label={isS3 ? t('backup.form.s3EndpointLabel') : t('backup.form.octopusUrlLabel')}
        placeholder={
          isS3 ? t('backup.form.s3EndpointPlaceholder') : t('backup.form.octopusUrlPlaceholder')
        }
        value={form.endpoint}
        onChange={(e) => updateField('endpoint', e.target.value)}
        required
        fullWidth
      />

      {isS3 ? (
        <Box
          sx={{
            display: 'grid',
            gap: 2,
            gridTemplateColumns: { xs: '1fr', sm: 'repeat(2, minmax(0, 1fr))' },
          }}
        >
          <TextField
            size="small"
            label={t('backup.form.s3BucketLabel')}
            value={form.s3Bucket}
            onChange={(e) => updateField('s3Bucket', e.target.value)}
            required
            fullWidth
          />
          <TextField
            size="small"
            label={t('backup.form.s3RegionLabel')}
            value={form.s3Region}
            onChange={(e) => updateField('s3Region', e.target.value)}
            fullWidth
          />
        </Box>
      ) : (
        <TextField
          size="small"
          label={t('backup.form.octopusPoolLabel')}
          value={form.octopusPool}
          onChange={(e) => updateField('octopusPool', e.target.value)}
          required
          fullWidth
        />
      )}

      <TextField
        size="small"
        label={t('backup.form.prefixLabel')}
        placeholder={t('backup.form.prefixPlaceholder')}
        value={form.prefix}
        onChange={(e) => updateField('prefix', e.target.value)}
        fullWidth
      />

      {isS3 ? (
        <>
          <Box
            sx={{
              display: 'grid',
              gap: 2,
              gridTemplateColumns: { xs: '1fr', sm: 'repeat(2, minmax(0, 1fr))' },
            }}
          >
            <TextField
              size="small"
              label={t('backup.form.s3AccessKeyLabel')}
              value={form.s3AccessKey}
              onChange={(e) => updateField('s3AccessKey', e.target.value)}
              fullWidth
            />
            <SecretTextField
              size="small"
              label={t('backup.form.s3SecretKeyLabel')}
              keepExisting={isEdit && Boolean(target?.has_secret)}
              keepExistingHelper={t('backup.form.secretKeepHelper')}
              value={form.s3SecretKey}
              onChange={(e) => updateField('s3SecretKey', e.target.value)}
              fullWidth
            />
          </Box>
          <FormControlLabel
            control={
              <Switch
                size="small"
                checked={form.s3UsePathStyle}
                onChange={(_, checked) => updateField('s3UsePathStyle', checked)}
              />
            }
            label={<Typography variant="body2">{t('backup.form.s3PathStyleLabel')}</Typography>}
          />
        </>
      ) : (
        <SecretTextField
          size="small"
          label={t('backup.form.octopusApiKeyLabel')}
          keepExisting={isEdit && Boolean(target?.has_secret)}
          keepExistingHelper={t('backup.form.secretKeepHelper')}
          value={form.octopusApiKey}
          onChange={(e) => updateField('octopusApiKey', e.target.value)}
          fullWidth
        />
      )}

      <FormControlLabel
        control={
          <Switch
            size="small"
            checked={form.enabled}
            onChange={(_, checked) => updateField('enabled', checked)}
          />
        }
        label={<Typography variant="body2">{t('backup.form.enabledLabel')}</Typography>}
      />
    </FormDialog>
  );
}
