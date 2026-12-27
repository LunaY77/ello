import { useEffect, useRef, type RefObject } from 'react';

import { isImeComposingKeyEvent } from '@/lib/keymap';

const EDITABLE_TARGET_SELECTOR =
  'input, textarea, select, [contenteditable=""], [contenteditable="true"], [contenteditable="plaintext-only"], [role="textbox"], [role="searchbox"], [role="combobox"], .xterm, .xterm-helper-textarea';

const FOREGROUND_OVERLAY_SELECTOR =
  '[role="dialog"], [role="alertdialog"], [role="menu"], [role="listbox"]:not([data-mc-list]), [aria-modal="true"], [data-radix-popper-content-wrapper]';

const INDEPENDENT_OVERLAY_ROOT_SELECTOR =
  '[role="dialog"], [role="alertdialog"], [aria-modal="true"], [data-radix-popper-content-wrapper]';

export interface UseGlobalKeydownOptions {
  /** 是否挂载全局监听（默认 `true`；为 `false` 时不注册监听器）。 */
  readonly enabled?: boolean;
  /** 监听挂载宿主（默认 `'window'`，支持 `'document'`）。 */
  readonly target?: 'window' | 'document';
  /** 是否在捕获阶段监听（默认 `false`）。 */
  readonly capture?: boolean;
  /**
   * 可选作用域容器引用：
   * - 当容器未挂载或处于 `[inert]` / 隐藏保活子树内时自动跳过；
   * - 当存在前景模态/菜单浮层且该容器位于最顶层活动浮层内部时允许响应，否则拦截后台响应。
   */
  readonly scopeRef?: RefObject<Element | null>;
  /** 是否允许处理已被 `event.preventDefault()` 标记的事件（默认 `false`）。 */
  readonly allowDefaultPrevented?: boolean;
  /** 是否放行长按连发 `event.repeat`（默认 `false`）。 */
  readonly allowRepeat?: boolean;
  /** 是否放行可编辑控件（`INPUT`、`TEXTAREA`、`SELECT`、`isContentEditable`、ARIA 文本框与终端）内的按键（默认 `false`）。 */
  readonly allowInEditable?: boolean;
  /** 是否在存在打开的前景模态 Dialog / AlertDialog / Popover 菜单时仍放行外部快捷键（默认 `false`）。 */
  readonly allowWhenModalOpen?: boolean;
}

function resolveEventElement(node: EventTarget | null): Element | null {
  if (node instanceof Element) return node;
  if (node instanceof Node) return node.parentElement;
  return null;
}

/**
 * 判断节点或其任一祖先是否处于未连接、`[inert]`、`[hidden]`、`aria-hidden="true"`、
 * 隐藏样式或零尺寸裁剪保活子树中（兼容真实浏览器与 jsdom）。
 */
export function isInertOrHiddenSubtree(node: EventTarget | null): boolean {
  const element = resolveEventElement(node);
  if (!element) return false;
  if (!element.isConnected) return true;
  if (element.closest('[inert], [hidden], [aria-hidden="true"]') !== null) {
    return true;
  }

  let cursor: Element | null = element;
  while (cursor) {
    if ((cursor as HTMLElement).inert) {
      return true;
    }
    if (cursor instanceof HTMLElement) {
      if (
        cursor.style.display === 'none' ||
        cursor.style.visibility === 'hidden' ||
        cursor.style.visibility === 'collapse'
      ) {
        return true;
      }
      if (typeof window !== 'undefined') {
        const style = window.getComputedStyle(cursor);
        if (
          style.display === 'none' ||
          style.visibility === 'hidden' ||
          style.visibility === 'collapse'
        ) {
          return true;
        }
        const clipsAll =
          style.overflow === 'hidden' || style.overflow === 'clip';
        const clipsX =
          clipsAll ||
          style.overflowX === 'hidden' ||
          style.overflowX === 'clip';
        const clipsY =
          clipsAll ||
          style.overflowY === 'hidden' ||
          style.overflowY === 'clip';
        if (
          (style.width === '0px' && clipsX) ||
          (style.height === '0px' && clipsY)
        ) {
          return true;
        }
      }
    }
    cursor = cursor.parentElement;
  }

  return false;
}

/** 判断目标节点是否属于可编辑输入控件、富文本编辑区或终端输入面。 */
export function isEditableKeydownTarget(target: EventTarget | null): boolean {
  const element = resolveEventElement(target);
  if (!element) return false;
  const tag = element.tagName;
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') {
    return true;
  }
  if (element instanceof HTMLElement && element.isContentEditable) {
    return true;
  }
  return element.closest(EDITABLE_TARGET_SELECTOR) !== null;
}

/**
 * 查找当前文档最顶层打开的前景模态或菜单弹层（自动排除 Tooltip 与 `data-state="closed"` 退场残留节点）。
 */
