import { create } from 'zustand';

import { getPrefsState } from './prefs';
import {
  compactLayoutToMaxPanes,
  countPanes,
  createSinglePaneLayout,
  findGroupByTab,
  listGroups,
  moveTab,
  openCompareSession as openCompareSessionInLayout,
  openTabInGroup as openTabInGroupInLayout,
  reorderTabInGroup as reorderTabInGroupInLayout,
  replaceLauncherTabInLayout,
  setActiveTabInGroup,
  splitLauncherTabRightInLayout,
  type LayoutNode,
  type ViewportSize,
} from './workbench-layout';
import {
  buildPersistedWorkbenchSpaces,
  createEmptyBotSpace,
  findMatchingEntityTabInLayout,
  hydrateWorkbenchSpaces,
  protectedMainTabIdForSessionKey,
  pruneUnreferencedSpaceTabs,
  removeTabFromSpace,
  renameTabIdInLayout,
  sanitizePersistedWorkbenchSpaces,
  selectActiveMaterializedSessionId,
  selectActiveSessionLayout,
  selectActiveSessionTabs,
  selectFocusedGroupAndTab,
  selectOpenSessionIds,
  selectSecondarySessionIds,
  selectSpaceAllTabs,
  selectSpaceTabsByKind,
  upsertToolTabInSpace,
  WORKBENCH_SPACES_STORAGE_KEY,
  writeWorkbenchSpacesRaw,
  type FocusedGroupAndTab,
} from './workbench-space-sync';

import { pickText } from '@/lib/i18n';
import { setLruRecord } from '@/utils/lru';

export {
  buildPersistedWorkbenchSpaces,
  createEmptyBotSpace,
  selectActiveMaterializedSessionId,
  selectActiveSessionLayout,
  selectActiveSessionTabs,
  selectFocusedGroupAndTab,
  selectOpenSessionIds,
  selectSecondarySessionIds,
  selectSpaceAllTabs,
  selectSpaceTabsByKind,
  WORKBENCH_SPACES_STORAGE_KEY,
  type FocusedGroupAndTab,
};

export const MAX_EXPANDED = 500;
export const MAX_SCROLL = 200;

/** 工作台持久化单空间会话上限与落盘防抖延迟。 */
export const MAX_SPACE_PANE_TABS = 25;
export const SPACES_PERSIST_DEBOUNCE_MS = 200;

export type SpaceKey = `bot:${string}`;
export type BotSpaceKey = `bot:${string}`;
export type SpacePaneKey = 'primary' | 'secondary';

export type PanelTabKind =
  'code' | 'browser' | 'terminal' | 'pr' | 'soul' | 'fork' | 'artifacts';

export interface PanelTab {
  id: string;
  kind: PanelTabKind;
  file?: string;
  pr?: string;
  botId?: string;
  sourceSessionId?: string;
  sourceSeq?: number;
  sourceNodeId?: string;
  sideSessionId?: string;
  title?: string;
  excerpt?: string;
}

export type SpaceTabKind =
  | 'home'
  | 'session'
  | 'draft'
  | 'launcher'
  | 'terminal'
  | 'browser'
  | 'file'
  | 'fork'
  | 'context';

export type SpaceFileViewMode = 'preview' | 'source' | 'diff';

export interface StageReadyNotice {
  id: string;
  botId: string;
  botName: string;
  spaceKey: BotSpaceKey;
  tabId: string;
  pane?: SpacePaneKey;
  summary: string;
  targetLabel: string;
  createdAt: number;
}

export interface SpaceTab {
  /** home:${botId} | session:${sid} | draft:${botId}:${n} | term:${tid} | browser:${btabId} | file:${path} */
  id: string;
  kind: SpaceTabKind;
  /** 仅 `home` 为 true：不可关闭、不可被清理。 */
  pinned?: boolean;
  title: string;
  botId?: string;
  sessionId?: string;
  /** 关联常驻 PTY 连接池 ID（不随组件卸载销毁）。 */
  terminalId?: string;
  /** 关联 Electron `WebContentsView` 原生视图 ID（`btab_*`）。 */
  browserTabId?: string;
  /** Browser 当前地址（用于持久化与 6-LRU 休眠恢复）。 */
  url?: string;
  /** File/Code 相对路径。 */
  filePath?: string;
  /** File 标签页视图模式（`.md`/`.mdx` 支持 `preview | source | diff`）。 */
  viewMode?: SpaceFileViewMode;
  /** 跳转定位行号（配合 `setCodeFlash` 高亮）。 */
  revealLine?: number;
  /** 自动铺场租约 ID（`run` / `session` / `acceptance` / `manual`），用于标签状态点与自动清场。 */
  leaseId?: string;
  /** 本地 `file://` 浏览器标签页授权的工作区根目录绝对路径。 */
  allowedLocalRoot?: string;
  /** 工具标签（`file` / `terminal` / `browser`）显式绑定的工作区 worktree ID，避免切换或关闭子会话后丢失上下文。 */
  worktreeId?: string;
  /** 终端前台有活跃命令运行时为 true，在标签上显示轻状态点。 */
  hasActiveProcess?: boolean;
  /** 会话存在未读提醒时为 true。 */
  hasUnread?: boolean;
  /** 旁路 `btw` 分支对话元数据（由 Fork 入口打开于分屏）。 */
  forkTab?: PanelTab;
  /** 关联队友纯名称（零 `@` 前缀，供一级分屏会话标签头展示归属）。 */
  botName?: string;
  /** 关联队友头像引用（供一级分屏会话标签头展示归属头像）。 */
  botAvatar?: string | null;
  /** 瞬态 `launcher` 标签关闭或向右侧分屏提升时，恢复打开启动器前所在标签 ID（绝不持久化）。 */
  returnTabId?: string;
}

/** 单个 Bot 空间的工作台状态：每个会话独立持有 1–4 格二叉树布局与标签字典。 */
export interface BotSpace {
  /** 当前激活会话键（真实 `sessionId`、`home:<botId>` 占位键或 `draft:<botId>:<n>` 草稿键）。 */
  activeSessionId: string | null;
  /** 每会话独立的二叉树分屏布局树，键为 `sessionKey`。 */
  layoutsBySessionId: Record<string, LayoutNode>;
  /** 当前空间内全部被引用的标签元数据字典。 */
  tabsById: Record<string, SpaceTab>;
  /** 每会话当前键盘聚焦的叶分组 ID（对应 `LayoutGroupNode.id`）。 */
  focusedGroupIdBySessionId: Record<string, string>;
}

/** 持久化落盘的顶层工作台快照结构。 */
export interface PersistedWorkbenchSpaces {
  version: 3;
  activeSpaceKey: SpaceKey | null;
  lastBotSpaceKey: BotSpaceKey | null;
  spacesByKey: Record<SpaceKey, BotSpace>;
}

export type AddProjectMode = 'browse' | 'clone' | 'create';

export interface CodeFlashRange {
  file: string;
  start: number;
  end: number;
}

export interface OpenSessionTabInput {
  botId: string;
  sessionId: string;
  title: string;
  isHome?: boolean;
  pane?: SpacePaneKey;
}

export interface OpenToolTabInput {
  kind: 'terminal' | 'browser' | 'file' | 'fork' | 'context';
  id?: string;
  title?: string;
  /** 关联来源会话 ID（用于工具标签保留上下文会话）。 */
  sessionId?: string;
  /** 显式绑定的工作区 worktree ID（优先透传给代码树、终端与本地浏览器）。 */
  worktreeId?: string;
  terminalId?: string;
  browserTabId?: string;
  url?: string;
  filePath?: string;
  viewMode?: SpaceFileViewMode;
  revealLine?: number;
  leaseId?: string;
  /** 本地 `file://` 浏览器标签页授权的工作区根目录绝对路径。 */
  allowedLocalRoot?: string;
  /** 浏览器标签同源复用（`--reuse-origin`）：若目标会话已有同 origin 浏览器标签则原地导航。 */
  reuseOrigin?: boolean;
  /** 是否聚焦目标标签与分屏（默认 true；false 时后台挂载不抢焦点）。 */
  focus?: boolean;
  /** 焦点礼仪：后台为非当前激活 Bot Space 铺场时不切换 `activeSpaceKey`。 */
  preserveActiveSpace?: boolean;
  forkTab?: PanelTab;
}

export interface CloseSplitTabRequest {
  seq: number;
  spaceKey: SpaceKey;
  sessionKey: string;
  tabId: string;
}

export type SpaceTabCloseBridgeHandler = (tabId: string) => void;

export type WorkbenchTabDisposerReason =
  'close' | 'lease' | 'remove_space' | 'prune';

export type WorkbenchTabDisposer = (
  tabs: readonly SpaceTab[],
  reason: WorkbenchTabDisposerReason,
) => void;

const spaceTabCloseBridgeHandlers = new Map<
  SpaceKey,
  SpaceTabCloseBridgeHandler
>();
const workbenchTabDisposers = new Set<WorkbenchTabDisposer>();
let closeSplitTabRequestSeq = 0;

/** 为指定空间注册宿主关闭标签回调（用于把分屏标签关闭桥接到统一终端保护链）。 */
export function registerSpaceTabCloseBridge(
  spaceKey: SpaceKey,
  handler: SpaceTabCloseBridgeHandler,
): () => void {
  spaceTabCloseBridgeHandlers.set(spaceKey, handler);
  return () => {
    if (spaceTabCloseBridgeHandlers.get(spaceKey) === handler) {
      spaceTabCloseBridgeHandlers.delete(spaceKey);
    }
  };
}

/** 触发已注册的宿主关闭标签回调；未注册时返回 `false` 以便调用方走独立兜底逻辑。 */
export function invokeSpaceTabCloseBridge(
  spaceKey: SpaceKey,
  tabId: string,
): boolean {
  const handler = spaceTabCloseBridgeHandlers.get(spaceKey);
  if (!handler) return false;
  handler(tabId);
  return true;
}

/** 注册标签移除/裁剪时的资源回收回调（用于清理 PTY 连接池与浏览器内存保活态）。 */
export function registerWorkbenchTabDisposer(
  disposer: WorkbenchTabDisposer,
): () => void {
  workbenchTabDisposers.add(disposer);
  return () => {
    workbenchTabDisposers.delete(disposer);
  };
}

function notifyWorkbenchTabDisposers(
  tabs: readonly SpaceTab[],
  reason: WorkbenchTabDisposerReason,
): void {
  if (tabs.length === 0) return;
  for (const disposer of workbenchTabDisposers) {
    try {
      disposer(tabs, reason);
    } catch {
      // 单一回收回调异常不影响其余状态清理
    }
  }
}

export interface WorkbenchState {
  activeSpaceKey: SpaceKey | null;
  lastBotSpaceKey: BotSpaceKey | null;
  /** 唯一权威工作台状态：每个 Bot 空间按会话独立持有 1–4 格二叉树布局与标签字典。 */
  spacesByKey: Record<SpaceKey, BotSpace>;
  /** 内存级 Bot 主会话 ID 绑定表（用于把 `home:<botId>` 占位布局无损升格至真实 `home_session_id`）。 */
  homeSessionIdByBotId: Record<string, string>;

  // ---- 界面辅助态 ----
  selectedItemId: string | null;
  codeTreeOpen: boolean;
  codeFlash: CodeFlashRange | null;
  sidebarFilter: { unreadOnly: boolean; showArchived: boolean };
  addProjectMode: AddProjectMode;
  /** ⌘⇧U 全局急跳 Mission Control 待拍板事项序列号。 */
  mcUrgentJumpSeq: number;
  /** 从 Mission Control 跳转单会话时，待全局一叠自动定位打开的 WorkItem ID。 */
  pendingItemDetailId: string | null;
  /** 跨 Space 后台铺场完成顶部非打断轻提示条（焦点礼仪）。 */
  stageReadyNotice: StageReadyNotice | null;
  /** 各 Space 最近一次铺场就绪记录（`StageReadyBanner` 8s 自动收起后依然常驻对话格 `36px` 顶栏可点）。 */
  stagePreviewBySpaceKey: Record<SpaceKey, StageReadyNotice>;
  /** ⌘W 请求关闭当前聚焦分屏非主会话标签的强类型一次性指令。 */
  closeSplitTabRequest: CloseSplitTabRequest | null;
  /** 新建标签页 Omnibox 幂等聚焦序列号（重复点击 `+` 或 `⌘T` 递增并重新选中输入框）。 */
  launcherFocusSeq: number;
  /** 视图展开记忆（有界 LRU，上限 500）。 */
  expanded: Record<string, boolean>;
  /** 会话滚动位置记忆（有界 LRU，上限 200）。 */
  scroll: Record<string, SessionScrollSnapshot>;
}

