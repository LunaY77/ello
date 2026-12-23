/**
 * 每会话二叉树分屏工作台的状态同步、清洗、持久化与兼容投影辅助模块。
 *
 * 职责边界：
 * 1. 读写工作台持久化快照（`WORKBENCH_V3_STORAGE_KEY`），首次读取时兼容解析已有本地存储数据并保留原键；
 * 2. 提供每会话布局树（`LayoutNode`）的不可变工具操作：主标签键推导、重命名草稿/Home 占位键、
 *    未引用标签字典回收，以及每会话空间状态到 `BotSpaceLayout` 的只读兼容投影。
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
  'delegation_peek',
]);

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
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

/** 递归替换布局树中的单个标签 ID（用于将 `home:<bot>` 或 `draft:...` 平滑升级为真实 `session:<sid>`）。 */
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

/** 在指定会话的二叉树布局中打开或聚焦工具标签。 */
export function upsertToolTabInSpaceV3(
  space: BotSpaceV3,
  sessionKey: string,
  tab: SpaceTab,
  mainSessionTab?: SpaceTab,
): BotSpaceV3 {
  const mainTabId = protectedMainTabIdForSessionKey(sessionKey);
  const existingLayout =
    space.layoutsBySessionId[sessionKey] ?? createSinglePaneLayout(mainTabId);
  const nextLayout = openToolTabInLayout(existingLayout, mainTabId, tab.id);
  const nextTabsById: Record<string, SpaceTab> = {
    ...space.tabsById,
    [tab.id]: tab,
  };
  if (mainSessionTab && !nextTabsById[mainTabId]) {
    nextTabsById[mainTabId] = mainSessionTab;
  }
  const focusedGroup =
    findGroupByTab(nextLayout, tab.id)?.id ??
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

/** 将持久化读取的工作台快照清洗为安全的运行时 `PersistedWorkbenchSpacesV3`。 */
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
    for (const [tabId, rawTab] of Object.entries(rawTabs)) {
      const clean = sanitizeTab(rawTab);
      if (clean && !TRANSIENT_PERSIST_KINDS.has(clean.kind)) {
        tabsById[tabId] = clean;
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
      const cleanLayout = pruneUnknownTabs(rawLayout, validTabIds, mainTabId);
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
      const sanitized = pruneUnknownTabs(layout, validIds, mainTabId);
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

  // 先收集所有已打开的 session 标签（确保左栏规则 1 看到已打开会话）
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
      // 兼容解析成功：落盘当前结构并保留原存储键作为回退兜底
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