export function findTopmostOpenOverlay(): HTMLElement | null {
  if (typeof document === 'undefined') return null;

  const candidates = document.querySelectorAll<HTMLElement>(
    FOREGROUND_OVERLAY_SELECTOR,
  );
  let topmost: HTMLElement | null = null;

  for (const el of candidates) {
    if (el.hasAttribute('data-radix-popper-content-wrapper')) {
      if (el.querySelector('[data-slot="tooltip-content"]')) continue;
      if (el.getAttribute('data-state') === 'closed') continue;
      const hasOpen = Boolean(el.querySelector('[data-state="open"]'));
      const hasClosed = Boolean(el.querySelector('[data-state="closed"]'));
      if (hasClosed && !hasOpen) continue;
      if (isInertOrHiddenSubtree(el)) continue;
      topmost = el;
      continue;
    }

    if (el.getAttribute('data-state') === 'closed') continue;
    if (isInertOrHiddenSubtree(el)) continue;
    // 模态弹窗或浮层容器内部的内联 role="listbox" / role="menu" 属于同一层内容，
    // 不应覆盖外层浮层根，避免反向锁死外层模态窗自身 scopeRef 快捷键；
    // 独立嵌套模态框或独立 Radix Popper 子浮层仍可正常接管最顶层优先级。
    if (
      topmost !== null &&
      topmost.contains(el) &&
      !el.matches(INDEPENDENT_OVERLAY_ROOT_SELECTOR)
    ) {
      continue;
    }
    topmost = el;
  }

  return topmost;
}

/**
 * 统一评估全局 `keydown` 五重标准守卫：
 * 1. `event.defaultPrevented`（默认跳过）；
 * 2. `event.repeat`（默认跳过长按连发，可通过 `allowRepeat` 显式放行）；
 * 3. IME 组合输入（`event.isComposing`、`key === 'Process'`、`keyCode === 229`，无条件跳过）；
 * 4. `[inert]` / 隐藏保活容器（校验 `scopeRef`、`event.target` 与无作用域下的 `document.activeElement`）；
 * 5. 前景模态/菜单浮层（默认仅允许最顶层活动浮层内部作用域响应，可通过 `allowWhenModalOpen` 覆盖）
 *    与可编辑元素（默认跳过 `INPUT`/`TEXTAREA`/`SELECT`/`isContentEditable`，可通过 `allowInEditable` 覆盖）。
 */
export function shouldDispatchGlobalKeydown(
  event: KeyboardEvent,
  options: UseGlobalKeydownOptions = {},
): boolean {
  if (!options.allowDefaultPrevented && event.defaultPrevented) {
    return false;
  }

  if (!options.allowRepeat && event.repeat) {
    return false;
  }

  if (isImeComposingKeyEvent(event)) {
    return false;
  }

  if (options.scopeRef !== undefined) {
    const scopeEl = options.scopeRef.current;
    if (!scopeEl || isInertOrHiddenSubtree(scopeEl)) {
      return false;
    }
  }

  if (isInertOrHiddenSubtree(event.target)) {
    return false;
  }

  if (
    options.scopeRef === undefined &&
    typeof document !== 'undefined' &&
    document.activeElement &&
    document.activeElement !== document.body &&
    document.activeElement !== document.documentElement &&
    isInertOrHiddenSubtree(document.activeElement)
  ) {
    return false;
  }

  if (!options.allowWhenModalOpen) {
    const topOverlay = findTopmostOpenOverlay();
    if (topOverlay !== null) {
      const scopeEl = options.scopeRef?.current ?? null;
      if (!scopeEl || !topOverlay.contains(scopeEl)) {
        return false;
      }
    }
  }

  if (!options.allowInEditable) {
    if (isEditableKeydownTarget(event.target)) {
      return false;
    }
    if (
      typeof document !== 'undefined' &&
      isEditableKeydownTarget(document.activeElement)
    ) {
      return false;
    }
  }

  return true;
}

/**
 * 统一的全局键盘监听 Hook（内置五重标准防呆守卫）：
 * - 通过稳定引用托管回调与守卫配置，避免高频重渲染反复拆装 `window`/`document` 事件监听器；
 * - `enabled === false` 或组件卸载时严格解除监听。
 */
export function useGlobalKeydown(
  handler: (event: KeyboardEvent) => void,
  options: UseGlobalKeydownOptions = {},
): void {
  const {
    enabled = true,
    target = 'window',
    capture = false,
    scopeRef,
    allowDefaultPrevented = false,
    allowRepeat = false,
    allowInEditable = false,
    allowWhenModalOpen = false,
  } = options;

  const handlerRef = useRef(handler);
  handlerRef.current = handler;

  const guardOptionsRef = useRef<UseGlobalKeydownOptions>(options);
  guardOptionsRef.current = {
    enabled,
    target,
    capture,
    scopeRef,
    allowDefaultPrevented,
    allowRepeat,
    allowInEditable,
    allowWhenModalOpen,
  };

  useEffect(() => {
    if (!enabled) return undefined;
    if (typeof window === 'undefined' || typeof document === 'undefined') {
      return undefined;
    }

    const host: Window | Document = target === 'document' ? document : window;
    const listener = (rawEvent: Event) => {
      const event = rawEvent as KeyboardEvent;
      if (!shouldDispatchGlobalKeydown(event, guardOptionsRef.current)) {
        return;
      }
      handlerRef.current(event);
    };

    host.addEventListener('keydown', listener, capture);
    return () => {
      host.removeEventListener('keydown', listener, capture);
    };
  }, [capture, enabled, target]);
}
