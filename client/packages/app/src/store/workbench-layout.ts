/**
 * 每会话独立二叉树分屏布局引擎（纯函数模块，零 React / DOM / 持久化副作用）。
 *
 * 模型不变量：
 * 1. 布局树为严格二叉树：叶节点为 `group`（持有非空有序 `tabs` 与当前 `active`），
 *    内部节点为 `split`（`dir: 'row'` 左右切分，`dir: 'col'` 上下切分，`ratio ∈ (0, 1)`）。
 * 2. 单会话叶节点上限由 `MAX_PANES`（默认 4）约束，单格最小尺寸由 `MIN_PANE_WIDTH × MIN_PANE_HEIGHT`
 *    （`320 × 200`）约束；所有拖拽落点与分割线拖动均严格守住上述边界。
 * 3. 主会话标签 `protectedSessionTabId` 永不可关闭、永不可被未知标签清洗移除；
 *    任何组被清空时自动折叠回父级兄弟节点，避免产生空壳分屏。
 * 4. 所有写操作均保持不可变性与引用结构共享，节点 ID 基于现有树确定性派生，无模块级可变计数器。
 */

export type SplitDirection = 'row' | 'col';

export type DropEdge = 'left' | 'right' | 'top' | 'bottom' | 'center';

export type LayoutNode =
  | { type: 'group'; id: string; tabs: string[]; active: string }
  | {
      type: 'split';
      id: string;
      dir: SplitDirection;
      ratio: number;
      a: LayoutNode;
      b: LayoutNode;
    };

export type LayoutGroupNode = Extract<LayoutNode, { type: 'group' }>;

export type LayoutSplitNode = Extract<LayoutNode, { type: 'split' }>;

export interface ViewportSize {
  width: number;
  height: number;
}

export interface PaneRect {
  x: number;
  y: number;
  width: number;
  height: number;
}

export type DropRejectReason =
  'max_panes' | 'min_size' | 'same_group' | 'invalid';

export interface CanDropResult {
  allowed: boolean;
  reason?: DropRejectReason;
}

/** 单会话二叉树最大分屏叶节点数。 */
export const MAX_PANES = 4;

/** 单个分屏叶节点允许的最小宽度（px）。 */
export const MIN_PANE_WIDTH = 320;

/** 单个分屏叶节点允许的最小高度（px）。 */
export const MIN_PANE_HEIGHT = 200;

/** 新拆出分屏时的默认分割比例（50/50）。 */
export const DEFAULT_SPLIT_RATIO = 0.5;
/** 主对话列与右侧工具列的默认黄金列比（`DESIGN.md` §8：`1.24fr : 1fr`）。 */
export const DEFAULT_PRIMARY_SPLIT_RATIO = 1.24 / (1.24 + 1);

/** 浮点尺寸边界容差，避免 1/3 等分数比例在精确边界处误判为小于最小尺寸。 */
const SIZE_EPSILON = 1e-6;

const VALID_DROP_EDGES: ReadonlySet<DropEdge> = new Set([
  'left',
  'right',
  'top',
  'bottom',
  'center',
]);

/** 禁止作为动态对象键使用的原型链保留名。 */
const FORBIDDEN_OBJECT_KEYS: ReadonlySet<string> = new Set([
  '__proto__',
  'constructor',
  'prototype',
]);

function isUnsafeObjectKey(key: string): boolean {
  return FORBIDDEN_OBJECT_KEYS.has(key);
}

/** 以自有可枚举数据属性写入普通对象，彻底避免 `__proto__` 等键触发原型链 setter。 */
function setOwnProperty<T>(
  target: Record<string, T>,
  key: string,
  value: T,
): void {
  Object.defineProperty(target, key, {
    value,
    writable: true,
    enumerable: true,
    configurable: true,
  });
}

/** 收集整棵树中已使用的全部节点 ID（同时覆盖 group 与 split）。 */
function collectNodeIds(node: LayoutNode, out: Set<string>): void {
  out.add(node.id);
  if (node.type === 'split') {
    collectNodeIds(node.a, out);
    collectNodeIds(node.b, out);
  }
}

/**
 * 基于当前树内已有 ID 确定性分配不冲突的新节点 ID（如 `g-2`、`s-1`）。
 * 取同前缀最大正整数编号 + 1，保证纯函数可复现且不与现有节点冲突。
 */
function allocateNodeId(
  root: LayoutNode,
  prefix: 'g' | 's',
  extraReserved?: ReadonlySet<string>,
): string {
  const used = new Set<string>();
  collectNodeIds(root, used);
  if (extraReserved) {
    for (const id of extraReserved) {
      used.add(id);
    }
  }
  const pattern = prefix === 'g' ? /^g-(\d+)$/ : /^s-(\d+)$/;
  let maxSeq = 0;
  for (const id of used) {
    const match = pattern.exec(id);
    if (match?.[1]) {
      const value = Number.parseInt(match[1], 10);
      if (Number.isSafeInteger(value) && value > maxSeq) {
        maxSeq = value;
      }
    }
  }
  let candidateSeq = maxSeq + 1;
  let candidate = `${prefix}-${candidateSeq}`;
  while (used.has(candidate)) {
    candidateSeq += 1;
    candidate = `${prefix}-${candidateSeq}`;
  }
  return candidate;
}

/** 按 ID 查找指定叶分组节点。 */
function findGroupById(
  node: LayoutNode,
  groupId: string,
): LayoutGroupNode | null {
  if (node.type === 'group') {
    return node.id === groupId ? node : null;
  }
  return findGroupById(node.a, groupId) ?? findGroupById(node.b, groupId);
}

