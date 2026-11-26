import { isTauri } from '@tauri-apps/api/core';

/** macOS（含 iPadOS 的桌面 UA）：主修饰键为 ⌘。 */
export function isMac(): boolean {
  const nav = navigator as Navigator & {
    userAgentData?: { platform?: string };
  };
  const platform = nav.userAgentData?.platform ?? nav.userAgent;
  return /mac/i.test(platform);
}

/** 运行在 Tauri 桌面壳中。 */
export function isDesktop(): boolean {
  return isTauri();
}
