/**
 * 内嵌浏览器原生 `WebContentsView` 几何边界归一化与帧同步调度器。
 *
 * 设计动机：
 * Electron 原生 `WebContentsView.setBounds` 使用主窗口绝对逻辑坐标 `(x, y, width, height)`。
 * 仅靠 `hostEl` 自身的 `ResizeObserver` 在左侧栏折叠/展开、右侧栏开关、分屏拖动或 CSS 宽度过渡期间
 * 只改变 `rect.left/top`（或分帧动画移动）时无法触发或明显滞后，导致原生浏览器漂移覆盖中间对话区。
 *
 * 本模块提供：
 * 1. `computeNormalizedBounds`：将浮点矩形裁剪/整数化为四元组，宽/高 `<= 0` 或不可见时立即归零隐藏；
 * 2. `createBrowserBoundsSyncScheduler`：在布局变化或 CSS 过渡期间按 `requestAnimationFrame` 持续采样，
 *    仅在 `(x, y, width, height, visible)` 发生实质变化时发出一次 IPC（杜绝洪泛），
 *    并在连续多帧稳定且过渡结束后自动停止，零常驻空转。
 */

export interface BoundsRectLike {
  readonly left: number;
  readonly top: number;
  readonly width: number;
  readonly height: number;
}

export interface BrowserBoundsTuple {
  readonly x: number;
  readonly y: number;
  readonly width: number;
  readonly height: number;
  readonly visible: boolean;
}

/** 不可见或零尺寸时的归零边界常量，确保主进程绝不残留旧坐标。 */
export const HIDDEN_BROWSER_BOUNDS: Readonly<BrowserBoundsTuple> =
  Object.freeze({
    x: 0,
    y: 0,
    width: 0,
    height: 0,
    visible: false,
  });

/** 会影响几何位置/尺寸的 CSS transition 属性白名单（过滤颜色/透明度悬停动画，避免无效唤醒）。 */
export const LAYOUT_TRANSITION_PROPERTIES: ReadonlySet<string> = new Set([
  'width',
  'min-width',
  'max-width',
  'height',
  'min-height',
  'max-height',
  'flex-basis',
  'transform',
  'translate',
  'left',
  'right',
  'top',
  'bottom',
  'margin-left',
  'margin-right',
  'margin-top',
  'margin-bottom',
  'padding-left',
  'padding-right',
  'padding-top',
  'padding-bottom',
]);

/** 判断 `TransitionEvent.propertyName` 是否属于可能移动/缩放浏览器宿主的布局属性。 */
export function isLayoutTransitionProperty(propertyName: string): boolean {
  return LAYOUT_TRANSITION_PROPERTIES.has(propertyName.trim().toLowerCase());
}

/**
 * 将 `DOMRect` 归一化为整数 `(x, y, width, height, visible)`。
 * - 若 `visible` 为 false、`rect` 缺失、包含非有限数，或裁剪后宽/高 `<= 0`，统一返回 `HIDDEN_BROWSER_BOUNDS`；
 * - 若宿主局部越过左/上视口边界（`left < 0` 或 `top < 0`），按实际可见交集收缩宽高而非平移覆盖相邻区域。
 */
export function computeNormalizedBounds(
  rect: BoundsRectLike | null | undefined,
  visible: boolean,
): BrowserBoundsTuple {
  if (!visible || !rect) {
    return HIDDEN_BROWSER_BOUNDS;
  }
  const { left, top, width: rawW, height: rawH } = rect;
  if (
    !Number.isFinite(left) ||
    !Number.isFinite(top) ||
    !Number.isFinite(rawW) ||
    !Number.isFinite(rawH)
  ) {
    return HIDDEN_BROWSER_BOUNDS;
  }

  const clippedLeft = left < 0 ? 0 : left;
  const clippedTop = top < 0 ? 0 : top;
  const clippedWidth = left < 0 ? rawW + left : rawW;
  const clippedHeight = top < 0 ? rawH + top : rawH;

  if (clippedWidth <= 0 || clippedHeight <= 0) {
    return HIDDEN_BROWSER_BOUNDS;
  }

  // 采用四边对齐取整，与主进程 scaleCssBoundsToDip 叠加后显著抑制独立宽高舍入缝隙
  // （双次取整最坏理论误差：zoom=18/14 时 <= 1.07 DIP，zoom=1.5 时 <= 1.25 DIP）
  const x = Math.max(0, Math.round(clippedLeft));
  const y = Math.max(0, Math.round(clippedTop));
  const right = Math.max(x, Math.round(clippedLeft + clippedWidth));
  const bottom = Math.max(y, Math.round(clippedTop + clippedHeight));
  const width = Math.max(0, right - x);
  const height = Math.max(0, bottom - y);

  if (width <= 0 || height <= 0) {
    return HIDDEN_BROWSER_BOUNDS;
  }

  return { x, y, width, height, visible: true };
}