/** 将分割比例归一化到合法开/闭区间；非有限值回退默认比例。 */
function sanitizeRatio(ratio: number): number {
  if (!Number.isFinite(ratio)) return DEFAULT_SPLIT_RATIO;
  return Math.min(1, Math.max(0, ratio));
}

/** 判断视口尺寸是否为合法非负有限数值。 */
function isValidViewport(viewport: ViewportSize): boolean {
  return (
    Number.isFinite(viewport.width) &&
    Number.isFinite(viewport.height) &&
    viewport.width >= 0 &&
    viewport.height >= 0
  );
}

/** 将分割线占位归一化为非负有限数值（默认 0，保持纯几何调用向后兼容）。 */
function sanitizeGutter(gutterSize: number): number {
  if (!Number.isFinite(gutterSize) || gutterSize <= 0) return 0;
  return gutterSize;
}

/**
 * 校验布局树在给定视口下是否所有叶节点均满足 `MIN_PANE_WIDTH × MIN_PANE_HEIGHT`。
 * 支持传入 `gutterSize`，按二叉树真实层级逐层扣减分割线占用。
 */
function allPanesMeetMinSize(
  node: LayoutNode,
  viewport: ViewportSize,
  gutterSize = 0,
): boolean {
  if (!isValidViewport(viewport)) return false;
  const rects = computePaneRects(node, viewport, gutterSize);
  for (const rect of Object.values(rects)) {
    if (
      rect.width + SIZE_EPSILON < MIN_PANE_WIDTH ||
      rect.height + SIZE_EPSILON < MIN_PANE_HEIGHT
    ) {
      return false;
    }
  }
  return true;
}

/**
 * 计算子树在保持自身内部 `ratio` 不变的前提下，为保证内部全部叶节点均满足
 * `MIN_PANE_WIDTH × MIN_PANE_HEIGHT` 所需的最小外接宽高（含逐层分割线占位）。
 */
function computeRequiredSubtreeSize(
  node: LayoutNode,
  gutterSize = 0,
): ViewportSize {
  if (node.type === 'group') {
    return { width: MIN_PANE_WIDTH, height: MIN_PANE_HEIGHT };
  }
  const safeGutter = sanitizeGutter(gutterSize);
  const reqA = computeRequiredSubtreeSize(node.a, safeGutter);
  const reqB = computeRequiredSubtreeSize(node.b, safeGutter);
  const safeRatio = Math.min(
    1 - SIZE_EPSILON,
    Math.max(SIZE_EPSILON, sanitizeRatio(node.ratio)),
  );
  if (node.dir === 'row') {
    return {
      width:
        safeGutter +
        Math.max(reqA.width / safeRatio, reqB.width / (1 - safeRatio)),
      height: Math.max(reqA.height, reqB.height),
    };
  }
  return {
    width: Math.max(reqA.width, reqB.width),
    height:
      safeGutter +
      Math.max(reqA.height / safeRatio, reqB.height / (1 - safeRatio)),
  };
}

/** 在指定分组关闭/移出位于 `removedIdx` 的标签后，计算新的激活标签。 */
function pickNextActiveTab(
  remainingTabs: readonly string[],
  previousActive: string,
  removedTabId: string,
  removedIdx: number,
): string {
  if (
    previousActive !== removedTabId &&
    remainingTabs.includes(previousActive)
  ) {
    return previousActive;
  }
  return (
    remainingTabs[removedIdx] ??
    remainingTabs[removedIdx - 1] ??
    remainingTabs[0] ??
    ''
  );
}

/**
 * 从树中移除指定分组内的某个标签；若该分组变空则返回 `null`，由父 `split` 折叠为另一侧兄弟节点。
 */
function removeTabFromGroup(
  node: LayoutNode,
  groupId: string,
  tabId: string,
): LayoutNode | null {
  if (node.type === 'group') {
    if (node.id !== groupId) return node;
    const idx = node.tabs.indexOf(tabId);
    if (idx < 0) return node;
    const nextTabs = node.tabs.filter((id) => id !== tabId);
    if (nextTabs.length === 0) return null;
    const nextActive = pickNextActiveTab(nextTabs, node.active, tabId, idx);
    return {
      ...node,
      tabs: nextTabs,
      active: nextActive,
    };
  }
  const nextA = removeTabFromGroup(node.a, groupId, tabId);
  const nextB = removeTabFromGroup(node.b, groupId, tabId);
  if (nextA === null && nextB === null) return null;
  if (nextA === null) return nextB;
  if (nextB === null) return nextA;
  if (nextA === node.a && nextB === node.b) return node;
  return { ...node, a: nextA, b: nextB };
}

/** 将指定叶节点替换为新的子树（纯不可变替换）。 */
function replaceGroupNode(
  node: LayoutNode,
  groupId: string,
  replacer: (group: LayoutGroupNode) => LayoutNode,
): LayoutNode {
  if (node.type === 'group') {
    return node.id === groupId ? replacer(node) : node;
  }
  const nextA = replaceGroupNode(node.a, groupId, replacer);
  const nextB = replaceGroupNode(node.b, groupId, replacer);
  if (nextA === node.a && nextB === node.b) return node;
  return { ...node, a: nextA, b: nextB };
}

