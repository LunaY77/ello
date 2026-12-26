/**
 * 每会话二叉树分屏工作台的状态同步、纯函数选择器、实体去重与持久化辅助模块。
 *
 * 职责边界：
 * 1. 读写工作台唯一持久化快照（`WORKBENCH_SPACES_STORAGE_KEY`）；
 * 2. 提供每会话布局树（`LayoutNode`）的不可变操作：主标签键推导、重命名草稿/Home 占位键、
 *    未引用标签字典回收、跨分屏同实体去重，以及供侧栏/快捷键/终端对账消费的纯函数派生选择器。
 */

import type {
  BotSpace,
  BotSpaceKey,
  PersistedWorkbenchSpaces,
  SpaceKey,
  SpaceTab,
  SpaceTabKind,
} from './workbench';
import {
  closeTab,
  createSinglePaneLayout,
  findGroupByTab,
  listGroups,
  openToolTab as openToolTabInLayout,
  pruneUnknownTabs,
  type LayoutGroupNode,
  type LayoutNode,
} from './workbench-layout';

/** 工作台持久化本地存储键名（保持既有键名确保已有本地布局无缝恢复）。 */
export const WORKBENCH_SPACES_STORAGE_KEY = 'ello.workbench.spaces.v3';

const PERSIST_SCHEMA_VERSION = 3;

const TRANSIENT_PERSIST_KINDS: ReadonlySet<string> = new Set([
  'home',
  'draft',
  'launcher',
]);

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

/** 归一化文件相对路径，消除前导 `./`、反斜杠与重复斜杠导致的伪差异。 */
export function normalizeEntityFilePath(rawPath: string): string {
  return rawPath
    .trim()
    .replace(/\\/g, '/')
    .replace(/^(?:\.\/)+/, '')
    .replace(/\/{2,}/g, '/');
}

/** 归一化浏览器地址用于跨分屏同实体比对（空白或无效输入安全回落为去空白原串）。 */
export function normalizeEntityUrl(rawUrl: string): string {
  const trimmed = rawUrl.trim();
  if (!trimmed) return '';
  try {
    const parsed = new URL(trimmed);
    const origin = parsed.origin.toLowerCase();
    const pathname =
      parsed.pathname === '/' && !parsed.search && !parsed.hash
        ? ''
        : parsed.pathname;
    return `${origin}${pathname}${parsed.search}${parsed.hash}`;
  } catch {
    return trimmed;
  }
}

/** 提取浏览器 URL 的归一化 origin（用于同源复用 `--reuse-origin`）。 */
export function extractEntityUrlOrigin(
  rawUrl: string | undefined,
): string | null {
  if (!rawUrl?.trim()) return null;
  try {
    return new URL(rawUrl.trim()).origin.toLowerCase();
  } catch {
    return null;
  }
}

/**
 * 提取工作台标签页的业务实体唯一标识键列表，用于确保同一 `session` / `browser` / `file` /
 * `terminal` / `fork` / `context` 实体在同一会话工作台内绝不跨分屏格重复挂双页签。
 */
export function getWorkbenchTabEntityKeys(
  tab: Pick<
    SpaceTab,
    | 'kind'
    | 'sessionId'
    | 'browserTabId'
    | 'url'
    | 'filePath'
    | 'terminalId'
    | 'forkTab'
  >,
): string[] {
  const keys: string[] = [];
  switch (tab.kind) {
    case 'session': {
      const sid = tab.sessionId?.trim();
      if (sid) keys.push(`session:${sid}`);
      break;
    }
    case 'browser': {
      const btabId = tab.browserTabId?.trim();
      if (btabId) keys.push(`browser-id:${btabId}`);
      const filePath = tab.filePath
        ? normalizeEntityFilePath(tab.filePath)
        : '';
      if (filePath) keys.push(`browser-file:${filePath}`);
      const url = tab.url ? normalizeEntityUrl(tab.url) : '';
      if (url) keys.push(`browser-url:${url}`);
      break;
    }
    case 'file': {
      const filePath = tab.filePath
        ? normalizeEntityFilePath(tab.filePath)
        : '';
      if (filePath) keys.push(`file:${filePath}`);
      break;
    }
    case 'terminal': {
      const tid = tab.terminalId?.trim();
      if (tid) keys.push(`terminal:${tid}`);
      break;
    }
    case 'fork': {
      const sideSid = tab.forkTab?.sideSessionId?.trim();
      if (sideSid) keys.push(`fork:${sideSid}`);
      break;
    }
    case 'context': {
      keys.push('context');
      break;
    }
    default:
      break;
  }
  return keys;
}

