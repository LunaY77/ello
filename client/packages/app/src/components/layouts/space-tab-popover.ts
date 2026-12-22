export const TERMINAL_CLOSE_POPOVER_WIDTH = 272;
export const TERMINAL_CLOSE_POPOVER_EDGE_PADDING = 8;

export interface TerminalClosePopoverPlacement {
  align: 'start' | 'end';
  alignOffset: number;
}

/**
 * 计算 `272px` 终端关闭确认气泡相对于 `SpaceTabBar` 容器的水平锚定方案：
 * - 当标签右侧到 `SpaceTabBar` 左边界间距足够（`>= 272 + 8`）且未超出右边界时，沿 `×` 右对齐（`align="end"`）；
 * - 当标签位于偏左位置或分屏过窄时，切换为左对齐（`align="start"`）并按 `[strip.left + 8, strip.right - 8 - 272]`
 *   夹紧 `alignOffset`，确保气泡完整落在中间工作台内，绝不向左越过左侧边栏分割线。
 */
export function computeTerminalClosePopoverPlacement({
  stripRect,
  tabRect,
  triggerRect,
  scrollableIndex,
  popoverWidth = TERMINAL_CLOSE_POPOVER_WIDTH,
  edgePadding = TERMINAL_CLOSE_POPOVER_EDGE_PADDING,
}: {
  stripRect: Pick<DOMRect, 'left' | 'right' | 'width'> | null;
  tabRect: Pick<DOMRect, 'left' | 'right' | 'width'> | null;
  triggerRect: Pick<DOMRect, 'left' | 'right' | 'width'> | null;
  scrollableIndex: number;
  popoverWidth?: number;
  edgePadding?: number;
}): TerminalClosePopoverPlacement {
  if (
    !stripRect ||
    !triggerRect ||
    stripRect.width <= 0 ||
    triggerRect.width <= 0
  ) {
    return {
      align: scrollableIndex <= 1 ? 'start' : 'end',
      alignOffset: 0,
    };
  }

  const minLeft = stripRect.left + edgePadding;
  const maxRight = stripRect.right - edgePadding;
  const endAlignedLeft = triggerRect.right - popoverWidth;
  if (endAlignedLeft >= minLeft && triggerRect.right <= maxRight) {
    return { align: 'end', alignOffset: 0 };
  }

  const preferredLeft =
    tabRect && tabRect.width > 0 ? tabRect.left : triggerRect.left;
  const maxLeft = Math.max(minLeft, maxRight - popoverWidth);
  const clampedLeft = Math.max(minLeft, Math.min(preferredLeft, maxLeft));
  return {
    align: 'start',
    alignOffset: Math.round(clampedLeft - triggerRect.left),
  };
}