/** 向指定分组追加或在指定索引插入标签（幂等去重）并激活该标签。 */
function appendAndActivateTab(
  root: LayoutNode,
  groupId: string,
  tabId: string,
  insertIndex?: number,
): LayoutNode {
  return replaceGroupNode(root, groupId, (group) => {
    const existingIdx = group.tabs.indexOf(tabId);
    const hasExplicitIndex =
      insertIndex !== undefined && Number.isFinite(insertIndex);
    if (existingIdx >= 0) {
      if (!hasExplicitIndex) {
        if (group.active === tabId) return group;
        return { ...group, active: tabId };
      }
      const without = group.tabs.filter((id) => id !== tabId);
      const clamped = Math.min(
        without.length,
        Math.max(0, Math.trunc(insertIndex)),
      );
      without.splice(clamped, 0, tabId);
      return { ...group, tabs: without, active: tabId };
    }
    const nextTabs = [...group.tabs];
    if (hasExplicitIndex) {
      const clamped = Math.min(
        nextTabs.length,
        Math.max(0, Math.trunc(insertIndex)),
      );
      nextTabs.splice(clamped, 0, tabId);
    } else {
      nextTabs.push(tabId);
    }
    return { ...group, tabs: nextTabs, active: tabId };
  });
}

/** 将指定分组沿某方向拆出包含单个 `newTabId` 的新叶分组。 */
function splitGroupWithTab(
  root: LayoutNode,
  targetGroupId: string,
  edge: Exclude<DropEdge, 'center'>,
  newTabId: string,
  ratio = DEFAULT_SPLIT_RATIO,
): LayoutNode {
  const newGroupId = allocateNodeId(root, 'g');
  const reserved = new Set<string>([newGroupId]);
  const newSplitId = allocateNodeId(root, 's', reserved);
  const newGroup: LayoutGroupNode = {
    type: 'group',
    id: newGroupId,
    tabs: [newTabId],
    active: newTabId,
  };
  const dir: SplitDirection =
    edge === 'left' || edge === 'right' ? 'row' : 'col';
  const placeBefore = edge === 'left' || edge === 'top';
  return replaceGroupNode(root, targetGroupId, (targetGroup) => ({
    type: 'split',
    id: newSplitId,
    dir,
    ratio: sanitizeRatio(ratio),
    a: placeBefore ? newGroup : targetGroup,
    b: placeBefore ? targetGroup : newGroup,
  }));
}

/**
 * 在不校验上限与最小尺寸的前提下执行一次标签搬移（用于 `canDropTab` 预演与 `moveTab` 正式应用）。
 * 若源分组仅剩该标签，搬移前自动折叠源分组，再落入目标分组或拆出新格。
 */
function applyMoveUnchecked(
  root: LayoutNode,
  sourceGroupId: string,
  tabId: string,
  targetGroupId: string,
  edge: DropEdge,
  insertIndex?: number,
): LayoutNode | null {
  const afterRemove = removeTabFromGroup(root, sourceGroupId, tabId);
  if (!afterRemove) return null;
  if (!findGroupById(afterRemove, targetGroupId)) return null;
  if (edge === 'center') {
    return appendAndActivateTab(afterRemove, targetGroupId, tabId, insertIndex);
  }
  return splitGroupWithTab(afterRemove, targetGroupId, edge, tabId);
}

/** 从树中删除指定集合内的叶分组，空出的父 `split` 折叠为剩余兄弟节点。 */
function pruneGroupsById(
  node: LayoutNode,
  evictedGroupIds: ReadonlySet<string>,
): LayoutNode | null {
  if (node.type === 'group') {
    return evictedGroupIds.has(node.id) ? null : node;
  }
  const nextA = pruneGroupsById(node.a, evictedGroupIds);
  const nextB = pruneGroupsById(node.b, evictedGroupIds);
  if (nextA === null && nextB === null) return null;
  if (nextA === null) return nextB;
  if (nextB === null) return nextA;
  if (nextA === node.a && nextB === node.b) return node;
  return { ...node, a: nextA, b: nextB };
}

/** 判断分组是否仅包含 `session:` 会话标签（用于多工具格场景下优先复用非对照会话的工具格）。 */
function isSessionOnlyGroup(group: LayoutGroupNode): boolean {
  return (
    group.tabs.length > 0 && group.tabs.every((id) => id.startsWith('session:'))
  );
}

/**
 * 创建仅包含单个主会话叶节点的初始单格布局。
 * 此时 `isSingleSessionOnly` 为 `true`，界面可省略冗余标签栏头。
 */
export function createSinglePaneLayout(sessionTabId: string): LayoutNode {
  return {
    type: 'group',
    id: 'g-1',
    tabs: sessionTabId ? [sessionTabId] : [],
    active: sessionTabId,
  };
}

/**
 * 按视觉阅读顺序（深度优先：先左/上 `a`，后右/下 `b`）列出布局树中的全部叶分组节点。
 */
export function listGroups(node: LayoutNode): LayoutGroupNode[] {
  if (node.type === 'group') return [node];
  return [...listGroups(node.a), ...listGroups(node.b)];
}

/**
 * 统计当前布局树中的分屏叶节点总数。
 */
export function countPanes(node: LayoutNode): number {
  if (node.type === 'group') return 1;
  return countPanes(node.a) + countPanes(node.b);
}

/**
 * 查找包含指定 `tabId` 的叶分组节点；未找到时返回 `null`。
 */
export function findGroupByTab(
  node: LayoutNode,
  tabId: string,
): LayoutGroupNode | null {
  if (node.type === 'group') {
    return node.tabs.includes(tabId) ? node : null;
  }
  return findGroupByTab(node.a, tabId) ?? findGroupByTab(node.b, tabId);
}

/**
 * 判断布局树是否仅包含单个分屏且该分屏仅含 1 个标签。
 * 用于单会话极简模式：仅 1 格且 1 个标签时隐藏标签头，降低视觉噪音。
 */
export function isSingleSessionOnly(node: LayoutNode): boolean {
  return node.type === 'group' && node.tabs.length === 1;
}