/** 会话滚动位置快照：同时记录像素偏移与离开前是否处于贴底跟随态。 */
export interface SessionScrollSnapshot {
  top: number;
  atBottom: boolean;
}

/** 读取结构化滚动快照或纯数字记录，缺省或无效值返回 `null`。 */
export function readSessionScrollSnapshot(
  raw: SessionScrollSnapshot | number | undefined,
): SessionScrollSnapshot | null {
  if (raw === undefined) return null;
  if (typeof raw === 'number') {
    return Number.isFinite(raw)
      ? { top: Math.max(0, raw), atBottom: false }
      : null;
  }
  if (
    typeof raw === 'object' &&
    typeof raw.top === 'number' &&
    Number.isFinite(raw.top)
  ) {
    return { top: Math.max(0, raw.top), atBottom: raw.atBottom };
  }
  return null;
}

export interface OpenSessionCompareTabMeta {
  /** 目标会话归属 Bot ID（供一级分屏标签头确定性解析头像）。 */
  botId?: string;
  /** 目标会话归属 Bot 纯名（组件层自动剥离前导 `@`）。 */
  botName?: string;
  /** 目标会话归属 Bot 头像引用。 */
  botAvatar?: string | null;
}

export interface WorkbenchActions {
  // ---- 每会话二叉树分屏布局操作 ----
  bindBotHomeSession: (botId: string, homeSessionId: string) => void;
  setSessionLayout: (
    spaceKey: SpaceKey,
    sessionKey: string,
    nextLayout: LayoutNode,
  ) => void;
  reorderTabInGroup: (
    spaceKey: SpaceKey,
    sessionKey: string,
    groupId: string,
    fromTabId: string,
    targetIndex: number,
  ) => void;
  setSessionFocusedGroup: (
    spaceKey: SpaceKey,
    sessionKey: string,
    groupId: string,
  ) => void;
  openSessionCompareTab: (
    botId: string,
    currentSessionKey: string,
    otherSessionId: string,
    otherTitle: string,
    meta?: OpenSessionCompareTabMeta,
  ) => void;
  openSessionLauncherTab: (
    botId: string,
    sessionKey: string,
    options?: { groupId?: string; title?: string },
  ) => SpaceTab;
  promoteSessionLauncherTab: (
    botId: string,
    sessionKey: string,
    launcherTabId: string,
    nextTab: SpaceTab,
    options?: {
      openInRightSplit?: boolean;
      viewport?: ViewportSize;
      gutterSize?: number;
    },
  ) => SpaceTab;
  requestCloseSplitTab: (
    spaceKey: SpaceKey,
    sessionKey: string,
    tabId: string,
  ) => void;
  clearCloseSplitTabRequest: (seq?: number) => void;

  // ---- Bot Spaces 核心操作 ----
  activateBotSpace: (botId: string, homeTitle?: string) => BotSpace;
  openHomeTab: (botId: string, homeTitle?: string) => SpaceTab;
  openSessionTab: (input: OpenSessionTabInput) => SpaceTab;
  openDraftTab: (
    botId: string,
    title?: string,
    pane?: SpacePaneKey,
  ) => SpaceTab;
  promoteDraftTab: (
    botId: string,
    draftTabId: string,
    session: { sessionId: string; title: string },
  ) => SpaceTab | null;
  openToolTab: (
    botId: string,
    input: OpenToolTabInput,
    pane?: SpacePaneKey,
  ) => SpaceTab;
  openContextTab: (
    botId: string,
    options?: {
      sessionId?: string | null;
      title?: string;
      pane?: SpacePaneKey;
    },
  ) => SpaceTab;
  selectSpaceTab: (spaceKey: SpaceKey, tabId: string) => void;
  closeSpaceTab: (spaceKey: SpaceKey, tabId: string) => SpaceTab | null;
  closeTabsByLease: (spaceKey: SpaceKey, leaseId: string) => number;
  setStageReadyNotice: (notice: StageReadyNotice | null) => void;
  dismissStageReadyNotice: (id?: string) => void;
  clearSpaceStagePreview: (spaceKey: SpaceKey) => void;
  jumpToStageReadyNotice: () => StageReadyNotice | null;
  toggleSplit: (spaceKey: SpaceKey) => void;
  updateSpaceTab: (
    spaceKey: SpaceKey,
    tabId: string,
    patch: Partial<Omit<SpaceTab, 'id' | 'kind' | 'pinned'>>,
  ) => void;
  pruneDeletedEntities: (valid: {
    validBotIds: ReadonlySet<string>;
    validSessionIds?: ReadonlySet<string>;
  }) => void;
  removeBotSpace: (botId: string) => SpaceTab[];
  removeSession: (botId: string, sessionId: string) => SpaceTab[];

  // ---- 工作台辅助操作 ----
  selectItem: (itemId: string | null) => void;
  openPanelTab: (tab: PanelTab) => void;
  setCodeTreeOpen: (open: boolean) => void;
  toggleCodeTree: () => void;
  setCodeFlash: (flash: CodeFlashRange | null) => void;
  toggleUnreadFilter: () => void;
  toggleArchivedFilter: () => void;
  setAddProjectMode: (mode: AddProjectMode) => void;
  requestMcUrgentJump: () => void;
  setPendingItemDetailId: (itemId: string | null) => void;
  setExpanded: (key: string, value: boolean) => void;
  setScroll: (key: string, value: SessionScrollSnapshot | number) => void;
}

type WorkbenchStore = WorkbenchState & { actions: WorkbenchActions };

const VALID_SPACE_TAB_KINDS = new Set<SpaceTabKind>([
  'home',
  'session',
  'draft',
  'launcher',
  'terminal',
  'browser',
  'file',
  'fork',
  'context',
]);

const VALID_FILE_VIEW_MODES = new Set<SpaceFileViewMode>([
  'preview',
  'source',
  'diff',
]);

let tabSeqCounter = 1;

function nextTabSeq(): number {
  tabSeqCounter += 1;
  return tabSeqCounter;
}

export function botSpaceKey(botId: string): BotSpaceKey {
  return `bot:${botId}`;
}

export function isBotSpaceKey(key: SpaceKey | null): key is BotSpaceKey {
  return typeof key === 'string' && key.startsWith('bot:');
}

export function extractBotIdFromSpaceKey(key: SpaceKey | null): string | null {
  return isBotSpaceKey(key) ? key.slice(4) : null;
}

export function parseSpaceKey(key: SpaceKey): { kind: 'bot'; id: string } {
  return { kind: 'bot', id: key.slice(4) };
}

export function homeTabId(botId: string): string {
  return `home:${botId}`;
}

/** 构造「提示词与上下文」分屏标签页的幂等唯一 ID。 */
export function contextTabId(botId: string, sessionId?: string | null): string {
  const cleanSessionId = sessionId?.trim();
  return cleanSessionId
    ? `context:session:${cleanSessionId}`
    : `context:bot:${botId}`;
}

