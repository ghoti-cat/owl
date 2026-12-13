import { createContext, useContext } from 'react';
import type { AlertColor } from '@mui/material/Alert';

export interface NotifyApi {
  show: (message: string, severity?: AlertColor) => void;
  success: (message: string) => void;
  error: (message: string) => void;
}

const NOOP_NOTIFY: NotifyApi = {
  show: () => undefined,
  success: () => undefined,
  error: () => undefined,
};

export const NotifyContext = createContext<NotifyApi>(NOOP_NOTIFY);

export function useNotify(): NotifyApi {
  return useContext(NotifyContext);
}