/**
 * 在给定容器视口尺寸下计算每个叶分组的绝对几何矩形（`x / y / width / height`）。
 * 采用剩余减法（`available - aSize`）避免子块相加时的浮点漂移，并按 `split` 节点逐层扣减 `gutterSize`。
 */
export function computePaneRects(
  node: LayoutNode,
  viewport: ViewportSize,
  gutterSize = 0,
): Record<string, PaneRect> {
  const rects: Record<string, PaneRect> = {};
  const safeGutter = sanitizeGutter(gutterSize);
  const rootWidth =
    Number.isFinite(viewport.width) && viewport.width > 0 ? viewport.width : 0;
  const rootHeight =
    Number.isFinite(viewport.height) && viewport.height > 0
      ? viewport.height
      : 0;

  const visit = (current: LayoutNode, rect: PaneRect): void => {
    if (current.type === 'group') {
      setOwnProperty(rects, current.id, rect);
      return;
    }
    const ratio = sanitizeRatio(current.ratio);
    if (current.dir === 'row') {
      const availableWidth = Math.max(0, rect.width - safeGutter);
      const aWidth = availableWidth * ratio;
      const bWidth = availableWidth - aWidth;
      visit(current.a, {
        x: rect.x,
        y: rect.y,
        width: aWidth,
        height: rect.height,
      });
      visit(current.b, {
        x: rect.x + aWidth + safeGutter,
        y: rect.y,
        width: bWidth,
        height: rect.height,
      });
      return;
    }
    const availableHeight = Math.max(0, rect.height - safeGutter);
    const aHeight = availableHeight * ratio;
    const bHeight = availableHeight - aHeight;
    visit(current.a, {
      x: rect.x,
      y: rect.y,
      width: rect.width,
      height: aHeight,
    });
    visit(current.b, {
      x: rect.x,
      y: rect.y + aHeight + safeGutter,
      width: rect.width,
      height: bHeight,
    });
  };

  visit(node, { x: 0, y: 0, width: rootWidth, height: rootHeight });
  return rects;
}

/**
 * 预判拖拽标签到目标分组某落点（中心合并或四向拆格）是否合法。
 *
 * 判定顺序与规则：
 * 1. 参数/节点/边合法性校验 -> `'invalid'`；
 * 2. 同组中心落点，或单标签组向自身四向拆格（无意义空操作）-> `'same_group'`；
 * 3. 计算净分屏数（若源分组仅 1 个标签，搬移后源分组折叠，拖换位不增加分屏数）：
 *    超 `maxPanes` -> `'max_panes'`；
 * 4. 四向拆格预演结果中任意叶节点小于 `320 × 200`（按树结构逐层扣减 `gutterSize`）-> `'min_size'`。
 */
export function canDropTab(
  node: LayoutNode,
  sourceTabId: string,
  targetGroupId: string,
  edge: DropEdge,
  viewport: ViewportSize,
  maxPanes = MAX_PANES,
  gutterSize = 0,
): CanDropResult {
  if (
    !sourceTabId ||
    !targetGroupId ||
    isUnsafeObjectKey(sourceTabId) ||
    isUnsafeObjectKey(targetGroupId) ||
    !VALID_DROP_EDGES.has(edge) ||
    !Number.isFinite(maxPanes) ||
    maxPanes < 1 ||
    !isValidViewport(viewport)
  ) {
    return { allowed: false, reason: 'invalid' };
  }

  const sourceGroup = findGroupByTab(node, sourceTabId);
  const targetGroup = findGroupById(node, targetGroupId);
  if (!sourceGroup || !targetGroup) {
    return { allowed: false, reason: 'invalid' };
  }

  if (sourceGroup.id === targetGroup.id) {
    if (edge === 'center' || sourceGroup.tabs.length <= 1) {
      return { allowed: false, reason: 'same_group' };
    }
  }

  if (edge === 'center') {
    return { allowed: true };
  }

  const currentPanes = countPanes(node);
  const willCollapseSource = sourceGroup.tabs.length === 1;
  const nextPanes = currentPanes + (willCollapseSource ? 0 : 1);
  if (nextPanes > Math.floor(maxPanes)) {
    return { allowed: false, reason: 'max_panes' };
  }

  const candidate = applyMoveUnchecked(
    node,
    sourceGroup.id,
    sourceTabId,
    targetGroup.id,
    edge,
  );
  if (!candidate) {
    return { allowed: false, reason: 'invalid' };
  }
  if (!allPanesMeetMinSize(candidate, viewport, gutterSize)) {
    return { allowed: false, reason: 'min_size' };
  }

  return { allowed: true };
}

/**
 * 在当前会话布局中打开或聚焦一个工具标签：
 * 1. 若 `tabId` 已在树中任意分屏打开，直接切换该分屏的 `active` 聚焦过去；
 * 2. 若当前尚无工具分屏（仅主会话一格），在主会话右侧分出一格放入并激活（若传入 `viewport` 且拆分会违反
 *    `320 × 200` 最小尺寸或超出 `MAX_PANES`，安全降级为放入主会话分组并激活）；
 * 3. 若已有工具分屏，放入已有工具分屏并激活（多格时优先复用非纯会话工具格）。
 */
