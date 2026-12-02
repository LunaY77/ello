import type {
  BrowserAgentCursorEvent,
  BrowserHandoffEvent,
  BrowserTabBounds,
  BrowserTabSnapshot,
  ElloDesktopBridge,
  OpenInOutcome,
  OpenInTarget,
} from './types';

/** 读取当前 Electron Preload 注入的桌面桥接对象；纯 Web 环境返回 null。 */
export function getElectronDesktopBridge(): ElloDesktopBridge | null {
  if (typeof window === 'undefined') return null;
  const candidate = window.elloDesktop as
    Partial<ElloDesktopBridge> | undefined;
  if (!candidate || candidate.isElectron !== true) {
    return null;
  }
  return candidate as ElloDesktopBridge;
}

/** 当前是否运行于 Electron 30+ 桌面壳层中。 */
export function isElectronDesktop(): boolean {
  return getElectronDesktopBridge() !== null;
}

/**
 * 在 Finder / VS Code / Terminal / 自定义应用中打开本地路径（决策 A9）。
 * 纯 Web 模式下优雅降级为复制路径到剪贴板（`Copy Path`），绝不经由 HTTP 暴露远程 RCE。
 */
export async function desktopOpenIn(
  target: OpenInTarget,
  targetPath: string,
  customApp?: string,
): Promise<OpenInOutcome> {
  const trimmed = targetPath.trim();
  if (!trimmed) {
    return { ok: false, error: 'Path must not be empty' };
  }

  const bridge = getElectronDesktopBridge();
  if (bridge) {
    try {
      const result = await bridge.openIn(target, trimmed, customApp);
      return {
        ok: true,
        mode: 'desktop',
        target: result.target,
        path: result.path,
      };
    } catch (err) {
      return {
        ok: false,
        error: err instanceof Error ? err.message : String(err),
      };
    }
  }

  // 纯 Web 降级：复制路径到剪贴板
  try {
    if (
      typeof navigator !== 'undefined' &&
      typeof navigator.clipboard.writeText === 'function'
    ) {
      await navigator.clipboard.writeText(trimmed);
      return { ok: true, mode: 'clipboard', target, path: trimmed };
    }
    return { ok: false, error: 'Clipboard unavailable' };
  } catch (err) {
    return {
      ok: false,
      error: err instanceof Error ? err.message : String(err),
    };
  }
}

/** 仅允许打开 `http:` 与 `https:` 外部链接；桌面端走 Electron shell，Web 端走新标签页。 */
export async function desktopOpenExternalUrl(
  rawUrl: string,
): Promise<'desktop' | 'window' | 'rejected'> {
  const trimmed = rawUrl.trim();
  if (!/^https?:\/\//i.test(trimmed)) {
    return 'rejected';
  }
  const bridge = getElectronDesktopBridge();
  if (bridge) {
    try {
      await bridge.openExternalUrl(trimmed);
      return 'desktop';
    } catch {
      return 'rejected';
    }
  }
  if (typeof window !== 'undefined') {
    window.open(trimmed, '_blank', 'noopener,noreferrer');
    return 'window';
  }
  return 'rejected';
}

/** 设置桌面防休眠开关（Web 模式下返回 false）。 */
export async function desktopSetKeepAwake(enabled: boolean): Promise<boolean> {
  const bridge = getElectronDesktopBridge();
  if (!bridge) return false;
  const res = await bridge.setKeepAwake(enabled);
  return res.enabled;
}

/** 设置桌面长按退出守卫开关（Web 模式下返回 false）。 */
export async function desktopSetQuitHold(enabled: boolean): Promise<boolean> {
  const bridge = getElectronDesktopBridge();
  if (!bridge) return false;
  const res = await bridge.setQuitHold(enabled);
  return res.enabled;
}

