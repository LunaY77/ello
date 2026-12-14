import type { BrowserHandoffEvent } from './types';

const pendingBrowserHandoffs = new Map<string, BrowserHandoffEvent>();

/**
 * 缓存刚到达的 `browser.handoff_required` 事件，避免 `workbench.command` 刚展开右分屏
 * `<BrowserTab browserTabId="btab_..." />` 挂载竞态期间丢失顶部人工接力条。
 */
export function recordPendingBrowserHandoff(event: BrowserHandoffEvent): void {
  const tabId = event.browser_tab_id.trim();
  if (!tabId) return;
  pendingBrowserHandoffs.set(tabId, event);
}

/** 读取指定 `btab_` 当前尚未决议的挂起人工接管事件。 */
export function getPendingBrowserHandoff(
  browserTabId: string,
): BrowserHandoffEvent | null {
  return pendingBrowserHandoffs.get(browserTabId) ?? null;
}

/** 清理指定 `btab_` 的挂起人工接管缓存（在用户点击恢复或取消后调用）。 */
export function clearPendingBrowserHandoff(browserTabId: string): void {
  pendingBrowserHandoffs.delete(browserTabId);
}