/** 判断两个工作台标签是否指向同一业务实体（支持可选浏览器同源复用）。 */
export function tabsRepresentSameEntity(
  a: SpaceTab,
  b: SpaceTab,
  options?: { reuseOrigin?: boolean },
): boolean {
  if (a.id === b.id) return true;
  if (a.kind !== b.kind) return false;
  const keysA = getWorkbenchTabEntityKeys(a);
  if (keysA.length > 0) {
    const keysB = new Set(getWorkbenchTabEntityKeys(b));
    for (const key of keysA) {
      if (keysB.has(key)) return true;
    }
  }
  if (options?.reuseOrigin && a.kind === 'browser') {
    const originA = extractEntityUrlOrigin(a.url);
    const originB = extractEntityUrlOrigin(b.url);
    if (originA && originB && originA === originB) {
      return true;
    }
  }
  return false;
}

/**
 * 在指定会话的完整分屏布局树（跨所有分屏格）中查找与 `candidate` 指向同一业务实体的已有标签。
 * 优先精确命中同 `id`，其次按实体标识键（及可选 `reuseOrigin`）跨分屏匹配。
 */
export function findMatchingEntityTabInLayout(
  space: BotSpace,
  layout: LayoutNode,
  candidate: SpaceTab,
  options?: { reuseOrigin?: boolean; excludeTabId?: string },
): SpaceTab | null {
  const excluded = options?.excludeTabId;
  const groups = listGroups(layout);

  if (candidate.id !== excluded) {
    for (const group of groups) {
      if (group.tabs.includes(candidate.id)) {
        const direct = space.tabsById[candidate.id];
        if (direct) return direct;
      }
    }
  }

  for (const group of groups) {
    for (const tabId of group.tabs) {
      if (tabId === excluded) continue;
      const existing = space.tabsById[tabId];
      if (existing && tabsRepresentSameEntity(existing, candidate, options)) {
        return existing;
      }
    }
  }

  return null;
}

/**
 * 清洗单会话布局树中跨分屏重复指向同一业务实体的冗余标签，自动折叠空分组，
 * 且永远保护主会话标签 `protectedMainTabId` 优先留存。
 */
export function deduplicateLayoutEntities(
  layout: LayoutNode,
  tabsById: Readonly<Record<string, SpaceTab>>,
  protectedMainTabId: string,
): LayoutNode {
  const seenKeys = new Set<string>();
  const mainTab = tabsById[protectedMainTabId];
  if (mainTab) {
    for (const key of getWorkbenchTabEntityKeys(mainTab)) {
      seenKeys.add(key);
    }
  }

  const duplicateTabIds: string[] = [];
  for (const group of listGroups(layout)) {
    for (const tabId of group.tabs) {
      if (tabId === protectedMainTabId) continue;
      const tab = tabsById[tabId];
      if (!tab) continue;
      const keys = getWorkbenchTabEntityKeys(tab);
      if (keys.length === 0) continue;
      if (keys.some((key) => seenKeys.has(key))) {
        duplicateTabIds.push(tabId);
        continue;
      }
      for (const key of keys) {
        seenKeys.add(key);
      }
    }
  }

  if (duplicateTabIds.length === 0) return layout;

  let next = layout;
  for (const dupId of duplicateTabIds) {
    next = closeTab(next, dupId, protectedMainTabId);
  }
  return next;
}

/** 从 `sessionKey` 推导对应受保护的主标签 ID。 */
export function protectedMainTabIdForSessionKey(sessionKey: string): string {
  if (
    sessionKey.startsWith('home:') ||
    sessionKey.startsWith('draft:') ||
    sessionKey.startsWith('session:')
  ) {
    return sessionKey;
  }
  return `session:${sessionKey}`;
}

/** 构造空的单 Bot 工作台空间快照。 */
export function createEmptyBotSpace(): BotSpace {
  return {
    activeSessionId: null,
    layoutsBySessionId: {},
    tabsById: {},
    focusedGroupIdBySessionId: {},
  };
}

/** 构造空的持久化顶层工作台快照。 */
export function createEmptyPersistedWorkbenchSpaces(): PersistedWorkbenchSpaces {
  return {
    version: PERSIST_SCHEMA_VERSION,
    activeSpaceKey: null,
    lastBotSpaceKey: null,
    spacesByKey: {},
  };
}