/** 创建或同步桌面原生 `WebContentsView` 标签页；纯 Web 环境返回 null。 */
export async function createDesktopBrowserTab(options: {
  browserTabId: string;
  profileId: string;
  url: string;
  bounds?: BrowserTabBounds;
}): Promise<BrowserTabSnapshot | null> {
  const bridge = getElectronDesktopBridge();
  if (!bridge) return null;
  return await bridge.createBrowserTab(options);
}

/** 同步 `ResizeObserver` 测得的 `WebContentsView` 像素边界；纯 Web 环境静默跳过。 */
export async function syncBrowserTabBounds(
  browserTabId: string,
  bounds: BrowserTabBounds,
): Promise<BrowserTabSnapshot | null> {
  const bridge = getElectronDesktopBridge();
  if (!bridge) return null;
  return await bridge.setBrowserTabBounds(browserTabId, bounds);
}

/** 导航原生 `WebContentsView` 标签页。 */
export async function navigateDesktopBrowserTab(
  browserTabId: string,
  url: string,
): Promise<BrowserTabSnapshot | null> {
  const bridge = getElectronDesktopBridge();
  if (!bridge) return null;
  return await bridge.navigateBrowserTab(browserTabId, url);
}

/** 控制原生 `WebContentsView` 历史前进或后退。 */
export async function goDesktopBrowserHistory(
  browserTabId: string,
  direction: 'back' | 'forward',
): Promise<BrowserTabSnapshot | null> {
  const bridge = getElectronDesktopBridge();
  if (!bridge) return null;
  return await bridge.goBrowserHistory(browserTabId, direction);
}

/** 刷新原生 `WebContentsView` 标签页。 */
export async function reloadDesktopBrowserTab(
  browserTabId: string,
): Promise<BrowserTabSnapshot | null> {
  const bridge = getElectronDesktopBridge();
  if (!bridge) return null;
  return await bridge.reloadBrowserTab(browserTabId);
}

/** 切换原生 `WebContentsView` Chrome DevTools。 */
export async function toggleDesktopBrowserDevTools(
  browserTabId: string,
  forceOpen?: boolean,
): Promise<BrowserTabSnapshot | null> {
  const bridge = getElectronDesktopBridge();
  if (!bridge) return null;
  return await bridge.openDevTools(browserTabId, forceOpen);
}

/** 切换原生 `WebContentsView` 隔离 Profile 分区。 */
export async function switchDesktopBrowserProfile(
  browserTabId: string,
  profileId: string,
): Promise<BrowserTabSnapshot | null> {
  const bridge = getElectronDesktopBridge();
  if (!bridge) return null;
  return await bridge.switchProfile(browserTabId, profileId);
}

/** 关闭原生 `WebContentsView` 标签页。 */
export async function closeDesktopBrowserTab(
  browserTabId: string,
): Promise<boolean> {
  const bridge = getElectronDesktopBridge();
  if (!bridge) return false;
  const res = await bridge.closeBrowserTab(browserTabId);
  return res.closed;
}

/** 订阅来自桌面主进程的浏览器实时事件（虚拟光标 / 人工接力 / 标签更新），返回统一清理函数。 */
export function subscribeDesktopBrowserEvents(handlers: {
  onAgentCursor?: (payload: BrowserAgentCursorEvent) => void;
  onHandoffRequired?: (payload: BrowserHandoffEvent) => void;
  onTabUpdated?: (payload: BrowserTabSnapshot) => void;
}): () => void {
  const bridge = getElectronDesktopBridge();
  if (!bridge) {
    return () => undefined;
  }
  const unsubs: (() => void)[] = [];
  if (handlers.onAgentCursor) {
    unsubs.push(bridge.onAgentCursor(handlers.onAgentCursor));
  }
  if (handlers.onHandoffRequired) {
    unsubs.push(bridge.onHandoffRequired(handlers.onHandoffRequired));
  }
  if (handlers.onTabUpdated) {
    unsubs.push(bridge.onTabUpdated(handlers.onTabUpdated));
  }
  return () => {
    for (const unsub of unsubs) {
      unsub();
    }
  };
}