export function createHomeTab(botId: string, title = 'Home'): SpaceTab {
  return {
    id: homeTabId(botId),
    kind: 'home',
    pinned: true,
    title,
    botId,
  };
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

/**
 * 严格按白名单清洗 `fork` 标签页的旁路对话元数据：
 * 仅允许 `fork` 专属合法字段，拒绝空白 `id`、非有限 `sourceSeq` 以及跨类型污染字段。
 */
function sanitizeForkTab(raw: unknown): PanelTab | undefined {
  if (!isRecord(raw) || raw.kind !== 'fork') return undefined;
  const id = typeof raw.id === 'string' ? raw.id.trim() : '';
  if (!id) return undefined;
  return {
    id,
    kind: 'fork',
    ...(typeof raw.botId === 'string' && raw.botId.trim()
      ? { botId: raw.botId.trim() }
      : {}),
    ...(typeof raw.sourceSessionId === 'string' && raw.sourceSessionId.trim()
      ? { sourceSessionId: raw.sourceSessionId.trim() }
      : {}),
    ...(typeof raw.sourceSeq === 'number' && Number.isFinite(raw.sourceSeq)
      ? { sourceSeq: raw.sourceSeq }
      : {}),
    ...(typeof raw.sourceNodeId === 'string' && raw.sourceNodeId.trim()
      ? { sourceNodeId: raw.sourceNodeId.trim() }
      : {}),
    ...(typeof raw.sideSessionId === 'string' && raw.sideSessionId.trim()
      ? { sideSessionId: raw.sideSessionId.trim() }
      : {}),
    ...(typeof raw.title === 'string' && raw.title.trim()
      ? { title: raw.title.trim() }
      : {}),
    ...(typeof raw.excerpt === 'string' && raw.excerpt.trim()
      ? { excerpt: raw.excerpt }
      : {}),
  };
}

/**
 * 按非 `undefined` 的合法 `fork` 字段增量合并 `forkTab` 元数据，
 * 避免二次打开 `fork` 标签时用缺失 `sideSessionId` / `excerpt` 的入参抹除已有字段。
 */
function mergeForkTab(
  existing: PanelTab | undefined,
  incoming: PanelTab | undefined,
): PanelTab | undefined {
  if (!incoming) return existing;
  const cleanIncoming = sanitizeForkTab(incoming);
  if (!cleanIncoming) return existing;
  if (!existing) return cleanIncoming;
  return {
    ...existing,
    id: cleanIncoming.id,
    kind: 'fork',
    ...(cleanIncoming.botId !== undefined
      ? { botId: cleanIncoming.botId }
      : {}),
    ...(cleanIncoming.sourceSessionId !== undefined
      ? { sourceSessionId: cleanIncoming.sourceSessionId }
      : {}),
    ...(cleanIncoming.sourceSeq !== undefined
      ? { sourceSeq: cleanIncoming.sourceSeq }
      : {}),
    ...(cleanIncoming.sourceNodeId !== undefined
      ? { sourceNodeId: cleanIncoming.sourceNodeId }
      : {}),
    ...(cleanIncoming.sideSessionId !== undefined
      ? { sideSessionId: cleanIncoming.sideSessionId }
      : {}),
    ...(cleanIncoming.title !== undefined
      ? { title: cleanIncoming.title }
      : {}),
    ...(cleanIncoming.excerpt !== undefined
      ? { excerpt: cleanIncoming.excerpt }
      : {}),
  };
}

const FORBIDDEN_TAB_KEYS = new Set(['__proto__', 'constructor', 'prototype']);

function cleanPureBotName(raw: unknown): string | undefined {
  if (typeof raw !== 'string') return undefined;
  const cleaned = raw
    .trim()
    .replace(/^[@＠]+/, '')
    .trim();
  return cleaned || undefined;
}

export function sanitizeSpaceTab(raw: unknown): SpaceTab | null {
  if (!isRecord(raw)) return null;
  if (typeof raw.id !== 'string' || !raw.id.trim()) return null;

  // 平滑兼容持久化快照中残留的 delegation_peek：以目标子会话转为标准一级 session 标签，缺失时安全剔除
  if (raw.kind === 'delegation_peek') {
    const childSid =
      typeof raw.delegationSessionId === 'string'
        ? raw.delegationSessionId.trim()
        : '';
    if (!childSid || FORBIDDEN_TAB_KEYS.has(childSid)) {
      return null;
    }
    const cleanBotName = cleanPureBotName(raw.botName);
    const cleanTitle =
      typeof raw.title === 'string' && raw.title.trim()
        ? raw.title.trim()
        : (cleanBotName ?? childSid);
    return {
      id: `session:${childSid}`,
      kind: 'session',
      title: cleanTitle,
      sessionId: childSid,
      ...(typeof raw.botId === 'string' && raw.botId.trim()
        ? { botId: raw.botId.trim() }
        : {}),
      ...(cleanBotName ? { botName: cleanBotName } : {}),
      ...(typeof raw.botAvatar === 'string' && raw.botAvatar.trim()
        ? { botAvatar: raw.botAvatar.trim() }
        : {}),
    };
  }

  if (
    typeof raw.kind !== 'string' ||
    !VALID_SPACE_TAB_KINDS.has(raw.kind as SpaceTabKind)
  ) {
    return null;
  }
  const kind = raw.kind as SpaceTabKind;
  if (kind === 'draft' || kind === 'launcher') return null;
  const cleanForkTab =
    kind === 'fork' ? sanitizeForkTab(raw.forkTab) : undefined;
  const cleanBotName = cleanPureBotName(raw.botName);
  return {
    id: raw.id,
    kind,
    ...(kind === 'home' ? { pinned: true } : {}),
    title:
      typeof raw.title === 'string' && raw.title.trim()
        ? raw.title.trim()
        : kind === 'home'
          ? 'Home'
          : kind,
    ...(typeof raw.botId === 'string' ? { botId: raw.botId } : {}),
    ...(typeof raw.sessionId === 'string' ? { sessionId: raw.sessionId } : {}),
    ...(cleanBotName ? { botName: cleanBotName } : {}),
    ...(typeof raw.botAvatar === 'string' && raw.botAvatar.trim()
      ? { botAvatar: raw.botAvatar.trim() }
      : {}),
    ...(typeof raw.terminalId === 'string'
      ? { terminalId: raw.terminalId }
      : {}),
    ...(typeof raw.browserTabId === 'string'
      ? { browserTabId: raw.browserTabId }
      : {}),
    ...(typeof raw.url === 'string' ? { url: raw.url } : {}),
    ...(typeof raw.filePath === 'string' ? { filePath: raw.filePath } : {}),
    ...(typeof raw.allowedLocalRoot === 'string' && raw.allowedLocalRoot.trim()
      ? { allowedLocalRoot: raw.allowedLocalRoot.trim() }
      : {}),
    ...(typeof raw.worktreeId === 'string' && raw.worktreeId.trim()
      ? { worktreeId: raw.worktreeId.trim() }
      : {}),
    ...(typeof raw.viewMode === 'string' &&
    VALID_FILE_VIEW_MODES.has(raw.viewMode as SpaceFileViewMode)
      ? { viewMode: raw.viewMode as SpaceFileViewMode }
      : {}),
    ...(typeof raw.leaseId === 'string' && raw.leaseId.trim()
      ? { leaseId: raw.leaseId.trim() }
      : {}),
    ...(cleanForkTab ? { forkTab: cleanForkTab } : {}),
  };
}

/** 清洗并验证外部持久化工作台快照，损坏输入安全回退空状态。 */
export function sanitizeWorkbenchSpacesSnapshot(
  raw: unknown,
): PersistedWorkbenchSpaces {
  return sanitizePersistedWorkbenchSpaces(
    raw,
    sanitizeSpaceTab,
    MAX_SPACE_PANE_TABS,
  );
}

let persistSpacesTimer: ReturnType<typeof setTimeout> | null = null;

function schedulePersistWorkbenchSpaces(state: WorkbenchState): void {
  if (persistSpacesTimer !== null) {
    clearTimeout(persistSpacesTimer);
  }
  const snapshot = buildPersistedWorkbenchSpaces(
    {
      activeSpaceKey: state.activeSpaceKey,
      lastBotSpaceKey: state.lastBotSpaceKey,
      spacesByKey: state.spacesByKey,
    },
    MAX_SPACE_PANE_TABS,
  );
  persistSpacesTimer = setTimeout(() => {
    persistSpacesTimer = null;
    writeWorkbenchSpacesRaw(snapshot);
  }, SPACES_PERSIST_DEBOUNCE_MS);
}

/** 立即将待落盘的工作台状态写入本地持久化存储。 */
export function flushWorkbenchSpacesPersist(): void {
  if (persistSpacesTimer !== null) {
    clearTimeout(persistSpacesTimer);
    persistSpacesTimer = null;
  }
  const state = useWorkbenchStore.getState();
  writeWorkbenchSpacesRaw(
    buildPersistedWorkbenchSpaces(
      {
        activeSpaceKey: state.activeSpaceKey,
        lastBotSpaceKey: state.lastBotSpaceKey,
        spacesByKey: state.spacesByKey,
      },
      MAX_SPACE_PANE_TABS,
    ),
  );
}

function omitRecordKey<T>(
  record: Record<string, T>,
  keyToRemove: string,
): Record<string, T> {
  if (!(keyToRemove in record)) return record;
  const out: Record<string, T> = {};
  for (const [key, value] of Object.entries(record)) {
    if (key !== keyToRemove) {
      out[key] = value;
    }
  }
  return out;
}

function basenameOfPath(filePath: string): string {
  const normalized = filePath.replace(/\/+$/, '');
  const parts = normalized.split('/');
  return parts[parts.length - 1] || filePath;
}

function createInitialWorkbenchState(hydrate = true): WorkbenchState {
  const hydrated = hydrate
    ? hydrateWorkbenchSpaces(sanitizeSpaceTab, MAX_SPACE_PANE_TABS)
    : {
        activeSpaceKey: null,
        lastBotSpaceKey: null,
        spacesByKey: {} as Record<SpaceKey, BotSpace>,
      };
  return {
    activeSpaceKey: hydrated.activeSpaceKey,
    lastBotSpaceKey: hydrated.lastBotSpaceKey,
    spacesByKey: hydrated.spacesByKey,
    homeSessionIdByBotId: {},
    selectedItemId: null,
    codeTreeOpen: false,
    codeFlash: null,
    sidebarFilter: { unreadOnly: false, showArchived: false },
    addProjectMode: 'browse',
    mcUrgentJumpSeq: 0,
    pendingItemDetailId: null,
    stageReadyNotice: null,
    stagePreviewBySpaceKey: {},
    closeSplitTabRequest: null,
    launcherFocusSeq: 0,
    expanded: {},
    scroll: {},
  };
}

/**
 * 工作台每会话二叉树分屏状态 Store（唯一真源）。
 * 私有不裸导出；通过原子 Selector Hooks 与稳定 `useWorkbenchActions()` 暴露。
 */
const useWorkbenchStore = create<WorkbenchStore>()((set, get) => {
  const commitSpaces = (
    updater: (state: WorkbenchState) => Partial<WorkbenchState> | null,
  ) => {
    const patch = updater(get());
    if (!patch) return;
    set(patch);
    schedulePersistWorkbenchSpaces(get());
  };

  const ensureBotSpace = (
    spacesByKey: Record<SpaceKey, BotSpace>,
    key: SpaceKey,
  ): BotSpace => spacesByKey[key] ?? createEmptyBotSpace();

  const resolveActiveSessionKeyForSpace = (
    state: WorkbenchState,
    botId: string,
    space: BotSpace,
    explicitSessionId?: string | null,
  ): { sessionKey: string; mainTab: SpaceTab } => {
    const cleanExplicit = explicitSessionId?.trim();
    if (cleanExplicit) {
      const mainTabId = protectedMainTabIdForSessionKey(cleanExplicit);
      const existing = space.tabsById[mainTabId];
      return {
        sessionKey: cleanExplicit,
        mainTab: existing ?? {
          id: mainTabId,
          kind: cleanExplicit.startsWith('home:')
            ? 'home'
            : cleanExplicit.startsWith('draft:')
              ? 'draft'
              : 'session',
          title: cleanExplicit,
          botId,
          ...(cleanExplicit.startsWith('home:')
            ? { pinned: true }
            : cleanExplicit.startsWith('draft:')
              ? {}
              : { sessionId: cleanExplicit }),
        },
      };
    }

    if (space.activeSessionId) {
      const activeKey = space.activeSessionId;
      const mainTabId = protectedMainTabIdForSessionKey(activeKey);
      const existing = space.tabsById[mainTabId];
      return {
        sessionKey: activeKey,
        mainTab: existing ?? {
          id: mainTabId,
          kind: activeKey.startsWith('home:')
            ? 'home'
            : activeKey.startsWith('draft:')
              ? 'draft'
              : 'session',
          title: 'Home',
          botId,
          ...(activeKey.startsWith('home:')
            ? { pinned: true }
            : activeKey.startsWith('draft:')
              ? {}
              : { sessionId: activeKey }),
        },
      };
    }

    const boundHome = state.homeSessionIdByBotId[botId];
    if (boundHome) {
      const mainTabId = `session:${boundHome}`;
      return {
        sessionKey: boundHome,
        mainTab: space.tabsById[mainTabId] ?? {
          id: mainTabId,
          kind: 'session',
          title: 'Home',
          botId,
          sessionId: boundHome,
        },
      };
    }

    const fallbackHome = createHomeTab(botId, 'Home');
    return { sessionKey: fallbackHome.id, mainTab: fallbackHome };
  };

  return {
    ...createInitialWorkbenchState(true),
    actions: {
      bindBotHomeSession: (botId, homeSessionId) => {
        const cleanHome = homeSessionId.trim();
        if (!botId || !cleanHome) return;
        const key = botSpaceKey(botId);
        const placeholderKey = homeTabId(botId);
        const canonicalTabId = `session:${cleanHome}`;
        commitSpaces((state) => {
          const prevBound = state.homeSessionIdByBotId[botId];
          const prevSpace = state.spacesByKey[key];
          const placeholderLayout =
            prevSpace?.layoutsBySessionId[placeholderKey];
          if (
            prevBound === cleanHome &&
            !placeholderLayout &&
            prevSpace?.activeSessionId !== placeholderKey
          ) {
            return null;
          }

          const nextHomeMap = {
            ...state.homeSessionIdByBotId,
            [botId]: cleanHome,
          };
          if (!prevSpace) {
            return { homeSessionIdByBotId: nextHomeMap };
          }

          let nextLayouts = { ...prevSpace.layoutsBySessionId };
          let nextFocused = { ...prevSpace.focusedGroupIdBySessionId };
          let nextTabs = { ...prevSpace.tabsById };

          if (placeholderLayout) {
            const promotedLayout = renameTabIdInLayout(
              placeholderLayout,
              placeholderKey,
              canonicalTabId,
            );
            nextLayouts = omitRecordKey(nextLayouts, placeholderKey);
            const existingCanonical = nextLayouts[cleanHome];
            // 仅当尚无已持久化的真实 homeSession 布局，或占位布局包含用户已打开的侧栏工具时升格覆盖
            if (!existingCanonical || countPanes(promotedLayout) > 1) {
              nextLayouts[cleanHome] = promotedLayout;
            }
            if (nextFocused[placeholderKey]) {
              nextFocused[cleanHome] = nextFocused[placeholderKey];
              nextFocused = omitRecordKey(nextFocused, placeholderKey);
            }
          }
          if (nextTabs[placeholderKey]) {
            if (!nextTabs[canonicalTabId]) {
              nextTabs[canonicalTabId] = {
                ...nextTabs[placeholderKey],
                id: canonicalTabId,
                kind: 'session',
                sessionId: cleanHome,
                pinned: undefined,
              };
            }
            nextTabs = omitRecordKey(nextTabs, placeholderKey);
          } else if (!nextTabs[canonicalTabId] && nextLayouts[cleanHome]) {
            nextTabs[canonicalTabId] = {
              id: canonicalTabId,
              kind: 'session',
              title: 'Home',
              botId,
              sessionId: cleanHome,
            };
          }

          const nextActiveSessionId =
            prevSpace.activeSessionId === placeholderKey ||
            prevSpace.activeSessionId === null
              ? cleanHome
              : prevSpace.activeSessionId;

          const nextSpace = pruneUnreferencedSpaceTabs({
            activeSessionId: nextActiveSessionId,
            layoutsBySessionId: nextLayouts,
            tabsById: nextTabs,
            focusedGroupIdBySessionId: nextFocused,
          });
          return {
            homeSessionIdByBotId: nextHomeMap,
            spacesByKey: {
              ...state.spacesByKey,
              [key]: nextSpace,
            },
          };
        });
      },

      setSessionLayout: (spaceKey, sessionKey, nextLayout) => {
        commitSpaces((state) => {
          const prevSpace = ensureBotSpace(state.spacesByKey, spaceKey);
          const prevLayout = prevSpace.layoutsBySessionId[sessionKey];
          if (prevLayout === nextLayout) return null;

          const groups = listGroups(nextLayout);
          const prevFocused = prevSpace.focusedGroupIdBySessionId[sessionKey];
          const nextFocusedGroupId =
            prevFocused && groups.some((g) => g.id === prevFocused)
              ? prevFocused
              : (groups[0]?.id ?? 'g-1');

          const nextSpace = pruneUnreferencedSpaceTabs({
            ...prevSpace,
            layoutsBySessionId: {
              ...prevSpace.layoutsBySessionId,
              [sessionKey]: nextLayout,
            },
            focusedGroupIdBySessionId: {
              ...prevSpace.focusedGroupIdBySessionId,
              [sessionKey]: nextFocusedGroupId,
            },
          });

          return {
            spacesByKey: {
              ...state.spacesByKey,
              [spaceKey]: nextSpace,
            },
          };
        });
      },

      reorderTabInGroup: (
        spaceKey,
        sessionKey,
        groupId,
        fromTabId,
        targetIndex,
      ) => {
        commitSpaces((state) => {
          const prevSpace = ensureBotSpace(state.spacesByKey, spaceKey);
          const storedLayout = prevSpace.layoutsBySessionId[sessionKey];
          const baseLayout =
            storedLayout ??
            createSinglePaneLayout(protectedMainTabIdForSessionKey(sessionKey));

          const nextLayout = reorderTabInGroupInLayout(
            baseLayout,
            groupId,
            fromTabId,
            targetIndex,
          );
          if (nextLayout === baseLayout && storedLayout) {
            return null;
          }

          return {
            spacesByKey: {
              ...state.spacesByKey,
              [spaceKey]: {
                ...prevSpace,
                layoutsBySessionId: {
                  ...prevSpace.layoutsBySessionId,
                  [sessionKey]: nextLayout,
                },
              },
            },
          };
        });
      },

      setSessionFocusedGroup: (spaceKey, sessionKey, groupId) => {
        commitSpaces((state) => {
          const prevSpace = ensureBotSpace(state.spacesByKey, spaceKey);
          if (prevSpace.focusedGroupIdBySessionId[sessionKey] === groupId) {
            return null;
          }
          return {
            spacesByKey: {
              ...state.spacesByKey,
              [spaceKey]: {
                ...prevSpace,
                focusedGroupIdBySessionId: {
                  ...prevSpace.focusedGroupIdBySessionId,
                  [sessionKey]: groupId,
                },
              },
            },
          };
        });
      },

      openSessionCompareTab: (
        botId,
        currentSessionKey,
        otherSessionId,
        otherTitle,
        meta,
      ) => {
        const cleanOther = otherSessionId.trim();
        if (!botId || !currentSessionKey || !cleanOther) return;
        const key = botSpaceKey(botId);
        const currentMainId =
          protectedMainTabIdForSessionKey(currentSessionKey);
        const canonicalTabId = `session:${cleanOther}`;
        const cleanMetaBotId = meta?.botId?.trim() || undefined;
        const cleanMetaBotName = cleanPureBotName(meta?.botName);
        const cleanMetaAvatar =
          meta?.botAvatar !== undefined ? (meta.botAvatar ?? null) : undefined;

        commitSpaces((state) => {
          const prevSpace = ensureBotSpace(state.spacesByKey, key);
          const baseLayout =
            prevSpace.layoutsBySessionId[currentSessionKey] ??
            createSinglePaneLayout(currentMainId);
          const candidateTab: SpaceTab = {
            id: canonicalTabId,
            kind: 'session',
            title: otherTitle.trim() || cleanMetaBotName || cleanOther,
            botId: cleanMetaBotId ?? botId,
            sessionId: cleanOther,
            ...(cleanMetaBotName ? { botName: cleanMetaBotName } : {}),
            ...(cleanMetaAvatar !== undefined
              ? { botAvatar: cleanMetaAvatar }
              : {}),
          };

          const existingMatch = findMatchingEntityTabInLayout(
            prevSpace,
            baseLayout,
            candidateTab,
          );
          const targetTabId = existingMatch?.id ?? canonicalTabId;
          const nextLayout = openCompareSessionInLayout(
            baseLayout,
            currentMainId,
            targetTabId,
          );

          const prevTab = existingMatch ?? prevSpace.tabsById[targetTabId];
          const mergedTab: SpaceTab = prevTab
            ? {
                ...prevTab,
                title:
                  otherTitle.trim() ||
                  prevTab.title ||
                  cleanMetaBotName ||
                  cleanOther,
                botId: cleanMetaBotId ?? prevTab.botId ?? botId,
                sessionId: cleanOther,
                ...(cleanMetaBotName !== undefined
                  ? { botName: cleanMetaBotName }
                  : {}),
                ...(cleanMetaAvatar !== undefined
                  ? { botAvatar: cleanMetaAvatar }
                  : {}),
              }
            : candidateTab;

          const focusedGroup =
            findGroupByTab(nextLayout, targetTabId)?.id ??
            prevSpace.focusedGroupIdBySessionId[currentSessionKey] ??
            'g-1';

          const metaUnchanged =
            prevTab !== undefined &&
            prevTab.title === mergedTab.title &&
            prevTab.botId === mergedTab.botId &&
            prevTab.botName === mergedTab.botName &&
            prevTab.botAvatar === mergedTab.botAvatar;
          if (
            nextLayout === baseLayout &&
            metaUnchanged &&
            prevSpace.focusedGroupIdBySessionId[currentSessionKey] ===
              focusedGroup
          ) {
            return null;
          }

          return {
            spacesByKey: {
              ...state.spacesByKey,
              [key]: {
                ...prevSpace,
                layoutsBySessionId: {
                  ...prevSpace.layoutsBySessionId,
                  [currentSessionKey]: nextLayout,
                },
                tabsById: {
                  ...prevSpace.tabsById,
                  [targetTabId]: mergedTab,
                },
                focusedGroupIdBySessionId: {
                  ...prevSpace.focusedGroupIdBySessionId,
                  [currentSessionKey]: focusedGroup,
                },
              },
            },
          };
        });
      },

      openSessionLauncherTab: (botId, sessionKey, options) => {
        const key = botSpaceKey(botId);
        const title = options?.title?.trim() || 'New Tab';
        let resolvedTab: SpaceTab = {
          id: `launcher:${options?.groupId ?? 'g-1'}`,
          kind: 'launcher',
          title,
          botId,
        };
        commitSpaces((state) => {
          const prevSpace = ensureBotSpace(state.spacesByKey, key);
          const mainTabId = protectedMainTabIdForSessionKey(sessionKey);
          const baseLayout =
            prevSpace.layoutsBySessionId[sessionKey] ??
            createSinglePaneLayout(mainTabId);
          const groups = listGroups(baseLayout);
          const preferredGroupId =
            options?.groupId ??
            prevSpace.focusedGroupIdBySessionId[sessionKey] ??
            groups[0]?.id ??
            'g-1';
          const targetGroup =
            groups.find((g) => g.id === preferredGroupId) ?? groups[0];
          const targetGroupId = targetGroup?.id ?? 'g-1';

          // 幂等检查：目标分屏已存在 `kind === 'launcher'` 页签时直接聚焦并刷新 Omnibox 焦点，绝不叠加空白页签。
          const existingLauncherId = targetGroup?.tabs.find((tabId) => {
            const meta = prevSpace.tabsById[tabId];
            return meta?.kind === 'launcher' || tabId.startsWith('launcher:');
          });

          if (existingLauncherId) {
            const existingMeta = prevSpace.tabsById[existingLauncherId];
            resolvedTab = existingMeta
              ? { ...existingMeta, title }
              : {
                  id: existingLauncherId,
                  kind: 'launcher',
                  title,
                  botId,
                };
            const nextLayout = setActiveTabInGroup(
              baseLayout,
              targetGroupId,
              existingLauncherId,
            );
            return {
              activeSpaceKey: key,
              lastBotSpaceKey: key,
              launcherFocusSeq: state.launcherFocusSeq + 1,
              spacesByKey: {
                ...state.spacesByKey,
                [key]: {
                  ...prevSpace,
                  activeSessionId: sessionKey,
                  layoutsBySessionId: {
                    ...prevSpace.layoutsBySessionId,
                    [sessionKey]: nextLayout,
                  },
                  tabsById: {
                    ...prevSpace.tabsById,
                    [existingLauncherId]: resolvedTab,
                  },
                  focusedGroupIdBySessionId: {
                    ...prevSpace.focusedGroupIdBySessionId,
                    [sessionKey]: targetGroupId,
                  },
                },
              },
            };
          }

          // 分配全树唯一启动器 ID：即使先前 `launcher:g-1` 被拖拽移入其他分屏，再点 `g-1` 的 `+` 也绝不碰撞重复 tabId。
          const usedTabIds = new Set<string>(Object.keys(prevSpace.tabsById));
          for (const group of groups) {
            for (const tabId of group.tabs) {
              usedTabIds.add(tabId);
            }
          }
          let launcherId = `launcher:${targetGroupId}`;
          if (usedTabIds.has(launcherId)) {
            let suffix = 2;
            while (usedTabIds.has(`launcher:${targetGroupId}:${suffix}`)) {
              suffix += 1;
            }
            launcherId = `launcher:${targetGroupId}:${suffix}`;
          }
          const returnTabId =
            targetGroup?.active && targetGroup.active !== launcherId
              ? targetGroup.active
              : undefined;
          resolvedTab = {
            id: launcherId,
            kind: 'launcher',
            title,
            botId,
            ...(returnTabId ? { returnTabId } : {}),
          };
          const nextLayout = openTabInGroupInLayout(
            baseLayout,
            targetGroupId,
            launcherId,
          );
          const nextTabsById: Record<string, SpaceTab> = {
            ...prevSpace.tabsById,
            [launcherId]: resolvedTab,
          };
          if (!nextTabsById[mainTabId]) {
            nextTabsById[mainTabId] = {
              id: mainTabId,
              kind: mainTabId.startsWith('home:')
                ? 'home'
                : mainTabId.startsWith('draft:')
                  ? 'draft'
                  : 'session',
              title: 'Home',
              botId,
              ...(mainTabId.startsWith('home:')
                ? { pinned: true }
                : mainTabId.startsWith('session:')
                  ? { sessionId: mainTabId.slice('session:'.length) }
                  : {}),
            };
          }

          return {
            activeSpaceKey: key,
            lastBotSpaceKey: key,
            launcherFocusSeq: state.launcherFocusSeq + 1,
            spacesByKey: {
              ...state.spacesByKey,
              [key]: {
                ...prevSpace,
                activeSessionId: sessionKey,
                layoutsBySessionId: {
                  ...prevSpace.layoutsBySessionId,
                  [sessionKey]: nextLayout,
                },
                tabsById: nextTabsById,
                focusedGroupIdBySessionId: {
                  ...prevSpace.focusedGroupIdBySessionId,
                  [sessionKey]: targetGroupId,
                },
              },
            },
          };
        });
        return resolvedTab;
      },

      promoteSessionLauncherTab: (
        botId,
        sessionKey,
        launcherTabId,
        nextTab,
        options,
      ) => {
        const key = botSpaceKey(botId);
        let promoted: SpaceTab = { ...nextTab, botId };
        commitSpaces((state) => {
          const prevSpace = ensureBotSpace(state.spacesByKey, key);
          const mainTabId = protectedMainTabIdForSessionKey(sessionKey);
          const baseLayout =
            prevSpace.layoutsBySessionId[sessionKey] ??
            createSinglePaneLayout(mainTabId);
          const launcherMeta = prevSpace.tabsById[launcherTabId];
          const isToolPromotion =
            nextTab.kind === 'file' ||
            nextTab.kind === 'terminal' ||
            nextTab.kind === 'browser' ||
            nextTab.kind === 'fork' ||
            nextTab.kind === 'context';
          const inheritedSessionId =
            isToolPromotion &&
            !nextTab.sessionId &&
            !sessionKey.startsWith('home:') &&
            !sessionKey.startsWith('draft:')
              ? sessionKey
              : undefined;
          const candidatePromoted: SpaceTab = {
            ...nextTab,
            botId,
            ...(inheritedSessionId ? { sessionId: inheritedSessionId } : {}),
          };

          const existingEntityTab = findMatchingEntityTabInLayout(
            prevSpace,
            baseLayout,
            candidatePromoted,
            { excludeTabId: launcherTabId },
          );
          promoted = existingEntityTab
            ? {
                ...existingEntityTab,
                ...candidatePromoted,
                id: existingEntityTab.id,
                ...(existingEntityTab.browserTabId
                  ? { browserTabId: existingEntityTab.browserTabId }
                  : {}),
                ...(existingEntityTab.terminalId
                  ? { terminalId: existingEntityTab.terminalId }
                  : {}),
              }
            : candidatePromoted;

          const nextLayout = options?.openInRightSplit
            ? splitLauncherTabRightInLayout(
                baseLayout,
                launcherTabId,
                promoted.id,
                mainTabId,
                {
                  returnTabId: launcherMeta?.returnTabId,
                  viewport: options.viewport,
                  gutterSize: options.gutterSize,
                },
              )
            : replaceLauncherTabInLayout(
                baseLayout,
                launcherTabId,
                promoted.id,
                mainTabId,
              );

          const nextFocusedGroup =
            findGroupByTab(nextLayout, promoted.id)?.id ??
            prevSpace.focusedGroupIdBySessionId[sessionKey] ??
            listGroups(nextLayout)[0]?.id ??
            'g-1';

          const nextTabsById: Record<string, SpaceTab> = {
            ...omitRecordKey(prevSpace.tabsById, launcherTabId),
            [promoted.id]: promoted,
          };

          const nextSpace = pruneUnreferencedSpaceTabs({
            ...prevSpace,
            activeSessionId: sessionKey,
            layoutsBySessionId: {
              ...prevSpace.layoutsBySessionId,
              [sessionKey]: nextLayout,
            },
            tabsById: nextTabsById,
            focusedGroupIdBySessionId: {
              ...prevSpace.focusedGroupIdBySessionId,
              [sessionKey]: nextFocusedGroup,
            },
          });

          return {
            activeSpaceKey: key,
            lastBotSpaceKey: key,
            spacesByKey: {
              ...state.spacesByKey,
              [key]: nextSpace,
            },
          };
        });
        return promoted;
      },

      requestCloseSplitTab: (spaceKey, sessionKey, tabId) => {
        closeSplitTabRequestSeq += 1;
        set({
          closeSplitTabRequest: {
            seq: closeSplitTabRequestSeq,
            spaceKey,
            sessionKey,
            tabId,
          },
        });
      },

      clearCloseSplitTabRequest: (seq) => {
        set((state) => {
          if (!state.closeSplitTabRequest) return state;
          if (seq !== undefined && state.closeSplitTabRequest.seq !== seq) {
            return state;
          }
          return { closeSplitTabRequest: null };
        });
      },

      activateBotSpace: (botId, homeTitle) => {
        const key = botSpaceKey(botId);
        let resolved = createEmptyBotSpace();
        commitSpaces((state) => {
          const prev = state.spacesByKey[key];
          if (prev) {
            resolved = prev;
            if (state.activeSpaceKey === key && state.lastBotSpaceKey === key) {
              return null;
            }
            return {
              activeSpaceKey: key,
              lastBotSpaceKey: key,
            };
          }
          const boundHome = state.homeSessionIdByBotId[botId];
          const sessionKey = boundHome ?? homeTabId(botId);
          const mainTabId = protectedMainTabIdForSessionKey(sessionKey);
          const mainTab: SpaceTab = boundHome
            ? {
                id: mainTabId,
                kind: 'session',
                title: homeTitle ?? 'Home',
                botId,
                sessionId: boundHome,
              }
            : createHomeTab(botId, homeTitle ?? 'Home');
          resolved = {
            activeSessionId: sessionKey,
            layoutsBySessionId: {
              [sessionKey]: createSinglePaneLayout(mainTabId),
            },
            tabsById: {
              [mainTabId]: mainTab,
            },
            focusedGroupIdBySessionId: {
              [sessionKey]: 'g-1',
            },
          };
          return {
            activeSpaceKey: key,
            lastBotSpaceKey: key,
            spacesByKey: { ...state.spacesByKey, [key]: resolved },
          };
        });
        return resolved;
      },

      openHomeTab: (botId, homeTitle) => {
        let homeTab = createHomeTab(botId, homeTitle ?? 'Home');
        commitSpaces((state) => {
          const key = botSpaceKey(botId);
          const prevSpace = ensureBotSpace(state.spacesByKey, key);
          const boundHomeSession = state.homeSessionIdByBotId[botId];
          const sessionKey = boundHomeSession ?? homeTabId(botId);
          const mainTabId = protectedMainTabIdForSessionKey(sessionKey);
          const existingTab = prevSpace.tabsById[mainTabId];
          const nextTab: SpaceTab = existingTab
            ? homeTitle && existingTab.title !== homeTitle
              ? { ...existingTab, title: homeTitle }
              : existingTab
            : boundHomeSession
              ? {
                  id: mainTabId,
                  kind: 'session',
                  title: homeTitle ?? 'Home',
                  botId,
                  sessionId: boundHomeSession,
                }
              : homeTab;
          homeTab = nextTab;

          const existingLayout = prevSpace.layoutsBySessionId[sessionKey];
          const mainGroup = existingLayout
            ? findGroupByTab(existingLayout, mainTabId)
            : null;
          const nextFocusedGroup = mainGroup?.id ?? 'g-1';
          const alreadyAligned =
            state.activeSpaceKey === key &&
            state.lastBotSpaceKey === key &&
            prevSpace.activeSessionId === sessionKey &&
            Boolean(existingLayout) &&
            prevSpace.tabsById[mainTabId] === nextTab &&
            prevSpace.focusedGroupIdBySessionId[sessionKey] ===
              nextFocusedGroup &&
            (!mainGroup || mainGroup.active === mainTabId);
          if (alreadyAligned) {
            return null;
          }

          const nextLayout = existingLayout
            ? mainGroup
              ? setActiveTabInGroup(existingLayout, mainGroup.id, mainTabId)
              : existingLayout
            : createSinglePaneLayout(mainTabId);
          const nextSpace: BotSpace = {
            ...prevSpace,
            activeSessionId: sessionKey,
            layoutsBySessionId: {
              ...prevSpace.layoutsBySessionId,
              [sessionKey]: nextLayout,
            },
            tabsById: {
              ...prevSpace.tabsById,
              [mainTabId]: nextTab,
            },
            focusedGroupIdBySessionId: {
              ...prevSpace.focusedGroupIdBySessionId,
              [sessionKey]: nextFocusedGroup,
            },
          };
          return {
            activeSpaceKey: key,
            lastBotSpaceKey: key,
            spacesByKey: { ...state.spacesByKey, [key]: nextSpace },
          };
        });
        return homeTab;
      },

      openSessionTab: ({ botId, sessionId, title, isHome }) => {
        if (isHome) {
          return get().actions.openHomeTab(botId, 'Home');
        }
        const targetId = `session:${sessionId}`;
        const resultTab: SpaceTab = {
          id: targetId,
          kind: 'session',
          title,
          botId,
          sessionId,
        };
        commitSpaces((state) => {
          const key = botSpaceKey(botId);
          const prevSpace = ensureBotSpace(state.spacesByKey, key);
          const existingLayout = prevSpace.layoutsBySessionId[sessionId];
          const existingTab = prevSpace.tabsById[targetId];
          const mainGroup = existingLayout
            ? findGroupByTab(existingLayout, targetId)
            : null;
          const nextFocusedGroup =
            prevSpace.focusedGroupIdBySessionId[sessionId] ??
            mainGroup?.id ??
            'g-1';
          const alreadyAligned =
            state.activeSpaceKey === key &&
            state.lastBotSpaceKey === key &&
            prevSpace.activeSessionId === sessionId &&
            Boolean(existingLayout) &&
            existingTab?.title === title &&
            existingTab.botId === botId &&
            existingTab.sessionId === sessionId;
          if (alreadyAligned) {
            return null;
          }

          const nextLayout = existingLayout ?? createSinglePaneLayout(targetId);
          const nextTab: SpaceTab = existingTab
            ? { ...existingTab, title, botId, sessionId }
            : resultTab;
          const nextSpace: BotSpace = {
            ...prevSpace,
            activeSessionId: sessionId,
            layoutsBySessionId: {
              ...prevSpace.layoutsBySessionId,
              [sessionId]: nextLayout,
            },
            tabsById: {
              ...prevSpace.tabsById,
              [targetId]: nextTab,
            },
            focusedGroupIdBySessionId: {
              ...prevSpace.focusedGroupIdBySessionId,
              [sessionId]: nextFocusedGroup,
            },
          };
          return {
            activeSpaceKey: key,
            lastBotSpaceKey: key,
            spacesByKey: { ...state.spacesByKey, [key]: nextSpace },
          };
        });
        return resultTab;
      },

      openDraftTab: (botId, title = 'New chat') => {
        const seq = nextTabSeq();
        const draftTab: SpaceTab = {
          id: `draft:${botId}:${String(seq)}`,
          kind: 'draft',
          title,
          botId,
        };
        commitSpaces((state) => {
          const key = botSpaceKey(botId);
          const prevSpace = ensureBotSpace(state.spacesByKey, key);
          const nextSpace: BotSpace = {
            ...prevSpace,
            activeSessionId: draftTab.id,
            layoutsBySessionId: {
              ...prevSpace.layoutsBySessionId,
              [draftTab.id]: createSinglePaneLayout(draftTab.id),
            },
            tabsById: {
              ...prevSpace.tabsById,
              [draftTab.id]: draftTab,
            },
            focusedGroupIdBySessionId: {
              ...prevSpace.focusedGroupIdBySessionId,
              [draftTab.id]: 'g-1',
            },
          };
          return {
            activeSpaceKey: key,
            lastBotSpaceKey: key,
            spacesByKey: { ...state.spacesByKey, [key]: nextSpace },
          };
        });
        return draftTab;
      },

      promoteDraftTab: (botId, draftTabId, session) => {
        let promoted: SpaceTab | null = null;
        commitSpaces((state) => {
          const key = botSpaceKey(botId);
          const prevSpace = state.spacesByKey[key];
          if (
            !prevSpace ||
            (!(draftTabId in prevSpace.layoutsBySessionId) &&
              !(draftTabId in prevSpace.tabsById))
          ) {
            return null;
          }

          const nextTab: SpaceTab = {
            id: `session:${session.sessionId}`,
            kind: 'session',
            title: session.title.trim() || 'New chat',
            botId,
            sessionId: session.sessionId,
          };
          promoted = nextTab;

          const nextLayouts: Record<string, LayoutNode> = {};
          let nextFocused = { ...prevSpace.focusedGroupIdBySessionId };
          let nextTabs = { ...prevSpace.tabsById, [nextTab.id]: nextTab };
          let promotedInserted = false;

          for (const [sid, layoutNode] of Object.entries(
            prevSpace.layoutsBySessionId,
          )) {
            if (sid === draftTabId) {
              nextLayouts[session.sessionId] = renameTabIdInLayout(
                layoutNode,
                draftTabId,
                nextTab.id,
              );
              if (nextFocused[draftTabId]) {
                nextFocused[session.sessionId] = nextFocused[draftTabId];
                nextFocused = omitRecordKey(nextFocused, draftTabId);
              }
              promotedInserted = true;
              continue;
            }
            nextLayouts[sid] = renameTabIdInLayout(
              layoutNode,
              draftTabId,
              nextTab.id,
            );
          }

          if (!promotedInserted && !nextLayouts[session.sessionId]) {
            nextLayouts[session.sessionId] = createSinglePaneLayout(nextTab.id);
            nextFocused[session.sessionId] = 'g-1';
          }
          nextTabs = omitRecordKey(nextTabs, draftTabId);

          const nextSpace = pruneUnreferencedSpaceTabs({
            activeSessionId:
              prevSpace.activeSessionId === draftTabId
                ? session.sessionId
                : prevSpace.activeSessionId,
            layoutsBySessionId: nextLayouts,
            tabsById: nextTabs,
            focusedGroupIdBySessionId: nextFocused,
          });
          return {
            spacesByKey: {
              ...state.spacesByKey,
              [key]: nextSpace,
            },
          };
        });
        return promoted;
      },

      openToolTab: (botId, input) => {
        const seq = nextTabSeq();
        const shouldFocus = input.focus !== false;
        const preserveSpace = input.preserveActiveSpace === true;
        const terminalId =
          input.kind === 'terminal'
            ? (input.terminalId ?? `term_${botId}_${String(seq)}`)
            : undefined;
        const browserTabId =
          input.kind === 'browser'
            ? (input.browserTabId ?? `btab_${botId}_${String(seq)}`)
            : undefined;
        const filePath =
          input.kind === 'file'
            ? (input.filePath ?? 'README.md')
            : input.kind === 'browser'
              ? input.filePath
              : undefined;
        const cleanFilePath = filePath?.trim() ?? '';
        const computedId =
          input.id ??
          (input.kind === 'terminal'
            ? `term:${terminalId ?? String(seq)}`
            : input.kind === 'browser'
              ? cleanFilePath
                ? `browser:file:${cleanFilePath}`
                : `browser:${browserTabId ?? String(seq)}`
              : input.kind === 'fork'
                ? `fork:${String(seq)}`
                : input.kind === 'context'
                  ? contextTabId(botId, input.sessionId)
                  : cleanFilePath
                    ? `file:${cleanFilePath}`
                    : `file:explorer:${String(seq)}`);
        const computedTitle =
          input.title?.trim() ||
          (input.kind === 'terminal'
            ? 'Terminal'
            : input.kind === 'browser'
              ? cleanFilePath
                ? basenameOfPath(cleanFilePath)
                : 'Browser'
              : input.kind === 'fork'
                ? 'btw'
                : input.kind === 'context'
                  ? pickText(getPrefsState().locale, {
                      zh: '提示词与上下文',
                      en: 'Prompt & Context',
                    })
                  : cleanFilePath
                    ? basenameOfPath(cleanFilePath)
                    : 'Files');

        const initialForkTab =
          input.kind === 'fork' ? sanitizeForkTab(input.forkTab) : undefined;

        let resolvedTab: SpaceTab = {
          id: computedId,
          kind: input.kind,
          title: computedTitle,
          botId,
          ...(input.sessionId !== undefined
            ? { sessionId: input.sessionId }
            : {}),
          ...(input.worktreeId !== undefined
            ? { worktreeId: input.worktreeId }
            : {}),
          ...(terminalId ? { terminalId } : {}),
          ...(browserTabId ? { browserTabId } : {}),
          ...(input.url !== undefined ? { url: input.url } : {}),
          ...(filePath !== undefined ? { filePath } : {}),
          ...(input.viewMode !== undefined ? { viewMode: input.viewMode } : {}),
          ...(input.revealLine !== undefined
            ? { revealLine: input.revealLine }
            : {}),
          ...(input.leaseId !== undefined ? { leaseId: input.leaseId } : {}),
          ...(input.allowedLocalRoot !== undefined
            ? { allowedLocalRoot: input.allowedLocalRoot }
            : {}),
          ...(initialForkTab ? { forkTab: initialForkTab } : {}),
        };

        const mergeExistingTab = (existing: SpaceTab): SpaceTab => {
          const mergedForkTab =
            input.kind === 'fork' && existing.kind === 'fork'
              ? mergeForkTab(existing.forkTab, input.forkTab)
              : undefined;
          return {
            ...existing,
            ...(input.title?.trim() ? { title: input.title.trim() } : {}),
            ...(input.sessionId !== undefined
              ? { sessionId: input.sessionId }
              : {}),
            ...(input.worktreeId !== undefined
              ? { worktreeId: input.worktreeId }
              : {}),
            ...(input.url !== undefined ? { url: input.url } : {}),
            ...(filePath !== undefined ? { filePath } : {}),
            ...(input.viewMode !== undefined
              ? { viewMode: input.viewMode }
              : {}),
            ...(input.revealLine !== undefined
              ? { revealLine: input.revealLine }
              : {}),
            ...(input.leaseId !== undefined ? { leaseId: input.leaseId } : {}),
            ...(input.allowedLocalRoot !== undefined
              ? { allowedLocalRoot: input.allowedLocalRoot }
              : {}),
            ...(mergedForkTab ? { forkTab: mergedForkTab } : {}),
          };
        };

        commitSpaces((state) => {
          const key = botSpaceKey(botId);
          const prevSpace = ensureBotSpace(state.spacesByKey, key);
          const explicitSessionHint =
            input.sessionId ?? input.forkTab?.sourceSessionId ?? null;
          // 若调用方显式指定已有 tab.id 且未传 sessionId（如增量补全已有 fork 元数据），回溯该 tab 所在原会话键
          const explicitExistingSessionKey =
            !explicitSessionHint && input.id && input.id in prevSpace.tabsById
              ? (Object.entries(prevSpace.layoutsBySessionId).find(
                  ([, node]) => findGroupByTab(node, input.id ?? '') !== null,
                )?.[0] ?? null)
              : null;
          const { sessionKey: targetSessionKey, mainTab } =
            resolveActiveSessionKeyForSpace(
              state,
              botId,
              prevSpace,
              explicitSessionHint ?? explicitExistingSessionKey,
            );

          const nextActiveSpaceKey = preserveSpace ? state.activeSpaceKey : key;
          const nextLastBotSpaceKey = preserveSpace
            ? state.lastBotSpaceKey
            : key;

          // 跨分屏同实体去重与同源复用严格收敛在当前 targetSessionKey 布局内，严禁跨会话扫描或修改其他会话槽位
          const sessionLayout = prevSpace.layoutsBySessionId[targetSessionKey];
          const matchedInSession = sessionLayout
            ? findMatchingEntityTabInLayout(
                prevSpace,
                sessionLayout,
                resolvedTab,
                { reuseOrigin: input.reuseOrigin },
              )
            : null;
          if (matchedInSession) {
            resolvedTab = mergeExistingTab(matchedInSession);
          } else if (!input.id) {
            // 若自动生成的 computedId 已被同 Bot 其他会话占用，分配会话隔离 ID 避免串台与关闭误删
            const ownedByAnotherSession = Object.entries(
              prevSpace.layoutsBySessionId,
            ).some(
              ([otherSessionKey, otherLayout]) =>
                otherSessionKey !== targetSessionKey &&
                findGroupByTab(otherLayout, resolvedTab.id) !== null,
            );
            if (ownedByAnotherSession) {
              const scopedId = `${computedId}::${targetSessionKey}`;
              const uniqueId =
                scopedId in prevSpace.tabsById
                  ? `${scopedId}::${String(seq)}`
                  : scopedId;
              resolvedTab = { ...resolvedTab, id: uniqueId };
            }
          }

          const nextSpace = upsertToolTabInSpace(
            prevSpace,
            targetSessionKey,
            resolvedTab,
            mainTab,
            { focus: shouldFocus, reuseOrigin: input.reuseOrigin },
          );
          return {
            activeSpaceKey: nextActiveSpaceKey,
            lastBotSpaceKey: nextLastBotSpaceKey,
            spacesByKey: {
              ...state.spacesByKey,
              [key]: nextSpace,
            },
          };
        });
        return resolvedTab;
      },

      openContextTab: (botId, options) => {
        const cleanSessionId = options?.sessionId?.trim() || undefined;
        const targetId = contextTabId(botId, cleanSessionId);
        const title =
          options?.title?.trim() ||
          pickText(getPrefsState().locale, {
            zh: '提示词与上下文',
            en: 'Prompt & Context',
          });
        let resolvedTab: SpaceTab = {
          id: targetId,
          kind: 'context',
          title,
          botId,
          ...(cleanSessionId ? { sessionId: cleanSessionId } : {}),
        };

        commitSpaces((state) => {
          const key = botSpaceKey(botId);
          const prevSpace = ensureBotSpace(state.spacesByKey, key);
          const existingContext = Object.values(prevSpace.tabsById).find(
            (tab) => tab.kind === 'context',
          );
          if (existingContext) {
            resolvedTab = {
              ...existingContext,
              id: targetId,
              kind: 'context',
              title,
              botId,
              sessionId: cleanSessionId,
            };
          }
          const { sessionKey: ctxSessionKey, mainTab } =
            resolveActiveSessionKeyForSpace(
              state,
              botId,
              prevSpace,
              cleanSessionId ?? null,
            );
          let cleanedSpace = prevSpace;
          for (const existingTab of Object.values(prevSpace.tabsById)) {
            if (existingTab.kind === 'context' && existingTab.id !== targetId) {
              cleanedSpace = removeTabFromSpace(cleanedSpace, existingTab.id);
            }
          }
          const nextSpace = upsertToolTabInSpace(
            cleanedSpace,
            ctxSessionKey,
            resolvedTab,
            mainTab,
          );
          return {
            activeSpaceKey: key,
            lastBotSpaceKey: key,
            spacesByKey: {
              ...state.spacesByKey,
              [key]: nextSpace,
            },
          };
        });
        return resolvedTab;
      },

      selectSpaceTab: (spaceKey, tabId) => {
        commitSpaces((state) => {
          const prevSpace = state.spacesByKey[spaceKey];
          if (!prevSpace) return null;

          const targetTab = prevSpace.tabsById[tabId];
          if (targetTab?.kind === 'home' && isBotSpaceKey(spaceKey)) {
            const botId = spaceKey.slice(4);
            const nextActive =
              state.homeSessionIdByBotId[botId] ?? homeTabId(botId);
            return {
              activeSpaceKey: spaceKey,
              lastBotSpaceKey: spaceKey,
              spacesByKey: {
                ...state.spacesByKey,
                [spaceKey]: { ...prevSpace, activeSessionId: nextActive },
              },
            };
          }

          const nextLayouts = { ...prevSpace.layoutsBySessionId };
          const nextFocused = { ...prevSpace.focusedGroupIdBySessionId };
          let nextActiveSession = prevSpace.activeSessionId;
          let found = false;

          // 优先在当前激活会话的布局树内聚焦，未命中时再扫描同空间其他会话
          const orderedSessionKeys = [
            ...(prevSpace.activeSessionId ? [prevSpace.activeSessionId] : []),
            ...Object.keys(nextLayouts).filter(
              (sid) => sid !== prevSpace.activeSessionId,
            ),
          ];
          for (const sidKey of orderedSessionKeys) {
            const node = nextLayouts[sidKey];
            if (!node) continue;
            const group = findGroupByTab(node, tabId);
            if (!group) continue;
            nextLayouts[sidKey] = setActiveTabInGroup(node, group.id, tabId);
            nextFocused[sidKey] = group.id;
            nextActiveSession = sidKey;
            found = true;
            break;
          }

          if (!found) {
            if (
              targetTab?.kind === 'session' &&
              targetTab.sessionId &&
              targetTab.sessionId in prevSpace.layoutsBySessionId
            ) {
              nextActiveSession = targetTab.sessionId;
              found = true;
            } else if (
              targetTab?.kind === 'draft' &&
              targetTab.id in prevSpace.layoutsBySessionId
            ) {
              nextActiveSession = targetTab.id;
              found = true;
            }
          }

          if (!found) return null;

          return {
            activeSpaceKey: spaceKey,
            ...(isBotSpaceKey(spaceKey) ? { lastBotSpaceKey: spaceKey } : {}),
            spacesByKey: {
              ...state.spacesByKey,
              [spaceKey]: {
                ...prevSpace,
                activeSessionId: nextActiveSession,
                layoutsBySessionId: nextLayouts,
                focusedGroupIdBySessionId: nextFocused,
              },
            },
          };
        });
      },

      closeSpaceTab: (spaceKey, tabId) => {
        let closedTab: SpaceTab | null = null;
        const disposedTabs: SpaceTab[] = [];
        commitSpaces((state) => {
          const prevSpace = state.spacesByKey[spaceKey];
          if (!prevSpace) return null;
          const prevTab = prevSpace.tabsById[tabId] ?? null;
          if (prevTab && (prevTab.pinned || prevTab.kind === 'home')) {
            return null;
          }
          const nextSpace = removeTabFromSpace(prevSpace, tabId);
          if (nextSpace === prevSpace) return null;
          if (prevTab && !(tabId in nextSpace.tabsById)) {
            closedTab = prevTab;
            disposedTabs.push(prevTab);
          }
          const staleStagePreview =
            state.stagePreviewBySpaceKey[spaceKey]?.tabId === tabId;
          const staleStageNotice =
            state.stageReadyNotice?.spaceKey === spaceKey &&
            state.stageReadyNotice.tabId === tabId;
          return {
            spacesByKey: {
              ...state.spacesByKey,
              [spaceKey]: nextSpace,
            },
            ...(staleStagePreview
              ? {
                  stagePreviewBySpaceKey: Object.fromEntries(
                    Object.entries(state.stagePreviewBySpaceKey).filter(
                      ([k]) => k !== spaceKey,
                    ),
                  ),
                }
              : {}),
            ...(staleStageNotice ? { stageReadyNotice: null } : {}),
          };
        });
        if (disposedTabs.length > 0) {
          notifyWorkbenchTabDisposers(disposedTabs, 'close');
        }
        return closedTab;
      },

      closeTabsByLease: (spaceKey, leaseId) => {
        const targetLease = leaseId.trim();
        if (!targetLease) return 0;
        let closedCount = 0;
        const removedById = new Map<string, SpaceTab>();
        commitSpaces((state) => {
          const prevSpace = state.spacesByKey[spaceKey];
          if (!prevSpace) return null;
          let nextSpace = prevSpace;
          for (const tab of Object.values(prevSpace.tabsById)) {
            if (!tab.pinned && tab.leaseId === targetLease) {
              const updated = removeTabFromSpace(nextSpace, tab.id);
              if (updated !== nextSpace) {
                removedById.set(tab.id, tab);
                nextSpace = updated;
                closedCount += 1;
              }
            }
          }
          if (closedCount === 0) return null;
          const currentPreview = state.stagePreviewBySpaceKey[spaceKey];
          const staleStagePreview = Boolean(
            currentPreview && removedById.has(currentPreview.tabId),
          );
          const staleStageNotice =
            state.stageReadyNotice?.spaceKey === spaceKey &&
            removedById.has(state.stageReadyNotice.tabId);
          return {
            spacesByKey: {
              ...state.spacesByKey,
              [spaceKey]: nextSpace,
            },
            ...(staleStagePreview
              ? {
                  stagePreviewBySpaceKey: Object.fromEntries(
                    Object.entries(state.stagePreviewBySpaceKey).filter(
                      ([k]) => k !== spaceKey,
                    ),
                  ),
                }
              : {}),
            ...(staleStageNotice ? { stageReadyNotice: null } : {}),
          };
        });
        if (removedById.size > 0) {
          notifyWorkbenchTabDisposers([...removedById.values()], 'lease');
        }
        return closedCount;
      },

      setStageReadyNotice: (notice) => {
        set((state) => ({
          stageReadyNotice: notice,
          stagePreviewBySpaceKey: notice
            ? {
                ...state.stagePreviewBySpaceKey,
                [notice.spaceKey]: notice,
              }
            : state.stagePreviewBySpaceKey,
        }));
      },

      dismissStageReadyNotice: (id) => {
        set((state) => {
          if (!state.stageReadyNotice) return state;
          if (id && state.stageReadyNotice.id !== id) return state;
          return { stageReadyNotice: null };
        });
      },

      clearSpaceStagePreview: (spaceKey) => {
        set((state) => {
          if (!state.stagePreviewBySpaceKey[spaceKey]) return state;
          const next = Object.fromEntries(
            Object.entries(state.stagePreviewBySpaceKey).filter(
              ([k]) => k !== spaceKey,
            ),
          );
          return { stagePreviewBySpaceKey: next };
        });
      },

      jumpToStageReadyNotice: () => {
        const notice = get().stageReadyNotice;
        if (!notice) return null;
        commitSpaces((state) => {
          const space = state.spacesByKey[notice.spaceKey];
          if (!space) {
            return {
              activeSpaceKey: notice.spaceKey,
              lastBotSpaceKey: notice.spaceKey,
            };
          }
          const nextLayouts = { ...space.layoutsBySessionId };
          const nextFocused = { ...space.focusedGroupIdBySessionId };
          let nextActiveSession = space.activeSessionId;
          for (const [sidKey, layout] of Object.entries(nextLayouts)) {
            const group = findGroupByTab(layout, notice.tabId);
            if (!group) continue;
            nextLayouts[sidKey] = setActiveTabInGroup(
              layout,
              group.id,
              notice.tabId,
            );
            nextFocused[sidKey] = group.id;
            nextActiveSession = sidKey;
            break;
          }
          return {
            activeSpaceKey: notice.spaceKey,
            lastBotSpaceKey: notice.spaceKey,
            spacesByKey: {
              ...state.spacesByKey,
              [notice.spaceKey]: {
                ...space,
                activeSessionId: nextActiveSession,
                layoutsBySessionId: nextLayouts,
                focusedGroupIdBySessionId: nextFocused,
              },
            },
          };
        });
        set({ stageReadyNotice: null });
        return notice;
      },

      toggleSplit: (spaceKey) => {
        if (!isBotSpaceKey(spaceKey)) return;
        const botId = spaceKey.slice(4);
        commitSpaces((state) => {
          const prevSpace = state.spacesByKey[spaceKey];
          if (!prevSpace) return null;
          const { sessionKey, mainTab } = resolveActiveSessionKeyForSpace(
            state,
            botId,
            prevSpace,
          );
          const mainTabId = protectedMainTabIdForSessionKey(sessionKey);
          const currentLayout =
            prevSpace.layoutsBySessionId[sessionKey] ??
            createSinglePaneLayout(mainTabId);

          // 已分屏 -> 收起：折叠回单格（无损保留所有已开标签在主格内，不杀死 PTY）
          if (countPanes(currentLayout) > 1) {
            const collapsedLayout = compactLayoutToMaxPanes(
              currentLayout,
              mainTabId,
              1,
            );
            const collapsedGroupId =
              listGroups(collapsedLayout)[0]?.id ?? 'g-1';
            const collapsedSpace = pruneUnreferencedSpaceTabs({
              ...prevSpace,
              layoutsBySessionId: {
                ...prevSpace.layoutsBySessionId,
                [sessionKey]: collapsedLayout,
              },
              focusedGroupIdBySessionId: {
                ...prevSpace.focusedGroupIdBySessionId,
                [sessionKey]: collapsedGroupId,
              },
            });
            return {
              spacesByKey: {
                ...state.spacesByKey,
                [spaceKey]: collapsedSpace,
              },
            };
          }

          // 单格 -> 分屏：优先把单格内当前激活或最近的非主标签拆出到右侧新格，否则新建快捷终端
          const onlyGroup = listGroups(currentLayout)[0];
          const candidateId =
            onlyGroup &&
            onlyGroup.active !== mainTabId &&
            onlyGroup.tabs.includes(onlyGroup.active)
              ? onlyGroup.active
              : onlyGroup
                ? [...onlyGroup.tabs]
                    .reverse()
                    .find((tabId) => tabId !== mainTabId)
                : undefined;

          if (onlyGroup && candidateId) {
            const splitLayout = moveTab(
              currentLayout,
              candidateId,
              onlyGroup.id,
              'right',
              { width: 1400, height: 800 },
            );
            const focusedGroup =
              findGroupByTab(splitLayout, candidateId)?.id ?? onlyGroup.id;
            return {
              spacesByKey: {
                ...state.spacesByKey,
                [spaceKey]: {
                  ...prevSpace,
                  layoutsBySessionId: {
                    ...prevSpace.layoutsBySessionId,
                    [sessionKey]: splitLayout,
                  },
                  focusedGroupIdBySessionId: {
                    ...prevSpace.focusedGroupIdBySessionId,
                    [sessionKey]: focusedGroup,
                  },
                },
              },
            };
          }

          const seq = nextTabSeq();
          const quickTerminal: SpaceTab = {
            id: `term:term_${botId}_${String(seq)}`,
            kind: 'terminal',
            title: 'Terminal',
            botId,
            terminalId: `term_${botId}_${String(seq)}`,
          };
          return {
            spacesByKey: {
              ...state.spacesByKey,
              [spaceKey]: upsertToolTabInSpace(
                prevSpace,
                sessionKey,
                quickTerminal,
                mainTab,
              ),
            },
          };
        });
      },

      updateSpaceTab: (spaceKey, tabId, patch) => {
        commitSpaces((state) => {
          const prevSpace = state.spacesByKey[spaceKey];
          const existing = prevSpace?.tabsById[tabId];
          if (!prevSpace || !existing) return null;
          const patchRecord = patch as Record<string, unknown>;
          const changed = Object.keys(patchRecord).some(
            (k) =>
              (existing as unknown as Record<string, unknown>)[k] !==
              patchRecord[k],
          );
          if (!changed) return null;
          return {
            spacesByKey: {
              ...state.spacesByKey,
              [spaceKey]: {
                ...prevSpace,
                tabsById: {
                  ...prevSpace.tabsById,
                  [tabId]: { ...existing, ...patch },
                },
              },
            },
          };
        });
      },

      pruneDeletedEntities: ({ validBotIds, validSessionIds }) => {
        const prunedTabs: SpaceTab[] = [];
        commitSpaces((state) => {
          let mutated = false;
          const prevTabsByKey = new Map<string, SpaceTab>();
          for (const [k, space] of Object.entries(state.spacesByKey)) {
            for (const tab of Object.values(space.tabsById)) {
              prevTabsByKey.set(`${k}::${tab.id}`, tab);
            }
          }

          const nextSpaces: Record<SpaceKey, BotSpace> = {};
          for (const [k, space] of Object.entries(state.spacesByKey)) {
            const sk = k as SpaceKey;
            if (!isBotSpaceKey(sk) || !validBotIds.has(sk.slice(4))) {
              mutated = true;
              continue;
            }
            if (!validSessionIds) {
              nextSpaces[sk] = space;
              continue;
            }
            let spaceChanged = false;
            const nextLayouts: Record<string, LayoutNode> = {};
            const nextFocused: Record<string, string> = {};
            for (const [sessionKey, node] of Object.entries(
              space.layoutsBySessionId,
            )) {
              const isTransient =
                sessionKey.startsWith('home:') ||
                sessionKey.startsWith('draft:');
              if (!isTransient && !validSessionIds.has(sessionKey)) {
                spaceChanged = true;
                continue;
              }
              nextLayouts[sessionKey] = node;
              if (space.focusedGroupIdBySessionId[sessionKey]) {
                nextFocused[sessionKey] =
                  space.focusedGroupIdBySessionId[sessionKey];
              }
            }
            const activeSessionStale = Boolean(
              space.activeSessionId &&
              !space.activeSessionId.startsWith('home:') &&
              !space.activeSessionId.startsWith('draft:') &&
              !validSessionIds.has(space.activeSessionId),
            );
            const deletedCompareTabIds = Object.values(space.tabsById)
              .filter(
                (tab) =>
                  tab.kind === 'session' &&
                  typeof tab.sessionId === 'string' &&
                  tab.sessionId.length > 0 &&
                  !validSessionIds.has(tab.sessionId),
              )
              .map((tab) => tab.id);

            if (
              spaceChanged ||
              activeSessionStale ||
              deletedCompareTabIds.length > 0
            ) {
              let cleanedSpace: BotSpace = {
                ...space,
                activeSessionId: activeSessionStale
                  ? null
                  : space.activeSessionId,
                layoutsBySessionId: nextLayouts,
                focusedGroupIdBySessionId: nextFocused,
              };
              for (const deadTabId of deletedCompareTabIds) {
                cleanedSpace = removeTabFromSpace(cleanedSpace, deadTabId);
              }
              const prunedSpace = pruneUnreferencedSpaceTabs(cleanedSpace);
              if (
                spaceChanged ||
                activeSessionStale ||
                prunedSpace !== cleanedSpace ||
                Object.keys(prunedSpace.tabsById).length !==
                  Object.keys(space.tabsById).length ||
                Object.entries(prunedSpace.layoutsBySessionId).some(
                  ([sid, node]) => space.layoutsBySessionId[sid] !== node,
                )
              ) {
                mutated = true;
                nextSpaces[sk] = prunedSpace;
              } else {
                nextSpaces[sk] = space;
              }
            } else {
              nextSpaces[sk] = space;
            }
          }

          if (!mutated) return null;

          const survivingKeys = new Set<string>();
          for (const [k, space] of Object.entries(nextSpaces)) {
            for (const tabId of Object.keys(space.tabsById)) {
              survivingKeys.add(`${k}::${tabId}`);
            }
          }
          for (const [compositeKey, tab] of prevTabsByKey) {
            if (!survivingKeys.has(compositeKey)) {
              prunedTabs.push(tab);
            }
          }

          const nextActive =
            state.activeSpaceKey && state.activeSpaceKey in nextSpaces
              ? state.activeSpaceKey
              : null;
          const nextLastBot =
            state.lastBotSpaceKey && state.lastBotSpaceKey in nextSpaces
              ? state.lastBotSpaceKey
              : null;
          return {
            activeSpaceKey: nextActive,
            lastBotSpaceKey: nextLastBot,
            spacesByKey: nextSpaces,
          };
        });
        if (prunedTabs.length > 0) {
          notifyWorkbenchTabDisposers(prunedTabs, 'prune');
        }
      },

      removeBotSpace: (botId) => {
        const key = botSpaceKey(botId);
        let removedTabs: SpaceTab[] = [];
        commitSpaces((state) => {
          const space = state.spacesByKey[key];
          if (!space) return null;
          removedTabs = Object.values(space.tabsById);
          const nextSpaces: Record<SpaceKey, BotSpace> = {};
          for (const [k, v] of Object.entries(state.spacesByKey)) {
            if (k !== key) {
              nextSpaces[k as SpaceKey] = v;
            }
          }
          return {
            activeSpaceKey:
              state.activeSpaceKey === key ? null : state.activeSpaceKey,
            lastBotSpaceKey:
              state.lastBotSpaceKey === key ? null : state.lastBotSpaceKey,
            spacesByKey: nextSpaces,
          };
        });
        if (removedTabs.length > 0) {
          notifyWorkbenchTabDisposers(removedTabs, 'remove_space');
        }
        return removedTabs;
      },

      removeSession: (botId, sessionId) => {
        const cleanSid = sessionId.trim();
        if (!botId || !cleanSid) return [];
        const targetKey = botSpaceKey(botId);
        const canonicalCompareTabId = `session:${cleanSid}`;
        const removedTabs: SpaceTab[] = [];
        commitSpaces((state) => {
          let mutated = false;
          const nextSpaces: Record<SpaceKey, BotSpace> = {
            ...state.spacesByKey,
          };

          for (const [k, prevSpace] of Object.entries(state.spacesByKey)) {
            const sk = k as SpaceKey;
            const prevTabIds = Object.keys(prevSpace.tabsById);
            const matchingTabIds = new Set<string>([canonicalCompareTabId]);
            for (const tab of Object.values(prevSpace.tabsById)) {
              if (tab.kind === 'session' && tab.sessionId === cleanSid) {
                matchingTabIds.add(tab.id);
              }
            }

            let workingSpace: BotSpace = prevSpace;
            let spaceMutated = false;

            if (sk === targetKey) {
              const hasOwnLayout = cleanSid in prevSpace.layoutsBySessionId;
              const hadActive = prevSpace.activeSessionId === cleanSid;
              if (hasOwnLayout || hadActive) {
                spaceMutated = true;
                workingSpace = {
                  ...prevSpace,
                  activeSessionId: hadActive ? null : prevSpace.activeSessionId,
                  layoutsBySessionId: omitRecordKey(
                    prevSpace.layoutsBySessionId,
                    cleanSid,
                  ),
                  focusedGroupIdBySessionId: omitRecordKey(
                    prevSpace.focusedGroupIdBySessionId,
                    cleanSid,
                  ),
                };
              }
            }

            for (const tabId of matchingTabIds) {
              const afterRemove = removeTabFromSpace(workingSpace, tabId);
              if (afterRemove !== workingSpace) {
                spaceMutated = true;
                workingSpace = afterRemove;
              }
            }

            if (!spaceMutated) continue;
            mutated = true;
            const nextSpace = pruneUnreferencedSpaceTabs(workingSpace);
            nextSpaces[sk] = nextSpace;

            const surviving = new Set(Object.keys(nextSpace.tabsById));
            for (const id of prevTabIds) {
              if (!surviving.has(id)) {
                const tab = prevSpace.tabsById[id];
                if (tab) removedTabs.push(tab);
              }
            }
          }

          if (!mutated) return null;
          return { spacesByKey: nextSpaces };
        });
        if (removedTabs.length > 0) {
          notifyWorkbenchTabDisposers(removedTabs, 'prune');
        }
        return removedTabs;
      },

      selectItem: (selectedItemId) => {
        set({ selectedItemId });
      },

      openPanelTab: (tab) => {
        const state = get();
        const activeBotId = extractBotIdFromSpaceKey(
          state.activeSpaceKey ?? state.lastBotSpaceKey,
        );
        if (!activeBotId) return;
        const space = state.spacesByKey[botSpaceKey(activeBotId)];
        if (tab.kind === 'code') {
          const targetFile = tab.file ?? 'README.md';
          if (/\.(html|htm)$/i.test(targetFile)) {
            state.actions.openToolTab(activeBotId, {
              kind: 'browser',
              filePath: targetFile,
              title: tab.title ?? basenameOfPath(targetFile),
            });
          } else {
            state.actions.openToolTab(activeBotId, {
              kind: 'file',
              filePath: targetFile,
              title: tab.title ?? basenameOfPath(targetFile),
            });
          }
        } else if (tab.kind === 'browser') {
          const existingBrowser = selectSpaceTabsByKind(space, 'browser')[0];
          state.actions.openToolTab(activeBotId, {
            kind: 'browser',
            id: existingBrowser?.id,
            browserTabId: existingBrowser?.browserTabId,
            title: existingBrowser?.title ?? tab.title ?? 'Browser',
          });
        } else if (tab.kind === 'terminal') {
          const existingTerm = selectSpaceTabsByKind(space, 'terminal')[0];
          state.actions.openToolTab(activeBotId, {
            kind: 'terminal',
            id: existingTerm?.id,
            terminalId: existingTerm?.terminalId,
            title: existingTerm?.title ?? tab.title ?? 'Terminal',
          });
        } else if (tab.kind === 'fork') {
          state.actions.openToolTab(activeBotId, {
            kind: 'fork',
            id: tab.id,
            title: tab.title ?? 'btw',
            forkTab: tab,
          });
        }
      },

      setCodeTreeOpen: (codeTreeOpen) => {
        set({ codeTreeOpen });
      },
      toggleCodeTree: () => {
        set((state) => ({ codeTreeOpen: !state.codeTreeOpen }));
      },
      setCodeFlash: (codeFlash) => {
        set({ codeFlash });
      },
      toggleUnreadFilter: () => {
        set((state) => ({
          sidebarFilter: {
            ...state.sidebarFilter,
            unreadOnly: !state.sidebarFilter.unreadOnly,
          },
        }));
      },
      toggleArchivedFilter: () => {
        set((state) => ({
          sidebarFilter: {
            ...state.sidebarFilter,
            showArchived: !state.sidebarFilter.showArchived,
          },
        }));
      },
      setAddProjectMode: (addProjectMode) => {
        set({ addProjectMode });
      },
      requestMcUrgentJump: () => {
        set((state) => ({ mcUrgentJumpSeq: state.mcUrgentJumpSeq + 1 }));
      },
      setPendingItemDetailId: (pendingItemDetailId) => {
        set({ pendingItemDetailId });
      },
      setExpanded: (key, value) => {
        set((state) => ({
          expanded: setLruRecord(state.expanded, key, value, MAX_EXPANDED),
        }));
      },
      setScroll: (key, value) => {
        const snapshot: SessionScrollSnapshot =
          typeof value === 'number'
            ? {
                top: Number.isFinite(value) ? Math.max(0, value) : 0,
                atBottom: false,
              }
            : {
                top: Number.isFinite(value.top) ? Math.max(0, value.top) : 0,
                atBottom: value.atBottom,
              };
        set((state) => ({
          scroll: setLruRecord(state.scroll, key, snapshot, MAX_SCROLL),
        }));
      },
    },
  };
});

// ---- 原子 Selector Hooks（TkDodo 范式） ----
export const useActiveSpaceKey = () =>
  useWorkbenchStore((s) => s.activeSpaceKey);
export const useLastBotSpaceKey = () =>
  useWorkbenchStore((s) => s.lastBotSpaceKey);
export const useSpacesByKey = () => useWorkbenchStore((s) => s.spacesByKey);
export const useSpace = (spaceKey: SpaceKey | null): BotSpace | null =>
  useWorkbenchStore((s) =>
    spaceKey ? (s.spacesByKey[spaceKey] ?? null) : null,
  );

export const useSelectedItemId = () =>
  useWorkbenchStore((s) => s.selectedItemId);
export const useCodeTreeOpen = () => useWorkbenchStore((s) => s.codeTreeOpen);
export const useCodeFlash = () => useWorkbenchStore((s) => s.codeFlash);
export const useSidebarFilter = () => useWorkbenchStore((s) => s.sidebarFilter);
export const useAddProjectMode = () =>
  useWorkbenchStore((s) => s.addProjectMode);
export const useMcUrgentJumpSeq = () =>
  useWorkbenchStore((s) => s.mcUrgentJumpSeq);
export const usePendingItemDetailId = () =>
  useWorkbenchStore((s) => s.pendingItemDetailId);
export const useStageReadyNotice = () =>
  useWorkbenchStore((s) => s.stageReadyNotice);
export const useSpaceStagePreview = (spaceKey: SpaceKey | null) =>
  useWorkbenchStore((s) =>
    spaceKey ? (s.stagePreviewBySpaceKey[spaceKey] ?? null) : null,
  );
export const useCloseSplitTabRequest = () =>
  useWorkbenchStore((s) => s.closeSplitTabRequest);
export const useLauncherFocusSeq = () =>
  useWorkbenchStore((s) => s.launcherFocusSeq);
export const useExpanded = (key: string) =>
  useWorkbenchStore((s) => s.expanded[key]);
export const useWorkbenchActions = () => useWorkbenchStore((s) => s.actions);

export const getWorkbenchState = (): WorkbenchStore =>
  useWorkbenchStore.getState();
export const getWorkbenchActions = (): WorkbenchActions =>
  useWorkbenchStore.getState().actions;
export const patchWorkbenchState = (patch: Partial<WorkbenchState>) => {
  useWorkbenchStore.setState(patch);
};
export const rehydrateWorkbenchSpaces = () => {
  const hydrated = hydrateWorkbenchSpaces(
    sanitizeSpaceTab,
    MAX_SPACE_PANE_TABS,
  );
  useWorkbenchStore.setState({
    activeSpaceKey: hydrated.activeSpaceKey,
    lastBotSpaceKey: hydrated.lastBotSpaceKey,
    spacesByKey: hydrated.spacesByKey,
  });
};
export const resetWorkbenchState = () => {
  if (persistSpacesTimer !== null) {
    clearTimeout(persistSpacesTimer);
    persistSpacesTimer = null;
  }
  useWorkbenchStore.setState(createInitialWorkbenchState(false));
};