/** 读取 `localStorage` 中的工作台持久化原始 JSON。 */
export function readWorkbenchSpacesRaw(
  storage: Pick<Storage, 'getItem'> | null = typeof window !== 'undefined'
    ? window.localStorage
    : null,
): unknown {
  if (!storage) return null;
  try {
    const raw = storage.getItem(WORKBENCH_SPACES_STORAGE_KEY);
    if (!raw) return null;
    return JSON.parse(raw) as unknown;
  } catch {
    return null;
  }
}

/** 将序列化快照写入 `WORKBENCH_SPACES_STORAGE_KEY`。 */
export function writeWorkbenchSpacesRaw(
  payload: unknown,
  storage: Pick<Storage, 'setItem' | 'removeItem'> | null = typeof window !==
  'undefined'
    ? window.localStorage
    : null,
): void {
  if (!storage) return;
  try {
    if (payload === null || payload === undefined) {
      storage.removeItem(WORKBENCH_SPACES_STORAGE_KEY);
      return;
    }
    storage.setItem(WORKBENCH_SPACES_STORAGE_KEY, JSON.stringify(payload));
  } catch {
    // 隐私模式或存储配额不足时静默降级
  }
}

function isValidLayoutNode(raw: unknown, depth = 0): raw is LayoutNode {
  if (depth > 16 || !isRecord(raw)) return false;
  if (raw.type === 'group') {
    return (
      typeof raw.id === 'string' &&
      raw.id.trim().length > 0 &&
      Array.isArray(raw.tabs) &&
      raw.tabs.every((t) => typeof t === 'string' && t.trim().length > 0) &&
      typeof raw.active === 'string'
    );
  }
  if (raw.type === 'split') {
    return (
      typeof raw.id === 'string' &&
      raw.id.trim().length > 0 &&
      (raw.dir === 'row' || raw.dir === 'col') &&
      typeof raw.ratio === 'number' &&
      Number.isFinite(raw.ratio) &&
      raw.ratio > 0 &&
      raw.ratio < 1 &&
      isValidLayoutNode(raw.a, depth + 1) &&
      isValidLayoutNode(raw.b, depth + 1)
    );
  }
  return false;
}

/** 递归替换布局树中的单个标签 ID（用于将占位键平滑升级为真实 `session:<sid>`）。 */
export function renameTabIdInLayout(
  node: LayoutNode,
  fromTabId: string,
  toTabId: string,
): LayoutNode {
  if (fromTabId === toTabId) return node;
  if (node.type === 'group') {
    let changed = false;
    const seen = new Set<string>();
    const nextTabs: string[] = [];
    for (const tabId of node.tabs) {
      const mapped = tabId === fromTabId ? toTabId : tabId;
      if (mapped !== tabId) changed = true;
      if (!seen.has(mapped)) {
        seen.add(mapped);
        nextTabs.push(mapped);
      } else {
        changed = true;
      }
    }
    const nextActive = node.active === fromTabId ? toTabId : node.active;
    if (!changed && nextActive === node.active) return node;
    return {
      ...node,
      tabs: nextTabs,
      active: nextTabs.includes(nextActive) ? nextActive : (nextTabs[0] ?? ''),
    };
  }
  const nextA = renameTabIdInLayout(node.a, fromTabId, toTabId);
  const nextB = renameTabIdInLayout(node.b, fromTabId, toTabId);
  if (nextA === node.a && nextB === node.b) return node;
  return { ...node, a: nextA, b: nextB };
}

/** 收集一棵布局树中引用的全部 `tabId`。 */
export function collectTabIdsInLayout(node: LayoutNode): Set<string> {
  const out = new Set<string>();
  for (const group of listGroups(node)) {
    for (const tabId of group.tabs) {
      out.add(tabId);
    }
  }
  return out;
}

/** 回收当前 Bot 空间内不再被任何会话布局引用的孤立标签元数据。 */
export function pruneUnreferencedSpaceTabs(space: BotSpace): BotSpace {
  const referenced = new Set<string>();
  for (const layout of Object.values(space.layoutsBySessionId)) {
    for (const group of listGroups(layout)) {
      for (const tabId of group.tabs) {
        referenced.add(tabId);
      }
    }
  }
  let changed = false;
  const nextTabsById: Record<string, SpaceTab> = {};
  for (const [tabId, tab] of Object.entries(space.tabsById)) {
    if (referenced.has(tabId)) {
      nextTabsById[tabId] = tab;
    } else {
      changed = true;
    }
  }
  if (!changed) return space;
  return { ...space, tabsById: nextTabsById };
}

