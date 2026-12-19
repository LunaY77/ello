import { describe, expect, it } from 'vitest';

import {
  computeDragScrollDelta,
  DRAG_SCROLL_MAX_STEP_PX,
  DRAG_SCROLL_MIN_STEP_PX,
} from './drag-scroll';

describe('computeDragScrollDelta', () => {
  const rect = { top: 100, bottom: 300 };

  it('returns 0 when container is not vertically scrollable or pointer is in the safe center zone', () => {
    expect(
      computeDragScrollDelta({
        clientY: 105,
        rect,
        scrollHeight: 200,
        clientHeight: 200,
      }),
    ).toBe(0);

    expect(
      computeDragScrollDelta({
        clientY: 200,
        rect,
        scrollHeight: 600,
        clientHeight: 200,
      }),
    ).toBe(0);
  });

  it('returns negative scroll delta near or above top edge and clamps at max speed', () => {
    const nearTop = computeDragScrollDelta({
      clientY: 112,
      rect,
      scrollHeight: 600,
      clientHeight: 200,
    });
    expect(nearTop).toBeLessThanOrEqual(-DRAG_SCROLL_MIN_STEP_PX);
    expect(nearTop).toBeGreaterThan(-DRAG_SCROLL_MAX_STEP_PX);

    const farAbove = computeDragScrollDelta({
      clientY: -100,
      rect,
      scrollHeight: 600,
      clientHeight: 200,
    });
    expect(farAbove).toBe(-DRAG_SCROLL_MAX_STEP_PX);
  });

  it('returns positive scroll delta near or below bottom edge and clamps at max speed', () => {
    const nearBottom = computeDragScrollDelta({
      clientY: 288,
      rect,
      scrollHeight: 600,
      clientHeight: 200,
    });
    expect(nearBottom).toBeGreaterThanOrEqual(DRAG_SCROLL_MIN_STEP_PX);
    expect(nearBottom).toBeLessThan(DRAG_SCROLL_MAX_STEP_PX);

    const farBelow = computeDragScrollDelta({
      clientY: 500,
      rect,
      scrollHeight: 600,
      clientHeight: 200,
    });
    expect(farBelow).toBe(DRAG_SCROLL_MAX_STEP_PX);
  });
});
