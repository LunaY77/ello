/** 指针靠近或越过滚动容器上下边缘时触发自动滚屏的缓冲带宽度（px）。 */
export const DRAG_SCROLL_EDGE_PX = 24;

/** 单帧最小滚屏步长（px）。 */
export const DRAG_SCROLL_MIN_STEP_PX = 2;

/** 单帧最大滚屏步长（px）。 */
export const DRAG_SCROLL_MAX_STEP_PX = 18;

export interface VerticalBounds {
  top: number;
  bottom: number;
}

/**
 * 计算左键拖拽选区时单帧应调整的 `scrollTop` 增量：
 * - 指针位于容器上下 `edgeZonePx` 缓冲带以内（含越出边界）时，返回与越界深度成正比的平滑步长；
 * - 指针位于容器安全中部区域或容器不可滚动时返回 `0`。
 */
export function computeDragScrollDelta(params: {
  clientY: number;
  rect: VerticalBounds;
  scrollHeight: number;
  clientHeight: number;
  edgeZonePx?: number;
  minStepPx?: number;
  maxStepPx?: number;
}): number {
  const {
    clientY,
    rect,
    scrollHeight,
    clientHeight,
    edgeZonePx = DRAG_SCROLL_EDGE_PX,
    minStepPx = DRAG_SCROLL_MIN_STEP_PX,
    maxStepPx = DRAG_SCROLL_MAX_STEP_PX,
  } = params;

  if (scrollHeight <= clientHeight || rect.bottom <= rect.top) {
    return 0;
  }

  const topThreshold = rect.top + edgeZonePx;
  const bottomThreshold = rect.bottom - edgeZonePx;
  const maxRampDepth = Math.max(1, edgeZonePx * 3);

  if (clientY < topThreshold) {
    const depth = Math.min(maxRampDepth, topThreshold - clientY);
    const ratio = depth / maxRampDepth;
    return -Math.round(minStepPx + (maxStepPx - minStepPx) * ratio);
  }

  if (clientY > bottomThreshold) {
    const depth = Math.min(maxRampDepth, clientY - bottomThreshold);
    const ratio = depth / maxRampDepth;
    return Math.round(minStepPx + (maxStepPx - minStepPx) * ratio);
  }

  return 0;
}