export function openToolTab(
  node: LayoutNode,
  sessionTabId: string,
  tabId: string,
  viewport?: ViewportSize,
  gutterSize = 0,
): LayoutNode {
  if (!tabId || isUnsafeObjectKey(tabId)) return node;

  const existing = findGroupByTab(node, tabId);
  if (existing) {
    return setActiveTabInGroup(node, existing.id, tabId);
  }

  const groups = listGroups(node);
  const sessionGroup = findGroupByTab(node, sessionTabId) ?? groups[0];
  if (!sessionGroup) return node;

  const otherGroups = groups.filter((group) => group.id !== sessionGroup.id);
  if (otherGroups.length > 0) {
    const targetToolGroup =
      otherGroups.find((group) => !isSessionOnlyGroup(group)) ?? otherGroups[0];
    if (targetToolGroup) {
      return appendAndActivateTab(node, targetToolGroup.id, tabId);
    }
  }

  if (countPanes(node) < MAX_PANES) {
    const primaryCandidate = splitGroupWithTab(
      node,
      sessionGroup.id,
      'right',
      tabId,
      DEFAULT_PRIMARY_SPLIT_RATIO,
    );
    if (
      !viewport ||
      allPanesMeetMinSize(primaryCandidate, viewport, gutterSize)
    ) {
      return primaryCandidate;
    }
    const balancedCandidate = splitGroupWithTab(
      node,
      sessionGroup.id,
      'right',
      tabId,
      DEFAULT_SPLIT_RATIO,
    );
    if (allPanesMeetMinSize(balancedCandidate, viewport, gutterSize)) {
      return balancedCandidate;
    }
  }

  return appendAndActivateTab(node, sessionGroup.id, tabId);
}

/**
 * 将另一会话 `otherSessionTabId` 放到当前会话旁对照查看。
 *
 * 铁律：严禁同一会话在树中出现两次：
 * - 若 `otherSessionTabId === currentSessionTabId`，仅聚焦当前会话不新增副本；
 * - 若 `otherSessionTabId` 已存在于树中任意分组，直接聚焦该分组内的已有标签；
 * - 否则优先在 `currentSessionTabId` 所在分组右侧拆出一格；若受 `MAX_PANES` 或 `viewport`
 *   最小尺寸限制无法再拆格，则复用已有相邻分组（无相邻分组时退回当前分组）并激活。
 */
export function openCompareSession(
  node: LayoutNode,
  currentSessionTabId: string,
  otherSessionTabId: string,
  viewport?: ViewportSize,
  gutterSize = 0,
): LayoutNode {
  if (!otherSessionTabId || isUnsafeObjectKey(otherSessionTabId)) return node;

  if (otherSessionTabId === currentSessionTabId) {
    const currentGroup = findGroupByTab(node, currentSessionTabId);
    return currentGroup
      ? setActiveTabInGroup(node, currentGroup.id, currentSessionTabId)
      : node;
  }

  const existing = findGroupByTab(node, otherSessionTabId);
  if (existing) {
    return setActiveTabInGroup(node, existing.id, otherSessionTabId);
  }

  const groups = listGroups(node);
  const anchorGroup = findGroupByTab(node, currentSessionTabId) ?? groups[0];
  if (!anchorGroup) return node;

  if (countPanes(node) < MAX_PANES) {
    const primaryCandidate = splitGroupWithTab(
      node,
      anchorGroup.id,
      'right',
      otherSessionTabId,
      DEFAULT_PRIMARY_SPLIT_RATIO,
    );
    if (
      !viewport ||
      allPanesMeetMinSize(primaryCandidate, viewport, gutterSize)
    ) {
      return primaryCandidate;
    }
    const balancedCandidate = splitGroupWithTab(
      node,
      anchorGroup.id,
      'right',
      otherSessionTabId,
      DEFAULT_SPLIT_RATIO,
    );
    if (allPanesMeetMinSize(balancedCandidate, viewport, gutterSize)) {
      return balancedCandidate;
    }
  }

  const adjacentGroup = groups.find((group) => group.id !== anchorGroup.id);
  const fallbackTarget = adjacentGroup ?? anchorGroup;
  return appendAndActivateTab(node, fallbackTarget.id, otherSessionTabId);
}

/**
 * 关闭指定标签；若所在分组变空则自动折叠回父级兄弟节点。
 * 铁律：主会话叶标签 `protectedSessionTabId` 永不可关闭，传入时原样返回输入树。
 */
export function closeTab(
  node: LayoutNode,
  tabId: string,
  protectedSessionTabId: string,
): LayoutNode {
  if (!tabId || tabId === protectedSessionTabId) return node;

  const sourceGroup = findGroupByTab(node, tabId);
  if (!sourceGroup) return node;

  const next = removeTabFromGroup(node, sourceGroup.id, tabId);
  if (!next) {
    return protectedSessionTabId
      ? createSinglePaneLayout(protectedSessionTabId)
      : node;
  }
  return next;
}

/**
 * 将 `tabId` 拖拽搬移到目标分组 `targetGroupId` 的指定落点（支持组内合并/指定位置插入、四向拆格与单标签格拖换位）。
 * 若 `canDropTab` 拒绝（超分屏上限、任意子叶小于 `320 × 200` 或非法落点），原样返回原树不破坏布局。
 */
export function moveTab(
  node: LayoutNode,
  tabId: string,
  targetGroupId: string,
  edge: DropEdge,
  viewport: ViewportSize,
  maxPanes = MAX_PANES,
  gutterSize = 0,
  insertIndex?: number,
): LayoutNode {
  const verdict = canDropTab(
    node,
    tabId,
    targetGroupId,
    edge,
    viewport,
    maxPanes,
    gutterSize,
  );
  if (!verdict.allowed) return node;

  const sourceGroup = findGroupByTab(node, tabId);
  if (!sourceGroup) return node;

  return (
    applyMoveUnchecked(
      node,
      sourceGroup.id,
      tabId,
      targetGroupId,
      edge,
      insertIndex,
    ) ?? node
  );
}

