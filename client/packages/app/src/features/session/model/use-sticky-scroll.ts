import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type RefObject,
} from 'react';

import {
  getWorkbenchActions,
  getWorkbenchState,
  readSessionScrollSnapshot,
} from '@/store/workbench';

const FOLLOW_EPSILON = 4;
const JUMP_THRESHOLD = 100;
const LOAD_THRESHOLD = 160;
const FALLBACK_RECT = { width: 800, height: 4000 };
/** 显式用户向上滚动意图窗口（ms），覆盖滚轮/触摸/键盘后异步触发的浏览器 scroll 事件，零 setTimeout。 */
const USER_SCROLL_INTENT_WINDOW_MS = 400;

function isEditableKeyTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  const tag = target.tagName;
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return true;
  if (target.isContentEditable) return true;
  return target.closest('[contenteditable="true"]') !== null;
}

/**
 * 虚拟列表容器尺寸观察器：真实浏览器用 ResizeObserver + getBoundingClientRect；
 * 无布局环境（jsdom 单测）容器尺寸为 0 时回退到虚拟视口尺寸，确保列表项可挂载。
 */
export function observeVirtualRect(
  instance: { scrollElement: HTMLElement | null },
  cb: (rect: { width: number; height: number }) => void,
): (() => void) | undefined {
  const el = instance.scrollElement;
  if (!el) return undefined;
  const measure = () => {
    const rect = el.getBoundingClientRect();
    cb(
      rect.height > 0 || rect.width > 0
        ? { width: rect.width, height: rect.height }
        : FALLBACK_RECT,
    );
  };
  measure();
  if (typeof ResizeObserver === 'undefined') return undefined;
  const ro = new ResizeObserver((entries) => {
    const rect = entries[0]?.contentRect;
    if (rect && (rect.width === 0 || rect.height === 0)) return;
    measure();
  });
  ro.observe(el);
  return () => {
    ro.disconnect();
  };
}

export interface StickyScrollOptions {
  scrollerRef?: RefObject<HTMLDivElement | null>;
  /** 内部虚拟列表容器引用；挂 ResizeObserver 后在跟随态下异步撑高自动贴底。 */
  contentRef?: RefObject<HTMLDivElement | null>;
  sessionId: string;
  /** 当前面板是否激活可见（来自 `usePaneActive()`）；保活容器置 `w-0 h-0` 期间冻结滚动状态。 */
  paneActive?: boolean;
  /** 转录记录是否已就绪；首次就绪且处于跟随态时执行末项对齐并贴底。 */
  ready?: boolean;
  itemCount: number;
  firstKey: string | null;
  /** 内容变化版本号（如虚拟列表总高度或草稿变化），用于在贴底时保持跟随。 */
  contentVersion?: unknown;
  canLoadOlder?: boolean;
  onLoadOlder?: () => void;
  /** 首次就绪或保活恢复贴底时的额外对齐回调（如 `virtualizer.scrollToIndex(last, { align: 'end' })`）。 */
  onStickToBottom?: () => void;
  /** 面板从失活切回激活且尺寸非零时触发（如 `virtualizer.measure()`）。 */
  onPaneReactivated?: () => void;
}

export interface StickyScrollResult {
  scrollerRef: RefObject<HTMLDivElement | null>;
  showJump: boolean;
  toBottom: (smooth?: boolean) => void;
  /** 显式锚点/刻度跳转前调用，立即退出贴底跟随态防止被自动拉回底部。 */
  detachFollow: () => void;
  onScroll: () => void;
}

/**
 * 统一的贴底跟随与滚动位置恢复 Hook：
 * - 接入 `paneActive` 免疫保活容器 `w-0 h-0` 归零误伤，恢复激活后重测并保持贴底；
 * - 仅在检测到显式用户向上滚动意图（wheel / touch / pointer / 键盘）时解除贴底跟随，
 *   虚拟列表估算修正、Markdown / 代码块 / 图片异步撑高绝不误判为上滑；
 * - 监听视口与内部虚拟列表容器 `ResizeObserver`，跟随态下持续贴齐底部并保持 `showJump = false`；
 * - 记忆 `{ top, atBottom }` 快照：只要上次离开时处于贴底态或无记录，重进一律贴底进入。
 */
