import { useEffect } from 'react';

import { useResolvedTheme } from './use-resolved-theme';

import { isDesktop } from '@/lib/platform';
import { usePrefsStore } from '@/store/prefs';

/** 把主题与根字号写到 `<html>`：`dark` class、`color-scheme` 与 font-size。 */
export function ThemeEffect() {
  const desktop = isDesktop();
  const resolved = useResolvedTheme();
  const fontSize = usePrefsStore((state) => state.fontSize);
  useEffect(() => {
    const root = document.documentElement;
    root.classList.toggle('dark', resolved === 'dark');
    root.style.colorScheme = resolved;
  }, [resolved]);
  useEffect(() => {
    // Web 版不提供字号设置，依赖浏览器缩放。
    document.documentElement.style.fontSize = `${desktop ? fontSize : 14}px`;
  }, [desktop, fontSize]);
  return null;
}