/**
 * 调整指定叶分组 `groupId` 内标签 `fromTabId` 的排列位置到目标索引 `targetIndex`：
 * - 严格钳制 `targetIndex` 至 `[0, group.tabs.length - 1]`，自动忽略非有限值与原型链保留键；
 * - 受保护主会话标签允许参与组内重排，且绝不丢弃、重复或破坏 `active` 有效性；
 * - 目标位置与原位置一致时返回原树引用（零冗余渲染）。
 */
export function reorderTabInGroup(
  node: LayoutNode,
  groupId: string,
  fromTabId: string,
  targetIndex: number,
): LayoutNode {
  if (
    !groupId ||
    !fromTabId ||
    isUnsafeObjectKey(groupId) ||
    isUnsafeObjectKey(fromTabId) ||
    !Number.isFinite(targetIndex)
  ) {
    return node;
  }

  return replaceGroupNode(node, groupId, (group) => {
    const fromIndex = group.tabs.indexOf(fromTabId);
    if (fromIndex < 0 || group.tabs.length <= 1) return group;

    const clampedTarget = Math.min(
      group.tabs.length - 1,
      Math.max(0, Math.trunc(targetIndex)),
    );
    if (clampedTarget === fromIndex) return group;

    const nextTabs = [...group.tabs];
    const [moved] = nextTabs.splice(fromIndex, 1);
    if (moved === undefined) return group;
    nextTabs.splice(clampedTarget, 0, moved);
    const nextActive = nextTabs.includes(group.active)
      ? group.active
      : (nextTabs[0] ?? '');
    return {
      ...group,
      tabs: nextTabs,
      active: nextActive,
    };
  });
}

/**
 * 调整指定 `splitId` 分割节点的比例 `nextRatio`，并根据子树递归最小尺寸严格钳制，
 * 确保调整后 `split.a` 与 `split.b` 内的每一个叶节点均不低于 `320 × 200`。
 * 若当前视口本身已窄到不存在满足最小尺寸的比例，或输入无效，则返回原树不变。
 */
export function resizeSplit(
  node: LayoutNode,
  splitId: string,
  nextRatio: number,
  viewport: ViewportSize,
  gutterSize = 0,
): LayoutNode {
  if (!splitId || !Number.isFinite(nextRatio) || !isValidViewport(viewport)) {
    return node;
  }
  const safeGutter = sanitizeGutter(gutterSize);

  const update = (current: LayoutNode, rect: PaneRect): LayoutNode => {
    if (current.type === 'group') return current;

    if (current.id === splitId) {
      const axisSize = Math.max(
        0,
        (current.dir === 'row' ? rect.width : rect.height) - safeGutter,
      );
      if (axisSize <= 0) return current;

      const reqA = computeRequiredSubtreeSize(current.a, safeGutter);
      const reqB = computeRequiredSubtreeSize(current.b, safeGutter);
      const minAxisA = current.dir === 'row' ? reqA.width : reqA.height;
      const minAxisB = current.dir === 'row' ? reqB.width : reqB.height;

      const minRatio = minAxisA / axisSize;
      const maxRatio = 1 - minAxisB / axisSize;
      if (minRatio > maxRatio + SIZE_EPSILON) {
        return current;
      }

      const safeMin = Math.min(minRatio, maxRatio);
      const safeMax = Math.max(minRatio, maxRatio);
      const clamped = Math.min(safeMax, Math.max(safeMin, nextRatio));
      if (clamped === current.ratio) return current;
      return { ...current, ratio: clamped };
    }

    const ratio = sanitizeRatio(current.ratio);
    let rectA: PaneRect;
    let rectB: PaneRect;
    if (current.dir === 'row') {
      const availableWidth = Math.max(0, rect.width - safeGutter);
      const aWidth = availableWidth * ratio;
      rectA = { x: rect.x, y: rect.y, width: aWidth, height: rect.height };
      rectB = {
        x: rect.x + aWidth + safeGutter,
        y: rect.y,
        width: availableWidth - aWidth,
        height: rect.height,
      };
    } else {
      const availableHeight = Math.max(0, rect.height - safeGutter);
      const aHeight = availableHeight * ratio;
      rectA = { x: rect.x, y: rect.y, width: rect.width, height: aHeight };
      rectB = {
        x: rect.x,
        y: rect.y + aHeight + safeGutter,
        width: rect.width,
        height: availableHeight - aHeight,
      };
    }

    const nextA = update(current.a, rectA);
    const nextB = update(current.b, rectB);
    if (nextA === current.a && nextB === current.b) return current;
    return { ...current, a: nextA, b: nextB };
  };

  return update(node, {
    x: 0,
    y: 0,
    width: viewport.width,
    height: viewport.height,
  });
}

/**
 * 切换指定叶分组的激活标签；仅当该分组存在且包含 `tabId` 时生效，否则原样返回原树。
 */
export function setActiveTabInGroup(
  node: LayoutNode,
  groupId: string,
  tabId: string,
): LayoutNode {
  if (
    !groupId ||
    !tabId ||
    isUnsafeObjectKey(groupId) ||
    isUnsafeObjectKey(tabId)
  ) {
    return node;
  }
  return replaceGroupNode(node, groupId, (group) => {
    if (!group.tabs.includes(tabId) || group.active === tabId) return group;
    return { ...group, active: tabId };
  });
}

/**
 * 将多格布局收缩至最多 `maxPanes` 格（典型用于 `960–1279px` 窄屏收缩到最多 2 格），
 * 保证零标签丢失：
 * - 永远保留包含 `protectedSessionTabId` 的主会话分组；
 * - 若 `maxPanes === 1`，其余所有分组的标签按视觉顺序去重合并进主会话分组；
 * - 若 `maxPanes >= 2`，额外保留前 `maxPanes - 1` 个非主会话分组，其余被折出分组的标签
 *   按视觉顺序去重合并进最后一个保留的工具分组，并折叠已清空的父 `split` 节点。
 */
