import { describe, expect, it } from 'vitest';

import {
  canDropTab,
  closeTab,
  compactLayoutToMaxPanes,
  computePaneRects,
  countPanes,
  createSinglePaneLayout,
  DEFAULT_PRIMARY_SPLIT_RATIO,
  DEFAULT_SPLIT_RATIO,
  findGroupByTab,
  isSingleSessionOnly,
  listGroups,
  MAX_PANES,
  MIN_PANE_HEIGHT,
  MIN_PANE_WIDTH,
  moveTab,
  openCompareSession,
  openTabInGroup,
  openToolTab,
  pruneUnknownTabs,
  reorderTabInGroup,
  replaceLauncherTabInLayout,
  resizeSplit,
  setActiveTabInGroup,
  splitLauncherTabRightInLayout,
  type LayoutNode,
  type ViewportSize,
} from './workbench-layout';

const DESKTOP_VIEWPORT: ViewportSize = { width: 1600, height: 900 };

/** 递归冻结布局树，验证所有纯函数操作绝不原地修改输入对象。 */
function deepFreeze<T>(value: T): T {
  if (typeof value === 'object' && value !== null) {
    Object.freeze(value);
    for (const child of Object.values(value as Record<string, unknown>)) {
      deepFreeze(child);
    }
  }
  return value;
}

/** 构建标准的 4 格 2×2 网格布局树（主会话在左上 `g-1`）。 */
function buildFourPaneGrid(): LayoutNode {
  return {
    type: 'split',
    id: 's-root',
    dir: 'row',
    ratio: 0.5,
    a: {
      type: 'split',
      id: 's-left',
      dir: 'col',
      ratio: 0.5,
      a: {
        type: 'group',
        id: 'g-1',
        tabs: ['session:main'],
        active: 'session:main',
      },
      b: {
        type: 'group',
        id: 'g-2',
        tabs: ['term:1', 'term:2'],
        active: 'term:2',
      },
    },
    b: {
      type: 'split',
      id: 's-right',
      dir: 'col',
      ratio: 0.5,
      a: {
        type: 'group',
        id: 'g-3',
        tabs: ['file:src/app.ts'],
        active: 'file:src/app.ts',
      },
      b: {
        type: 'group',
        id: 'g-4',
        tabs: ['browser:preview', 'file:README.md'],
        active: 'browser:preview',
      },
    },
  };
}

