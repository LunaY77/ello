// @vitest-environment jsdom
import { act, fireEvent, render, screen } from '@testing-library/react';
import { createElement, useRef } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { useStickyScroll } from './use-sticky-scroll';

import {
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
} from '@/store/workbench';

interface ScrollerMetrics {
  scrollHeight: number;
  clientHeight: number;
  clientWidth: number;
}

function attachScrollerMetrics(
  el: HTMLElement,
  metrics: ScrollerMetrics,
): void {
  Object.defineProperty(el, 'scrollHeight', {
    configurable: true,
    get: () => metrics.scrollHeight,
  });
  Object.defineProperty(el, 'clientHeight', {
    configurable: true,
    get: () => metrics.clientHeight,
  });
  Object.defineProperty(el, 'clientWidth', {
    configurable: true,
    get: () => metrics.clientWidth,
  });
}

interface HarnessProps {
  sessionId: string;
  paneActive?: boolean;
  ready?: boolean;
  itemCount: number;
  firstKey: string | null;
  contentVersion?: unknown;
  metrics: ScrollerMetrics;
  onStickToBottom?: () => void;
  onPaneReactivated?: () => void;
}

function StickyScrollHarness({
  sessionId,
  paneActive = true,
  ready = true,
  itemCount,
  firstKey,
  contentVersion = 0,
  metrics,
  onStickToBottom,
  onPaneReactivated,
}: HarnessProps) {
  const scrollerRef = useRef<HTMLDivElement>(null);
  const contentRef = useRef<HTMLDivElement>(null);

  const { showJump, toBottom, detachFollow, onScroll } = useStickyScroll({
    scrollerRef,
    contentRef,
    sessionId,
    paneActive,
    ready,
    itemCount,
    firstKey,
    contentVersion,
    onStickToBottom,
    onPaneReactivated,
  });

  return createElement(
    'div',
    null,
    createElement(
      'div',
      {
        ref: (node: HTMLDivElement | null) => {
          scrollerRef.current = node;
          if (node) attachScrollerMetrics(node, metrics);
        },
        'data-testid': 'sticky-scroller',
        'data-show-jump': showJump ? 'true' : 'false',
        onScroll,
      },
      createElement('div', {
        ref: contentRef,
        'data-testid': 'sticky-content',
      }),
    ),
    createElement(
      'button',
      {
        type: 'button',
        'data-testid': 'btn-to-bottom',
        onClick: () => {
          toBottom(false);
        },
      },
      'bottom',
    ),
    createElement(
      'button',
      {
        type: 'button',
        'data-testid': 'btn-detach',
        onClick: () => {
          detachFollow();
        },
      },
      'detach',
    ),
  );
}

