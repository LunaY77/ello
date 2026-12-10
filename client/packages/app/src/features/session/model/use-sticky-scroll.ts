import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type RefObject,
} from 'react';

import { getWorkbenchActions, getWorkbenchState } from '@/store/workbench';

const FOLLOW_EPSILON = 4;
const JUMP_THRESHOLD = 100;
const LOAD_THRESHOLD = 160;
const FALLBACK_RECT = { width: 800, height: 4000 };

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
  sessionId: string;
  itemCount: number;
  firstKey: string | null;
  /** 内容变化版本号（如虚拟列表总高度或草稿变化），用于在贴底时保持跟随。 */
  contentVersion?: unknown;
  canLoadOlder?: boolean;
  onLoadOlder?: () => void;
}

export interface StickyScrollResult {
  scrollerRef: RefObject<HTMLDivElement | null>;
  showJump: boolean;
  toBottom: (smooth?: boolean) => void;
  onScroll: () => void;
}

/**
 * 统一的贴底跟随与滚动位置恢复 Hook：
 * - 切回会话时恢复上次滚动位置，首次打开时滚到底部；
 * - 贴底时内容增长自动保持贴底，用户向上滚动立即解除跟随；
 * - 向上补页时保持当前视口位置不跳动。
 */
export function useStickyScroll({
  scrollerRef: externalRef,
  sessionId,
  itemCount,
  firstKey,
  contentVersion,
  canLoadOlder = false,
  onLoadOlder,
}: StickyScrollOptions): StickyScrollResult {
  const internalRef = useRef<HTMLDivElement>(null);
  const scrollerRef = externalRef ?? internalRef;
  const followingRef = useRef(true);
  const lastTopRef = useRef(0);
  const prevFirstKeyRef = useRef<string | null>(firstKey);
  const prevCountRef = useRef(itemCount);
  const prevHeightRef = useRef(0);
  const [showJump, setShowJump] = useState(false);

  const toBottom = useCallback(
    (smooth = false) => {
      const node = scrollerRef.current;
      if (!node) return;
      followingRef.current = true;
      if (smooth) node.scrollTo({ top: node.scrollHeight, behavior: 'smooth' });
      else node.scrollTop = node.scrollHeight;
    },
    [scrollerRef],
  );

  // 打开或切换会话时：恢复看过的位置，否则到底部；离开时保存滚动位置。
  useLayoutEffect(() => {
    const node = scrollerRef.current;
    if (!node) return;
    const saved = getWorkbenchState().scroll[sessionId];
    if (saved !== undefined) {
      node.scrollTop = saved;
      followingRef.current =
        node.scrollHeight - node.clientHeight - saved <= FOLLOW_EPSILON;
    } else {
      node.scrollTop = node.scrollHeight;
      followingRef.current = true;
    }
    lastTopRef.current = node.scrollTop;
    prevFirstKeyRef.current = firstKey;
    prevCountRef.current = itemCount;
    prevHeightRef.current = node.scrollHeight;
    return () => {
      getWorkbenchActions().setScroll(sessionId, node.scrollTop);
    };
    // 仅在切换会话时恢复与保存滚动位置。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sessionId]);

  // 内容变化或向上补页后：保持贴底或补偿 prepend 高度差。
  useLayoutEffect(() => {
    const node = scrollerRef.current;
    if (!node) return;
    const prepended =
      prevFirstKeyRef.current !== null &&
      firstKey !== null &&
      firstKey !== prevFirstKeyRef.current &&
      itemCount > prevCountRef.current;

    if (prepended && !followingRef.current) {
      const delta = node.scrollHeight - prevHeightRef.current;
      if (delta > 0) node.scrollTop += delta;
    } else if (followingRef.current) {
      node.scrollTop = node.scrollHeight;
    }

    lastTopRef.current = node.scrollTop;
    prevFirstKeyRef.current = firstKey;
    prevCountRef.current = itemCount;
    prevHeightRef.current = node.scrollHeight;
  }, [itemCount, firstKey, contentVersion, scrollerRef]);

  // 最近一页太短、填不满视口时自动向上补页。
  useEffect(() => {
    const node = scrollerRef.current;
    if (!node || !canLoadOlder || !onLoadOlder) return;
    if (node.scrollHeight <= node.clientHeight + LOAD_THRESHOLD) {
      onLoadOlder();
    }
  }, [canLoadOlder, onLoadOlder, itemCount, scrollerRef]);

  const onScroll = useCallback(() => {
    const node = scrollerRef.current;
    if (!node) return;
    const distance = node.scrollHeight - node.clientHeight - node.scrollTop;
    setShowJump(distance > JUMP_THRESHOLD);
    if (distance <= FOLLOW_EPSILON) followingRef.current = true;
    else if (node.scrollTop < lastTopRef.current) followingRef.current = false;
    lastTopRef.current = node.scrollTop;
    prevHeightRef.current = node.scrollHeight;
    if (canLoadOlder && onLoadOlder && node.scrollTop < LOAD_THRESHOLD) {
      onLoadOlder();
    }
  }, [canLoadOlder, onLoadOlder, scrollerRef]);

  return { scrollerRef, showJump, toBottom, onScroll };
}