/** 向指定分组静默追加标签但不改变当前分组的 `active` 标签（供后台 `focus: false` 铺场使用）。 */
function appendTabQuietlyInGroup(
  node: LayoutNode,
  groupId: string,
  tabId: string,
): LayoutNode {
  if (node.type === 'group') {
    if (node.id !== groupId || node.tabs.includes(tabId)) return node;
    return { ...node, tabs: [...node.tabs, tabId] };
  }
  const nextA = appendTabQuietlyInGroup(node.a, groupId, tabId);
  const nextB = appendTabQuietlyInGroup(node.b, groupId, tabId);
  if (nextA === node.a && nextB === node.b) return node;
  return { ...node, a: nextA, b: nextB };
}

/**
 * 在指定会话的二叉树布局中打开或聚焦工具标签（自动跨分屏按业务实体去重）。
 * 当 `options.focus === false` 时仅后台挂入工具分屏，不抢夺当前焦点分组与已有激活标签。
 */
export function upsertToolTabInSpace(
  space: BotSpace,
  sessionKey: string,
  tab: SpaceTab,
  mainSessionTab?: SpaceTab,
  options?: { focus?: boolean; reuseOrigin?: boolean },
): BotSpace {
  const shouldFocus = options?.focus !== false;
  const mainTabId = protectedMainTabIdForSessionKey(sessionKey);
  const existingLayout =
    space.layoutsBySessionId[sessionKey] ?? createSinglePaneLayout(mainTabId);
  const matched = findMatchingEntityTabInLayout(space, existingLayout, tab, {
    reuseOrigin: options?.reuseOrigin,
  });
  const effectiveTab: SpaceTab =
    matched && matched.id !== tab.id ? { ...tab, id: matched.id } : tab;

  let nextLayout: LayoutNode;
  if (shouldFocus) {
    nextLayout = openToolTabInLayout(
      existingLayout,
      mainTabId,
      effectiveTab.id,
    );
  } else if (findGroupByTab(existingLayout, effectiveTab.id)) {
    nextLayout = existingLayout;
  } else {
    const groups = listGroups(existingLayout);
    const sessionGroup = findGroupByTab(existingLayout, mainTabId) ?? groups[0];
    const otherGroups = sessionGroup
      ? groups.filter((group) => group.id !== sessionGroup.id)
      : [];
    const targetToolGroup =
      otherGroups.find(
        (group) =>
          group.tabs.length > 0 &&
          !group.tabs.every((id) => id.startsWith('session:')),
      ) ?? otherGroups[0];
    nextLayout = targetToolGroup
      ? appendTabQuietlyInGroup(
          existingLayout,
          targetToolGroup.id,
          effectiveTab.id,
        )
      : openToolTabInLayout(existingLayout, mainTabId, effectiveTab.id);
  }

  const nextTabsById: Record<string, SpaceTab> = {
    ...space.tabsById,
    [effectiveTab.id]: effectiveTab,
  };
  if (mainSessionTab && !nextTabsById[mainTabId]) {
    nextTabsById[mainTabId] = mainSessionTab;
  }
  const prevFocusedGroup =
    space.focusedGroupIdBySessionId[sessionKey] ??
    findGroupByTab(nextLayout, mainTabId)?.id ??
    'g-1';
  const focusedGroup = shouldFocus
    ? (findGroupByTab(nextLayout, effectiveTab.id)?.id ?? prevFocusedGroup)
    : prevFocusedGroup;
  return {
    ...space,
    activeSessionId: shouldFocus
      ? sessionKey
      : (space.activeSessionId ?? sessionKey),
    layoutsBySessionId: {
      ...space.layoutsBySessionId,
      [sessionKey]: nextLayout,
    },
    tabsById: nextTabsById,
    focusedGroupIdBySessionId: {
      ...space.focusedGroupIdBySessionId,
      [sessionKey]: focusedGroup,
    },
  };
}