describe('useStickyScroll', () => {
  let resizeCallbacks: Array<() => void> = [];
  const OriginalResizeObserver = globalThis.ResizeObserver;

  beforeEach(() => {
    resetWorkbenchState();
    resizeCallbacks = [];
    class MockResizeObserver implements ResizeObserver {
      private cb: () => void;
      constructor(cb: ResizeObserverCallback) {
        this.cb = () => {
          cb([], this);
        };
      }
      observe() {
        resizeCallbacks.push(this.cb);
      }
      unobserve() {}
      disconnect() {
        resizeCallbacks = resizeCallbacks.filter((fn) => fn !== this.cb);
      }
    }
    globalThis.ResizeObserver = MockResizeObserver;
  });

  afterEach(() => {
    globalThis.ResizeObserver = OriginalResizeObserver;
    resetWorkbenchState();
    vi.restoreAllMocks();
  });

  const triggerResizeObservers = () => {
    act(() => {
      for (const cb of [...resizeCallbacks]) {
        cb();
      }
    });
  };

  it('preserves bottom follow across paneActive false -> true transitions and ignores 0x0 scroll clamping', () => {
    const metrics: ScrollerMetrics = {
      scrollHeight: 2400,
      clientHeight: 600,
      clientWidth: 800,
    };
    const onStickToBottom = vi.fn();
    const onPaneReactivated = vi.fn();

    const { rerender } = render(
      createElement(StickyScrollHarness, {
        sessionId: 'sess-keepalive',
        paneActive: true,
        ready: true,
        itemCount: 30,
        firstKey: 'turn-1',
        metrics,
        onStickToBottom,
        onPaneReactivated,
      }),
    );

    const scroller = screen.getByTestId('sticky-scroller');
    expect(scroller.scrollTop).toBe(1800);
    expect(scroller).toHaveAttribute('data-show-jump', 'false');
    expect(onStickToBottom).toHaveBeenCalledTimes(1);

    // 切往 /b/:botId：保活容器失活并被浏览器置 w-0 h-0 夹逼 scrollTop = 0
    rerender(
      createElement(StickyScrollHarness, {
        sessionId: 'sess-keepalive',
        paneActive: false,
        ready: true,
        itemCount: 30,
        firstKey: 'turn-1',
        metrics,
        onStickToBottom,
        onPaneReactivated,
      }),
    );
    expect(getWorkbenchState().scroll['sess-keepalive']).toEqual({
      top: 1800,
      atBottom: true,
    });

    metrics.clientWidth = 0;
    metrics.clientHeight = 0;
    scroller.scrollTop = 0;
    fireEvent.scroll(scroller);
    expect(scroller).toHaveAttribute('data-show-jump', 'false');

    // 后台收到新消息导致总高增长，然后从 /b/:botId 切回 /s/:sessionId
    metrics.scrollHeight = 3200;
    metrics.clientWidth = 800;
    metrics.clientHeight = 600;
    rerender(
      createElement(StickyScrollHarness, {
        sessionId: 'sess-keepalive',
        paneActive: true,
        ready: true,
        itemCount: 34,
        firstKey: 'turn-1',
        metrics,
        onStickToBottom,
        onPaneReactivated,
      }),
    );

    expect(onPaneReactivated).toHaveBeenCalledTimes(1);
    expect(scroller.scrollTop).toBe(2600);
    expect(scroller).toHaveAttribute('data-show-jump', 'false');
  });

  it('keeps following bottom when virtual height expands or scrollTop shifts without explicit user scroll-up intent, and detaches only on user intent', () => {
    const metrics: ScrollerMetrics = {
      scrollHeight: 2000,
      clientHeight: 500,
      clientWidth: 800,
    };

    render(
      createElement(StickyScrollHarness, {
        sessionId: 'sess-expand',
        paneActive: true,
        ready: true,
        itemCount: 25,
        firstKey: 'turn-1',
        metrics,
      }),
    );

    const scroller = screen.getByTestId('sticky-scroller');
    expect(scroller.scrollTop).toBe(1500);

    // 虚拟列表测量修正导致 scrollTop 轻微回退且总高骤增（无任何 wheel/touch/pointer/key 意图）
    metrics.scrollHeight = 3400;
    scroller.scrollTop = 1480;
    fireEvent.scroll(scroller);
    expect(scroller).toHaveAttribute('data-show-jump', 'false');

    // ResizeObserver 收到内部容器尺寸增长，立刻重新贴底
    triggerResizeObservers();
    expect(scroller.scrollTop).toBe(2900);
    expect(scroller).toHaveAttribute('data-show-jump', 'false');

    // 用户显式向上滚动（wheel deltaY < 0）后上移视口，立即解除贴底跟随并展示回底按钮
    fireEvent.wheel(scroller, { deltaY: -120 });
    scroller.scrollTop = 2100;
    fireEvent.scroll(scroller);
    expect(scroller).toHaveAttribute('data-show-jump', 'true');

    // 解除跟随后再发生内容撑高，绝不强行把用户拉回底部
    metrics.scrollHeight = 4000;
    triggerResizeObservers();
    expect(scroller.scrollTop).toBe(2100);
    expect(scroller).toHaveAttribute('data-show-jump', 'true');
  });

  it('distinguishes atBottom: true (always snaps to latest bottom on re-entry) from atBottom: false (restores saved historical pixel offset)', () => {
    // 1. atBottom: true 时即使离开期间高度增长，重进仍无条件贴底
    getWorkbenchActions().setScroll('sess-at-bottom', {
      top: 1200,
      atBottom: true,
    });
    const bottomMetrics: ScrollerMetrics = {
      scrollHeight: 3600,
      clientHeight: 600,
      clientWidth: 800,
    };
    const onStickToBottom = vi.fn();

    const first = render(
      createElement(StickyScrollHarness, {
        sessionId: 'sess-at-bottom',
        paneActive: true,
        ready: true,
        itemCount: 40,
        firstKey: 'turn-1',
        metrics: bottomMetrics,
        onStickToBottom,
      }),
    );

    const bottomScroller = screen.getByTestId('sticky-scroller');
    expect(bottomScroller.scrollTop).toBe(3000);
    expect(bottomScroller).toHaveAttribute('data-show-jump', 'false');
    expect(onStickToBottom).toHaveBeenCalledTimes(1);
    first.unmount();

    // 2. atBottom: false 时精确恢复历史浏览像素并保持非贴底态
    getWorkbenchActions().setScroll('sess-mid-history', {
      top: 920,
      atBottom: false,
    });
    const historyMetrics: ScrollerMetrics = {
      scrollHeight: 3600,
      clientHeight: 600,
      clientWidth: 800,
    };

    const second = render(
      createElement(StickyScrollHarness, {
        sessionId: 'sess-mid-history',
        paneActive: true,
        ready: true,
        itemCount: 40,
        firstKey: 'turn-1',
        metrics: historyMetrics,
      }),
    );

    const historyScroller = screen.getByTestId('sticky-scroller');
    expect(historyScroller.scrollTop).toBe(920);
    expect(historyScroller).toHaveAttribute('data-show-jump', 'true');

    // 离开时仍保留 atBottom: false 与历史位置
    second.unmount();
    expect(getWorkbenchState().scroll['sess-mid-history']).toEqual({
      top: 920,
      atBottom: false,
    });
  });

  it('snaps to bottom once transcript transitions from loading to ready', () => {
    const metrics: ScrollerMetrics = {
      scrollHeight: 0,
      clientHeight: 600,
      clientWidth: 800,
    };
    const onStickToBottom = vi.fn();

    const { rerender } = render(
      createElement(StickyScrollHarness, {
        sessionId: 'sess-cold-load',
        paneActive: true,
        ready: false,
        itemCount: 0,
        firstKey: null,
        metrics,
        onStickToBottom,
      }),
    );
    expect(onStickToBottom).not.toHaveBeenCalled();

    metrics.scrollHeight = 2800;
    rerender(
      createElement(StickyScrollHarness, {
        sessionId: 'sess-cold-load',
        paneActive: true,
        ready: true,
        itemCount: 24,
        firstKey: 'turn-1',
        metrics,
        onStickToBottom,
      }),
    );

    const scroller = screen.getByTestId('sticky-scroller');
    expect(onStickToBottom).toHaveBeenCalledTimes(1);
    expect(scroller.scrollTop).toBe(2200);
    expect(scroller).toHaveAttribute('data-show-jump', 'false');
  });

  it('clears pointerDown intent on window blur and toBottom, and preserves pre-hide scroll snapshot on same-frame session switch + reactivation', () => {
    const metrics: ScrollerMetrics = {
      scrollHeight: 2400,
      clientHeight: 600,
      clientWidth: 800,
    };

    const { rerender } = render(
      createElement(StickyScrollHarness, {
        sessionId: 'sess-a',
        paneActive: true,
        ready: true,
        itemCount: 30,
        firstKey: 'turn-1',
        metrics,
      }),
    );

    const scroller = screen.getByTestId('sticky-scroller');
    expect(scroller.scrollTop).toBe(1800);

    // 1. pointerdown 后未收到 pointerup 直接触发 window blur，应清零拖动标志，不误判后续布局微调
    fireEvent.pointerDown(scroller);
    fireEvent(window, new Event('blur'));
    metrics.scrollHeight = 2600;
    scroller.scrollTop = 1790;
    fireEvent.scroll(scroller);
    expect(scroller).toHaveAttribute('data-show-jump', 'false');

    // 重新贴底，并验证 toBottom() 也会清理残留 pointerdown 态
    fireEvent.pointerDown(scroller);
    fireEvent.click(screen.getByTestId('btn-to-bottom'));
    expect(scroller.scrollTop).toBe(2000);
    metrics.scrollHeight = 2700;
    scroller.scrollTop = 1990;
    fireEvent.scroll(scroller);
    expect(scroller).toHaveAttribute('data-show-jump', 'false');
    triggerResizeObservers();
    expect(scroller.scrollTop).toBe(2100);

    // 2. sess-a 失活并被浏览器夹逼 scrollTop = 0
    rerender(
      createElement(StickyScrollHarness, {
        sessionId: 'sess-a',
        paneActive: false,
        ready: true,
        itemCount: 30,
        firstKey: 'turn-1',
        metrics,
      }),
    );
    metrics.clientWidth = 0;
    metrics.clientHeight = 0;
    scroller.scrollTop = 0;
    fireEvent.scroll(scroller);

    // 3. 同帧直接切换到 sess-b 并同时恢复 paneActive = true：sess-a 快照不得被归零覆盖
    metrics.clientWidth = 800;
    metrics.clientHeight = 600;
    metrics.scrollHeight = 1600;
    rerender(
      createElement(StickyScrollHarness, {
        sessionId: 'sess-b',
        paneActive: true,
        ready: true,
        itemCount: 18,
        firstKey: 'turn-b1',
        metrics,
      }),
    );

    expect(getWorkbenchState().scroll['sess-a']).toEqual({
      top: 2100,
      atBottom: true,
    });
    expect(scroller.scrollTop).toBe(1000);
  });
});
