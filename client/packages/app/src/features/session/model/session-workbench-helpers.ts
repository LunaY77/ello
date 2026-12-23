/**
 * 会话工作台分屏快捷键与布局纯辅助函数（零 React 副作用）。
 *
 * 覆盖核心不变量：
 * 1. 跨浏览器 IME 组合输入守卫（覆盖 `isComposing`、`key === 'Process'` 与 WebKit `keyCode === 229`）；
 * 2. `⌘\` / `Ctrl+\` 快捷键的前景弹窗、`[inert]` 后台保活子树、可编辑控件与 `.xterm` 终端守卫；
 * 3. 单栏/双栏分屏切换、默认 57%/43% 主次比例与标签关闭均委托给 `@/store/workbench-layout` 纯函数引擎。
 */

import { getOverlaysState } from '@/store/overlays';
import {
  closeTab,
  createSinglePaneLayout,
  findGroupByTab,
  isSingleSessionOnly,
  openToolTab,
  type LayoutNode,
  type ViewportSize,
} from '@/store/workbench-layout';

/** 默认双栏分屏主会话占比（57% / 43%）。 */
export const DEFAULT_SESSION_SPLIT_RATIO = 0.57;

const FOREGROUND_OVERLAY_SELECTOR =
  '[role="dialog"], [role="alertdialog"], [aria-modal="true"], [role="menu"], [role="listbox"], [data-radix-popper-content-wrapper]';

const EDITABLE_OR_TERMINAL_SELECTOR =
  'input, textarea, select, [contenteditable=""], [contenteditable="true"], [role="textbox"], [role="searchbox"], [role="combobox"], .xterm';

/**
 * 跨浏览器判定键盘事件是否处于 IME 组合输入态：
 * 同时覆盖标准 `isComposing`、`key === 'Process'` 与 WebKit 遗留 `keyCode === 229`。
 */
export function isImeComposingKeyboardEvent(event: {
  isComposing?: boolean;
  key?: string;
  nativeEvent?: { isComposing?: boolean; key?: string };
}): boolean {
  if (event.isComposing === true || event.nativeEvent?.isComposing === true) {
    return true;
  }
  if (event.key === 'Process' || event.nativeEvent?.key === 'Process') {
    return true;
  }
  const directKeyCode: unknown = Reflect.get(event, 'keyCode');
  if (directKeyCode === 229) return true;
  if (event.nativeEvent) {
    const nativeKeyCode: unknown = Reflect.get(event.nativeEvent, 'keyCode');
    if (nativeKeyCode === 229) return true;
  }
  return false;
}

/**
 * 校验全局 `⌘\` / `Ctrl+\` 分屏切换快捷键是否应被当前工作区消费：
 * 1. 拦截已消费、长按重复、IME 组合输入与非目标修饰键；
 * 2. 拦截未挂载、`[inert]` / `[hidden]` / `aria-hidden="true"` 子树；
 * 3. 拦截全局弹窗 Store 或 DOM 前景浮层打开的情形；
 * 4. 拦截焦点或事件源处于输入框、可编辑区或 `.xterm` 终端内的情形。
 */
export function shouldHandleSessionSplitShortcut(
  event: KeyboardEvent,
  root: HTMLElement | null,
  mac: boolean,
): boolean {
  if (event.defaultPrevented || event.repeat) return false;
  if (isImeComposingKeyboardEvent(event)) return false;

  const modPressed = mac
    ? event.metaKey && !event.ctrlKey
    : event.ctrlKey && !event.metaKey;
  if (!modPressed || event.altKey || event.shiftKey) return false;
  if (event.key !== '\\') return false;

  if (!root || !root.isConnected) return false;
  if (root.closest('[inert], [hidden], [aria-hidden="true"]')) return false;

  if (getOverlaysState().dialog !== null) return false;

  if (typeof document !== 'undefined') {
    const overlays = document.querySelectorAll(FOREGROUND_OVERLAY_SELECTOR);
    for (const overlay of overlays) {
      if (
        overlay.closest('[hidden], [inert]') ||
        overlay.getAttribute('data-state') === 'closed'
      ) {
        continue;
      }
      return false;
    }

    const activeEl = document.activeElement;
    if (
      typeof Element !== 'undefined' &&
      activeEl instanceof Element &&
      activeEl.closest(EDITABLE_OR_TERMINAL_SELECTOR)
    ) {
      return false;
    }
  }

  if (
    typeof Element !== 'undefined' &&
    event.target instanceof Element &&
    event.target.closest(EDITABLE_OR_TERMINAL_SELECTOR)
  ) {
    return false;
  }

  return true;
}

/**
 * 切换单栏纯对话与双栏分屏工作台：
 * - 当前为单栏（仅含主会话）时，以 57% / 43% 比例在右侧打开 `defaultSideTabId`；
 * - 当前为多分屏时，干净收敛回单主会话格。
 */
export function toggleSplitWorkbenchLayout(params: {
  layout: LayoutNode;
  mainSessionTabId: string;
  defaultSideTabId: string;
  viewport?: ViewportSize;
  splitRatio?: number;
}): LayoutNode {
  const {
    layout,
    mainSessionTabId,
    defaultSideTabId,
    viewport,
    splitRatio = DEFAULT_SESSION_SPLIT_RATIO,
  } = params;

  if (!isSingleSessionOnly(layout)) {
    return createSinglePaneLayout(mainSessionTabId);
  }

  const opened = openToolTab(
    layout,
    mainSessionTabId,
    defaultSideTabId,
    viewport,
  );
  if (opened.type === 'split') {
    return {
      ...opened,
      ratio: splitRatio,
    };
  }
  return opened;
}

/**
 * 打开或聚焦指定工具/旁问标签；若从单格首次拆出双栏，默认套用 57% / 43% 主次比例。
 */
export function openOrFocusWorkbenchTab(params: {
  layout: LayoutNode;
  mainSessionTabId: string;
  targetTabId: string;
  viewport?: ViewportSize;
  splitRatio?: number;
}): LayoutNode {
  const {
    layout,
    mainSessionTabId,
    targetTabId,
    viewport,
    splitRatio = DEFAULT_SESSION_SPLIT_RATIO,
  } = params;
  const wasSingle = isSingleSessionOnly(layout);
  const next = openToolTab(layout, mainSessionTabId, targetTabId, viewport);
  if (wasSingle && next.type === 'split') {
    return {
      ...next,
      ratio: splitRatio,
    };
  }
  return next;
}

/** 检查指定旁问或工具标签当前是否已打开在布局树中。 */
export function isWorkbenchTabOpen(
  layout: LayoutNode,
  tabId: string | undefined,
): boolean {
  if (!tabId) return false;
  return findGroupByTab(layout, tabId) !== null;
}

/** 仅关闭非受保护标签的安全封装。 */
export function closeWorkbenchSideTab(
  layout: LayoutNode,
  tabId: string,
  protectedSessionTabId: string,
): LayoutNode {
  return closeTab(layout, tabId, protectedSessionTabId);
}
