/**
 * Bot Spaces `v2 -> v3` 纯函数迁移模块（零 `localStorage` / DOM 副作用）。
 *
 * 职责边界：
 * - 将旧版全局两栏结构（`ello.workbench.spaces.v2`）确定性迁移为每会话独立二叉树分屏布局
 *   （`ello.workbench.spaces.v3`）；
 * - 任何损坏 JSON 或非法结构绝不抛异常，统一返回 `{ ok: false, data: emptyV3, reason }`，
 *   便于调用方在迁移失败时保留 v2 原始数据一版不丢失；
 * - 严禁迁移 `home`、`launcher`、`draft` 瞬态标签，并完整保留 `leaseId`、`worktreeId`、
 *   `allowedLocalRoot`、`forkTab` 等持久化业务元数据。
 */

import type {
  BotSpaceKey,
  InspectorTab,
  PanelTab,
  PanelTabKind,
  SpaceFileViewMode,
  SpaceKey,
  SpaceTab,
} from './workbench';
import {
  createSinglePaneLayout,
  DEFAULT_SPLIT_RATIO,
  type LayoutGroupNode,
  type LayoutNode,
} from './workbench-layout';

/** v3 每会话二叉树工作台持久化键名。 */
export const WORKBENCH_V3_STORAGE_KEY = 'ello.workbench.spaces.v3';

/** 单个 Bot 空间在 v3 中的持久化快照：每个会话持有独立的二叉树分屏布局。 */
export interface BotSpaceV3 {
  /** 当前激活会话 ID；若无法从 `primary.activeTabId` 或 `homeSessionByBotId` 解析则为 `null`。 */
  activeSessionId: string | null;
  /** 每会话独立的二叉树分屏布局树，键为 `sessionId`。 */
  layoutsBySessionId: Record<string, LayoutNode>;
  /** 当前空间内所有被布局树引用的持久化标签元数据字典（不含 `home` / `launcher` / `draft`）。 */
  tabsById: Record<string, SpaceTab>;
  /** 每会话当前键盘聚焦的叶分组 ID（对应 `LayoutGroupNode.id`）。 */
  focusedGroupIdBySessionId: Record<string, string>;
}

/** `ello.workbench.spaces.v3` 顶层持久化快照结构。 */
export interface PersistedWorkbenchSpacesV3 {
  version: 3;
  activeSpaceKey: SpaceKey | null;
  lastBotSpaceKey: BotSpaceKey | null;
  spacesByKey: Record<SpaceKey, BotSpaceV3>;
  inspectorTab: InspectorTab;
}

/** `migrateWorkbenchV2ToV3` 的判别联合返回结果。 */
export type MigrateWorkbenchResult =
  | {
      ok: true;
      data: PersistedWorkbenchSpacesV3;
      warnings: string[];
    }
  | {
      ok: false;
      data: PersistedWorkbenchSpacesV3;
      reason: string;
    };

type MigratableTabKind =
  'session' | 'terminal' | 'browser' | 'file' | 'fork' | 'context';

interface TaggedTab {
  tab: SpaceTab;
  pane: 'primary' | 'secondary';
}

interface SessionBucket {
  primaryToolTabs: SpaceTab[];
  secondaryTabs: SpaceTab[];
}

const RECOGNIZED_V2_ROOT_KEYS: ReadonlySet<string> = new Set([
  'version',
  'activeSpaceKey',
  'lastBotSpaceKey',
  'spacesByKey',
  'inspectorTab',
]);

const TRANSIENT_TAB_KINDS: ReadonlySet<string> = new Set([
  'home',
  'launcher',
  'draft',
]);

const MIGRATABLE_TAB_KINDS: ReadonlySet<MigratableTabKind> = new Set([
  'session',
  'terminal',
  'browser',
  'file',
  'fork',
  'context',
]);

const VALID_FILE_VIEW_MODES: ReadonlySet<SpaceFileViewMode> = new Set([
  'preview',
  'source',
  'diff',
]);

