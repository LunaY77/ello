/**
 * 内置浏览器标签页关键会话态内存保活池（按 `browserTabId` 索引）：
 * 在切换会话导致外层分屏画布重建/切走时，无损保留子标签列表、当前激活子标签、
 * 地址栏历史栈与控制权状态，切回原会话时立即恢复而不丢失浏览上下文。
 */

import type { BrowserControlOwner } from '../components/browser-handoff-api';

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
  controlOwner: BrowserControlOwner;
  controlEpoch: number;
}

const MAX_KEPT_BROWSER_SESSIONS = 32;
const browserSessionSnapshots = new Map<string, BrowserSessionSnapshot>();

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
    controlOwner: snapshot.controlOwner,
    controlEpoch: snapshot.controlEpoch,
  });
  while (browserSessionSnapshots.size > MAX_KEPT_BROWSER_SESSIONS) {
    const oldest = browserSessionSnapshots.keys().next().value;
    if (oldest === undefined) break;
    browserSessionSnapshots.delete(oldest);
  }
}

/** 显式关闭浏览器标签时清理对应保活会话态，避免内存残留。 */
export function deleteBrowserSessionSnapshot(browserTabId: string): void {
  browserSessionSnapshots.delete(browserTabId);
}

/** 清空全部内存保活浏览器会话态（用于测试隔离）。 */
export function resetBrowserSessionSnapshots(): void {
  browserSessionSnapshots.clear();
}
