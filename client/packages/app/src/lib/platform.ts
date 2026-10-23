import { isTauri } from '@tauri-apps/api/core';

/** macOS（含 iPadOS 的桌面 UA）：主修饰键为 ⌘。 */
export function isMac(): boolean {
  const platform = (
    navigator as Navigator & { userAgentData?: { platform?: string } }
  ).userAgentData?.platform;
  return /mac/i.test(platform ?? navigator.platform ?? '');
}

/** 运行在 Tauri 桌面壳中。 */
export function isDesktop(): boolean {
  return isTauri();
}
