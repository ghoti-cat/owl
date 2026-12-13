import { useState } from 'react';
import IconButton from '@mui/material/IconButton';
import InputAdornment from '@mui/material/InputAdornment';
import TextField, { type TextFieldProps } from '@mui/material/TextField';
import VisibilityOffOutlinedIcon from '@mui/icons-material/VisibilityOffOutlined';
import VisibilityOutlinedIcon from '@mui/icons-material/VisibilityOutlined';
import { useI18n } from '../../i18n/context';

type SecretTextFieldProps = Omit<TextFieldProps, 'type'> & {
  keepExisting?: boolean;
  keepExistingHelper?: string;
};

export function SecretTextField({
  keepExisting = false,
  keepExistingHelper,
  helperText,
  slotProps,
  ...rest
}: SecretTextFieldProps) {
  const { t } = useI18n();
  const [visible, setVisible] = useState(false);

  const toggleAdornment = (
    <InputAdornment position="end">
      <IconButton
        edge="end"
        size="small"
        onClick={() => setVisible((prev) => !prev)}
        aria-label={visible ? t('auth.hideSecret') : t('auth.showSecret')}
      >
        {visible ? (
          <VisibilityOffOutlinedIcon fontSize="small" />
        ) : (
          <VisibilityOutlinedIcon fontSize="small" />
        )}
      </IconButton>
    </InputAdornment>
  );

  const existingInputSlot =
    slotProps?.input && typeof slotProps.input === 'object' ? slotProps.input : undefined;

  return (
    <TextField
      {...rest}
      type={visible ? 'text' : 'password'}
      helperText={keepExisting && keepExistingHelper ? keepExistingHelper : helperText}
      slotProps={{
        ...slotProps,
        input: {
          ...existingInputSlot,
          endAdornment: toggleAdornment,
        },
      }}
    />
  );
}