/** 判断两次归一化边界是否完全一致（用于精确去重，避免无意义 IPC 洪泛）。 */
export function areBoundsEqual(
  prev: BrowserBoundsTuple | null,
  next: BrowserBoundsTuple,
): boolean {
  if (prev === null) return false;
  return (
    prev.x === next.x &&
    prev.y === next.y &&
    prev.width === next.width &&
    prev.height === next.height &&
    prev.visible === next.visible
  );
}

/**
 * 收集需要注册 `ResizeObserver` 的关键布局容器集合：
 * 包含 `hostEl` 自身、向上祖先链（含分屏容器/工作区/主区）以及左右可伸缩侧栏与 `documentElement`。
 * 监听左右侧栏自身尺寸变化可确保即使 `hostEl` 宽高不变、仅发生水平平移时也立即触发重算。
 */
export function collectObservedLayoutElements(hostEl: Element): Element[] {
  const targets = new Set<Element>([hostEl]);

  let cursor: Element | null = hostEl.parentElement;
  let depth = 0;
  while (cursor && depth < 8) {
    targets.add(cursor);
    cursor = cursor.parentElement;
    depth += 1;
  }

  const doc = hostEl.ownerDocument;
  targets.add(doc.documentElement);
  const landmarkSelectors = [
    '[data-landmark="sidebar"]',
    '[data-landmark="right-panel"]',
    '[data-landmark="main"]',
    '[data-testid="bots-workspace-pane"]',
    '[data-testid="bot-space-workspace"]',
    '[data-testid="split-workbench-canvas"]',
    '[data-testid="space-pane-primary"]',
    '[data-testid="space-pane-secondary"]',
  ];
  for (const selector of landmarkSelectors) {
    const matched = doc.querySelector(selector);
    if (matched) {
      targets.add(matched);
    }
  }

  return [...targets];
}

export interface BrowserBoundsSyncSchedulerOptions {
  /** 读取当前宿主矩形；卸载或脱离文档时返回 null。 */
  measure: () => BoundsRectLike | null;
  /** 返回业务侧期望的可见性（综合 paneActive / overlay / loadError / url）。 */
  isVisible: () => boolean;
  /** 当整数边界四元组或可见态发生变化时的下发回调。 */
  onBoundsChange: (bounds: BrowserBoundsTuple) => void;
  /** 连续多少帧坐标稳定后自动停止 rAF 轮询（默认 4 帧）。 */
  defaultStableFrames?: number;
  /** 单次触发后至少追踪的帧数，覆盖 CSS 过渡尚未开始首帧的延迟（默认 4 帧）。 */
  defaultMinFrames?: number;
  /** 异常未收到 `transitionend` 时的最大安全帧上限（默认 120 帧，覆盖 120Hz 下 500ms 过渡）。 */
  maxFrames?: number;
  /** 可注入的帧调度器（默认使用全局 `requestAnimationFrame` / `cancelAnimationFrame`）。 */
  requestFrame?: (cb: () => void) => number;
  cancelFrame?: (id: number) => void;
}

export interface ScheduleSettleOptions {
  /** 覆盖本次追踪所需的连续稳定帧数。 */
  stableFrames?: number;
  /** 覆盖本次追踪的最少观察帧数。 */
  minFrames?: number;
}

export interface BrowserBoundsSyncScheduler {
  /** 立即采样一次并按需下发；`force: true` 跳过与上次相同值的去重。 */
  syncNow: (options?: { force?: boolean; visibleOverride?: boolean }) => void;
  /** 启动或续期轻量 rAF 帧同步循环，直至连续多帧坐标稳定。 */
  scheduleSettle: (options?: ScheduleSettleOptions) => void;
  /** 收到布局类 `transitionrun` 时调用：保持 rAF 帧同步直至过渡结束（受 maxFrames 安全上限保护）。 */
  notifyTransitionStart: () => void;
  /** 收到布局类 `transitionend` / `transitioncancel` 时调用：立即采样并收尾稳定帧。 */
  notifyTransitionEnd: () => void;
  /** 立即停止 rAF 循环并下发归零隐藏边界。 */
  hideNow: (options?: { force?: boolean }) => void;
  /** 清除上次下发缓存（例如原生视图重建就绪后强制刷新一次坐标）。 */
  resetLastSent: () => void;
  /** 彻底停止调度器并释放挂起帧回调。 */
  dispose: () => void;
}

/**
 * 创建可单测的 `WebContentsView` 边界同步调度器。
 * 保证：
 * - 同一 `(x, y, width, height, visible)` 绝不重复触发 `onBoundsChange`；
 * - 任何布局平移、分屏拖拽或 CSS 过渡都会逐帧追踪并在连续多帧稳定后自动休眠；
 * - 卸载或不可见时立刻终止帧循环并归零坐标。
 */
