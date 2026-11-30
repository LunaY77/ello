import { useEffect } from 'react';

import { useResolvedTheme } from './use-resolved-theme';

import { isDesktop } from '@/lib/platform';
import { usePrefsStore } from '@/store/prefs';

/** 把主题、强调色、语言与根字号写到 `<html>`。 */
export function ThemeEffect() {
  const desktop = isDesktop();
  const resolved = useResolvedTheme();
  const accent = usePrefsStore((state) => state.accent);
  const locale = usePrefsStore((state) => state.locale);
  const fontSize = usePrefsStore((state) => state.fontSize);

  useEffect(() => {
    const root = document.documentElement;
    root.classList.toggle('dark', resolved === 'dark');
    root.style.colorScheme = resolved;
  }, [resolved]);

  useEffect(() => {
    document.documentElement.dataset.accent = accent;
  }, [accent]);

  useEffect(() => {
    document.documentElement.lang = locale;
  }, [locale]);

  useEffect(() => {
    if (desktop) {
      document.documentElement.style.fontSize = `${fontSize}px`;
    } else {
      document.documentElement.style.removeProperty('font-size');
    }
  }, [desktop, fontSize]);

  return null;
}