/** 从空间内全部会话布局树中安全关闭非主会话标签（含未落盘草稿会话），并回收未引用元数据。 */
export function removeTabFromSpace(space: BotSpace, tabId: string): BotSpace {
  let mutated = false;
  const nextLayouts: Record<string, LayoutNode> = {};
  const nextFocused: Record<string, string> = {};
  const isDraftSessionTab = tabId.startsWith('draft:');

  for (const [sessionKey, layout] of Object.entries(space.layoutsBySessionId)) {
    if (isDraftSessionTab && sessionKey === tabId) {
      mutated = true;
      continue;
    }
    const protectedId = protectedMainTabIdForSessionKey(sessionKey);
    const updated = closeTab(layout, tabId, protectedId);
    if (updated !== layout) {
      mutated = true;
      const groups = listGroups(updated);
      const currentFocused = space.focusedGroupIdBySessionId[sessionKey];
      nextFocused[sessionKey] =
        currentFocused && groups.some((g) => g.id === currentFocused)
          ? currentFocused
          : (groups[0]?.id ?? 'g-1');
    } else if (space.focusedGroupIdBySessionId[sessionKey]) {
      nextFocused[sessionKey] = space.focusedGroupIdBySessionId[sessionKey];
    }
    nextLayouts[sessionKey] = updated;
  }

  if (!mutated && !(tabId in space.tabsById)) return space;
  const nextActiveSessionId =
    isDraftSessionTab && space.activeSessionId === tabId
      ? (Object.keys(nextLayouts)[0] ?? null)
      : space.activeSessionId;
  return pruneUnreferencedSpaceTabs({
    ...space,
    activeSessionId: nextActiveSessionId,
    layoutsBySessionId: nextLayouts,
    focusedGroupIdBySessionId: nextFocused,
  });
}

// ---- 纯函数派生选择器（唯一二叉树真源，零双写镜像） ----

/** 列出指定空间内当前被引用的全部标签页（优先按当前激活会话布局的阅读顺序输出）。 */
export function selectSpaceAllTabs(
  space: BotSpace | null | undefined,
): SpaceTab[] {
  if (!space) return [];
  const seen = new Set<string>();
  const out: SpaceTab[] = [];
  const pushTab = (tabId: string) => {
    if (seen.has(tabId)) return;
    const tab = space.tabsById[tabId];
    if (!tab) return;
    seen.add(tabId);
    out.push(tab);
  };

  const activeKey = space.activeSessionId;
  if (activeKey) {
    const activeLayout = space.layoutsBySessionId[activeKey];
    if (activeLayout) {
      for (const group of listGroups(activeLayout)) {
        for (const tabId of group.tabs) {
          pushTab(tabId);
        }
      }
    }
  }
  for (const [sessionKey, layout] of Object.entries(space.layoutsBySessionId)) {
    if (sessionKey === activeKey) continue;
    for (const group of listGroups(layout)) {
      for (const tabId of group.tabs) {
        pushTab(tabId);
      }
    }
  }
  for (const tabId of Object.keys(space.tabsById)) {
    pushTab(tabId);
  }
  return out;
}

/** 按 `SpaceTabKind` 筛选指定空间内所有已打开的标签页（供后台终端对账、浏览器同步等复用）。 */
export function selectSpaceTabsByKind(
  space: BotSpace | null | undefined,
  kind: SpaceTabKind,
): SpaceTab[] {
  if (!space) return [];
  return selectSpaceAllTabs(space).filter((tab) => tab.kind === kind);
}

/** 读取指定（或当前激活）会话的二叉树分屏布局树。 */
export function selectActiveSessionLayout(
  space: BotSpace | null | undefined,
  sessionKey?: string | null,
): LayoutNode | null {
  if (!space) return null;
  const resolvedKey = sessionKey ?? space.activeSessionId;
  if (!resolvedKey) return null;
  return space.layoutsBySessionId[resolvedKey] ?? null;
}

/** 列出指定（或当前激活）会话布局树中的所有标签元数据。 */
export function selectActiveSessionTabs(
  space: BotSpace | null | undefined,
  sessionKey?: string | null,
): SpaceTab[] {
  if (!space) return [];
  const layout = selectActiveSessionLayout(space, sessionKey);
  if (!layout) return [];
  const seen = new Set<string>();
  const out: SpaceTab[] = [];
  for (const group of listGroups(layout)) {
    for (const tabId of group.tabs) {
      if (seen.has(tabId)) continue;
      const tab = space.tabsById[tabId];
      if (!tab) continue;
      seen.add(tabId);
      out.push(tab);
    }
  }
  return out;
}

export interface FocusedGroupAndTab {
  sessionKey: string;
  layout: LayoutNode;
  group: LayoutGroupNode;
  tab: SpaceTab | null;
}

