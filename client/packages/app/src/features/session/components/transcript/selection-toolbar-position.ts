export const TOOLBAR_HEIGHT = 32;
export const TOOLBAR_GAP = 8;
export const VIEWPORT_MARGIN = 12;
export const DEFAULT_TOOLBAR_WIDTH = 228;

export interface TranscriptSelectionPayload {
  text: string;
  stepKey?: string;
}

export interface SelectionToolbarPosition {
  left: number;
  top: number;
  placement: 'bottom' | 'top';
}

/** 计算划词浮动胶囊的防视口裁切坐标：优先选区下方 8px，不足则自动翻转至选区上方 8px，水平严格钳制在视口内。 */
export function computeSelectionToolbarPosition(
  rect: Pick<DOMRect, 'left' | 'top' | 'bottom' | 'width'>,
  viewportWidth: number,
  viewportHeight: number,
  toolbarWidth = DEFAULT_TOOLBAR_WIDTH,
): SelectionToolbarPosition {
  const belowTop = rect.bottom + TOOLBAR_GAP;
  const overflowsBottom =
    belowTop + TOOLBAR_HEIGHT > viewportHeight - VIEWPORT_MARGIN;
  const placement: 'bottom' | 'top' = overflowsBottom ? 'top' : 'bottom';
  const rawTop = overflowsBottom
    ? rect.top - TOOLBAR_GAP - TOOLBAR_HEIGHT
    : belowTop;
  const top = Math.max(
    VIEWPORT_MARGIN,
    Math.min(rawTop, viewportHeight - TOOLBAR_HEIGHT - VIEWPORT_MARGIN),
  );

  const centerX = rect.left + rect.width / 2;
  const rawLeft = centerX - toolbarWidth / 2;
  const maxLeft = Math.max(
    VIEWPORT_MARGIN,
    viewportWidth - toolbarWidth - VIEWPORT_MARGIN,
  );
  const left = Math.max(VIEWPORT_MARGIN, Math.min(rawLeft, maxLeft));

  return { left, top, placement };
}
