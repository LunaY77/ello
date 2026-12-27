import { useEffect, useRef, type RefObject } from 'react';

import { isImeComposingKeyEvent } from '@/lib/keymap';

const EDITABLE_TARGET_SELECTOR =
  'input, textarea, select, [contenteditable=""], [contenteditable="true"], [contenteditable="plaintext-only"], [role="textbox"], [role="searchbox"], [role="combobox"], .xterm, .xterm-helper-textarea, .monaco-editor';

const FOREGROUND_OVERLAY_SELECTOR =
  '[role="dialog"], [role="alertdialog"], [role="menu"], [role="listbox"]:not([data-mc-list]), [aria-modal="true"], [data-radix-popper-content-wrapper]';

const INDEPENDENT_OVERLAY_ROOT_SELECTOR =
  '[role="dialog"], [role="alertdialog"], [aria-modal="true"], [data-radix-popper-content-wrapper]';

/**
 * macOS Safari/WebKit 中文/日文/韩文输入法在按 Enter 确认或 Esc 取消候选词时，会先派发
 * `compositionend`，再于同一事件循环或数十毫秒内派发 `keydown(key='Enter'|'Escape', isComposing=false)`。
 * 在此后置窗口内统一拦截紧随的 Enter / Escape，避免误触全局快捷键或提交表单。
 */
export const IME_POST_COMPOSITION_GUARD_MS = 50;

interface DocumentCompositionState {
  refCount: number;
  composing: boolean;
  composingTarget: Node | null;
  lastCompositionEndAt: number;
  onCompositionStart: (event: Event) => void;
  onCompositionEnd: () => void;
  onCompositionCancel: () => void;
  onFocusOut: (event: FocusEvent) => void;
  onWindowBlur: () => void;
}

const documentCompositionTrackers = new WeakMap<
  Document,
  DocumentCompositionState
>();

function resolveEventPathTarget(event: Event): EventTarget | null {
  if (typeof event.composedPath === 'function') {
    const path = event.composedPath();
    if (path.length > 0 && path[0]) {
      return path[0];
    }
  }
  return event.target;
}

function resolveEventNode(target: EventTarget | null): Node | null {
  return target instanceof Node ? target : null;
}

/**
 * 在文档级维护引用计数的 `compositionstart` / `compositionend` / `compositioncancel` / `focusout`
 * 与 `window` `blur` 监听：首个 `useGlobalKeydown` 挂载时注册，最后一个卸载时完整移除并复位状态（零泄漏），
 * 同时避免组字中途元素卸载或窗口失焦导致 `composing` 永久锁死。
 */
function acquireDocumentCompositionTracker(doc: Document): () => void {
  let state = documentCompositionTrackers.get(doc);
  if (!state) {
    const resetComposing = (tracker: DocumentCompositionState) => {
      tracker.composing = false;
      tracker.composingTarget = null;
    };

    const tracker: DocumentCompositionState = {
      refCount: 0,
      composing: false,
      composingTarget: null,
      lastCompositionEndAt: -Infinity,
      onCompositionStart: (event: Event) => {
        tracker.composing = true;
        tracker.composingTarget = resolveEventNode(
          resolveEventPathTarget(event),
        );
      },
      onCompositionEnd: () => {
        resetComposing(tracker);
        tracker.lastCompositionEndAt = Date.now();
      },
      onCompositionCancel: () => {
        resetComposing(tracker);
      },
      onFocusOut: (event: FocusEvent) => {
        if (!tracker.composing) return;
        const target = tracker.composingTarget;
        if (!target || target === doc) return;
        if (!target.isConnected) {
          resetComposing(tracker);
          return;
        }
        const leaving = resolveEventNode(resolveEventPathTarget(event));
        const nextFocus = resolveEventNode(event.relatedTarget);
        const leftComposingTarget =
          leaving === target ||
          (target instanceof Element &&
            leaving !== null &&
            target.contains(leaving));
        const stayedInsideTarget =
          target instanceof Element &&
          nextFocus !== null &&
          target.contains(nextFocus);
        if (leftComposingTarget && !stayedInsideTarget) {
          resetComposing(tracker);
        }
      },
      onWindowBlur: () => {
        resetComposing(tracker);
      },
    };
    doc.addEventListener('compositionstart', tracker.onCompositionStart, true);
    doc.addEventListener('compositionend', tracker.onCompositionEnd, true);
    doc.addEventListener(
      'compositioncancel',
      tracker.onCompositionCancel,
      true,
    );
    doc.addEventListener('focusout', tracker.onFocusOut, true);
    doc.defaultView?.addEventListener('blur', tracker.onWindowBlur);
    documentCompositionTrackers.set(doc, tracker);
    state = tracker;
  }

  state.refCount += 1;
  let released = false;

  return () => {
    if (released) return;
    released = true;
    state.refCount -= 1;
    if (state.refCount <= 0) {
      doc.removeEventListener(
        'compositionstart',
        state.onCompositionStart,
        true,
      );
      doc.removeEventListener('compositionend', state.onCompositionEnd, true);
      doc.removeEventListener(
        'compositioncancel',
        state.onCompositionCancel,
        true,
      );
      doc.removeEventListener('focusout', state.onFocusOut, true);
      doc.defaultView?.removeEventListener('blur', state.onWindowBlur);
      state.composing = false;
      state.composingTarget = null;
      state.lastCompositionEndAt = -Infinity;
      documentCompositionTrackers.delete(doc);
    }
  };
}

