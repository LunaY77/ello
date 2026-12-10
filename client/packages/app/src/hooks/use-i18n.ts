import { useCallback } from 'react';

import {
  pickText,
  translate,
  type Locale,
  type LocalizedText,
  type MessageKey,
} from '@/lib/i18n';
import { useLocale, usePrefsActions } from '@/store/prefs';

export function useI18n() {
  const locale = useLocale();
  const setLocale = usePrefsActions().setLocale;

  const t = useCallback(
    (key: MessageKey, vars?: Record<string, string | number>) =>
      translate(locale, key, vars),
    [locale],
  );

  const pick = useCallback(
    (value: string | LocalizedText | null | undefined) =>
      pickText(locale, value),
    [locale],
  );

  return { locale, setLocale, t, pick };
}

export type { Locale, LocalizedText, MessageKey };
