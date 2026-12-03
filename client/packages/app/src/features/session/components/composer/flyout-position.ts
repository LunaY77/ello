export interface FlyoutVerticalMetrics {
  /** Popover 定位容器顶边（视口坐标 px）。 */
  containerTop: number;
  /** Popover 定位容器底边（视口坐标 px）。 */
  containerBottom: number;
  /** Popover 定位容器顶部边框宽度（px）。 */
  containerBorderTop: number;
  /** 当前悬浮/聚焦行的顶边（视口坐标 px）。 */
  rowTop: number;
  /** 二级浮层实测或预估高度（px）。 */
  flyoutHeight: number;
  /** 当前视口高度（px）。 */
  viewportHeight: number;
  /** 距离视口上下边缘的最小留白（px）。 */
  viewportMargin?: number;
}

export const FLYOUT_VIEWPORT_MARGIN = 8;
export const FLYOUT_ROW_OFFSET = 6;
export const FLYOUT_ESTIMATED_HEIGHT = 200;
export const FLYOUT_REQUIRED_HORIZONTAL_SPACE = 208;

/**
 * 计算二级浮层相对 Popover 定位容器 padding-box 顶部的 `top` 偏移量（px）：
 * - 优先与当前悬浮/聚焦行顶部对齐（补偿 6px 卡片内边距）；
 * - 菜单高度不小于浮层时，将浮层限制在主菜单上下边界与视口边界的交集内；
 * - 菜单高度小于浮层时，保持浮层底边与主菜单底边齐平，并限制在视口上下边界内。
 */
export function computeFlyoutTop({
  containerTop,
  containerBottom,
  containerBorderTop,
  rowTop,
  flyoutHeight,
  viewportHeight,
  viewportMargin = FLYOUT_VIEWPORT_MARGIN,
}: FlyoutVerticalMetrics): number {
  const containerHeight = Math.max(0, containerBottom - containerTop);
  const safeFlyoutHeight = Math.max(0, flyoutHeight);
  if (containerHeight === 0 && safeFlyoutHeight === 0) {
    return 0;
  }

  const viewportMin = viewportMargin;
  const viewportMax = Math.max(
    viewportMin,
    viewportHeight - viewportMargin - safeFlyoutHeight,
  );
  const desired = rowTop - FLYOUT_ROW_OFFSET;

  let clampedViewportTop: number;
  if (containerHeight >= safeFlyoutHeight) {
    const containerMin = Math.max(viewportMin, containerTop);
    const containerMax = Math.min(
      viewportMax,
      containerBottom - safeFlyoutHeight,
    );
    clampedViewportTop =
      containerMin <= containerMax
        ? Math.min(Math.max(desired, containerMin), containerMax)
        : Math.min(Math.max(desired, viewportMin), viewportMax);
  } else {
    const bottomAligned = containerBottom - safeFlyoutHeight;
    clampedViewportTop = Math.min(
      Math.max(bottomAligned, viewportMin),
      viewportMax,
    );
  }

  return Math.round(clampedViewportTop - (containerTop + containerBorderTop));
}

export function computeFlyoutSide(
  containerLeft: number,
  containerRight: number,
  viewportWidth: number,
): 'right' | 'left' {
  const spaceRight = viewportWidth - containerRight;
  const spaceLeft = containerLeft;
  return spaceRight < FLYOUT_REQUIRED_HORIZONTAL_SPACE &&
    spaceLeft > FLYOUT_REQUIRED_HORIZONTAL_SPACE
    ? 'left'
    : 'right';
}

export function isRowVisibleInScrollContainer(
  rowTop: number,
  rowBottom: number,
  scrollTop: number,
  scrollBottom: number,
): boolean {
  const rowHeight = rowBottom - rowTop;
  const scrollHeight = scrollBottom - scrollTop;
  if (rowHeight <= 0 || scrollHeight <= 0) {
    return true;
  }
  return rowBottom > scrollTop && rowTop < scrollBottom;
}
