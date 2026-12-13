import { getElectronDesktopBridge, isElectronDesktop } from './desktop';

/**
 * macOS（含 iPadOS 的桌面 UA）：主修饰键为 ⌘。
 * 在 Electron 桌面端优先使用主进程注入的 `window.elloDesktop.platform`（`darwin` / `win32` / `linux`），
 * 避免依赖容易被覆盖的浏览器 UA 字符串。
 */
export function isMac(): boolean {
  const desktop = getElectronDesktopBridge();
  if (desktop?.platform) {
    return desktop.platform === 'darwin';
  }
  const nav = navigator as Navigator & {
    userAgentData?: { platform?: string };
  };
  const platform = nav.userAgentData?.platform ?? nav.userAgent;
  return /mac/i.test(platform);
}

/** 运行在 Electron 桌面壳中。 */
export function isDesktop(): boolean {
  return isElectronDesktop();
}
