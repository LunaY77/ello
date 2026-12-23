import { createContext, useCallback, useContext } from 'react';

import { useI18n } from '@/hooks/use-i18n';
import {
  pickText,
  translate,
  type Locale,
  type LocalizedText,
  type MessageKey,
} from '@/lib/i18n';

/**
 * 可选子树语言覆盖上下文（默认 `null` 时 100% 透传全局 `useI18n()`）：
 * 用于在 Storybook 或隔离预览子树中演示双语文案，避免写入 `localStorage['ello.prefs']` 污染全局偏好。
 */
export const ChromeLocaleContext = createContext<Locale | null>(null);

export function useChromeI18n() {
  const base = useI18n();
  const override = useContext(ChromeLocaleContext);
  const locale = override ?? base.locale;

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

  return { locale, setLocale: base.setLocale, t, pick };
}