/** 读取指定（或当前激活）会话中键盘聚焦的分屏叶分组及其当前激活标签。 */
export function selectFocusedGroupAndTab(
  space: BotSpace | null | undefined,
  sessionKey?: string | null,
): FocusedGroupAndTab | null {
  if (!space) return null;
  const resolvedKey = sessionKey ?? space.activeSessionId;
  if (!resolvedKey) return null;
  const layout = space.layoutsBySessionId[resolvedKey];
  if (!layout) return null;
  const groups = listGroups(layout);
  const focusedId = space.focusedGroupIdBySessionId[resolvedKey];
  const group =
    (focusedId ? groups.find((g) => g.id === focusedId) : undefined) ??
    groups[0];
  if (!group) return null;
  return {
    sessionKey: resolvedKey,
    layout,
    group,
    tab: space.tabsById[group.active] ?? null,
  };
}

/** 收集空间内所有已打开的非瞬态会话 ID（含各会话主布局与分屏对照会话）。 */
export function selectOpenSessionIds(
  space: BotSpace | null | undefined,
): Set<string> {
  const ids = new Set<string>();
  if (!space) return ids;
  for (const sessionKey of Object.keys(space.layoutsBySessionId)) {
    if (
      sessionKey &&
      !sessionKey.startsWith('home:') &&
      !sessionKey.startsWith('draft:')
    ) {
      ids.add(sessionKey);
    }
  }
  for (const tab of Object.values(space.tabsById)) {
    if (tab.kind === 'session' && tab.sessionId) {
      ids.add(tab.sessionId);
    }
  }
  return ids;
}

/** 收集空间内在非主位（分屏对照格）打开的会话 ID。 */
export function selectSecondarySessionIds(
  space: BotSpace | null | undefined,
): Set<string> {
  const ids = new Set<string>();
  if (!space) return ids;
  for (const [sessionKey, layout] of Object.entries(space.layoutsBySessionId)) {
    const mainTabId = protectedMainTabIdForSessionKey(sessionKey);
    for (const group of listGroups(layout)) {
      for (const tabId of group.tabs) {
        if (tabId === mainTabId) continue;
        const tab = space.tabsById[tabId];
        if (tab?.kind === 'session' && tab.sessionId) {
          ids.add(tab.sessionId);
        }
      }
    }
  }
  return ids;
}

/** 在指定空间内解析当前激活的已物化会话 ID（优先聚焦对照会话，次之空间激活会话，最后回退主会话）。 */
export function selectActiveMaterializedSessionId(
  space: BotSpace | null | undefined,
  homeSessionId?: string | null,
): string | null {
  const focused = selectFocusedGroupAndTab(space);
  if (focused?.tab?.kind === 'session' && focused.tab.sessionId) {
    return focused.tab.sessionId;
  }
  const activeKey = space?.activeSessionId ?? null;
  if (
    activeKey &&
    !activeKey.startsWith('home:') &&
    !activeKey.startsWith('draft:')
  ) {
    return activeKey;
  }
  return homeSessionId ?? null;
}

/** 对布局树中每个叶分组应用最大标签数限制，优先保留受保护主标签与当前激活标签。 */
function enforceGroupTabCapInLayout(
  node: LayoutNode,
  protectedMainTabId: string,
  maxTabs: number,
): LayoutNode {
  if (node.type === 'group') {
    if (node.tabs.length <= maxTabs) return node;
    const next = [...node.tabs];
    while (next.length > maxTabs) {
      const evictIdx = next.findIndex(
        (id) => id !== protectedMainTabId && id !== node.active,
      );
      if (evictIdx < 0) break;
      next.splice(evictIdx, 1);
    }
    return {
      ...node,
      tabs: next,
      active: next.includes(node.active) ? node.active : (next[0] ?? ''),
    };
  }
  const nextA = enforceGroupTabCapInLayout(node.a, protectedMainTabId, maxTabs);
  const nextB = enforceGroupTabCapInLayout(node.b, protectedMainTabId, maxTabs);
  if (nextA === node.a && nextB === node.b) return node;
  return { ...node, a: nextA, b: nextB };
}

/**
 * 将持久化读取的工作台快照清洗为安全的运行时 `PersistedWorkbenchSpaces`：
 * - 丢弃非 `bot:*` 空间、未知/瞬态标签类型与损坏布局树；
 * - 将 `delegation_peek` 快照平滑归一化为标准 `kind: 'session'` 标签；
 * - 对每会话布局树执行跨分屏同实体去重与孤立标签元数据回收。
 */