export function compactLayoutToMaxPanes(
  node: LayoutNode,
  protectedSessionTabId: string,
  maxPanes: number,
): LayoutNode {
  if (!Number.isFinite(maxPanes)) return node;
  const limit = Math.max(1, Math.floor(maxPanes));
  const groups = listGroups(node);
  if (groups.length <= limit) return node;

  const protectedGroup =
    findGroupByTab(node, protectedSessionTabId) ?? groups[0];
  if (!protectedGroup) return node;

  const otherGroups = groups.filter((group) => group.id !== protectedGroup.id);
  const keptToolGroups = otherGroups.slice(0, limit - 1);
  const evictedGroups = otherGroups.slice(limit - 1);
  if (evictedGroups.length === 0) return node;

  const keptGroups: LayoutGroupNode[] = [protectedGroup, ...keptToolGroups];
  const sinkGroup = keptToolGroups[keptToolGroups.length - 1] ?? protectedGroup;

  const existingTabIds = new Set<string>();
  for (const group of keptGroups) {
    for (const tabId of group.tabs) {
      existingTabIds.add(tabId);
    }
  }

  const tabsToMerge: string[] = [];
  for (const evicted of evictedGroups) {
    for (const tabId of evicted.tabs) {
      if (!existingTabIds.has(tabId)) {
        existingTabIds.add(tabId);
        tabsToMerge.push(tabId);
      }
    }
  }

  const evictedIds = new Set(evictedGroups.map((group) => group.id));
  const pruned = pruneGroupsById(node, evictedIds);
  if (!pruned) return node;

  if (tabsToMerge.length === 0) return pruned;

  return replaceGroupNode(pruned, sinkGroup.id, (group) => ({
    ...group,
    tabs: [...group.tabs, ...tabsToMerge],
    active: group.tabs.includes(group.active)
      ? group.active
      : (group.tabs[0] ?? tabsToMerge[0] ?? ''),
  }));
}

/**
 * 清洗布局树中不在 `validTabIds` 集合内的失效/已删除标签，空组自动折叠。
 * 铁律：`protectedSessionTabId` 永远受保护不会被清洗；若整棵树被清空则回退到单主会话布局。
 */
export function pruneUnknownTabs(
  node: LayoutNode,
  validTabIds: ReadonlySet<string>,
  protectedSessionTabId: string,
): LayoutNode {
  const seen = new Set<string>();

  const prune = (current: LayoutNode): LayoutNode | null => {
    if (current.type === 'group') {
      const nextTabs: string[] = [];
      let changed = false;

      for (const tabId of current.tabs) {
        const keep = tabId === protectedSessionTabId || validTabIds.has(tabId);
        if (!keep || seen.has(tabId)) {
          changed = true;
          continue;
        }
        seen.add(tabId);
        nextTabs.push(tabId);
      }

      if (nextTabs.length === 0) return null;

      const nextActive = nextTabs.includes(current.active)
        ? current.active
        : (nextTabs[0] ?? '');
      if (!changed && nextActive === current.active) return current;
      return {
        ...current,
        tabs: nextTabs,
        active: nextActive,
      };
    }

    const nextA = prune(current.a);
    const nextB = prune(current.b);
    if (nextA === null && nextB === null) return null;
    if (nextA === null) return nextB;
    if (nextB === null) return nextA;
    if (nextA === current.a && nextB === current.b) return current;
    return { ...current, a: nextA, b: nextB };
  };

  const pruned = prune(node);
  if (!pruned) {
    return protectedSessionTabId
      ? createSinglePaneLayout(protectedSessionTabId)
      : node;
  }
  if (
    protectedSessionTabId &&
    !isUnsafeObjectKey(protectedSessionTabId) &&
    !findGroupByTab(pruned, protectedSessionTabId)
  ) {
    const firstGroup = listGroups(pruned)[0];
    if (firstGroup) {
      return replaceGroupNode(pruned, firstGroup.id, (group) => ({
        ...group,
        tabs: [protectedSessionTabId, ...group.tabs],
      }));
    }
  }
  return pruned;
}

/**
 * 在指定叶分组 `targetGroupId` 末尾打开并激活 `tabId`（全树幂等：若该标签已存在于任意分组则直接聚焦，
 * 杜绝同一 `tabId` 跨分屏重复挂载；若目标分组不存在则回退到首个叶分组）。
 */
export function openTabInGroup(
  node: LayoutNode,
  targetGroupId: string,
  tabId: string,
): LayoutNode {
  if (
    !tabId ||
    isUnsafeObjectKey(tabId) ||
    (targetGroupId && isUnsafeObjectKey(targetGroupId))
  ) {
    return node;
  }
  const existingGroup = findGroupByTab(node, tabId);
  if (existingGroup) {
    return setActiveTabInGroup(node, existingGroup.id, tabId);
  }
  const target =
    (targetGroupId ? findGroupById(node, targetGroupId) : null) ??
    listGroups(node)[0];
  if (!target) return node;
  return appendAndActivateTab(node, target.id, tabId);
}

/**
 * 将瞬态新建标签页（`launcherTabId`）原地替换为真实内容标签（`nextTabId`），不留空白残余页签：
 * 1. 若 `nextTabId === protectedSessionTabId`，关闭瞬态页签并激活受保护主会话所在分组；
 * 2. 若 `nextTabId` 已存在于树中其他分组或同一分组，先去重移除旧引用（源组变空则折叠），再在原位放入并激活；
 * 3. 若瞬态页签已不存在，回退到首个分组追加并激活。
 */
