/**
 * 分屏网页预览标签页关键会话态内存保活池（按 `browserTabId` 索引）：
 * 在切换会话导致外层分屏画布重建/切走时，无损保留子标签列表、当前激活子标签与地址栏历史栈，
 * 切回原会话时立即恢复而不丢失浏览上下文；关闭外层标签或裁剪工作台空间时统一回收主标签及
 * 全部子标签对应的桌面原生 `WebContentsView`。
 */
import { closeDesktopBrowserTab, isElectronDesktop } from '@/lib/desktop';

export interface PersistedBrowserSubTab {
  browser_tab_id: string;
  url: string;
  title: string;
}

export interface BrowserSessionSnapshot {
  subTabs: PersistedBrowserSubTab[];
  activeSubTabId: string;
  history: string[];
  historyIndex: number;
}

const MAX_KEPT_BROWSER_SESSIONS = 32;
const browserSessionSnapshots = new Map<string, BrowserSessionSnapshot>();
const BROWSER_SESSION_CLEANUP_SYMBOL = Symbol.for(
  'ello.workbench.browserSessionCleanup',
);

/** 读取指定 `browserTabId` 保活的会话浏览态；不存在时返回 `undefined`。 */
export function getBrowserSessionSnapshot(
  browserTabId: string,
): BrowserSessionSnapshot | undefined {
  return browserSessionSnapshots.get(browserTabId);
}

/** 写入或刷新指定 `browserTabId` 的浏览会话态（受有界 LRU 上限保护）。 */
export function setBrowserSessionSnapshot(
  browserTabId: string,
  snapshot: BrowserSessionSnapshot,
): void {
  if (!browserTabId) return;
  if (browserSessionSnapshots.has(browserTabId)) {
    browserSessionSnapshots.delete(browserTabId);
  }
  browserSessionSnapshots.set(browserTabId, {
    subTabs: snapshot.subTabs.map((item) => ({ ...item })),
    activeSubTabId: snapshot.activeSubTabId,
    history: [...snapshot.history],
    historyIndex: snapshot.historyIndex,
  });
  while (browserSessionSnapshots.size > MAX_KEPT_BROWSER_SESSIONS) {
    const oldest = browserSessionSnapshots.keys().next().value;
    if (oldest === undefined) break;
    browserSessionSnapshots.delete(oldest);
  }
}

/**
 * 收集外层网页预览标签关联的全部去重 `browser_tab_id`（主标签 + 保活快照中的全部子标签）。
 * 必须在清理快照前调用，确保多子标签场景不会漏掉任何子视图。
 */
export function collectBrowserSessionTabIds(
  primaryBrowserTabId: string,
): string[] {
  const uniqueIds = new Set<string>();
  const normalizedPrimary = primaryBrowserTabId.trim();
  if (normalizedPrimary) {
    uniqueIds.add(normalizedPrimary);
  }
  const snapshot = normalizedPrimary
    ? browserSessionSnapshots.get(normalizedPrimary)
    : undefined;
  if (snapshot) {
    for (const subTab of snapshot.subTabs) {
      const subId = subTab.browser_tab_id.trim();
      if (subId) {
        uniqueIds.add(subId);
      }
    }
    const activeId = snapshot.activeSubTabId.trim();
    if (activeId) {
      uniqueIds.add(activeId);
    }
  }
  return [...uniqueIds];
}

/** 显式关闭浏览器标签时清理对应保活会话态，避免内存残留。 */
export function deleteBrowserSessionSnapshot(browserTabId: string): void {
  browserSessionSnapshots.delete(browserTabId);
}

/**
 * 释放外层网页预览标签及其全部子标签资源：
 * 1. 先从保活快照收集去重后的主标签与全部子标签 ID；
 * 2. 在 Electron 桌面端逐一销毁全部底层 `WebContentsView`；
 * 3. 最后移除内存保活快照，防止多子标签视图永久滞留主进程。
 */
export function disposeBrowserSessionViews(
  primaryBrowserTabId: string,
  options?: { closeDesktopViews?: boolean },
): string[] {
  const tabIds = collectBrowserSessionTabIds(primaryBrowserTabId);
  if (options?.closeDesktopViews !== false && isElectronDesktop()) {
    for (const tabId of tabIds) {
      void closeDesktopBrowserTab(tabId).catch(() => undefined);
    }
  }
  deleteBrowserSessionSnapshot(primaryBrowserTabId);
  return tabIds;
}

// 向全局注册网页预览多子标签清理钩子，供 features/connection 的 close_tab 与 cleanup_lease
// 同步释放主标签与全部子标签原生视图及保活快照，避免跨 Feature 反向环依赖。
Reflect.set(
  globalThis,
  BROWSER_SESSION_CLEANUP_SYMBOL,
  (primaryBrowserTabId: string) => {
    disposeBrowserSessionViews(primaryBrowserTabId);
  },
);

/** 清空全部内存保活浏览器会话态（用于测试隔离）。 */
export function resetBrowserSessionSnapshots(): void {
  browserSessionSnapshots.clear();
}
