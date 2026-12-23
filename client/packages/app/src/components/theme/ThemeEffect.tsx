import { useEffect } from 'react';

import { useResolvedTheme } from './use-resolved-theme';

import {
  desktopSetLocale,
  desktopSetThemeSource,
  desktopSetZoomFactor,
} from '@/lib/desktop';
import { isDesktop } from '@/lib/platform';
import {
  useBotFloorPrefs,
  useFontSize,
  useLocale,
  useTheme,
} from '@/store/prefs';

/** 把主题、语言、Bot 底色微光与桌面端真实字号缩放同步到 `<html>` / Electron `nativeTheme` / `webFrame`。 */
export function ThemeEffect() {
  const desktop = isDesktop();
  const theme = useTheme();
  const resolved = useResolvedTheme();
  const locale = useLocale();
  const fontSize = useFontSize();
  const botFloor = useBotFloorPrefs();

  useEffect(() => {
    const root = document.documentElement;
    root.classList.toggle('dark', resolved === 'dark');
    root.style.colorScheme = resolved;
  }, [resolved]);

  useEffect(() => {
    const root = document.documentElement;
    root.setAttribute('data-bot-floor', '');
    root.style.setProperty('--bot-hue', String(botFloor.hue));
    root.style.setProperty(
      '--bot-chroma',
      String(botFloor.enabled ? botFloor.chroma : 0),
    );
  }, [botFloor.chroma, botFloor.enabled, botFloor.hue]);

  useEffect(() => {
    void desktopSetThemeSource(theme);
  }, [theme]);

  useEffect(() => {
    document.documentElement.lang = locale;
    void desktopSetLocale(locale);
  }, [locale]);

  useEffect(() => {
    if (desktop) {
      const appliedZoom = desktopSetZoomFactor(fontSize / 14);
      if (appliedZoom !== null) {
        // Electron 原生 webFrame 缩放已覆盖全部 px/rem 元素，避免再叠乘根字号导致双重放大。
        document.documentElement.style.removeProperty('font-size');
      } else {
        document.documentElement.style.fontSize = `${fontSize}px`;
      }
    } else {
      document.documentElement.style.removeProperty('font-size');
    }
  }, [desktop, fontSize]);

  return null;
}