function isWebKitPostCompositionConfirmKey(event: {
  readonly key?: string;
  readonly code?: string;
  readonly keyCode?: number;
}): boolean {
  return (
    event.key === 'Enter' ||
    event.key === 'Escape' ||
    event.code === 'Enter' ||
    event.code === 'NumpadEnter' ||
    event.code === 'Escape' ||
    event.keyCode === 13 ||
    event.keyCode === 27
  );
}

/**
 * 综合检测当前按键是否处于 IME 组合态或 macOS Safari/WebKit `compositionend` 后置窗口内。
 */
function isImeOrPostCompositionKeyEvent(event: KeyboardEvent): boolean {
  if (isImeComposingKeyEvent(event)) {
    return true;
  }
  if (typeof document === 'undefined') {
    return false;
  }
  const tracker = documentCompositionTrackers.get(document);
  if (!tracker) {
    return false;
  }
  if (tracker.composing) {
    if (tracker.composingTarget && !tracker.composingTarget.isConnected) {
      tracker.composing = false;
      tracker.composingTarget = null;
    } else if (
      tracker.composingTarget instanceof Element &&
      document.activeElement &&
      document.activeElement !== document.body &&
      document.activeElement !== document.documentElement &&
      !tracker.composingTarget.contains(document.activeElement) &&
      !tracker.composingTarget.shadowRoot?.contains(document.activeElement)
    ) {
      tracker.composing = false;
      tracker.composingTarget = null;
    } else {
      return true;
    }
  }
  if (
    isWebKitPostCompositionConfirmKey(event) &&
    Number.isFinite(tracker.lastCompositionEndAt)
  ) {
    const elapsed = Date.now() - tracker.lastCompositionEndAt;
    if (elapsed >= 0 && elapsed <= IME_POST_COMPOSITION_GUARD_MS) {
      return true;
    }
  }
  return false;
}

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
  /** 是否放行可编辑控件（`INPUT`、`TEXTAREA`、`SELECT`、`isContentEditable`、ARIA 文本框、终端与 `.monaco-editor`）内的按键（默认 `false`）。 */
  readonly allowInEditable?: boolean;
  /** 是否在存在打开的前景模态 Dialog / AlertDialog / Popover 菜单时仍放行外部快捷键（默认 `false`）。 */
  readonly allowWhenModalOpen?: boolean;
}

function resolveEventElement(node: EventTarget | null): Element | null {
  if (node instanceof Element) return node;
  if (node instanceof Node) return node.parentElement;
  return null;
}

/** 优先从 `event.composedPath()[0]` 取真实事件源（穿透开放 Shadow DOM），回退 `event.target`。 */
function resolveKeyboardEventTarget(event: KeyboardEvent): EventTarget | null {
  return resolveEventPathTarget(event);
}

/** 逐层穿透 Shadow DOM 获取最深层焦点元素。 */
function resolveDeepActiveElement(doc: Document): Element | null {
  let active: Element | null = doc.activeElement;
  while (active?.shadowRoot?.activeElement) {
    active = active.shadowRoot.activeElement;
  }
  return active;
}

function hasInlineZeroSizeClip(el: HTMLElement): boolean {
  const { width, height, overflow, overflowX, overflowY } = el.style;
  const clipsAll = overflow === 'hidden' || overflow === 'clip';
  const clipsX = clipsAll || overflowX === 'hidden' || overflowX === 'clip';
  const clipsY = clipsAll || overflowY === 'hidden' || overflowY === 'clip';
  if ((width === '0px' || width === '0') && clipsX) {
    return true;
  }
  if ((height === '0px' || height === '0') && clipsY) {
    return true;
  }
  return false;
}