export function sanitizePersistedWorkbenchSpaces(
  raw: unknown,
  sanitizeTab: (rawTab: unknown) => SpaceTab | null,
  maxSessionCount = 25,
): PersistedWorkbenchSpaces {
  const empty = createEmptyPersistedWorkbenchSpaces();
  if (
    !isRecord(raw) ||
    raw.version !== PERSIST_SCHEMA_VERSION ||
    !isRecord(raw.spacesByKey)
  ) {
    return empty;
  }
  const spacesByKey: Record<SpaceKey, BotSpace> = {};
  for (const [key, rawSpace] of Object.entries(raw.spacesByKey)) {
    if (!key.startsWith('bot:') || !isRecord(rawSpace)) continue;
    const rawTabs = isRecord(rawSpace.tabsById) ? rawSpace.tabsById : {};
    const tabsById: Record<string, SpaceTab> = {};
    const renamedTabIds = new Map<string, string>();
    for (const [tabId, rawTab] of Object.entries(rawTabs)) {
      const clean = sanitizeTab(rawTab);
      if (clean && !TRANSIENT_PERSIST_KINDS.has(clean.kind)) {
        if (clean.id !== tabId) {
          renamedTabIds.set(tabId, clean.id);
        }
        if (!(clean.id in tabsById)) {
          tabsById[clean.id] = clean;
        }
      }
    }
    const validTabIds = new Set(Object.keys(tabsById));
    const rawLayouts = isRecord(rawSpace.layoutsBySessionId)
      ? rawSpace.layoutsBySessionId
      : {};
    const layoutsBySessionId: Record<string, LayoutNode> = {};
    const focusedGroupIdBySessionId: Record<string, string> = {};
    const rawFocused = isRecord(rawSpace.focusedGroupIdBySessionId)
      ? rawSpace.focusedGroupIdBySessionId
      : {};

    const activeSessionId =
      typeof rawSpace.activeSessionId === 'string' &&
      rawSpace.activeSessionId.trim() &&
      !rawSpace.activeSessionId.startsWith('draft:')
        ? rawSpace.activeSessionId.trim()
        : null;

    const sessionEntries = Object.entries(rawLayouts).filter(
      ([sessionKey, rawLayout]) =>
        Boolean(sessionKey.trim()) &&
        !sessionKey.startsWith('draft:') &&
        isValidLayoutNode(rawLayout),
    );
    const cappedEntries =
      sessionEntries.length <= maxSessionCount
        ? sessionEntries
        : (() => {
            const tail = sessionEntries.slice(-maxSessionCount);
            if (
              activeSessionId &&
              !tail.some(([sid]) => sid === activeSessionId)
            ) {
              const activeEntry = sessionEntries.find(
                ([sid]) => sid === activeSessionId,
              );
              if (activeEntry) {
                return [...tail.slice(1), activeEntry];
              }
            }
            return tail;
          })();

    for (const [sessionKey, rawLayout] of cappedEntries) {
      const mainTabId = protectedMainTabIdForSessionKey(sessionKey);
      validTabIds.add(mainTabId);
      let remappedLayout = rawLayout as LayoutNode;
      for (const [fromId, toId] of renamedTabIds) {
        remappedLayout = renameTabIdInLayout(remappedLayout, fromId, toId);
      }
      const prunedLayout = pruneUnknownTabs(
        remappedLayout,
        validTabIds,
        mainTabId,
      );
      const dedupedLayout = deduplicateLayoutEntities(
        prunedLayout,
        tabsById,
        mainTabId,
      );
      const cleanLayout = enforceGroupTabCapInLayout(
        dedupedLayout,
        mainTabId,
        maxSessionCount,
      );
      layoutsBySessionId[sessionKey] = cleanLayout;
      const rawFocusGroup = rawFocused[sessionKey];
      const groups = listGroups(cleanLayout);
      focusedGroupIdBySessionId[sessionKey] =
        typeof rawFocusGroup === 'string' &&
        groups.some((g) => g.id === rawFocusGroup)
          ? rawFocusGroup
          : (groups[0]?.id ?? 'g-1');
    }

    const fallbackSessionId = Object.keys(layoutsBySessionId)[0] ?? null;
    spacesByKey[key as SpaceKey] = pruneUnreferencedSpaceTabs({
      activeSessionId:
        activeSessionId && activeSessionId in layoutsBySessionId
          ? activeSessionId
          : fallbackSessionId,
      layoutsBySessionId,
      tabsById,
      focusedGroupIdBySessionId,
    });
  }

  const rawActiveKey =
    typeof raw.activeSpaceKey === 'string' &&
    raw.activeSpaceKey.startsWith('bot:')
      ? (raw.activeSpaceKey as SpaceKey)
      : null;
  const rawLastBot =
    typeof raw.lastBotSpaceKey === 'string' &&
    raw.lastBotSpaceKey.startsWith('bot:')
      ? (raw.lastBotSpaceKey as BotSpaceKey)
      : null;

  return {
    version: PERSIST_SCHEMA_VERSION,
    activeSpaceKey:
      rawActiveKey && rawActiveKey in spacesByKey ? rawActiveKey : null,
    lastBotSpaceKey:
      rawLastBot && rawLastBot in spacesByKey ? rawLastBot : null,
    spacesByKey,
  };
}

