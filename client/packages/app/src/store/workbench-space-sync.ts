/**
 * 每会话二叉树分屏工作台的状态同步、清洗、实体去重、持久化与兼容投影辅助模块。
 *
 * 职责边界：
 * 1. 读写工作台持久化快照（`WORKBENCH_V3_STORAGE_KEY`），首次读取时兼容解析已有本地存储数据并保留原键；
 * 2. 提供每会话布局树（`LayoutNode`）的不可变工具操作：主标签键推导、重命名草稿/Home 占位键、
 *    未引用标签字典回收、跨分屏同实体去重，以及每会话空间状态到 `BotSpaceLayout` 的只读兼容投影。
 */

import type {
  BotSpaceKey,
  BotSpaceLayout,
  InspectorTab,
  SpaceKey,
  SpaceTab,
} from './workbench';
import {
  closeTab,
  createSinglePaneLayout,
  findGroupByTab,
  listGroups,
  openToolTab as openToolTabInLayout,
  pruneUnknownTabs,
  type LayoutNode,
} from './workbench-layout';
import {
  createEmptyPersistedWorkbenchSpacesV3,
  migrateWorkbenchV2ToV3,
  WORKBENCH_V3_STORAGE_KEY,
  type BotSpaceV3,
  type PersistedWorkbenchSpacesV3,
} from './workbench-migration';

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
  space: BotSpaceV3,
  layout: LayoutNode,
  candidate: SpaceTab,
  options?: { reuseOrigin?: boolean; excludeTabId?: string },
): SpaceTab | null {
  const excluded = options?.excludeTabId;
  const groups = listGroups(layout);

  // 1. 精确 ID 优先
  if (candidate.id !== excluded) {
    for (const group of groups) {
      if (group.tabs.includes(candidate.id)) {
        const direct = space.tabsById[candidate.id];
        if (direct) return direct;
      }
    }
  }

  // 2. 跨分屏业务实体键匹配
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
export function createEmptyBotSpaceV3(): BotSpaceV3 {
  return {
    activeSessionId: null,
    layoutsBySessionId: {},
    tabsById: {},
    focusedGroupIdBySessionId: {},
  };
}

/** 读取 `localStorage` 中的工作台持久化原始 JSON。 */
export function readWorkbenchSpacesV3Raw(
  storage: Pick<Storage, 'getItem'> | null = typeof window !== 'undefined'
    ? window.localStorage
    : null,
): unknown {
  if (!storage) return null;
  try {
    const raw = storage.getItem(WORKBENCH_V3_STORAGE_KEY);
    if (!raw) return null;
    return JSON.parse(raw) as unknown;
  } catch {
    return null;
  }
}

/** 将序列化快照写入 `WORKBENCH_V3_STORAGE_KEY`（不修改或删除兼容存储键）。 */
export function writeWorkbenchSpacesV3Raw(
  payload: unknown,
  storage: Pick<Storage, 'setItem' | 'removeItem'> | null = typeof window !==
  'undefined'
    ? window.localStorage
    : null,
): void {
  if (!storage) return;
  try {
    if (payload === null || payload === undefined) {
      storage.removeItem(WORKBENCH_V3_STORAGE_KEY);
      return;
    }
    storage.setItem(WORKBENCH_V3_STORAGE_KEY, JSON.stringify(payload));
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
export function pruneUnreferencedSpaceV3Tabs(space: BotSpaceV3): BotSpaceV3 {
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

/** 在指定会话的二叉树布局中打开或聚焦工具标签（自动跨分屏按业务实体去重）。 */
export function upsertToolTabInSpaceV3(
  space: BotSpaceV3,
  sessionKey: string,
  tab: SpaceTab,
  mainSessionTab?: SpaceTab,
): BotSpaceV3 {
  const mainTabId = protectedMainTabIdForSessionKey(sessionKey);
  const existingLayout =
    space.layoutsBySessionId[sessionKey] ?? createSinglePaneLayout(mainTabId);
  const matched = findMatchingEntityTabInLayout(space, existingLayout, tab);
  const effectiveTab: SpaceTab =
    matched && matched.id !== tab.id ? { ...tab, id: matched.id } : tab;

  const nextLayout = openToolTabInLayout(
    existingLayout,
    mainTabId,
    effectiveTab.id,
  );
  const nextTabsById: Record<string, SpaceTab> = {
    ...space.tabsById,
    [effectiveTab.id]: effectiveTab,
  };
  if (mainSessionTab && !nextTabsById[mainTabId]) {
    nextTabsById[mainTabId] = mainSessionTab;
  }
  const focusedGroup =
    findGroupByTab(nextLayout, effectiveTab.id)?.id ??
    space.focusedGroupIdBySessionId[sessionKey] ??
    'g-1';
  return {
    ...space,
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

/** 从空间内全部会话布局树中安全关闭非主会话标签，并回收未引用元数据。 */
export function removeTabFromSpaceV3(
  space: BotSpaceV3,
  tabId: string,
): BotSpaceV3 {
  let mutated = false;
  const nextLayouts: Record<string, LayoutNode> = {};
  const nextFocused: Record<string, string> = {
    ...space.focusedGroupIdBySessionId,
  };

  for (const [sessionKey, layout] of Object.entries(space.layoutsBySessionId)) {
    const protectedId = protectedMainTabIdForSessionKey(sessionKey);
    const updated = closeTab(layout, tabId, protectedId);
    if (updated !== layout) {
      mutated = true;
      const groups = listGroups(updated);
      const currentFocused = nextFocused[sessionKey];
      if (!currentFocused || !groups.some((g) => g.id === currentFocused)) {
        nextFocused[sessionKey] = groups[0]?.id ?? 'g-1';
      }
    }
    nextLayouts[sessionKey] = updated;
  }

  if (!mutated && !(tabId in space.tabsById)) return space;
  return pruneUnreferencedSpaceV3Tabs({
    ...space,
    layoutsBySessionId: nextLayouts,
    focusedGroupIdBySessionId: nextFocused,
  });
}

/**
 * 将持久化读取的工作台快照清洗为安全的运行时 `PersistedWorkbenchSpacesV3`：
 * - 自动将历史持久化快照中残留的 `delegation_peek` 标签平滑转换为标准 `kind: 'session'`（以目标子会话为 `sessionId`）或安全剔除；
 * - 同步去重单会话布局树内跨分屏指向同一实体的冗余页签。
 */
export function sanitizePersistedWorkbenchV3(
  raw: unknown,
  sanitizeTab: (rawTab: unknown) => SpaceTab | null,
): PersistedWorkbenchSpacesV3 | null {
  if (!isRecord(raw) || raw.version !== 3 || !isRecord(raw.spacesByKey)) {
    return null;
  }
  const spacesByKey: Record<SpaceKey, BotSpaceV3> = {};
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

    for (const [sessionKey, rawLayout] of Object.entries(rawLayouts)) {
      if (
        !sessionKey.trim() ||
        sessionKey.startsWith('draft:') ||
        sessionKey.startsWith('home:') ||
        !isValidLayoutNode(rawLayout)
      ) {
        continue;
      }
      const mainTabId = protectedMainTabIdForSessionKey(sessionKey);
      validTabIds.add(mainTabId);
      let remappedLayout = rawLayout;
      for (const [fromId, toId] of renamedTabIds) {
        remappedLayout = renameTabIdInLayout(remappedLayout, fromId, toId);
      }
      const prunedLayout = pruneUnknownTabs(
        remappedLayout,
        validTabIds,
        mainTabId,
      );
      const cleanLayout = deduplicateLayoutEntities(
        prunedLayout,
        tabsById,
        mainTabId,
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

    const activeSessionId =
      typeof rawSpace.activeSessionId === 'string' &&
      rawSpace.activeSessionId.trim() &&
      !rawSpace.activeSessionId.startsWith('draft:')
        ? rawSpace.activeSessionId.trim()
        : null;

    spacesByKey[key as SpaceKey] = pruneUnreferencedSpaceV3Tabs({
      activeSessionId,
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
  const inspectorTab: InspectorTab =
    raw.inspectorTab === 'chats' ||
    raw.inspectorTab === 'memory' ||
    raw.inspectorTab === 'settings'
      ? raw.inspectorTab
      : 'home';

  return {
    version: 3,
    activeSpaceKey:
      rawActiveKey && rawActiveKey in spacesByKey ? rawActiveKey : null,
    lastBotSpaceKey:
      rawLastBot && rawLastBot in spacesByKey ? rawLastBot : null,
    spacesByKey,
    inspectorTab,
  };
}

/** 构造落盘到工作台本地存储的纯净持久化快照（剥离草稿/启动器/运行瞬态字段）。 */
export function buildPersistedWorkbenchSpacesV3(params: {
  activeSpaceKey: SpaceKey | null;
  lastBotSpaceKey: BotSpaceKey | null;
  spacesV3ByKey: Record<SpaceKey, BotSpaceV3>;
  inspectorTab: InspectorTab;
}): PersistedWorkbenchSpacesV3 {
  const cleanSpaces: Record<SpaceKey, BotSpaceV3> = {};
  for (const [key, space] of Object.entries(params.spacesV3ByKey)) {
    const cleanTabs: Record<string, SpaceTab> = {};
    for (const [tabId, tab] of Object.entries(space.tabsById)) {
      if (TRANSIENT_PERSIST_KINDS.has(tab.kind)) continue;
      const { hasActiveProcess: _ignored, ...rest } = tab;
      cleanTabs[tabId] = rest;
    }
    const validIds = new Set(Object.keys(cleanTabs));
    const cleanLayouts: Record<string, LayoutNode> = {};
    const cleanFocused: Record<string, string> = {};

    for (const [sessionKey, layout] of Object.entries(
      space.layoutsBySessionId,
    )) {
      if (
        sessionKey.startsWith('draft:') ||
        sessionKey.startsWith('home:') ||
        !sessionKey.trim()
      ) {
        continue;
      }
      const mainTabId = protectedMainTabIdForSessionKey(sessionKey);
      validIds.add(mainTabId);
      const sanitized = deduplicateLayoutEntities(
        pruneUnknownTabs(layout, validIds, mainTabId),
        cleanTabs,
        mainTabId,
      );
      cleanLayouts[sessionKey] = sanitized;
      const groups = listGroups(sanitized);
      const prevFocused = space.focusedGroupIdBySessionId[sessionKey];
      cleanFocused[sessionKey] =
        prevFocused && groups.some((g) => g.id === prevFocused)
          ? prevFocused
          : (groups[0]?.id ?? 'g-1');
    }

    const persistedActiveSession =
      space.activeSessionId &&
      !space.activeSessionId.startsWith('draft:') &&
      !space.activeSessionId.startsWith('home:')
        ? space.activeSessionId
        : null;

    cleanSpaces[key as SpaceKey] = pruneUnreferencedSpaceV3Tabs({
      activeSessionId: persistedActiveSession,
      layoutsBySessionId: cleanLayouts,
      tabsById: cleanTabs,
      focusedGroupIdBySessionId: cleanFocused,
    });
  }

  return {
    version: 3,
    activeSpaceKey: params.activeSpaceKey,
    lastBotSpaceKey: params.lastBotSpaceKey,
    spacesByKey: cleanSpaces,
    inspectorTab: params.inspectorTab,
  };
}

/** 将每会话空间快照投影为兼容的 `BotSpaceLayout`（供宿主路由、侧栏与终端对账只读消费）。 */
export function projectV3SpaceToCompatLayout(
  botId: string,
  space: BotSpaceV3,
  createHomeTabFn: (botId: string, title?: string) => SpaceTab,
  defaultRatio: number,
): BotSpaceLayout {
  const home = createHomeTabFn(botId, 'Home');
  const primaryTabs: SpaceTab[] = [home];
  const secondaryTabs: SpaceTab[] = [];
  const seenPrimary = new Set<string>([home.id]);
  const seenSecondary = new Set<string>();

  const activeSessionKey = space.activeSessionId;
  const activeLayout = activeSessionKey
    ? space.layoutsBySessionId[activeSessionKey]
    : undefined;

  // 先收集所有已打开的 session 标签（确保左栏看到已打开会话）
  for (const tab of Object.values(space.tabsById)) {
    if (tab.kind === 'session' && !seenPrimary.has(tab.id)) {
      seenPrimary.add(tab.id);
      primaryTabs.push(tab);
    }
  }

  // 把激活会话（以及其他会话）里的工具标签投影到 secondary，确保 Root 后台进程对账与终端保活可见
  const activeGroups = activeLayout ? listGroups(activeLayout) : [];
  const mainTabId = activeSessionKey
    ? protectedMainTabIdForSessionKey(activeSessionKey)
    : home.id;

  if (activeGroups.length > 1) {
    for (const group of activeGroups) {
      for (const tabId of group.tabs) {
        if (tabId === mainTabId) continue;
        const tab = space.tabsById[tabId];
        if (!tab || tab.kind === 'home' || seenSecondary.has(tab.id)) continue;
        seenSecondary.add(tab.id);
        secondaryTabs.push(tab);
      }
    }
  } else {
    for (const tab of Object.values(space.tabsById)) {
      if (
        tab.kind !== 'session' &&
        tab.kind !== 'home' &&
        !seenSecondary.has(tab.id)
      ) {
        seenSecondary.add(tab.id);
        secondaryTabs.push(tab);
      }
    }
  }

  const activePrimaryTabId =
    activeSessionKey && seenPrimary.has(mainTabId) ? mainTabId : home.id;
  const MAX_COMPAT_TABS = 25;
  const cappedPrimaryTabs =
    primaryTabs.length <= MAX_COMPAT_TABS
      ? primaryTabs
      : (() => {
          const tail = primaryTabs.slice(-(MAX_COMPAT_TABS - 1));
          const activeTab = primaryTabs.find(
            (tab) => tab.id === activePrimaryTabId,
          );
          if (
            activeTab &&
            activeTab.id !== home.id &&
            !tail.some((tab) => tab.id === activeTab.id)
          ) {
            return [home, ...tail.slice(1), activeTab];
          }
          return [home, ...tail];
        })();
  const focusedGroupId = activeSessionKey
    ? space.focusedGroupIdBySessionId[activeSessionKey]
    : undefined;
  const focusedGroup = activeGroups.find((g) => g.id === focusedGroupId);
  const focusedInSecondary = Boolean(
    focusedGroup &&
    focusedGroup.active !== mainTabId &&
    seenSecondary.has(focusedGroup.active),
  );

  return {
    primary: {
      tabs: cappedPrimaryTabs,
      activeTabId: cappedPrimaryTabs.some((t) => t.id === activePrimaryTabId)
        ? activePrimaryTabId
        : home.id,
    },
    secondary:
      secondaryTabs.length > 0
        ? {
            tabs: secondaryTabs,
            activeTabId:
              focusedGroup && seenSecondary.has(focusedGroup.active)
                ? focusedGroup.active
                : (secondaryTabs[0]?.id ?? ''),
          }
        : null,
    splitRatio:
      activeLayout?.type === 'split' && activeLayout.dir === 'row'
        ? activeLayout.ratio
        : defaultRatio,
    focusedPane:
      secondaryTabs.length > 0 && focusedInSecondary ? 'secondary' : 'primary',
  };
}

/**
 * 统一水合入口：优先读取当前工作台持久化存储，缺失时兼容解析已存历史快照并写入，同时保留原存储键。
 */
export function hydrateWorkbenchSpacesWithV3Fallback(params: {
  readV2Raw: () => unknown;
  sanitizeTab: (rawTab: unknown) => SpaceTab | null;
  sanitizeV2: (raw: unknown) => {
    activeSpaceKey: SpaceKey | null;
    lastBotSpaceKey: BotSpaceKey | null;
    spacesByKey: Record<SpaceKey, BotSpaceLayout>;
    inspectorTab: InspectorTab;
  };
  createHomeTabFn: (botId: string, title?: string) => SpaceTab;
  defaultRatio: number;
}): {
  activeSpaceKey: SpaceKey | null;
  lastBotSpaceKey: BotSpaceKey | null;
  spacesByKey: Record<SpaceKey, BotSpaceLayout>;
  spacesV3ByKey: Record<SpaceKey, BotSpaceV3>;
  inspectorTab: InspectorTab;
} {
  const rawV3 = readWorkbenchSpacesV3Raw();
  const parsedV3 = sanitizePersistedWorkbenchV3(rawV3, params.sanitizeTab);
  if (parsedV3) {
    const projected: Record<SpaceKey, BotSpaceLayout> = {};
    for (const [key, spaceV3] of Object.entries(parsedV3.spacesByKey)) {
      if (!key.startsWith('bot:')) continue;
      projected[key as SpaceKey] = projectV3SpaceToCompatLayout(
        key.slice(4),
        spaceV3,
        params.createHomeTabFn,
        params.defaultRatio,
      );
    }
    return {
      activeSpaceKey: parsedV3.activeSpaceKey,
      lastBotSpaceKey: parsedV3.lastBotSpaceKey,
      spacesByKey: projected,
      spacesV3ByKey: parsedV3.spacesByKey,
      inspectorTab: parsedV3.inspectorTab,
    };
  }

  const rawV2 = params.readV2Raw();
  if (rawV2 !== null && rawV2 !== undefined) {
    const migrated = migrateWorkbenchV2ToV3(rawV2);
    const v2Compat = params.sanitizeV2(rawV2);
    if (migrated.ok) {
      if (Object.keys(migrated.data.spacesByKey).length > 0) {
        writeWorkbenchSpacesV3Raw(migrated.data);
      }
      return {
        activeSpaceKey: migrated.data.activeSpaceKey ?? v2Compat.activeSpaceKey,
        lastBotSpaceKey:
          migrated.data.lastBotSpaceKey ?? v2Compat.lastBotSpaceKey,
        spacesByKey: v2Compat.spacesByKey,
        spacesV3ByKey: migrated.data.spacesByKey,
        inspectorTab: migrated.data.inspectorTab,
      };
    }
    return {
      ...v2Compat,
      spacesV3ByKey: {},
    };
  }

  const empty = createEmptyPersistedWorkbenchSpacesV3();
  return {
    activeSpaceKey: empty.activeSpaceKey,
    lastBotSpaceKey: empty.lastBotSpaceKey,
    spacesByKey: {},
    spacesV3ByKey: {},
    inspectorTab: empty.inspectorTab,
  };
}