/**
 * 判断节点或其任一祖先是否处于未连接、`[inert]`、`[hidden]`、`aria-hidden="true"`、
 * 隐藏样式或零尺寸裁剪保活子树中（兼容真实浏览器与 jsdom）。
 *
 * 性能与正确性策略：
 * - 先执行零成本 DOM 语义属性（`inert`/`hidden`/`aria-hidden`）与内联样式短路；
 * - 绝不对 `hidden`/`invisible` 等 CSS 类名做静态臆断，避免误杀 Tailwind 响应式/状态可见元素
 *   （如 `hidden @[440px]:flex`、`hidden group-focus-within:inline-flex`）；
 * - 真实浏览器通过 O(1) `element.checkVisibility({ checkVisibilityCSS: true, visibilityProperty: true })`
 *   判定真实生效样式，缺失该 API 的环境（如 jsdom）回退 `getComputedStyle`。
 */
export function isInertOrHiddenSubtree(node: EventTarget | null): boolean {
  const element = resolveEventElement(node);
  if (!element) return false;
  if (!element.isConnected) return true;
  if (element.closest('[inert], [hidden], [aria-hidden="true"]') !== null) {
    return true;
  }

  let cursor: Element | null = element;
  while (cursor && cursor !== document.documentElement) {
    if ((cursor as HTMLElement).inert) {
      return true;
    }
    if (cursor instanceof HTMLElement) {
      if (
        cursor.hidden ||
        cursor.style.display === 'none' ||
        cursor.style.visibility === 'hidden' ||
        cursor.style.visibility === 'collapse' ||
        hasInlineZeroSizeClip(cursor)
      ) {
        return true;
      }
    }
    cursor = cursor.parentElement;
  }

  if (typeof element.checkVisibility === 'function') {
    return !element.checkVisibility({
      checkVisibilityCSS: true,
      visibilityProperty: true,
    });
  }

  // jsdom 或缺少 checkVisibility 的旧环境：读取真实计算样式（visibility 自动继承；存在样式表时同步检查祖先 display）
  if (typeof window !== 'undefined') {
    const selfStyle = window.getComputedStyle(element);
    if (
      selfStyle.display === 'none' ||
      selfStyle.visibility === 'hidden' ||
      selfStyle.visibility === 'collapse'
    ) {
      return true;
    }
    if (document.styleSheets.length > 0) {
      let ancestor = element.parentElement;
      while (ancestor && ancestor !== document.documentElement) {
        if (window.getComputedStyle(ancestor).display === 'none') {
          return true;
        }
        ancestor = ancestor.parentElement;
      }
    }
  }

  return false;
}

/** 判断目标节点是否属于可编辑输入控件、富文本编辑区、终端或代码编辑器输入面。 */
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

function isEditableKeydownEvent(event: KeyboardEvent): boolean {
  if (typeof event.composedPath === 'function') {
    const path = event.composedPath();
    for (const node of path) {
      if (node instanceof Element) {
        if (isEditableKeydownTarget(node)) {
          return true;
        }
      }
    }
  } else if (isEditableKeydownTarget(event.target)) {
    return true;
  }

  if (typeof document !== 'undefined') {
    const deepActive = resolveDeepActiveElement(document);
    if (isEditableKeydownTarget(deepActive)) {
      return true;
    }
  }
  return false;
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
 * 3. IME 组合输入（`event.isComposing`、`key === 'Process'`、`keyCode === 229`，以及文档级
 *    `compositionstart`/`compositionend` 状态与 macOS Safari/WebKit `compositionend` 后置窗口，无条件跳过）；
 * 4. `[inert]` / 隐藏保活容器（校验 `scopeRef`、事件源与无作用域下的 `document.activeElement`）；
 * 5. 前景模态/菜单浮层（默认仅允许最顶层活动浮层内部作用域响应，可通过 `allowWhenModalOpen` 覆盖）
 *    与可编辑元素（默认跳过 `INPUT`/`TEXTAREA`/`SELECT`/`isContentEditable`/`.xterm`/`.monaco-editor` 及
 *    Shadow DOM 内可编辑控件，可通过 `allowInEditable` 覆盖）。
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

  if (isImeOrPostCompositionKeyEvent(event)) {
    return false;
  }

  if (options.scopeRef !== undefined) {
    const scopeEl = options.scopeRef.current;
    if (!scopeEl || isInertOrHiddenSubtree(scopeEl)) {
      return false;
    }
  }

  const eventTarget = resolveKeyboardEventTarget(event);
  if (isInertOrHiddenSubtree(eventTarget)) {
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

  if (!options.allowInEditable && isEditableKeydownEvent(event)) {
    return false;
  }

  return true;
}

/**
 * 统一的全局键盘监听 Hook（内置五重标准防呆守卫）：
 * - 通过稳定引用托管回调与守卫配置，避免高频重渲染反复拆装 `window`/`document` 事件监听器；
 * - 共享文档级引用计数 `compositionstart`/`compositionend` 追踪，最后一位卸载时彻底清理状态；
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

    const releaseCompositionTracker =
      acquireDocumentCompositionTracker(document);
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
      releaseCompositionTracker();
    };
  }, [capture, enabled, target]);
}