export function replaceLauncherTabInLayout(
  node: LayoutNode,
  launcherTabId: string,
  nextTabId: string,
  protectedSessionTabId: string,
): LayoutNode {
  if (
    !launcherTabId ||
    !nextTabId ||
    isUnsafeObjectKey(launcherTabId) ||
    isUnsafeObjectKey(nextTabId)
  ) {
    return node;
  }
  if (nextTabId === protectedSessionTabId) {
    const withoutLauncher = closeTab(
      node,
      launcherTabId,
      protectedSessionTabId,
    );
    const mainGroup = findGroupByTab(withoutLauncher, protectedSessionTabId);
    return mainGroup
      ? setActiveTabInGroup(
          withoutLauncher,
          mainGroup.id,
          protectedSessionTabId,
        )
      : withoutLauncher;
  }

  const launcherGroup = findGroupByTab(node, launcherTabId);
  if (!launcherGroup) {
    const existing = findGroupByTab(node, nextTabId);
    if (existing) {
      return setActiveTabInGroup(node, existing.id, nextTabId);
    }
    const first = listGroups(node)[0];
    return first ? appendAndActivateTab(node, first.id, nextTabId) : node;
  }

  let base = node;
  const existingNextGroup = findGroupByTab(base, nextTabId);
  if (existingNextGroup && existingNextGroup.id !== launcherGroup.id) {
    const deduped = removeTabFromGroup(base, existingNextGroup.id, nextTabId);
    if (deduped && findGroupById(deduped, launcherGroup.id)) {
      base = deduped;
    }
  }

  return replaceGroupNode(base, launcherGroup.id, (group) => {
    const launcherIdx = group.tabs.indexOf(launcherTabId);
    if (launcherIdx < 0) {
      return {
        ...group,
        tabs: group.tabs.includes(nextTabId)
          ? group.tabs
          : [...group.tabs, nextTabId],
        active: nextTabId,
      };
    }
    const nextTabs: string[] = [];
    for (let i = 0; i < group.tabs.length; i += 1) {
      const currentId = group.tabs[i];
      if (!currentId) continue;
      if (i === launcherIdx) {
        nextTabs.push(nextTabId);
      } else if (currentId !== nextTabId) {
        nextTabs.push(currentId);
      }
    }
    return {
      ...group,
      tabs: nextTabs,
      active: nextTabId,
    };
  });
}

/**
 * 将瞬态新建标签页（`launcherTabId`）所选内容拆入右侧分屏，同时销毁原瞬态页签并恢复源分组原激活标签：
 * - 若拆入右侧会触发 4 格上限或最小尺寸限制，降级并入右侧已有相邻分组（无相邻分组时并入锚点分组）。
 */
export function splitLauncherTabRightInLayout(
  node: LayoutNode,
  launcherTabId: string,
  nextTabId: string,
  protectedSessionTabId: string,
  options?: {
    returnTabId?: string;
    viewport?: ViewportSize;
    gutterSize?: number;
  },
): LayoutNode {
  if (
    !launcherTabId ||
    !nextTabId ||
    isUnsafeObjectKey(launcherTabId) ||
    isUnsafeObjectKey(nextTabId)
  ) {
    return node;
  }

  const launcherGroup = findGroupByTab(node, launcherTabId);
  const anchorGroupId = launcherGroup?.id ?? listGroups(node)[0]?.id ?? null;

  // 1. 先移除瞬态新建标签页并尽量恢复打开前的活动标签
  let base = closeTab(node, launcherTabId, protectedSessionTabId);
  if (
    anchorGroupId &&
    options?.returnTabId &&
    findGroupById(base, anchorGroupId)?.tabs.includes(options.returnTabId)
  ) {
    base = setActiveTabInGroup(base, anchorGroupId, options.returnTabId);
  }

  // 2. 若目标标签是受保护主会话，直接聚焦主会话
  if (nextTabId === protectedSessionTabId) {
    const mainGroup = findGroupByTab(base, protectedSessionTabId);
    return mainGroup
      ? setActiveTabInGroup(base, mainGroup.id, protectedSessionTabId)
      : base;
  }

  // 3. 若目标标签已在某分组中存在，且当前单格或已有分屏，直接去重或聚焦
  const existing = findGroupByTab(base, nextTabId);
  if (existing) {
    return setActiveTabInGroup(base, existing.id, nextTabId);
  }

  // 4. 在锚点分组（若已折叠则回退最后一个可见分组）右侧拆出新分屏；超限或窄视口时优雅降级
  const groups = listGroups(base);
  const anchor =
    (anchorGroupId ? findGroupById(base, anchorGroupId) : null) ??
    groups[groups.length - 1];
  if (!anchor) return base;

  const gutterSize = options?.gutterSize ?? 0;
  if (countPanes(base) < MAX_PANES) {
    const primaryCandidate = splitGroupWithTab(
      base,
      anchor.id,
      'right',
      nextTabId,
      DEFAULT_PRIMARY_SPLIT_RATIO,
    );
    if (
      !options?.viewport ||
      allPanesMeetMinSize(primaryCandidate, options.viewport, gutterSize)
    ) {
      return primaryCandidate;
    }
    const balancedCandidate = splitGroupWithTab(
      base,
      anchor.id,
      'right',
      nextTabId,
      DEFAULT_SPLIT_RATIO,
    );
    if (allPanesMeetMinSize(balancedCandidate, options.viewport, gutterSize)) {
      return balancedCandidate;
    }
  }

  const fallbackTarget =
    groups.find((group) => group.id !== anchor.id) ?? anchor;
  return appendAndActivateTab(base, fallbackTarget.id, nextTabId);
}