const VALID_PANEL_TAB_KINDS_LOCAL: ReadonlySet<PanelTabKind> = new Set([
  'code',
  'browser',
  'terminal',
  'pr',
  'soul',
  'fork',
  'artifacts',
]);

const MIN_MIGRATED_SPLIT_RATIO = 0.1;
const MAX_MIGRATED_SPLIT_RATIO = 0.9;

/** 禁止作为动态对象键使用的原型链保留名。 */
const FORBIDDEN_OBJECT_KEYS: ReadonlySet<string> = new Set([
  '__proto__',
  'constructor',
  'prototype',
]);

function isSafeObjectKey(key: string): boolean {
  return !FORBIDDEN_OBJECT_KEYS.has(key);
}

function hasOwnKey(obj: object, key: string): boolean {
  return Object.prototype.hasOwnProperty.call(obj, key);
}

/** 以自有可枚举数据属性写入普通对象，防止动态键触发原型链 setter。 */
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

/** 构造默认空 v3 工作台持久化结构。 */
export function createEmptyPersistedWorkbenchSpacesV3(): PersistedWorkbenchSpacesV3 {
  return {
    version: 3,
    activeSpaceKey: null,
    lastBotSpaceKey: null,
    spacesByKey: {},
    inspectorTab: 'home',
  };
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function readNonEmptyString(value: unknown): string | undefined {
  if (typeof value !== 'string') return undefined;
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed : undefined;
}

function readSafeKey(value: unknown): string | undefined {
  const str = readNonEmptyString(value);
  return str && isSafeObjectKey(str) ? str : undefined;
}

function sessionTabIdFor(sessionId: string): string {
  return `session:${sessionId}`;
}

/** 从 v2 `session` 标签安全解析 `sessionId`（优先 `tab.sessionId`，其次 `session:<id>` 前缀）。 */
function resolveSessionIdFromTab(tab: SpaceTab): string | undefined {
  const direct = readNonEmptyString(tab.sessionId);
  if (direct) return direct;
  if (tab.id.startsWith('session:')) {
    return readNonEmptyString(tab.id.slice('session:'.length));
  }
  return undefined;
}

/** 清洗并保留 `forkTab` 元数据，确保旁问来源会话与定位锚点完整迁移并过滤原型污染键。 */
function sanitizeForkTab(
  rawForkTab: unknown,
  fallbackId: string,
  fallbackTitle: string,
  botId: string,
  warnings: string[],
): PanelTab | undefined {
  if (!isRecord(rawForkTab)) return undefined;
  const rawForkId = readNonEmptyString(rawForkTab.id);
  const id = rawForkId && isSafeObjectKey(rawForkId) ? rawForkId : fallbackId;
  const rawKind = rawForkTab.kind;
  const kind: PanelTabKind =
    typeof rawKind === 'string' &&
    VALID_PANEL_TAB_KINDS_LOCAL.has(rawKind as PanelTabKind)
      ? (rawKind as PanelTabKind)
      : 'fork';

  const file = readNonEmptyString(rawForkTab.file);
  const pr = readNonEmptyString(rawForkTab.pr);
  const forkBotId = readSafeKey(rawForkTab.botId);
  const rawSourceSessionId = readNonEmptyString(rawForkTab.sourceSessionId);
  let sourceSessionId: string | undefined;
  if (rawSourceSessionId) {
    if (isSafeObjectKey(rawSourceSessionId)) {
      sourceSessionId = rawSourceSessionId;
    } else {
      warnings.push(
        `bot:${botId}: ignored unsafe forkTab.sourceSessionId "${rawSourceSessionId}".`,
      );
    }
  }
  const sourceNodeId = readNonEmptyString(rawForkTab.sourceNodeId);
  const sideSessionId = readSafeKey(rawForkTab.sideSessionId);
  const title = readNonEmptyString(rawForkTab.title) ?? fallbackTitle;
  const excerpt =
    typeof rawForkTab.excerpt === 'string' && rawForkTab.excerpt.length > 0
      ? rawForkTab.excerpt
      : undefined;
  const sourceSeq =
    typeof rawForkTab.sourceSeq === 'number' &&
    Number.isInteger(rawForkTab.sourceSeq) &&
    rawForkTab.sourceSeq >= 0
      ? rawForkTab.sourceSeq
      : undefined;

  return {
    id,
    kind,
    ...(file ? { file } : {}),
    ...(pr ? { pr } : {}),
    ...(forkBotId ? { botId: forkBotId } : {}),
    ...(sourceSessionId ? { sourceSessionId } : {}),
    ...(sourceSeq !== undefined ? { sourceSeq } : {}),
    ...(sourceNodeId ? { sourceNodeId } : {}),
    ...(sideSessionId ? { sideSessionId } : {}),
    ...(title ? { title } : {}),
    ...(excerpt ? { excerpt } : {}),
  };
}

/**
 * 清洗单条 v2 `SpaceTab`：
 * - 丢弃 `home` / `launcher` / `draft` 瞬态标签（不计为错误警告）；
 * - 丢弃非法结构或未知 `kind`（记录警告）；
 * - 剥离 `pinned`、`hasActiveProcess`、`hasUnread`、`returnTabId` 等旧瞬时字段；
 * - 完整保留 `leaseId`、`worktreeId`、`allowedLocalRoot`、`viewMode`、`revealLine`、`forkTab` 等。
 */
function sanitizeV2TabForMigration(
  raw: unknown,
  botId: string,
  warnings: string[],
): SpaceTab | null {
  if (!isRecord(raw)) {
    warnings.push(`bot:${botId}: skipped non-object tab entry.`);
    return null;
  }

  const rawKind = typeof raw.kind === 'string' ? raw.kind : '';
  if (TRANSIENT_TAB_KINDS.has(rawKind)) {
    return null;
  }

  if (!MIGRATABLE_TAB_KINDS.has(rawKind as MigratableTabKind)) {
    warnings.push(
      `bot:${botId}: skipped unsupported tab kind "${rawKind || 'unknown'}".`,
    );
    return null;
  }

  const kind = rawKind as MigratableTabKind;
  const rawId = readNonEmptyString(raw.id);
  if (!rawId) {
    warnings.push(`bot:${botId}: skipped ${kind} tab with missing id.`);
    return null;
  }
  if (!isSafeObjectKey(rawId)) {
    warnings.push(
      `bot:${botId}: skipped ${kind} tab with unsafe id "${rawId}".`,
    );
    return null;
  }
  if (kind !== 'session' && rawId.startsWith('session:')) {
    warnings.push(
      `bot:${botId}: skipped ${kind} tab "${rawId}" because "session:" prefix is reserved for session tabs.`,
    );
    return null;
  }

  const title = readNonEmptyString(raw.title) ?? kind;
  const tabBotId = readSafeKey(raw.botId) ?? botId;
  const rawSessionId = readNonEmptyString(raw.sessionId);
  let sessionId: string | undefined;
  if (rawSessionId) {
    if (isSafeObjectKey(rawSessionId)) {
      sessionId = rawSessionId;
    } else {
      warnings.push(
        `bot:${botId}: ignored unsafe sessionId "${rawSessionId}" on tab "${rawId}".`,
      );
    }
  }
  const terminalId = readNonEmptyString(raw.terminalId);
  const browserTabId = readNonEmptyString(raw.browserTabId);
  const url = readNonEmptyString(raw.url);
  const filePath = readNonEmptyString(raw.filePath);
  const allowedLocalRoot = readNonEmptyString(raw.allowedLocalRoot);
  const worktreeId = readNonEmptyString(raw.worktreeId);
  const leaseId = readNonEmptyString(raw.leaseId);
  const viewMode =
    typeof raw.viewMode === 'string' &&
    VALID_FILE_VIEW_MODES.has(raw.viewMode as SpaceFileViewMode)
      ? (raw.viewMode as SpaceFileViewMode)
      : undefined;
  const revealLine =
    typeof raw.revealLine === 'number' &&
    Number.isInteger(raw.revealLine) &&
    raw.revealLine > 0
      ? raw.revealLine
      : undefined;
  const forkTab = sanitizeForkTab(raw.forkTab, rawId, title, botId, warnings);

  const sanitized: SpaceTab = {
    id: rawId,
    kind,
    title,
    botId: tabBotId,
    ...(sessionId ? { sessionId } : {}),
    ...(terminalId ? { terminalId } : {}),
    ...(browserTabId ? { browserTabId } : {}),
    ...(url ? { url } : {}),
    ...(filePath ? { filePath } : {}),
    ...(viewMode ? { viewMode } : {}),
    ...(revealLine !== undefined ? { revealLine } : {}),
    ...(leaseId ? { leaseId } : {}),
    ...(allowedLocalRoot ? { allowedLocalRoot } : {}),
    ...(worktreeId ? { worktreeId } : {}),
    ...(forkTab ? { forkTab } : {}),
  };

  if (kind === 'session') {
    const resolvedSessionId = resolveSessionIdFromTab(sanitized);
    if (!resolvedSessionId || !isSafeObjectKey(resolvedSessionId)) {
      warnings.push(
        `bot:${botId}: skipped session tab "${rawId}" without valid safe sessionId.`,
      );
      return null;
    }
    return {
      ...sanitized,
      id: sessionTabIdFor(resolvedSessionId),
      sessionId: resolvedSessionId,
    };
  }

  return sanitized;
}

/** 规范化 v2 分屏比例：保留合法 `(0, 1)` 区间比例，越界时安全钳制并记录警告。 */
function normalizeSplitRatio(
  rawRatio: unknown,
  botId: string,
  warnings: string[],
): number {
  if (rawRatio === undefined) return DEFAULT_SPLIT_RATIO;
  if (typeof rawRatio !== 'number' || !Number.isFinite(rawRatio)) {
    warnings.push(
      `bot:${botId}: invalid splitRatio, fell back to ${DEFAULT_SPLIT_RATIO}.`,
    );
    return DEFAULT_SPLIT_RATIO;
  }
  if (rawRatio <= 0 || rawRatio >= 1) {
    warnings.push(
      `bot:${botId}: out-of-range splitRatio (${rawRatio}), fell back to ${DEFAULT_SPLIT_RATIO}.`,
    );
    return DEFAULT_SPLIT_RATIO;
  }
  if (
    rawRatio < MIN_MIGRATED_SPLIT_RATIO ||
    rawRatio > MAX_MIGRATED_SPLIT_RATIO
  ) {
    const clamped = Math.min(
      MAX_MIGRATED_SPLIT_RATIO,
      Math.max(MIN_MIGRATED_SPLIT_RATIO, rawRatio),
    );
    warnings.push(
      `bot:${botId}: clamped extreme splitRatio (${rawRatio}) to ${clamped}.`,
    );
    return clamped;
  }
  return rawRatio;
}

function getOrCreateBucket(
  buckets: Map<string, SessionBucket>,
  sessionId: string,
): SessionBucket {
  let existing = buckets.get(sessionId);
  if (!existing) {
    existing = { primaryToolTabs: [], secondaryTabs: [] };
    buckets.set(sessionId, existing);
  }
  return existing;
}

/** 迁移单个 `bot:<botId>` 空间；若该条目结构损坏则返回 `null`。 */
function migrateSingleBotSpace(
  botId: string,
  rawLayout: unknown,
  homeSessionByBotId: Record<string, string> | undefined,
  warnings: string[],
): BotSpaceV3 | null {
  if (
    !isRecord(rawLayout) ||
    !isRecord(rawLayout.primary) ||
    !Array.isArray(rawLayout.primary.tabs)
  ) {
    warnings.push(`bot:${botId}: invalid v2 layout structure.`);
    return null;
  }

  const rawPrimaryActiveId = readNonEmptyString(rawLayout.primary.activeTabId);
  const rawSecondary = isRecord(rawLayout.secondary)
    ? rawLayout.secondary
    : null;
  if (
    rawLayout.secondary !== undefined &&
    rawLayout.secondary !== null &&
    (!rawSecondary || !Array.isArray(rawSecondary.tabs))
  ) {
    warnings.push(`bot:${botId}: ignored malformed secondary pane.`);
  }

  const rawSecondaryTabs =
    rawSecondary && Array.isArray(rawSecondary.tabs) ? rawSecondary.tabs : [];
  const rawSecondaryActiveId = rawSecondary
    ? readNonEmptyString(rawSecondary.activeTabId)
    : undefined;
  const hasOriginalSecondary = rawSecondaryTabs.length > 0;
  const splitRatio = normalizeSplitRatio(rawLayout.splitRatio, botId, warnings);
  const focusedPane =
    rawLayout.focusedPane === 'secondary' && hasOriginalSecondary
      ? 'secondary'
      : 'primary';

  // 提取旧 home 标签标题（仅用于合成主对话 session 标签时提供可读标题，home 标签本身绝不迁移）
  let homeTabTitle: string | undefined;
  for (const item of rawLayout.primary.tabs) {
    if (isRecord(item) && item.kind === 'home') {
      homeTabTitle = readNonEmptyString(item.title);
      break;
    }
  }

  // 清洗并跨分屏去重（与 v2 语义一致：primary 优先于 secondary）
  const seenTabIds = new Set<string>();
  const primaryTabs: SpaceTab[] = [];
  const secondaryTabs: SpaceTab[] = [];
  const taggedTabs: TaggedTab[] = [];
  const rawIdToCanonicalId = new Map<string, string>();

  const collectFromPane = (
    items: readonly unknown[],
    pane: 'primary' | 'secondary',
  ): void => {
    for (const entry of items) {
      const originalId = isRecord(entry)
        ? readNonEmptyString(entry.id)
        : undefined;
      const sanitized = sanitizeV2TabForMigration(entry, botId, warnings);
      if (!sanitized) continue;
      if (originalId) {
        rawIdToCanonicalId.set(originalId, sanitized.id);
      }
      if (seenTabIds.has(sanitized.id)) {
        warnings.push(
          `bot:${botId}: deduplicated repeated tab "${sanitized.id}".`,
        );
        continue;
      }
      seenTabIds.add(sanitized.id);
      if (pane === 'primary') {
        primaryTabs.push(sanitized);
      } else {
        secondaryTabs.push(sanitized);
      }
      taggedTabs.push({ tab: sanitized, pane });
    }
  };

  collectFromPane(rawLayout.primary.tabs, 'primary');
  collectFromPane(rawSecondaryTabs, 'secondary');

  const canonicalPrimaryActiveId = rawPrimaryActiveId
    ? (rawIdToCanonicalId.get(rawPrimaryActiveId) ?? rawPrimaryActiveId)
    : undefined;
  const canonicalSecondaryActiveId = rawSecondaryActiveId
    ? (rawIdToCanonicalId.get(rawSecondaryActiveId) ?? rawSecondaryActiveId)
    : undefined;

  // 规则 1：primary.activeTabId 是会话就作为当前会话，否则回退主对话（自有属性读取并校验安全键）
  const rawHomeSession =
    homeSessionByBotId && hasOwnKey(homeSessionByBotId, botId)
      ? readNonEmptyString(homeSessionByBotId[botId])
      : undefined;
  let homeSessionId: string | null = null;
  if (rawHomeSession) {
    if (isSafeObjectKey(rawHomeSession)) {
      homeSessionId = rawHomeSession;
    } else {
      warnings.push(
        `bot:${botId}: ignored unsafe homeSessionByBotId value "${rawHomeSession}".`,
      );
    }
  }
  const activePrimaryTab = canonicalPrimaryActiveId
    ? primaryTabs.find((tab) => tab.id === canonicalPrimaryActiveId)
    : undefined;

  let activeSessionId: string | null = null;
  if (activePrimaryTab?.kind === 'session' && activePrimaryTab.sessionId) {
    activeSessionId = activePrimaryTab.sessionId;
  } else if (homeSessionId) {
    activeSessionId = homeSessionId;
  } else if (activePrimaryTab?.sessionId) {
    activeSessionId = activePrimaryTab.sessionId;
    warnings.push(
      `bot:${botId}: missing homeSessionByBotId mapping; fell back to active tab session "${activeSessionId}".`,
    );
  } else {
    const firstSessionTab =
      primaryTabs.find((tab) => tab.kind === 'session') ??
      secondaryTabs.find((tab) => tab.kind === 'session');
    if (firstSessionTab?.sessionId) {
      activeSessionId = firstSessionTab.sessionId;
      warnings.push(
        `bot:${botId}: missing homeSessionByBotId mapping; fell back to session "${activeSessionId}".`,
      );
    } else if (
      rawLayout.primary.tabs.length > 0 ||
      rawSecondaryTabs.length > 0
    ) {
      warnings.push(
        `bot:${botId}: missing homeSessionByBotId mapping and no session tabs found.`,
      );
    }
  }

  const tabsById: Record<string, SpaceTab> = {};
  const buckets = new Map<string, SessionBucket>();

  const ensureSessionRegistered = (
    sessionId: string,
    explicitTab?: SpaceTab,
  ): void => {
    getOrCreateBucket(buckets, sessionId);
    const sidTabId = sessionTabIdFor(sessionId);
    if (explicitTab) {
      setOwnProperty(tabsById, sidTabId, explicitTab);
      return;
    }
    if (!hasOwnKey(tabsById, sidTabId)) {
      setOwnProperty(tabsById, sidTabId, {
        id: sidTabId,
        kind: 'session',
        title:
          sessionId === homeSessionId ? (homeTabTitle ?? 'Home') : sessionId,
        botId,
        sessionId,
      });
    }
  };

  if (activeSessionId) {
    ensureSessionRegistered(activeSessionId);
  }

  // 注册所有会话标签，并把位于右栏的对照会话纳入当前会话的右格
  for (const { tab, pane } of taggedTabs) {
    if (tab.kind !== 'session' || !tab.sessionId) continue;
    ensureSessionRegistered(tab.sessionId, tab);
    if (
      pane === 'secondary' &&
      activeSessionId &&
      tab.sessionId !== activeSessionId
    ) {
      getOrCreateBucket(buckets, activeSessionId).secondaryTabs.push(tab);
    }
  }

  // 规则 2、3、4：分发工具标签与旁问（fork）标签到各自归属会话
  for (const { tab, pane } of taggedTabs) {
    if (tab.kind === 'session') continue;

    if (tab.kind === 'fork') {
      // 旁问归属优先级：forkTab.sourceSessionId -> tab.sessionId -> activeSessionId
      const forkOwner =
        readSafeKey(tab.forkTab?.sourceSessionId) ??
        readSafeKey(tab.sessionId) ??
        activeSessionId ??
        null;
      if (!forkOwner) {
        warnings.push(
          `bot:${botId}: dropped fork tab "${tab.id}" because no target session could be resolved.`,
        );
        continue;
      }
      ensureSessionRegistered(forkOwner);
      setOwnProperty(tabsById, tab.id, tab);
      getOrCreateBucket(buckets, forkOwner).secondaryTabs.push(tab);
      continue;
    }

    // 工具标签：带 sessionId 的归对应会话，没有的归当前会话
    const toolOwner = readSafeKey(tab.sessionId) ?? activeSessionId;
    if (!toolOwner) {
      warnings.push(
        `bot:${botId}: dropped tool tab "${tab.id}" because no target session could be resolved.`,
      );
      continue;
    }
    ensureSessionRegistered(toolOwner);
    setOwnProperty(tabsById, tab.id, tab);
    const bucket = getOrCreateBucket(buckets, toolOwner);
    if (pane === 'secondary') {
      bucket.secondaryTabs.push(tab);
    } else {
      bucket.primaryToolTabs.push(tab);
    }
  }

  // 为每个会话构建独立二叉树分屏布局
  const layoutsBySessionId: Record<string, LayoutNode> = {};
  const focusedGroupIdBySessionId: Record<string, string> = {};

  for (const [sessionId, bucket] of buckets.entries()) {
    const mainTabId = sessionTabIdFor(sessionId);
    const leftTabs: string[] = [mainTabId];
    const leftSeen = new Set<string>([mainTabId]);
    for (const tool of bucket.primaryToolTabs) {
      if (!leftSeen.has(tool.id)) {
        leftSeen.add(tool.id);
        leftTabs.push(tool.id);
      }
    }

    const leftActive =
      sessionId === activeSessionId &&
      canonicalPrimaryActiveId &&
      leftSeen.has(canonicalPrimaryActiveId)
        ? canonicalPrimaryActiveId
        : mainTabId;

    const rightTabs: string[] = [];
    const rightSeen = new Set<string>();
    for (const tab of bucket.secondaryTabs) {
      if (!leftSeen.has(tab.id) && !rightSeen.has(tab.id)) {
        rightSeen.add(tab.id);
        rightTabs.push(tab.id);
      }
    }

    if (rightTabs.length === 0) {
      const single = createSinglePaneLayout(mainTabId);
      setOwnProperty(
        layoutsBySessionId,
        sessionId,
        leftTabs.length === 1
          ? single
          : {
              type: 'group',
              id: 'g-1',
              tabs: leftTabs,
              active: leftActive,
            },
      );
      setOwnProperty(focusedGroupIdBySessionId, sessionId, 'g-1');
      continue;
    }

    const rightActive =
      canonicalSecondaryActiveId && rightSeen.has(canonicalSecondaryActiveId)
        ? canonicalSecondaryActiveId
        : (rightTabs[0] ?? '');

    const leftGroup: LayoutGroupNode = {
      type: 'group',
      id: 'g-1',
      tabs: leftTabs,
      active: leftActive,
    };
    const rightGroup: LayoutGroupNode = {
      type: 'group',
      id: 'g-2',
      tabs: rightTabs,
      active: rightActive,
    };

    const effectiveRatio = hasOriginalSecondary
      ? splitRatio
      : DEFAULT_SPLIT_RATIO;

    setOwnProperty(layoutsBySessionId, sessionId, {
      type: 'split',
      id: 's-1',
      dir: 'row',
      ratio: effectiveRatio,
      a: leftGroup,
      b: rightGroup,
    });
    setOwnProperty(
      focusedGroupIdBySessionId,
      sessionId,
      sessionId === activeSessionId && focusedPane === 'secondary'
        ? 'g-2'
        : 'g-1',
    );
  }

  return {
    activeSessionId,
    layoutsBySessionId,
    tabsById,
    focusedGroupIdBySessionId,
  };
}

/**
 * 将 v2 工作台持久化快照（原始 JSON 字符串或已解析对象）纯函数迁移为 v3 结构。
 *
 * 容错契约：
 * - 任何损坏 JSON、错误版本号、非法根结构或全部空间条目损坏均绝不抛异常，
 *   返回 `{ ok: false, data: emptyV3, reason }`，由调用方保留 v2 原数据一版；
 * - 合法空对象 `{}` 返回 `{ ok: true, data: emptyV3, warnings: [] }`。
 */
export function migrateWorkbenchV2ToV3(
  rawV2: unknown,
  homeSessionByBotId?: Record<string, string>,
): MigrateWorkbenchResult {
  const empty = createEmptyPersistedWorkbenchSpacesV3();

  try {
    let parsed: unknown = rawV2;
    if (typeof rawV2 === 'string') {
      if (rawV2.trim().length === 0) {
        return { ok: false, data: empty, reason: 'empty_json_input' };
      }
      try {
        parsed = JSON.parse(rawV2) as unknown;
      } catch {
        return { ok: false, data: empty, reason: 'invalid_json' };
      }
    }

    if (!isRecord(parsed)) {
      return { ok: false, data: empty, reason: 'invalid_root_structure' };
    }

    const rootKeys = Object.keys(parsed);
    if (rootKeys.length === 0) {
      return { ok: true, data: empty, warnings: [] };
    }

    const hasRecognizedKey = rootKeys.some((key) =>
      RECOGNIZED_V2_ROOT_KEYS.has(key),
    );
    if (!hasRecognizedKey) {
      return { ok: false, data: empty, reason: 'unrecognized_v2_schema' };
    }

    if (parsed.version !== undefined && parsed.version !== 2) {
      const versionDesc =
        typeof parsed.version === 'string' ||
        typeof parsed.version === 'number' ||
        typeof parsed.version === 'boolean'
          ? String(parsed.version)
          : typeof parsed.version;
      return {
        ok: false,
        data: empty,
        reason: `unsupported_version:${versionDesc}`,
      };
    }

    if (parsed.spacesByKey !== undefined && !isRecord(parsed.spacesByKey)) {
      return { ok: false, data: empty, reason: 'invalid_spaces_by_key' };
    }

    const warnings: string[] = [];
    const spacesByKey: Record<SpaceKey, BotSpaceV3> = {};
    let totalBotEntries = 0;
    let validBotEntries = 0;

    if (isRecord(parsed.spacesByKey)) {
      for (const [spaceKey, rawLayout] of Object.entries(parsed.spacesByKey)) {
        if (!isSafeObjectKey(spaceKey) || !spaceKey.startsWith('bot:')) {
          warnings.push(`Dropped non-bot space key "${spaceKey}".`);
          continue;
        }
        const botId = spaceKey.slice('bot:'.length).trim();
        if (!botId || !isSafeObjectKey(botId)) {
          warnings.push(
            `Dropped invalid or unsafe bot space key "${spaceKey}".`,
          );
          continue;
        }
        totalBotEntries += 1;
        const migrated = migrateSingleBotSpace(
          botId,
          rawLayout,
          homeSessionByBotId,
          warnings,
        );
        if (migrated) {
          validBotEntries += 1;
          setOwnProperty(spacesByKey, `bot:${botId}`, migrated);
        }
      }
    }

    if (totalBotEntries > 0 && validBotEntries === 0) {
      return { ok: false, data: empty, reason: 'corrupted_space_entries' };
    }

    const rawActiveSpaceKey = readNonEmptyString(parsed.activeSpaceKey);
    const activeSpaceKey: SpaceKey | null =
      rawActiveSpaceKey &&
      rawActiveSpaceKey.startsWith('bot:') &&
      hasOwnKey(spacesByKey, rawActiveSpaceKey)
        ? (rawActiveSpaceKey as SpaceKey)
        : null;

    const rawLastBotSpaceKey = readNonEmptyString(parsed.lastBotSpaceKey);
    const lastBotSpaceKey: BotSpaceKey | null =
      rawLastBotSpaceKey &&
      rawLastBotSpaceKey.startsWith('bot:') &&
      hasOwnKey(spacesByKey, rawLastBotSpaceKey)
        ? (rawLastBotSpaceKey as BotSpaceKey)
        : null;

    const inspectorTab: InspectorTab =
      parsed.inspectorTab === 'chats' ||
      parsed.inspectorTab === 'memory' ||
      parsed.inspectorTab === 'settings'
        ? parsed.inspectorTab
        : 'home';

    return {
      ok: true,
      data: {
        version: 3,
        activeSpaceKey,
        lastBotSpaceKey,
        spacesByKey,
        inspectorTab,
      },
      warnings,
    };
  } catch {
    return { ok: false, data: empty, reason: 'unexpected_migration_error' };
  }
}