export function createBrowserBoundsSyncScheduler(
  options: BrowserBoundsSyncSchedulerOptions,
): BrowserBoundsSyncScheduler {
  const defaultStableFrames = Math.max(1, options.defaultStableFrames ?? 4);
  const defaultMinFrames = Math.max(1, options.defaultMinFrames ?? 4);
  const maxFrames = Math.max(defaultStableFrames, options.maxFrames ?? 120);

  const reqFrame =
    options.requestFrame ??
    ((cb: () => void) => {
      if (typeof requestAnimationFrame === 'function') {
        return requestAnimationFrame(cb);
      }
      const timer: unknown = setTimeout(cb, 16);
      return Number(timer);
    });
  const cancelFrame =
    options.cancelFrame ??
    ((id: number) => {
      if (typeof cancelAnimationFrame === 'function') {
        cancelAnimationFrame(id);
      } else {
        clearTimeout(id);
      }
    });

  let disposed = false;
  let rafId: number | null = null;
  let lastSent: BrowserBoundsTuple | null = null;
  let lastSample: BrowserBoundsTuple | null = null;
  let framesElapsed = 0;
  let consecutiveStable = 0;
  let targetStableFrames = defaultStableFrames;
  let targetMinFrames = defaultMinFrames;
  let activeTransitions = 0;

  const stopLoop = () => {
    if (rafId !== null) {
      cancelFrame(rafId);
      rafId = null;
    }
  };

  const emitIfNeeded = (next: BrowserBoundsTuple, force: boolean) => {
    if (disposed) return;
    if (!force && areBoundsEqual(lastSent, next)) {
      return;
    }
    lastSent = next;
    options.onBoundsChange(next);
  };

  const sampleOnce = (visibleOverride?: boolean): BrowserBoundsTuple => {
    const visible =
      visibleOverride !== undefined ? visibleOverride : options.isVisible();
    if (!visible) {
      return HIDDEN_BROWSER_BOUNDS;
    }
    return computeNormalizedBounds(options.measure(), true);
  };

  const syncNow = (syncOpts?: {
    force?: boolean;
    visibleOverride?: boolean;
  }) => {
    if (disposed) return;
    const next = sampleOnce(syncOpts?.visibleOverride);
    lastSample = next;
    emitIfNeeded(next, Boolean(syncOpts?.force));
  };

  const stepFrame = () => {
    rafId = null;
    if (disposed) return;

    framesElapsed += 1;
    const prevSample = lastSample;
    const next = sampleOnce();
    lastSample = next;

    if (areBoundsEqual(prevSample, next)) {
      consecutiveStable += 1;
    } else {
      consecutiveStable = 0;
    }

    emitIfNeeded(next, false);

    // 若当前已明确不可见且已下发归零边界，无需继续空转追帧
    if (!next.visible && activeTransitions === 0) {
      return;
    }

    const reachedSafetyCeiling = framesElapsed >= maxFrames;
    const settled =
      framesElapsed >= targetMinFrames &&
      activeTransitions === 0 &&
      consecutiveStable >= targetStableFrames;

    if (reachedSafetyCeiling) {
      activeTransitions = 0;
      return;
    }

    if (!settled) {
      rafId = reqFrame(stepFrame);
    }
  };

  const ensureLoopRunning = (settleOpts?: ScheduleSettleOptions) => {
    if (disposed) return;
    targetStableFrames = Math.max(
      1,
      settleOpts?.stableFrames ?? defaultStableFrames,
    );
    targetMinFrames = Math.max(1, settleOpts?.minFrames ?? defaultMinFrames);
    framesElapsed = 0;
    consecutiveStable = 0;
    if (rafId === null) {
      rafId = reqFrame(stepFrame);
    }
  };

  const scheduleSettle = (settleOpts?: ScheduleSettleOptions) => {
    if (disposed) return;
    // 先立即采样一次，消除首个事件到下一帧之间的 16ms 滞后
    syncNow();
    ensureLoopRunning(settleOpts);
  };

  const notifyTransitionStart = () => {
    if (disposed) return;
    activeTransitions += 1;
    syncNow();
    ensureLoopRunning({
      stableFrames: defaultStableFrames,
      minFrames: defaultMinFrames,
    });
  };

  const notifyTransitionEnd = () => {
    if (disposed) return;
    activeTransitions = Math.max(0, activeTransitions - 1);
    syncNow();
    ensureLoopRunning({ stableFrames: 2, minFrames: 2 });
  };

  const hideNow = (hideOpts?: { force?: boolean }) => {
    if (disposed) return;
    activeTransitions = 0;
    stopLoop();
    lastSample = HIDDEN_BROWSER_BOUNDS;
    emitIfNeeded(HIDDEN_BROWSER_BOUNDS, Boolean(hideOpts?.force));
  };

  const resetLastSent = () => {
    lastSent = null;
  };

  const dispose = () => {
    disposed = true;
    activeTransitions = 0;
    stopLoop();
  };

  return {
    syncNow,
    scheduleSettle,
    notifyTransitionStart,
    notifyTransitionEnd,
    hideNow,
    resetLastSent,
    dispose,
  };
}