/** 构造落盘到本地存储的纯净工作台快照（剥离草稿、启动器与运行瞬态字段，并按上限裁剪持久化会话数）。 */
export function buildPersistedWorkbenchSpaces(
  params: {
    activeSpaceKey: SpaceKey | null;
    lastBotSpaceKey: BotSpaceKey | null;
    spacesByKey: Record<SpaceKey, BotSpace>;
  },
  maxSessionCount = 25,
): PersistedWorkbenchSpaces {
  const cleanSpaces: Record<SpaceKey, BotSpace> = {};
  for (const [key, space] of Object.entries(params.spacesByKey)) {
    const cleanTabs: Record<string, SpaceTab> = {};
    for (const [tabId, tab] of Object.entries(space.tabsById)) {
      if (TRANSIENT_PERSIST_KINDS.has(tab.kind)) continue;
      const { hasActiveProcess: _ignored, ...rest } = tab;
      cleanTabs[tabId] = rest;
    }
    const validIds = new Set(Object.keys(cleanTabs));
    const cleanLayouts: Record<string, LayoutNode> = {};
    const cleanFocused: Record<string, string> = {};

    const persistedActiveSession =
      space.activeSessionId && !space.activeSessionId.startsWith('draft:')
        ? space.activeSessionId
        : null;

    const persistedEntries = Object.entries(space.layoutsBySessionId).filter(
      ([sessionKey]) =>
        Boolean(sessionKey.trim()) && !sessionKey.startsWith('draft:'),
    );
    const cappedEntries =
      persistedEntries.length <= maxSessionCount
        ? persistedEntries
        : (() => {
            const tail = persistedEntries.slice(-maxSessionCount);
            if (
              persistedActiveSession &&
              !tail.some(([sid]) => sid === persistedActiveSession)
            ) {
              const activeEntry = persistedEntries.find(
                ([sid]) => sid === persistedActiveSession,
              );
              if (activeEntry) {
                return [...tail.slice(1), activeEntry];
              }
            }
            return tail;
          })();

    for (const [sessionKey, layout] of cappedEntries) {
      const mainTabId = protectedMainTabIdForSessionKey(sessionKey);
      validIds.add(mainTabId);
      const sanitized = enforceGroupTabCapInLayout(
        deduplicateLayoutEntities(
          pruneUnknownTabs(layout, validIds, mainTabId),
          cleanTabs,
          mainTabId,
        ),
        mainTabId,
        maxSessionCount,
      );
      cleanLayouts[sessionKey] = sanitized;
      const groups = listGroups(sanitized);
      const prevFocused = space.focusedGroupIdBySessionId[sessionKey];
      cleanFocused[sessionKey] =
        prevFocused && groups.some((g) => g.id === prevFocused)
          ? prevFocused
          : (groups[0]?.id ?? 'g-1');
    }

    const fallbackPersistedSession = Object.keys(cleanLayouts)[0] ?? null;
    cleanSpaces[key as SpaceKey] = pruneUnreferencedSpaceTabs({
      activeSessionId:
        persistedActiveSession && persistedActiveSession in cleanLayouts
          ? persistedActiveSession
          : fallbackPersistedSession,
      layoutsBySessionId: cleanLayouts,
      tabsById: cleanTabs,
      focusedGroupIdBySessionId: cleanFocused,
    });
  }

  return {
    version: PERSIST_SCHEMA_VERSION,
    activeSpaceKey: params.activeSpaceKey,
    lastBotSpaceKey: params.lastBotSpaceKey,
    spacesByKey: cleanSpaces,
  };
}

/** 从本地持久化存储水合并清洗唯一工作台状态。 */
export function hydrateWorkbenchSpaces(
  sanitizeTab: (rawTab: unknown) => SpaceTab | null,
  maxSessionCount = 25,
): PersistedWorkbenchSpaces {
  const raw = readWorkbenchSpacesRaw();
  return sanitizePersistedWorkbenchSpaces(raw, sanitizeTab, maxSessionCount);
}