export function useStickyScroll({
  scrollerRef: externalRef,
  contentRef,
  sessionId,
  paneActive = true,
  ready = true,
  itemCount,
  firstKey,
  contentVersion,
  canLoadOlder = false,
  onLoadOlder,
  onStickToBottom,
  onPaneReactivated,
}: StickyScrollOptions): StickyScrollResult {
  const internalRef = useRef<HTMLDivElement>(null);
  const scrollerRef = externalRef ?? internalRef;

  const followingRef = useRef(true);
  const lastTopRef = useRef(0);
  const prevFirstKeyRef = useRef<string | null>(firstKey);
  const prevCountRef = useRef(itemCount);
  const prevHeightRef = useRef(0);

  const paneActiveRef = useRef(paneActive);
  paneActiveRef.current = paneActive;
  const prevPaneActiveRef = useRef(paneActive);
  const wasFollowingBeforeInactiveRef = useRef<boolean | null>(null);
  const savedInactiveTopRef = useRef<number | null>(null);
  const pendingReactivationRef = useRef<{
    shouldFollow: boolean;
    savedTop: number;
  } | null>(null);

  const initialReadyBottomDoneRef = useRef(false);
  const pendingRestoreTopRef = useRef<number | null>(null);

  const userScrollUpAtRef = useRef(-Infinity);
  const pointerDownOnScrollerRef = useRef(false);
  const touchStartYRef = useRef<number | null>(null);

  const onStickToBottomRef = useRef(onStickToBottom);
  onStickToBottomRef.current = onStickToBottom;
  const onPaneReactivatedRef = useRef(onPaneReactivated);
  onPaneReactivatedRef.current = onPaneReactivated;

  const readyRef = useRef(ready);
  readyRef.current = ready;
  const itemCountRef = useRef(itemCount);
  itemCountRef.current = itemCount;

  const [showJump, setShowJump] = useState(false);

  const alignToBottom = useCallback(
    (node: HTMLDivElement, withPreAlign = false) => {
      if (withPreAlign) {
        onStickToBottomRef.current?.();
      }
      const maxTop = Math.max(0, node.scrollHeight - node.clientHeight);
      node.scrollTop = maxTop;
      lastTopRef.current = node.scrollTop;
      prevHeightRef.current = node.scrollHeight;
      setShowJump(false);
    },
    [],
  );

  const hasRecentUserScrollUpIntent = useCallback((): boolean => {
    if (pointerDownOnScrollerRef.current) return true;
    return (
      Date.now() - userScrollUpAtRef.current <= USER_SCROLL_INTENT_WINDOW_MS
    );
  }, []);

  const toBottom = useCallback(
    (smooth = false) => {
      const node = scrollerRef.current;
      if (!node) return;
      followingRef.current = true;
      userScrollUpAtRef.current = -Infinity;
      pointerDownOnScrollerRef.current = false;
      pendingRestoreTopRef.current = null;
      setShowJump(false);
      const maxTop = Math.max(0, node.scrollHeight - node.clientHeight);
      if (smooth && typeof node.scrollTo === 'function') {
        node.scrollTo({ top: maxTop, behavior: 'smooth' });
      } else {
        node.scrollTop = maxTop;
        lastTopRef.current = node.scrollTop;
      }
      prevHeightRef.current = node.scrollHeight;
    },
    [scrollerRef],
  );

  const detachFollow = useCallback(() => {
    followingRef.current = false;
    initialReadyBottomDoneRef.current = true;
    pendingRestoreTopRef.current = null;
  }, []);

  // 监听显式用户向上滚动意图（wheel / touch / pointerdown 滚条拖动 / 键盘向上导航）。
  useEffect(() => {
    const node = scrollerRef.current;
    if (!node) return undefined;

    const handleWheel = (event: WheelEvent) => {
      if (!paneActiveRef.current) return;
      if (event.deltaY < 0) {
        userScrollUpAtRef.current = Date.now();
      } else if (event.deltaY > 0) {
        userScrollUpAtRef.current = -Infinity;
      }
    };

    const handleTouchStart = (event: TouchEvent) => {
      if (!paneActiveRef.current) return;
      touchStartYRef.current = event.touches[0]?.clientY ?? null;
    };

    const handleTouchMove = (event: TouchEvent) => {
      if (!paneActiveRef.current) return;
      const currentY = event.touches[0]?.clientY;
      if (currentY === undefined) return;
      if (touchStartYRef.current !== null) {
        if (currentY > touchStartYRef.current + 2) {
          userScrollUpAtRef.current = Date.now();
        } else if (currentY < touchStartYRef.current - 2) {
          userScrollUpAtRef.current = -Infinity;
        }
      }
      touchStartYRef.current = currentY;
    };

    const handleTouchEnd = () => {
      touchStartYRef.current = null;
    };

    const handlePointerDown = (event: PointerEvent) => {
      if (!paneActiveRef.current) return;
      if (event.target === node) {
        pointerDownOnScrollerRef.current = true;
      }
    };

    const handlePointerUp = () => {
      pointerDownOnScrollerRef.current = false;
    };

    const handleWindowBlur = () => {
      pointerDownOnScrollerRef.current = false;
      touchStartYRef.current = null;
    };

    const handleKeyDown = (event: KeyboardEvent) => {
      if (!paneActiveRef.current) return;
      if (isEditableKeyTarget(event.target)) return;
      if (
        event.key === 'PageUp' ||
        event.key === 'Home' ||
        event.key === 'ArrowUp'
      ) {
        userScrollUpAtRef.current = Date.now();
      } else if (
        event.key === 'PageDown' ||
        event.key === 'End' ||
        event.key === 'ArrowDown'
      ) {
        userScrollUpAtRef.current = -Infinity;
      }
    };

    node.addEventListener('wheel', handleWheel, { passive: true });
    node.addEventListener('touchstart', handleTouchStart, { passive: true });
    node.addEventListener('touchmove', handleTouchMove, { passive: true });
    node.addEventListener('touchend', handleTouchEnd, { passive: true });
    node.addEventListener('touchcancel', handleTouchEnd, { passive: true });
    node.addEventListener('pointerdown', handlePointerDown, { passive: true });
    window.addEventListener('pointerup', handlePointerUp, { passive: true });
    window.addEventListener('pointercancel', handlePointerUp, {
      passive: true,
    });
    window.addEventListener('blur', handleWindowBlur);
    window.addEventListener('keydown', handleKeyDown);

    return () => {
      node.removeEventListener('wheel', handleWheel);
      node.removeEventListener('touchstart', handleTouchStart);
      node.removeEventListener('touchmove', handleTouchMove);
      node.removeEventListener('touchend', handleTouchEnd);
      node.removeEventListener('touchcancel', handleTouchEnd);
      node.removeEventListener('pointerdown', handlePointerDown);
      window.removeEventListener('pointerup', handlePointerUp);
      window.removeEventListener('pointercancel', handlePointerUp);
      window.removeEventListener('blur', handleWindowBlur);
      window.removeEventListener('keydown', handleKeyDown);
    };
  }, [scrollerRef]);

  // 打开或切换会话时：仅当明确停在历史位置（atBottom: false）才恢复像素，否则一律贴底进入；离开时保存快照。
  useLayoutEffect(() => {
    const node = scrollerRef.current;
    if (!node) return undefined;

    const saved = readSessionScrollSnapshot(
      getWorkbenchState().scroll[sessionId],
    );
    userScrollUpAtRef.current = -Infinity;
    pointerDownOnScrollerRef.current = false;
    wasFollowingBeforeInactiveRef.current = null;
    savedInactiveTopRef.current = null;
    pendingReactivationRef.current = null;

    if (saved && !saved.atBottom) {
      followingRef.current = false;
      initialReadyBottomDoneRef.current = true;
      if (readyRef.current && itemCountRef.current > 0) {
        pendingRestoreTopRef.current = null;
        node.scrollTop = saved.top;
        lastTopRef.current = node.scrollTop;
        const dist = Math.max(
          0,
          node.scrollHeight - node.clientHeight - node.scrollTop,
        );
        setShowJump(dist > JUMP_THRESHOLD);
      } else {
        pendingRestoreTopRef.current = saved.top;
        lastTopRef.current = saved.top;
        setShowJump(false);
      }
    } else {
      followingRef.current = true;
      pendingRestoreTopRef.current = null;
      initialReadyBottomDoneRef.current = false;
      if (paneActiveRef.current) {
        if (readyRef.current && itemCountRef.current > 0) {
          initialReadyBottomDoneRef.current = true;
          alignToBottom(node, true);
        } else {
          alignToBottom(node, false);
        }
      } else {
        setShowJump(false);
      }
    }

    prevFirstKeyRef.current = firstKey;
    prevCountRef.current = itemCount;
    prevHeightRef.current = node.scrollHeight;

    return () => {
      // 读取切会话前上一提交周期的激活态（prevPaneActiveRef），防止同帧切会话+激活误将保活归零的 scrollTop 写回旧会话
      const wasActive = prevPaneActiveRef.current;
      const top = wasActive
        ? (pendingRestoreTopRef.current ?? node.scrollTop)
        : (savedInactiveTopRef.current ?? lastTopRef.current);
      const atBottom = wasActive
        ? followingRef.current
        : (wasFollowingBeforeInactiveRef.current ?? followingRef.current);
      getWorkbenchActions().setScroll(sessionId, { top, atBottom });
    };
    // 仅在切换会话时恢复与保存滚动快照。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sessionId]);

  // 保活容器失活 / 恢复激活守卫：失活时冻结跟随态并落盘快照；恢复后重测并还原贴底或历史位置。
  useLayoutEffect(() => {
    const prevActive = prevPaneActiveRef.current;
    prevPaneActiveRef.current = paneActive;
    const node = scrollerRef.current;
    if (!node) return undefined;

    if (prevActive && !paneActive) {
      const snapFollowing = followingRef.current;
      const snapTop = pendingRestoreTopRef.current ?? node.scrollTop;
      wasFollowingBeforeInactiveRef.current = snapFollowing;
      savedInactiveTopRef.current = snapTop;
      pendingReactivationRef.current = null;
      getWorkbenchActions().setScroll(sessionId, {
        top: snapTop,
        atBottom: snapFollowing,
      });
      return undefined;
    }

    if (!prevActive && paneActive) {
      const shouldFollow =
        wasFollowingBeforeInactiveRef.current ?? followingRef.current;
      const savedTop = savedInactiveTopRef.current ?? lastTopRef.current;
      wasFollowingBeforeInactiveRef.current = null;
      savedInactiveTopRef.current = null;

      const applyReactivation = () => {
        const el = scrollerRef.current;
        if (!el || !paneActiveRef.current) return;
        pendingReactivationRef.current = null;
        onPaneReactivatedRef.current?.();
        if (shouldFollow) {
          followingRef.current = true;
          const canAlignLast = readyRef.current && itemCountRef.current > 0;
          if (canAlignLast) {
            initialReadyBottomDoneRef.current = true;
          }
          alignToBottom(el, canAlignLast);
        } else {
          followingRef.current = false;
          el.scrollTop = savedTop;
          lastTopRef.current = el.scrollTop;
          prevHeightRef.current = el.scrollHeight;
          const dist = Math.max(
            0,
            el.scrollHeight - el.clientHeight - el.scrollTop,
          );
          setShowJump(dist > JUMP_THRESHOLD);
        }
      };

      if (node.clientWidth > 0 && node.clientHeight > 0) {
        applyReactivation();
        return undefined;
      }

      pendingReactivationRef.current = { shouldFollow, savedTop };
      const rafId = requestAnimationFrame(() => {
        if (!pendingReactivationRef.current) return;
        applyReactivation();
      });
      return () => {
        cancelAnimationFrame(rafId);
      };
    }

    return undefined;
  }, [alignToBottom, paneActive, scrollerRef, sessionId]);

  // 首次就绪、内容变化或向上补页后：保持贴底或补偿 prepend 高度差。
  useLayoutEffect(() => {
    const node = scrollerRef.current;
    if (!node || !paneActive) return;

    if (ready && itemCount > 0 && pendingRestoreTopRef.current !== null) {
      const restoreTop = pendingRestoreTopRef.current;
      pendingRestoreTopRef.current = null;
      node.scrollTop = restoreTop;
      lastTopRef.current = node.scrollTop;
      prevFirstKeyRef.current = firstKey;
      prevCountRef.current = itemCount;
      prevHeightRef.current = node.scrollHeight;
      const dist = Math.max(
        0,
        node.scrollHeight - node.clientHeight - node.scrollTop,
      );
      setShowJump(dist > JUMP_THRESHOLD);
      return;
    }

    if (
      ready &&
      itemCount > 0 &&
      followingRef.current &&
      !initialReadyBottomDoneRef.current
    ) {
      initialReadyBottomDoneRef.current = true;
      alignToBottom(node, true);
      prevFirstKeyRef.current = firstKey;
      prevCountRef.current = itemCount;
      return;
    }

    const prepended =
      prevFirstKeyRef.current !== null &&
      firstKey !== null &&
      firstKey !== prevFirstKeyRef.current &&
      itemCount > prevCountRef.current;

    if (prepended && !followingRef.current) {
      const delta = node.scrollHeight - prevHeightRef.current;
      if (delta > 0) node.scrollTop += delta;
      lastTopRef.current = node.scrollTop;
      prevHeightRef.current = node.scrollHeight;
    } else if (followingRef.current) {
      alignToBottom(node, false);
    } else {
      lastTopRef.current = node.scrollTop;
      prevHeightRef.current = node.scrollHeight;
    }

    prevFirstKeyRef.current = firstKey;
    prevCountRef.current = itemCount;
  }, [
    alignToBottom,
    contentVersion,
    firstKey,
    itemCount,
    paneActive,
    ready,
    scrollerRef,
  ]);

  // 监听滚动视口与内部虚拟列表容器尺寸变化：只要面板激活且处于跟随态，异步撑高即刻贴底并保持 showJump = false。
  const hasItems = itemCount > 0;
  useEffect(() => {
    if (typeof ResizeObserver === 'undefined') return undefined;
    const scroller = scrollerRef.current;
    const content = contentRef?.current ?? null;
    if (!scroller && !content) return undefined;

    const ro = new ResizeObserver(() => {
      const el = scrollerRef.current;
      if (!el || !paneActiveRef.current) return;
      if (
        el.clientWidth === 0 &&
        el.clientHeight === 0 &&
        el.scrollHeight === 0
      ) {
        return;
      }

      const pending = pendingReactivationRef.current;
      if (pending && (el.clientWidth > 0 || el.clientHeight > 0)) {
        pendingReactivationRef.current = null;
        onPaneReactivatedRef.current?.();
        if (pending.shouldFollow) {
          followingRef.current = true;
          const canAlignLast = readyRef.current && itemCountRef.current > 0;
          if (canAlignLast) {
            initialReadyBottomDoneRef.current = true;
          }
          alignToBottom(el, canAlignLast);
        } else {
          followingRef.current = false;
          el.scrollTop = pending.savedTop;
          lastTopRef.current = el.scrollTop;
          prevHeightRef.current = el.scrollHeight;
          const dist = Math.max(
            0,
            el.scrollHeight - el.clientHeight - el.scrollTop,
          );
          setShowJump(dist > JUMP_THRESHOLD);
        }
        return;
      }

      if (followingRef.current) {
        alignToBottom(el, false);
      } else {
        prevHeightRef.current = el.scrollHeight;
      }
    });

    if (scroller) ro.observe(scroller);
    if (content && content !== scroller) ro.observe(content);
    return () => {
      ro.disconnect();
    };
  }, [alignToBottom, contentRef, hasItems, scrollerRef]);

  // 最近一页太短、填不满视口时自动向上补页。
  useEffect(() => {
    const node = scrollerRef.current;
    if (!node || !paneActive || !canLoadOlder || !onLoadOlder) return;
    if (node.scrollHeight <= node.clientHeight + LOAD_THRESHOLD) {
      onLoadOlder();
    }
  }, [canLoadOlder, itemCount, onLoadOlder, paneActive, scrollerRef]);

  const onScroll = useCallback(() => {
    if (!paneActiveRef.current) return;
    const node = scrollerRef.current;
    if (!node) return;

    const distance = Math.max(
      0,
      node.scrollHeight - node.clientHeight - node.scrollTop,
    );

    if (distance <= FOLLOW_EPSILON) {
      followingRef.current = true;
      userScrollUpAtRef.current = -Infinity;
      setShowJump(false);
    } else if (
      hasRecentUserScrollUpIntent() &&
      node.scrollTop < lastTopRef.current
    ) {
      followingRef.current = false;
      setShowJump(distance > JUMP_THRESHOLD);
    } else if (!followingRef.current) {
      setShowJump(distance > JUMP_THRESHOLD);
    } else {
      // 处于跟随态且无显式用户向上滚动意图：纯由虚拟高度重测或异步撑高引起，绝不解除跟随或闪烁回底按钮。
      setShowJump(false);
    }

    lastTopRef.current = node.scrollTop;
    prevHeightRef.current = node.scrollHeight;

    if (canLoadOlder && onLoadOlder && node.scrollTop < LOAD_THRESHOLD) {
      onLoadOlder();
    }
  }, [canLoadOlder, hasRecentUserScrollUpIntent, onLoadOlder, scrollerRef]);

  return { scrollerRef, showJump, toBottom, detachFollow, onScroll };
}
