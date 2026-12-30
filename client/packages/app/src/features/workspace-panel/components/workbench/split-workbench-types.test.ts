import { describe, expect, it } from 'vitest';

import {
  CANVAS_PADDING_TOTAL,
  DROP_EDGE_THRESHOLD,
  SPLIT_GUTTER_SIZE,
  computeCanvasContentViewport,
  computeInnerWorkbenchViewport,
  computeWorkbenchPaneRects,
  resolveDropEdge,
  resolveLiveCanvasViewportMode,
  resolveTabBarInsertIndex,
} from './split-workbench-types';

import type { LayoutNode } from '@/store/workbench-layout';

describe('split-workbench-types pure layout helpers', () => {
  it('enables seamless multi-pane wide mode on live canvas >= 641px (0px outer padding + 1px divider) and falls back to narrow below 641px', () => {
    expect(CANVAS_PADDING_TOTAL).toBe(0);
    expect(SPLIT_GUTTER_SIZE).toBe(1);
    expect(resolveLiveCanvasViewportMode(918)).toBe('wide');
    expect(resolveLiveCanvasViewportMode(641)).toBe('wide');
    expect(resolveLiveCanvasViewportMode(640)).toBe('narrow');
    expect(resolveLiveCanvasViewportMode(520)).toBe('narrow');
  });

  it('computes per-split pane rects and branch-aware inner viewports accurately for 918x756 live canvas', () => {
    const liveCanvas = { width: 918, height: 756 };
    expect(computeCanvasContentViewport(liveCanvas)).toEqual({
      width: 918 - CANVAS_PADDING_TOTAL,
      height: 756 - CANVAS_PADDING_TOTAL,
    });

    const threePane: LayoutNode = {
      type: 'split',
      id: 's-1',
      dir: 'row',
      ratio: 0.5,
      a: {
        type: 'group',
        id: 'g-1',
        tabs: ['session:main'],
        active: 'session:main',
      },
      b: {
        type: 'split',
        id: 's-2',
        dir: 'col',
        ratio: 0.5,
        a: {
          type: 'group',
          id: 'g-2',
          tabs: ['file:a.ts'],
          active: 'file:a.ts',
        },
        b: { type: 'group', id: 'g-3', tabs: ['term:1'], active: 'term:1' },
      },
    };

    const rects = computeWorkbenchPaneRects(liveCanvas, threePane);
    expect(rects['g-1']).toEqual({ x: 0, y: 0, width: 458.5, height: 756 });
    expect(rects['g-2']).toEqual({
      x: 459.5,
      y: 0,
      width: 458.5,
      height: 377.5,
    });
    expect(rects['g-3']).toEqual({
      x: 459.5,
      y: 378.5,
      width: 458.5,
      height: 377.5,
    });

    // 左列再纵向拆格（形成 2×2）时，仅沿目标叶分支统计，不把并行右列已有纵向分割线叠加为 2 条
    const innerParallelCol = computeInnerWorkbenchViewport(
      liveCanvas,
      threePane,
      'bottom',
      'g-1',
    );
    expect(innerParallelCol).toEqual({
      width: 918 - CANVAS_PADDING_TOTAL - SPLIT_GUTTER_SIZE,
      height: 756 - CANVAS_PADDING_TOTAL - SPLIT_GUTTER_SIZE,
    });

    // 右上叶再纵向拆格形成串联 2 条纵向分割线时，准确扣减 2 × SPLIT_GUTTER_SIZE
    const innerSerialCol = computeInnerWorkbenchViewport(
      liveCanvas,
      threePane,
      'bottom',
      'g-2',
    );
    expect(innerSerialCol).toEqual({
      width: 918 - CANVAS_PADDING_TOTAL - SPLIT_GUTTER_SIZE,
      height: 756 - CANVAS_PADDING_TOTAL - SPLIT_GUTTER_SIZE * 2,
    });
  });

  it('uses 25% edge hot zones for resolveDropEdge and computes midpoint insertion slots for TabBar drag', () => {
    expect(DROP_EDGE_THRESHOLD).toBe(0.25);

    const rect = { left: 100, top: 200, width: 400, height: 400 };
    expect(resolveDropEdge(150, 400, rect)).toBe('left');
    expect(resolveDropEdge(450, 400, rect)).toBe('right');
    expect(resolveDropEdge(300, 240, rect)).toBe('top');
    expect(resolveDropEdge(300, 560, rect)).toBe('bottom');
    // 25%~75% 中心区域归属 center 合并
    expect(resolveDropEdge(300, 400, rect)).toBe('center');
    expect(resolveDropEdge(210, 310, rect)).toBe('center');

    const tabRects = [
      { left: 10, width: 80 }, // midpoint 50
      { left: 96, width: 80 }, // midpoint 136
      { left: 182, width: 80 }, // midpoint 222
    ];
    expect(resolveTabBarInsertIndex(20, tabRects)).toBe(0);
    expect(resolveTabBarInsertIndex(60, tabRects)).toBe(1);
    expect(resolveTabBarInsertIndex(140, tabRects)).toBe(2);
    expect(resolveTabBarInsertIndex(250, tabRects)).toBe(3);
    expect(resolveTabBarInsertIndex(100, [])).toBe(0);
  });
});