describe('workbench-layout pure binary split tree engine', () => {
  it('creates single-pane layout and reports inspection helpers accurately', () => {
    const layout = createSinglePaneLayout('session:s1');

    expect(layout).toEqual({
      type: 'group',
      id: 'g-1',
      tabs: ['session:s1'],
      active: 'session:s1',
    });
    expect(MAX_PANES).toBe(4);
    expect(MIN_PANE_WIDTH).toBe(320);
    expect(MIN_PANE_HEIGHT).toBe(200);
    expect(DEFAULT_SPLIT_RATIO).toBe(0.5);

    expect(countPanes(layout)).toBe(1);
    expect(listGroups(layout)).toEqual([layout]);
    expect(findGroupByTab(layout, 'session:s1')).toEqual(layout);
    expect(findGroupByTab(layout, 'missing')).toBeNull();
    expect(isSingleSessionOnly(layout)).toBe(true);

    const twoTabSinglePane: LayoutNode = {
      type: 'group',
      id: 'g-1',
      tabs: ['session:s1', 'file:a.ts'],
      active: 'session:s1',
    };
    expect(isSingleSessionOnly(twoTabSinglePane)).toBe(false);

    const split = openToolTab(layout, 'session:s1', 'term:1');
    expect(isSingleSessionOnly(split)).toBe(false);
    expect(countPanes(split)).toBe(2);
  });

  it('computes exact pane rects for single, row/col, and 2x2 nested grids without drift', () => {
    const single = createSinglePaneLayout('session:s1');
    expect(computePaneRects(single, { width: 1200, height: 800 })).toEqual({
      'g-1': { x: 0, y: 0, width: 1200, height: 800 },
    });

    const grid = buildFourPaneGrid();
    const rects = computePaneRects(grid, { width: 1200, height: 800 });
    expect(rects).toEqual({
      'g-1': { x: 0, y: 0, width: 600, height: 400 },
      'g-2': { x: 0, y: 400, width: 600, height: 400 },
      'g-3': { x: 600, y: 0, width: 600, height: 400 },
      'g-4': { x: 600, y: 400, width: 600, height: 400 },
    });

    // 非整除比例下左右宽度严格相加等于总宽度
    const oddSplit: LayoutNode = {
      type: 'split',
      id: 's-1',
      dir: 'row',
      ratio: 1 / 3,
      a: {
        type: 'group',
        id: 'g-1',
        tabs: ['session:s1'],
        active: 'session:s1',
      },
      b: { type: 'group', id: 'g-2', tabs: ['term:1'], active: 'term:1' },
    };
    const oddRects = computePaneRects(oddSplit, { width: 961, height: 500 });
    expect((oddRects['g-1']?.width ?? 0) + (oddRects['g-2']?.width ?? 0)).toBe(
      961,
    );

    // 异常视口回退 0，不产生 NaN
    const badRects = computePaneRects(single, {
      width: Number.NaN,
      height: -50,
    });
    expect(badRects['g-1']).toEqual({ x: 0, y: 0, width: 0, height: 0 });
  });

  it('opens tool tabs by splitting right once, reusing existing tool pane, and focusing existing tabs', () => {
    const t0 = deepFreeze(createSinglePaneLayout('session:s1'));

    // 1. 尚无工具格：在会话右侧分出一格
    const t1 = deepFreeze(
      openToolTab(t0, 'session:s1', 'term:1', DESKTOP_VIEWPORT),
    );
    expect(countPanes(t1)).toBe(2);
    expect(t1.type).toBe('split');
    if (t1.type === 'split') {
      expect(t1.dir).toBe('row');
      expect(t1.ratio).toBe(DEFAULT_PRIMARY_SPLIT_RATIO);
      expect(t1.a).toEqual({
        type: 'group',
        id: 'g-1',
        tabs: ['session:s1'],
        active: 'session:s1',
      });
      expect(t1.b).toEqual({
        type: 'group',
        id: 'g-2',
        tabs: ['term:1'],
        active: 'term:1',
      });
    }

    // 2. 已有工具格：放入已有工具格并激活，不再新增第三格
    const t2 = deepFreeze(
      openToolTab(t1, 'session:s1', 'file:README.md', DESKTOP_VIEWPORT),
    );
    expect(countPanes(t2)).toBe(2);
    const toolGroup = findGroupByTab(t2, 'file:README.md');
    expect(toolGroup?.tabs).toEqual(['term:1', 'file:README.md']);
    expect(toolGroup?.active).toBe('file:README.md');

    // 3. 已开着：聚焦切回该标签，不重复添加
    const t3 = openToolTab(t2, 'session:s1', 'term:1', DESKTOP_VIEWPORT);
    expect(countPanes(t3)).toBe(2);
    const focusedGroup = findGroupByTab(t3, 'term:1');
    expect(focusedGroup?.tabs).toEqual(['term:1', 'file:README.md']);
    expect(focusedGroup?.active).toBe('term:1');

    // 4. 窄视口（无法满足 320px×2）时降级放入主会话分组，绝不拆出 <320px 的格
    const narrow = openToolTab(t0, 'session:s1', 'term:1', {
      width: 560,
      height: 800,
    });
    expect(countPanes(narrow)).toBe(1);
    expect(findGroupByTab(narrow, 'term:1')?.tabs).toEqual([
      'session:s1',
      'term:1',
    ]);
    expect(findGroupByTab(narrow, 'term:1')?.active).toBe('term:1');
  });

  it('opens compare sessions side-by-side and forbids duplicating the same session', () => {
    const t0 = deepFreeze(createSinglePaneLayout('session:s1'));

    // 禁止同一会话对照自己
    const selfCompare = openCompareSession(
      t0,
      'session:s1',
      'session:s1',
      DESKTOP_VIEWPORT,
    );
    expect(selfCompare).toBe(t0);
    expect(countPanes(selfCompare)).toBe(1);

    // 放到旁边对照
    const t1 = deepFreeze(
      openCompareSession(t0, 'session:s1', 'session:s2', DESKTOP_VIEWPORT),
    );
    expect(countPanes(t1)).toBe(2);
    expect(t1.type).toBe('split');
    if (t1.type === 'split') {
      expect(t1.dir).toBe('row');
      expect(findGroupByTab(t1.a, 'session:s1')).not.toBeNull();
      expect(findGroupByTab(t1.b, 'session:s2')).not.toBeNull();
    }

    // 在对照格再开一个工具标签后，再次对照同一会话仅切换聚焦而不重复插入
    const withToolInRight = openToolTab(
      t1,
      'session:s1',
      'file:diff.ts',
      DESKTOP_VIEWPORT,
    );
    const rightBefore = findGroupByTab(withToolInRight, 'session:s2');
    expect(rightBefore?.active).toBe('file:diff.ts');

    const refocused = openCompareSession(
      withToolInRight,
      'session:s1',
      'session:s2',
      DESKTOP_VIEWPORT,
    );
    const allTabs = listGroups(refocused).flatMap((g) => g.tabs);
    expect(allTabs.filter((id) => id === 'session:s2')).toHaveLength(1);
    expect(findGroupByTab(refocused, 'session:s2')?.active).toBe('session:s2');

    // 已满 4 格时不再突破上限，复用相邻格激活对照会话
    const full = deepFreeze(buildFourPaneGrid());
    const compareAtCap = openCompareSession(
      full,
      'session:main',
      'session:compare',
      DESKTOP_VIEWPORT,
    );
    expect(countPanes(compareAtCap)).toBe(MAX_PANES);
    expect(findGroupByTab(compareAtCap, 'session:compare')?.active).toBe(
      'session:compare',
    );
  });

  it('protects the primary session from closing and collapses emptied groups cleanly', () => {
    const single = deepFreeze(createSinglePaneLayout('session:main'));
    // 主会话永不可关闭
    expect(closeTab(single, 'session:main', 'session:main')).toBe(single);

    // 即使主会话所在格有其他标签，主会话依然不可关闭
    const split = openToolTab(single, 'session:main', 'file:a.ts');
    const withSecond = openToolTab(split, 'session:main', 'term:1');
    const frozen = deepFreeze(withSecond);

    expect(closeTab(frozen, 'session:main', 'session:main')).toBe(frozen);

    // 关闭右侧活动标签 term:1，激活切回 file:a.ts，仍为 2 格
    const afterCloseTerm = closeTab(frozen, 'term:1', 'session:main');
    expect(countPanes(afterCloseTerm)).toBe(2);
    expect(findGroupByTab(afterCloseTerm, 'file:a.ts')?.active).toBe(
      'file:a.ts',
    );

    // 关闭右侧最后一个标签 file:a.ts，右侧空组自动折叠回左侧主会话单格
    const collapsed = closeTab(afterCloseTerm, 'file:a.ts', 'session:main');
    expect(countPanes(collapsed)).toBe(1);
    expect(isSingleSessionOnly(collapsed)).toBe(true);
    expect(collapsed).toEqual({
      type: 'group',
      id: 'g-1',
      tabs: ['session:main'],
      active: 'session:main',
    });

    // 深层 4 格关闭整个右下格后折叠父级 s-right，剩余 3 格
    let grid = buildFourPaneGrid();
    grid = closeTab(grid, 'browser:preview', 'session:main');
    grid = closeTab(grid, 'file:README.md', 'session:main');
    expect(countPanes(grid)).toBe(3);
    expect(findGroupByTab(grid, 'file:src/app.ts')).not.toBeNull();
  });

  it('enforces 4-pane cap, 320x200 min size, same-group guard, merges, 4-way splits, and drag swaps', () => {
    // 1. 同组中心落点与单标签组自身拆格拦截
    const single = deepFreeze(createSinglePaneLayout('session:main'));
    expect(
      canDropTab(single, 'session:main', 'g-1', 'center', DESKTOP_VIEWPORT),
    ).toEqual({ allowed: false, reason: 'same_group' });
    expect(
      canDropTab(single, 'session:main', 'g-1', 'right', DESKTOP_VIEWPORT),
    ).toEqual({ allowed: false, reason: 'same_group' });

    // 2. 非法参数拦截
    expect(
      canDropTab(single, 'nonexistent', 'g-1', 'right', DESKTOP_VIEWPORT),
    ).toEqual({ allowed: false, reason: 'invalid' });
    expect(
      canDropTab(
        single,
        'session:main',
        'missing-group',
        'right',
        DESKTOP_VIEWPORT,
      ),
    ).toEqual({ allowed: false, reason: 'invalid' });

    // 3. 精确 320×200 最小尺寸边界校验
    const twoTabGroup: LayoutNode = deepFreeze({
      type: 'group',
      id: 'g-1',
      tabs: ['session:main', 'file:a.ts'],
      active: 'session:main',
    });
    // 水平拆格边界：640px 恰好 320+320 允许，639px 为 319.5<320 拒绝
    expect(
      canDropTab(twoTabGroup, 'file:a.ts', 'g-1', 'right', {
        width: 640,
        height: 200,
      }),
    ).toEqual({ allowed: true });
    expect(
      canDropTab(twoTabGroup, 'file:a.ts', 'g-1', 'right', {
        width: 639,
        height: 200,
      }),
    ).toEqual({ allowed: false, reason: 'min_size' });
    // 垂直拆格边界：400px 恰好 200+200 允许，399px 为 199.5<200 拒绝
    expect(
      canDropTab(twoTabGroup, 'file:a.ts', 'g-1', 'bottom', {
        width: 320,
        height: 400,
      }),
    ).toEqual({ allowed: true });
    expect(
      canDropTab(twoTabGroup, 'file:a.ts', 'g-1', 'bottom', {
        width: 320,
        height: 399,
      }),
    ).toEqual({ allowed: false, reason: 'min_size' });

    // 被拒绝的 moveTab 原样返回原树不破坏布局
    expect(
      moveTab(twoTabGroup, 'file:a.ts', 'g-1', 'right', {
        width: 639,
        height: 200,
      }),
    ).toBe(twoTabGroup);

    // 4. 从多标签组四向拆格（top / left / bottom / right）
    const splitLeft = moveTab(
      twoTabGroup,
      'file:a.ts',
      'g-1',
      'left',
      DESKTOP_VIEWPORT,
    );
    expect(countPanes(splitLeft)).toBe(2);
    expect(splitLeft.type).toBe('split');
    if (splitLeft.type === 'split') {
      expect(splitLeft.dir).toBe('row');
      expect(findGroupByTab(splitLeft.a, 'file:a.ts')).not.toBeNull();
      expect(findGroupByTab(splitLeft.b, 'session:main')).not.toBeNull();
    }

    // 5. 单标签格拖拽换位与旋转（左->下，原组自动折叠，仍保持 2 格）
    const rotated = moveTab(
      splitLeft,
      'file:a.ts',
      'g-1',
      'bottom',
      DESKTOP_VIEWPORT,
    );
    expect(countPanes(rotated)).toBe(2);
    expect(rotated.type).toBe('split');
    if (rotated.type === 'split') {
      expect(rotated.dir).toBe('col');
      expect(findGroupByTab(rotated.a, 'session:main')).not.toBeNull();
      expect(findGroupByTab(rotated.b, 'file:a.ts')).not.toBeNull();
    }

    // 6. 中心合并：把单标签格并入目标格，源格折叠回单格
    const merged = moveTab(
      rotated,
      'file:a.ts',
      'g-1',
      'center',
      DESKTOP_VIEWPORT,
    );
    expect(countPanes(merged)).toBe(1);
    expect(findGroupByTab(merged, 'file:a.ts')?.tabs).toEqual([
      'session:main',
      'file:a.ts',
    ]);
    expect(findGroupByTab(merged, 'file:a.ts')?.active).toBe('file:a.ts');

    // 7. 4 格上限拦截 vs 单标签格满 4 格时的拖换位允许
    const full = deepFreeze(buildFourPaneGrid());
    // g-2 有 2 个标签，拆出 term:1 会变成 5 格 -> max_panes 拒绝
    expect(
      canDropTab(full, 'term:1', 'g-3', 'right', { width: 2400, height: 1200 }),
    ).toEqual({ allowed: false, reason: 'max_panes' });
    expect(
      moveTab(full, 'term:1', 'g-3', 'right', { width: 2400, height: 1200 }),
    ).toBe(full);

    // g-2 的 term:1 合并到 g-3 中心不增加格数 -> 允许
    expect(
      canDropTab(full, 'term:1', 'g-3', 'center', DESKTOP_VIEWPORT),
    ).toEqual({ allowed: true });

    // g-3 只有 1 个标签（file:src/app.ts），拖到 g-1 上方换位会先折叠 g-3 再拆 g-1，净格数仍为 4 -> 允许！
    expect(
      canDropTab(full, 'file:src/app.ts', 'g-1', 'top', {
        width: 1600,
        height: 1200,
      }),
    ).toEqual({ allowed: true });
    const repositioned = moveTab(full, 'file:src/app.ts', 'g-1', 'top', {
      width: 1600,
      height: 1200,
    });
    expect(countPanes(repositioned)).toBe(4);
    const rectsAfter = computePaneRects(repositioned, {
      width: 1600,
      height: 1200,
    });
    for (const rect of Object.values(rectsAfter)) {
      expect(rect.width).toBeGreaterThanOrEqual(MIN_PANE_WIDTH);
      expect(rect.height).toBeGreaterThanOrEqual(MIN_PANE_HEIGHT);
    }
  });

  it('clamps resizeSplit strictly so no leaf drops below 320x200 even across nested splits', () => {
    const simpleRow: LayoutNode = deepFreeze({
      type: 'split',
      id: 's-1',
      dir: 'row',
      ratio: 0.5,
      a: {
        type: 'group',
        id: 'g-1',
        tabs: ['session:s1'],
        active: 'session:s1',
      },
      b: { type: 'group', id: 'g-2', tabs: ['term:1'], active: 'term:1' },
    });

    // 1280px 宽 -> 允许比例区间 [320/1280 = 0.25, 1 - 320/1280 = 0.75]
    const tooLeft = resizeSplit(simpleRow, 's-1', 0.05, {
      width: 1280,
      height: 800,
    });
    expect(tooLeft.type === 'split' ? tooLeft.ratio : -1).toBeCloseTo(0.25, 6);
    expect(
      computePaneRects(tooLeft, { width: 1280, height: 800 })['g-1']?.width,
    ).toBeCloseTo(320, 6);

    const tooRight = resizeSplit(simpleRow, 's-1', 0.98, {
      width: 1280,
      height: 800,
    });
    expect(tooRight.type === 'split' ? tooRight.ratio : -1).toBeCloseTo(
      0.75,
      6,
    );
    expect(
      computePaneRects(tooRight, { width: 1280, height: 800 })['g-2']?.width,
    ).toBeCloseTo(320, 6);

    // 嵌套横拆：右侧内部 ratio=0.5 有 2 个并排叶节点，右侧整体至少需要 640px！
    const nestedRow: LayoutNode = deepFreeze({
      type: 'split',
      id: 's-outer',
      dir: 'row',
      ratio: 0.4,
      a: {
        type: 'group',
        id: 'g-1',
        tabs: ['session:s1'],
        active: 'session:s1',
      },
      b: {
        type: 'split',
        id: 's-inner',
        dir: 'row',
        ratio: 0.5,
        a: { type: 'group', id: 'g-2', tabs: ['term:1'], active: 'term:1' },
        b: {
          type: 'group',
          id: 'g-3',
          tabs: ['file:a.ts'],
          active: 'file:a.ts',
        },
      },
    });
    // 1280px 总宽下，右侧至少 640px => s-outer.ratio 最大只能到 0.5
    const clampedNested = resizeSplit(nestedRow, 's-outer', 0.7, {
      width: 1280,
      height: 800,
    });
    expect(
      clampedNested.type === 'split' ? clampedNested.ratio : -1,
    ).toBeCloseTo(0.5, 6);
    const nestedRects = computePaneRects(clampedNested, {
      width: 1280,
      height: 800,
    });
    for (const rect of Object.values(nestedRects)) {
      expect(rect.width).toBeGreaterThanOrEqual(MIN_PANE_WIDTH - 1e-6);
      expect(rect.height).toBeGreaterThanOrEqual(MIN_PANE_HEIGHT - 1e-6);
    }

    // 垂直切分钳制（height=600 -> 最小比例 200/600 = 1/3）
    const simpleCol: LayoutNode = deepFreeze({
      type: 'split',
      id: 's-col',
      dir: 'col',
      ratio: 0.5,
      a: {
        type: 'group',
        id: 'g-1',
        tabs: ['session:s1'],
        active: 'session:s1',
      },
      b: { type: 'group', id: 'g-2', tabs: ['term:1'], active: 'term:1' },
    });
    const clampedCol = resizeSplit(simpleCol, 's-col', 0.1, {
      width: 1000,
      height: 600,
    });
    expect(
      computePaneRects(clampedCol, { width: 1000, height: 600 })['g-1']?.height,
    ).toBeCloseTo(200, 6);

    // 视口已经窄到无法满足最小尺寸或输入 NaN / 未知 splitId 时原样返回
    expect(
      resizeSplit(simpleRow, 's-1', 0.4, { width: 500, height: 800 }),
    ).toBe(simpleRow);
    expect(
      resizeSplit(simpleRow, 's-1', Number.NaN, { width: 1280, height: 800 }),
    ).toBe(simpleRow);
    expect(
      resizeSplit(simpleRow, 'missing', 0.4, { width: 1280, height: 800 }),
    ).toBe(simpleRow);
  });

  it('switches active tab in group only when group and tab are valid', () => {
    const grid = deepFreeze(buildFourPaneGrid());
    const updated = setActiveTabInGroup(grid, 'g-2', 'term:1');
    expect(findGroupByTab(updated, 'term:1')?.active).toBe('term:1');

    // 已激活或不存在的 tabId / groupId 返回原引用
    expect(setActiveTabInGroup(updated, 'g-2', 'term:1')).toBe(updated);
    expect(setActiveTabInGroup(grid, 'g-2', 'file:src/app.ts')).toBe(grid);
    expect(setActiveTabInGroup(grid, 'g-missing', 'term:1')).toBe(grid);
  });

  it('compacts 4-pane layout to max 2 panes for 960-1279px viewports without losing any tab', () => {
    const grid = deepFreeze(buildFourPaneGrid());
    const originalTabs = listGroups(grid).flatMap((g) => g.tabs);

    const compacted = compactLayoutToMaxPanes(grid, 'session:main', 2);
    expect(countPanes(compacted)).toBe(2);

    const groups = listGroups(compacted);
    expect(groups).toHaveLength(2);
    // 主会话保留在原主格 g-1，不被污染
    expect(groups[0]?.id).toBe('g-1');
    expect(groups[0]?.tabs).toEqual(['session:main']);
    // 被折出的 g-3 与 g-4 的全部工具标签合并进保留的工具格 g-2，无一丢失
    expect(groups[1]?.id).toBe('g-2');
    expect(groups[1]?.tabs).toEqual([
      'term:1',
      'term:2',
      'file:src/app.ts',
      'browser:preview',
      'file:README.md',
    ]);
    expect(groups[1]?.active).toBe('term:2');

    const compactedTabs = groups.flatMap((g) => g.tabs);
    expect(new Set(compactedTabs)).toEqual(new Set(originalTabs));
    expect(compactedTabs).toHaveLength(originalTabs.length);

    // 即使主会话位于最右侧叶节点，仍优先保护主会话所在格并合并工具标签到保留的工具格
    const mainOnRight = compactLayoutToMaxPanes(grid, 'browser:preview', 2);
    expect(countPanes(mainOnRight)).toBe(2);
    expect(findGroupByTab(mainOnRight, 'browser:preview')?.id).toBe('g-4');
    const rightCompactedTabs = listGroups(mainOnRight).flatMap((g) => g.tabs);
    expect(new Set(rightCompactedTabs)).toEqual(new Set(originalTabs));
    expect(rightCompactedTabs).toHaveLength(originalTabs.length);

    // 收缩至 1 格时全部标签合并进主会话格，零丢失
    const onePane = compactLayoutToMaxPanes(grid, 'session:main', 1);
    expect(countPanes(onePane)).toBe(1);
    expect(listGroups(onePane)[0]?.tabs).toEqual(originalTabs);

    // 已满足上限时原样返回
    expect(compactLayoutToMaxPanes(compacted, 'session:main', 2)).toBe(
      compacted,
    );
  });

  it('prunes unknown tabs, collapses empty groups, and always preserves protectedSessionTabId', () => {
    const grid = deepFreeze(buildFourPaneGrid());
    // 故意不把 session:main 放入 validTabIds，验证主会话仍受铁律保护
    const valid = new Set<string>(['term:1', 'file:README.md']);

    const pruned = pruneUnknownTabs(grid, valid, 'session:main');
    expect(countPanes(pruned)).toBe(3);
    expect(findGroupByTab(pruned, 'session:main')?.tabs).toEqual([
      'session:main',
    ]);
    expect(findGroupByTab(pruned, 'term:1')).toEqual({
      type: 'group',
      id: 'g-2',
      tabs: ['term:1'],
      active: 'term:1',
    });
    // g-3 的 file:src/app.ts 被清洗后自动折叠
    expect(findGroupByTab(pruned, 'file:src/app.ts')).toBeNull();
    // g-4 剩余 file:README.md，active 从已删除的 browser:preview 自动切过去
    expect(findGroupByTab(pruned, 'file:README.md')).toEqual({
      type: 'group',
      id: 'g-4',
      tabs: ['file:README.md'],
      active: 'file:README.md',
    });

    // 当全部非主会话标签都失效时折叠为单主会话格
    const allInvalid = pruneUnknownTabs(
      grid,
      new Set<string>(),
      'session:main',
    );
    expect(allInvalid).toEqual({
      type: 'group',
      id: 'g-1',
      tabs: ['session:main'],
      active: 'session:main',
    });

    // 无失效标签时保持原树引用不变
    const allValid = new Set(listGroups(grid).flatMap((g) => g.tabs));
    expect(pruneUnknownTabs(grid, allValid, 'session:main')).toBe(grid);

    // 损坏树缺失 protectedSessionTabId 但仍有其他合法标签时，兜底补回首个叶分组
    const corruptedMissingProtected: LayoutNode = deepFreeze({
      type: 'split',
      id: 's-corrupt',
      dir: 'row',
      ratio: 0.5,
      a: {
        type: 'group',
        id: 'g-stale',
        tabs: ['stale:dead'],
        active: 'stale:dead',
      },
      b: {
        type: 'group',
        id: 'g-live',
        tabs: ['term:1'],
        active: 'term:1',
      },
    });
    const repaired = pruneUnknownTabs(
      corruptedMissingProtected,
      new Set<string>(['term:1']),
      'session:main',
    );
    expect(countPanes(repaired)).toBe(1);
    expect(repaired).toEqual({
      type: 'group',
      id: 'g-live',
      tabs: ['session:main', 'term:1'],
      active: 'term:1',
    });
  });

  it('guards against __proto__/constructor/prototype keys and handles 4-way same_group, NaN ratio, and fractional viewports', () => {
    // 1. 原型污染键防线：computePaneRects 安全写入自有属性，不污染原型链
    const pollutedTree: LayoutNode = deepFreeze({
      type: 'split',
      id: 's-1',
      dir: 'row',
      ratio: 0.5,
      a: {
        type: 'group',
        id: '__proto__',
        tabs: ['session:main'],
        active: 'session:main',
      },
      b: {
        type: 'group',
        id: 'constructor',
        tabs: ['term:1'],
        active: 'term:1',
      },
    });
    const rects = computePaneRects(pollutedTree, { width: 1000, height: 600 });
    expect(Object.getPrototypeOf(rects)).toBe(Object.prototype);
    expect(Object.prototype.hasOwnProperty.call(rects, '__proto__')).toBe(true);
    expect(Object.prototype.hasOwnProperty.call(rects, 'constructor')).toBe(
      true,
    );
    expect(Object.getOwnPropertyDescriptor(rects, '__proto__')?.value).toEqual({
      x: 0,
      y: 0,
      width: 500,
      height: 600,
    });
    expect(
      Object.getOwnPropertyDescriptor(rects, 'constructor')?.value,
    ).toEqual({
      x: 500,
      y: 0,
      width: 500,
      height: 600,
    });
    expect(({} as Record<string, unknown>).width).toBeUndefined();

    // 交互操作对原型保留键直接拒绝
    expect(
      canDropTab(
        pollutedTree,
        'session:main',
        '__proto__',
        'right',
        DESKTOP_VIEWPORT,
      ),
    ).toEqual({ allowed: false, reason: 'invalid' });
    expect(
      canDropTab(
        pollutedTree,
        'constructor',
        'g-1',
        'center',
        DESKTOP_VIEWPORT,
      ),
    ).toEqual({ allowed: false, reason: 'invalid' });
    const clean = deepFreeze(createSinglePaneLayout('session:main'));
    expect(openToolTab(clean, 'session:main', '__proto__')).toBe(clean);
    expect(openCompareSession(clean, 'session:main', 'prototype')).toBe(clean);
    expect(setActiveTabInGroup(clean, 'constructor', 'session:main')).toBe(
      clean,
    );

    // 2. 单标签组向自身四个方向及中心拖拽均返回 same_group
    for (const edge of ['left', 'right', 'top', 'bottom', 'center'] as const) {
      expect(
        canDropTab(clean, 'session:main', 'g-1', edge, DESKTOP_VIEWPORT),
      ).toEqual({ allowed: false, reason: 'same_group' });
      expect(
        moveTab(clean, 'session:main', 'g-1', edge, DESKTOP_VIEWPORT),
      ).toBe(clean);
    }

    // 3. 分割节点 ratio 为 NaN 时 computePaneRects 与 resizeSplit 安全回退 0.5，零 NaN 输出
    const nanSplit: LayoutNode = deepFreeze({
      type: 'split',
      id: 's-nan',
      dir: 'row',
      ratio: Number.NaN,
      a: {
        type: 'group',
        id: 'g-1',
        tabs: ['session:main'],
        active: 'session:main',
      },
      b: {
        type: 'group',
        id: 'g-2',
        tabs: ['term:1'],
        active: 'term:1',
      },
    });
    const nanRects = computePaneRects(nanSplit, { width: 1000, height: 500 });
    expect(nanRects['g-1']).toEqual({ x: 0, y: 0, width: 500, height: 500 });
    expect(nanRects['g-2']).toEqual({ x: 500, y: 0, width: 500, height: 500 });
    const resizedFromNan = resizeSplit(nanSplit, 's-nan', 0.4, {
      width: 1000,
      height: 500,
    });
    expect(resizedFromNan.type === 'split' ? resizedFromNan.ratio : -1).toBe(
      0.4,
    );

    // 4. 非整数视口（小数像素）下的尺寸守恒、落点校验与比例钳制
    const fractionalViewport: ViewportSize = { width: 1279.5, height: 719.75 };
    const fracRects = computePaneRects(nanSplit, fractionalViewport);
    expect(
      (fracRects['g-1']?.width ?? 0) + (fracRects['g-2']?.width ?? 0),
    ).toBe(1279.5);
    expect(fracRects['g-1']?.height).toBe(719.75);

    const twoTab: LayoutNode = deepFreeze({
      type: 'group',
      id: 'g-1',
      tabs: ['session:main', 'file:a.ts'],
      active: 'session:main',
    });
    expect(
      canDropTab(twoTab, 'file:a.ts', 'g-1', 'right', {
        width: 640.5,
        height: 400.25,
      }),
    ).toEqual({ allowed: true });
    expect(
      canDropTab(twoTab, 'file:a.ts', 'g-1', 'right', {
        width: 639.5,
        height: 400.25,
      }),
    ).toEqual({ allowed: false, reason: 'min_size' });
    const fracResized = resizeSplit(
      nanSplit,
      's-nan',
      0.05,
      fractionalViewport,
    );
    const fracAfter = computePaneRects(fracResized, fractionalViewport);
    expect(fracAfter['g-1']?.width).toBeCloseTo(MIN_PANE_WIDTH, 6);
    expect(
      (fracAfter['g-1']?.width ?? 0) + (fracAfter['g-2']?.width ?? 0),
    ).toBeCloseTo(1279.5, 6);
  });

  it('reorders tabs within a group with boundary clamping, protected tab support, and cross-group indexed insert', () => {
    const layout: LayoutNode = deepFreeze({
      type: 'split',
      id: 's-1',
      dir: 'row',
      ratio: 0.5,
      a: {
        type: 'group',
        id: 'g-1',
        tabs: ['session:main', 'file:a.ts', 'term:1'],
        active: 'session:main',
      },
      b: {
        type: 'group',
        id: 'g-2',
        tabs: ['browser:preview'],
        active: 'browser:preview',
      },
    });

    // 同栏把末尾标签移到最前，保留 active 有效且不丢受保护主会话标签
    const movedFirst = reorderTabInGroup(layout, 'g-1', 'term:1', 0);
    expect(findGroupByTab(movedFirst, 'term:1')?.tabs).toEqual([
      'term:1',
      'session:main',
      'file:a.ts',
    ]);
    expect(findGroupByTab(movedFirst, 'session:main')?.active).toBe(
      'session:main',
    );

    // 主会话标签允许参与组内重排，负数与越界索引自动钳制
    const mainToEnd = reorderTabInGroup(layout, 'g-1', 'session:main', 99);
    expect(findGroupByTab(mainToEnd, 'session:main')?.tabs).toEqual([
      'file:a.ts',
      'term:1',
      'session:main',
    ]);
    const backToStart = reorderTabInGroup(mainToEnd, 'g-1', 'session:main', -5);
    expect(findGroupByTab(backToStart, 'session:main')?.tabs).toEqual([
      'session:main',
      'file:a.ts',
      'term:1',
    ]);

    // 原位不动、非法索引或原型保留键均原样返回原引用
    expect(reorderTabInGroup(layout, 'g-1', 'file:a.ts', 1)).toBe(layout);
    expect(reorderTabInGroup(layout, 'g-1', 'file:a.ts', Number.NaN)).toBe(
      layout,
    );
    expect(reorderTabInGroup(layout, '__proto__', 'file:a.ts', 0)).toBe(layout);
    expect(reorderTabInGroup(layout, 'g-1', 'missing', 0)).toBe(layout);

    // 跨栏中心合入支持指定插入索引（插入到 g-1 索引 1，原单标签格 g-2 自动折叠）
    const insertedMid = moveTab(
      layout,
      'browser:preview',
      'g-1',
      'center',
      DESKTOP_VIEWPORT,
      MAX_PANES,
      0,
      1,
    );
    expect(countPanes(insertedMid)).toBe(1);
    expect(findGroupByTab(insertedMid, 'browser:preview')?.tabs).toEqual([
      'session:main',
      'browser:preview',
      'file:a.ts',
      'term:1',
    ]);
    expect(findGroupByTab(insertedMid, 'browser:preview')?.active).toBe(
      'browser:preview',
    );
  });

  it('deducts per-split gutters recursively so 902x740 content allows left-1 + right-2 and 2x2 while rejecting 3 horizontal columns', () => {
    // 1200×800 默认桌面窗扣除 272px 侧栏与 10px 外距后画布宽 918×756，扣 16px 画布内边距后净内容区 902×740
    const contentViewport: ViewportSize = { width: 902, height: 740 };
    const gutter = 8;

    const twoPane: LayoutNode = deepFreeze({
      type: 'split',
      id: 's-1',
      dir: 'row',
      ratio: 0.5,
      a: {
        type: 'group',
        id: 'g-1',
        tabs: ['session:main', 'file:left.ts'],
        active: 'session:main',
      },
      b: {
        type: 'group',
        id: 'g-2',
        tabs: ['file:right.ts', 'term:1'],
        active: 'file:right.ts',
      },
    });

    // 右栏纵向拆出第 3 格（左 1 + 右上下 2）：每格宽 447 >= 320，右侧每格高 366 >= 200 -> 允许
    expect(
      canDropTab(
        twoPane,
        'term:1',
        'g-2',
        'bottom',
        contentViewport,
        MAX_PANES,
        gutter,
      ),
    ).toEqual({ allowed: true });

    const threePane = moveTab(
      twoPane,
      'term:1',
      'g-2',
      'bottom',
      contentViewport,
      MAX_PANES,
      gutter,
    );
    expect(countPanes(threePane)).toBe(3);
    const rects3 = computePaneRects(threePane, contentViewport, gutter);
    expect(rects3['g-1']).toEqual({ x: 0, y: 0, width: 447, height: 740 });
    expect(rects3['g-2']).toEqual({ x: 455, y: 0, width: 447, height: 366 });
    expect(rects3['g-3']).toEqual({ x: 455, y: 374, width: 447, height: 366 });

    // 左栏继续纵向拆出第 4 格（2×2 四格）：每格 447×366 -> 允许
    expect(
      canDropTab(
        threePane,
        'file:left.ts',
        'g-1',
        'bottom',
        contentViewport,
        MAX_PANES,
        gutter,
      ),
    ).toEqual({ allowed: true });
    const fourPane = moveTab(
      threePane,
      'file:left.ts',
      'g-1',
      'bottom',
      contentViewport,
      MAX_PANES,
      gutter,
    );
    expect(countPanes(fourPane)).toBe(4);
    for (const rect of Object.values(
      computePaneRects(fourPane, contentViewport, gutter),
    )) {
      expect(rect.width).toBe(447);
      expect(rect.height).toBe(366);
    }

    // 902px 净宽下横向再拆第 3 列（右列 447px -> (447-8)/2 = 219.5 < 320）-> 真实几何拒绝
    expect(
      canDropTab(
        twoPane,
        'term:1',
        'g-2',
        'right',
        contentViewport,
        MAX_PANES,
        gutter,
      ),
    ).toEqual({ allowed: false, reason: 'min_size' });

    // 带逐层 gutter 的 resizeSplit 钳制：左右列均不低于 320px
    const clampedRow = resizeSplit(
      threePane,
      's-1',
      0.1,
      contentViewport,
      gutter,
    );
    const clampedRects = computePaneRects(clampedRow, contentViewport, gutter);
    expect(clampedRects['g-1']?.width).toBeCloseTo(MIN_PANE_WIDTH, 6);
    expect(
      (clampedRects['g-1']?.width ?? 0) +
        gutter +
        (clampedRects['g-2']?.width ?? 0),
    ).toBeCloseTo(contentViewport.width, 6);
  });

  it('opens launcher tabs inside a target group, replaces them in-place, and splits right while destroying transient launchers', () => {
    const single = deepFreeze(createSinglePaneLayout('session:main'));

    // 1. openTabInGroup appends transient launcher tab into g-1 without duplicating
    const withLauncher = deepFreeze(
      openTabInGroup(single, 'g-1', 'launcher:g-1'),
    );
    expect(isSingleSessionOnly(withLauncher)).toBe(false);
    expect(findGroupByTab(withLauncher, 'launcher:g-1')?.tabs).toEqual([
      'session:main',
      'launcher:g-1',
    ]);
    expect(findGroupByTab(withLauncher, 'launcher:g-1')?.active).toBe(
      'launcher:g-1',
    );

    // Re-calling openTabInGroup is idempotent and preserves tab count
    const idempotent = openTabInGroup(withLauncher, 'g-1', 'launcher:g-1');
    expect(findGroupByTab(idempotent, 'launcher:g-1')?.tabs).toEqual([
      'session:main',
      'launcher:g-1',
    ]);

    // Defense-in-depth: openTabInGroup never duplicates a tabId that already lives in another group
    const twoPanesWithLauncherInRight: LayoutNode = deepFreeze({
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
        type: 'group',
        id: 'g-2',
        tabs: ['file:a.ts', 'launcher:g-1'],
        active: 'file:a.ts',
      },
    });
    const dedupCrossGroup = openTabInGroup(
      twoPanesWithLauncherInRight,
      'g-1',
      'launcher:g-1',
    );
    const allTabsAfterCross = listGroups(dedupCrossGroup).flatMap(
      (g) => g.tabs,
    );
    expect(
      allTabsAfterCross.filter((id) => id === 'launcher:g-1'),
    ).toHaveLength(1);
    expect(findGroupByTab(dedupCrossGroup, 'launcher:g-1')?.active).toBe(
      'launcher:g-1',
    );

    // 2. replaceLauncherTabInLayout promotes launcher in-place with zero leftover launcher tab
    const replaced = deepFreeze(
      replaceLauncherTabInLayout(
        withLauncher,
        'launcher:g-1',
        'term:1',
        'session:main',
      ),
    );
    expect(findGroupByTab(replaced, 'launcher:g-1')).toBeNull();
    expect(findGroupByTab(replaced, 'term:1')?.tabs).toEqual([
      'session:main',
      'term:1',
    ]);
    expect(findGroupByTab(replaced, 'term:1')?.active).toBe('term:1');

    // If replacement tab already exists in another group, launcher is removed and existing tab is activated
    const splitWithFile = deepFreeze(
      openToolTab(single, 'session:main', 'file:a.ts', DESKTOP_VIEWPORT),
    );
    const splitWithLauncherInLeft = deepFreeze(
      openTabInGroup(splitWithFile, 'g-1', 'launcher:g-1'),
    );
    const dedupReplaced = replaceLauncherTabInLayout(
      splitWithLauncherInLeft,
      'launcher:g-1',
      'file:a.ts',
      'session:main',
    );
    expect(findGroupByTab(dedupReplaced, 'launcher:g-1')).toBeNull();
    expect(
      listGroups(dedupReplaced)
        .flatMap((g) => g.tabs)
        .filter((id) => id === 'file:a.ts'),
    ).toHaveLength(1);
    expect(findGroupByTab(dedupReplaced, 'file:a.ts')?.active).toBe(
      'file:a.ts',
    );

    // 3. splitLauncherTabRightInLayout destroys launcher and opens target in a right split pane
    const splitRight = splitLauncherTabRightInLayout(
      withLauncher,
      'launcher:g-1',
      'browser:1',
      'session:main',
      { viewport: DESKTOP_VIEWPORT },
    );
    expect(findGroupByTab(splitRight, 'launcher:g-1')).toBeNull();
    expect(countPanes(splitRight)).toBe(2);
    expect(findGroupByTab(splitRight, 'session:main')?.id).toBe('g-1');
    expect(findGroupByTab(splitRight, 'browser:1')?.id).not.toBe('g-1');

    // Narrow viewport falls back cleanly without breaking 320px minimum pane width
    const narrowSplit = splitLauncherTabRightInLayout(
      withLauncher,
      'launcher:g-1',
      'browser:1',
      'session:main',
      { viewport: { width: 520, height: 700 } },
    );
    expect(findGroupByTab(narrowSplit, 'launcher:g-1')).toBeNull();
    expect(countPanes(narrowSplit)).toBe(1);
    expect(findGroupByTab(narrowSplit, 'browser:1')?.active).toBe('browser:1');

    // Exact 8px gutter boundary: 648px content width splits into 320 + 8 + 320 (allowed), 647px falls back (319.5 < 320)
    const exactGutterAllowed = splitLauncherTabRightInLayout(
      withLauncher,
      'launcher:g-1',
      'browser:1',
      'session:main',
      { viewport: { width: 648, height: 700 }, gutterSize: 8 },
    );
    expect(countPanes(exactGutterAllowed)).toBe(2);
    const exactGutterBlocked = splitLauncherTabRightInLayout(
      withLauncher,
      'launcher:g-1',
      'browser:1',
      'session:main',
      { viewport: { width: 647, height: 700 }, gutterSize: 8 },
    );
    expect(countPanes(exactGutterBlocked)).toBe(1);
    expect(findGroupByTab(exactGutterBlocked, 'browser:1')?.active).toBe(
      'browser:1',
    );
  });

  it('falls back from 1.24fr:1fr to 0.5 at 700px and downgrades to a single pane at <=640px', () => {
    const base = createSinglePaneLayout('session:main');
    const narrowFallbackViewport = { width: 700, height: 700 };

    // At 700px with 8px gutter: 692 * (1 - 1.24/2.24) = 308.9px < 320px, while 692 * 0.5 = 346px >= 320px
    const openedTool = openToolTab(
      base,
      'session:main',
      'file:a.ts',
      narrowFallbackViewport,
      8,
    );
    expect(countPanes(openedTool)).toBe(2);
    expect(openedTool.type).toBe('split');
    if (openedTool.type === 'split') {
      expect(openedTool.ratio).toBe(0.5);
    }

    const openedCompare = openCompareSession(
      base,
      'session:main',
      'compare:s2',
      narrowFallbackViewport,
      8,
    );
    expect(countPanes(openedCompare)).toBe(2);
    expect(openedCompare.type).toBe('split');
    if (openedCompare.type === 'split') {
      expect(openedCompare.ratio).toBe(0.5);
    }

    // At <=640px (with 8px gutter -> 316px per half < 320px), safely degrades to single pane
    const singlePaneTool = openToolTab(
      base,
      'session:main',
      'file:a.ts',
      { width: 640, height: 700 },
      8,
    );
    expect(countPanes(singlePaneTool)).toBe(1);
    expect(findGroupByTab(singlePaneTool, 'file:a.ts')?.active).toBe(
      'file:a.ts',
    );
  });
});
