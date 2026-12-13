import { createContext, useContext } from 'react';
import { readLocalStorage } from '../utils/storage';
import { enMessages, type TranslationKey } from './en';
import { zhMessages } from './zh';

export type Locale = 'en' | 'zh';

export const LOCALE_STORAGE_KEY = 'owl.locale';

function detectBrowserLocale(): Locale {
  const nav = typeof navigator !== 'undefined' ? navigator : undefined;
  const candidate = nav?.language || nav?.languages?.[0] || 'en';
  return candidate.toLowerCase().startsWith('zh') ? 'zh' : 'en';
}

export function loadInitialLocale(): Locale {
  const saved = readLocalStorage(LOCALE_STORAGE_KEY);
  if (saved === 'en' || saved === 'zh') {
    return saved;
  }
  return detectBrowserLocale();
}

export function translate(
  locale: Locale,
  key: TranslationKey,
  vars?: Record<string, string | number>,
): string {
  const dict = locale === 'zh' ? zhMessages : enMessages;
  let template: string = dict[key] ?? enMessages[key] ?? key;
  if (!vars) {
    return template;
  }
  for (const [varName, value] of Object.entries(vars)) {
    template = template.replaceAll(`{{${varName}}}`, String(value));
  }
  return template;
}

interface I18nContextValue {
  locale: Locale;
  setLocale: (next: Locale) => void;
  t: (key: TranslationKey, vars?: Record<string, string | number>) => string;
}

export const I18nContext = createContext<I18nContextValue | null>(null);

export function useI18n(): I18nContextValue {
  const ctx = useContext(I18nContext);
  if (!ctx) {
    throw new Error('useI18n must be used within I18nProvider');
  }
  return ctx;
}
