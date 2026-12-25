import { create } from 'zustand';

import {
  DEFAULT_RP_TABS,
  getPrefsState,
  hydrateWorkbenchTabs,
  readWorkbenchSpacesRaw,
  sanitizePanelTabs,
  VALID_PANEL_TAB_KINDS,
  WORKBENCH_SPACES_STORAGE_KEY,
  WORKBENCH_TABS_STORAGE_KEY,
  type PanelTab,
  type PanelTabKind,
} from './prefs';
import {
  compactLayoutToMaxPanes,
  countPanes,
  createSinglePaneLayout,
  findGroupByTab,
  listGroups,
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
  WORKBENCH_V3_STORAGE_KEY,
  type BotSpaceV3,
  type PersistedWorkbenchSpacesV3,
} from './workbench-migration';
import {
  buildPersistedWorkbenchSpacesV3,
  collectTabIdsInLayout,
  createEmptyBotSpaceV3,
  findMatchingEntityTabInLayout,
  hydrateWorkbenchSpacesWithV3Fallback,
  protectedMainTabIdForSessionKey,
  pruneUnreferencedSpaceV3Tabs,
  removeTabFromSpaceV3,
  renameTabIdInLayout,
  tabsRepresentSameEntity,
  upsertToolTabInSpaceV3,
  writeWorkbenchSpacesV3Raw,
} from './workbench-space-sync';

import { pickText } from '@/lib/i18n';
import { setLruRecord } from '@/utils/lru';

export {
  DEFAULT_RP_TABS,
  hydrateWorkbenchTabs,
  sanitizePanelTabs,
  VALID_PANEL_TAB_KINDS,
  WORKBENCH_SPACES_STORAGE_KEY,
  WORKBENCH_TABS_STORAGE_KEY,
  WORKBENCH_V3_STORAGE_KEY,
  type BotSpaceV3,
  type PanelTab,
  type PanelTabKind,
  type PersistedWorkbenchSpacesV3,
};

export const MAX_EXPANDED = 500;
export const MAX_SCROLL = 200;

/** Bot Spaces 常量：单分屏持久化上限、分屏比例范围与默认比例、防抖延迟。 */
export const MAX_SPACE_PANE_TABS = 25;
export const SPLIT_RATIO_MIN = 0.3;
export const SPLIT_RATIO_MAX = 0.7;
export const SPLIT_RATIO_DEFAULT = 0.52;
export const SPLIT_RATIO_RESET = 0.5;
export const SPACES_PERSIST_DEBOUNCE_MS = 200;

export type SpaceKey = `bot:${string}`;
export type BotSpaceKey = `bot:${string}`;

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
  pane: SpacePaneKey;
  summary: string;
  targetLabel: string;
  createdAt: number;
}

export type SpacePaneKey = 'primary' | 'secondary';

export type InspectorTab = 'home' | 'chats' | 'memory' | 'settings';

export interface SpaceTab {
  /** home:${botId} | session:${sid} | draft:${botId}:${n} | term:${tid} | browser:${btabId} | file:${path} */
  id: string;
  kind: SpaceTabKind;
  /** 仅 `home` 为 true：不可关闭、不可拖拽越位。 */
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
  /** 旁路 `btw` 分支对话元数据（由 Fork 入口打开于右侧分屏）。 */
  forkTab?: PanelTab;
  /** 关联队友纯名称（零 `@` 前缀，供一级分屏会话标签头展示归属）。 */
  botName?: string;
  /** 关联队友头像引用（供一级分屏会话标签头展示归属头像）。 */
  botAvatar?: string | null;
  /** 瞬态 `launcher` 标签关闭或向对侧分屏提升时，恢复打开启动器前所在标签 ID（绝不持久化）。 */
  returnTabId?: string;
}

export interface SpacePaneState {
  tabs: SpaceTab[];
  activeTabId: string;
}

export interface BotSpaceLayout {
  /** 左栏（主 Pane，`bot:*` 空间 index 0 恒为 pinned `Home`）。 */
  primary: SpacePaneState;
  /** 右栏（副 Pane，`null` 表示全宽单栏；无固定 `Home`；最后标签关闭自动收起）。 */
  secondary: SpacePaneState | null;
  /** 分屏比例（`0.3 ~ 0.7`，默认 `0.52`）。 */
  splitRatio: number;
  /** 当前键盘焦点所在分屏（`⌘T` / `⌘W` / `⌘1-9` 精准作用于此分屏）。 */
  focusedPane: SpacePaneKey;
}

export interface PersistedWorkbenchSpaces {
  version: 2;
  activeSpaceKey: SpaceKey | null;
  lastBotSpaceKey: BotSpaceKey | null;
  spacesByKey: Record<SpaceKey, BotSpaceLayout>;
  inspectorTab: InspectorTab;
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
  /** 浏览器标签同源复用（`--reuse-origin`）：若目标分屏已有同 origin 浏览器标签则原地导航。 */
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

export type SpaceTabCloseBridgeHandler = (
  pane: SpacePaneKey,
  tabId: string,
) => void;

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
  pane: SpacePaneKey,
  tabId: string,
): boolean {
  const handler = spaceTabCloseBridgeHandlers.get(spaceKey);
  if (!handler) return false;
  handler(pane, tabId);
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
  // ---- Bot Spaces 一等状态（含每会话二叉树分屏布局与兼容投影） ----
  activeSpaceKey: SpaceKey | null;
  lastBotSpaceKey: BotSpaceKey | null;
  spacesByKey: Record<SpaceKey, BotSpaceLayout>;
  /** 每会话独立 1–4 格二叉树分屏布局状态。 */
  spacesV3ByKey: Record<SpaceKey, BotSpaceV3>;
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

/** 兼容读取结构化滚动快照与纯数字历史记录，缺省或无效值返回 `null`。 */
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
  activateBotSpace: (botId: string, homeTitle?: string) => BotSpaceLayout;
  openHomeTab: (botId: string, homeTitle?: string) => SpaceTab;
  openSessionTab: (input: OpenSessionTabInput) => SpaceTab;
  openDraftTab: (
    botId: string,
    title?: string,
    pane?: SpacePaneKey,
  ) => SpaceTab;
  openLauncherTab: (
    botId: string,
    pane?: SpacePaneKey,
    title?: string,
  ) => SpaceTab;
  promoteLauncherTab: (
    botId: string,
    launcherTabId: string,
    nextTab: SpaceTab,
    options?: { targetPane?: SpacePaneKey },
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
  selectSpaceTab: (
    spaceKey: SpaceKey,
    pane: SpacePaneKey,
    tabId: string,
  ) => void;
  setFocusedPane: (spaceKey: SpaceKey, pane: SpacePaneKey) => void;
  closeSpaceTab: (
    spaceKey: SpaceKey,
    pane: SpacePaneKey,
    tabId: string,
  ) => SpaceTab | null;
  closeTabsByLease: (spaceKey: SpaceKey, leaseId: string) => number;
  setStageReadyNotice: (notice: StageReadyNotice | null) => void;
  dismissStageReadyNotice: (id?: string) => void;
  jumpToStageReadyNotice: () => StageReadyNotice | null;
  reorderSpaceTab: (
    spaceKey: SpaceKey,
    pane: SpacePaneKey,
    fromIndex: number,
    toIndex: number,
  ) => void;
  moveTabAcrossPanes: (
    spaceKey: SpaceKey,
    fromPane: SpacePaneKey,
    tabId: string,
    toPane: SpacePaneKey,
    insertIndex?: number,
  ) => void;
  toggleSplit: (spaceKey: SpaceKey) => void;
  setSplitRatio: (spaceKey: SpaceKey, ratio: number) => void;
  resetSplitRatio: (spaceKey: SpaceKey) => void;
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

function extractUrlOrigin(rawUrl: string | undefined): string | null {
  if (!rawUrl) return null;
  try {
    return new URL(rawUrl).origin;
  } catch {
    return null;
  }
}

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

/** 构造「提示词与上下文」原生右侧分屏标签页的幂等唯一 ID。 */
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

export function createBotSpaceLayout(
  botId: string,
  homeTitle = 'Home',
): BotSpaceLayout {
  const home = createHomeTab(botId, homeTitle);
  return {
    primary: {
      tabs: [home],
      activeTabId: home.id,
    },
    secondary: null,
    splitRatio: SPLIT_RATIO_DEFAULT,
    focusedPane: 'primary',
  };
}

function clampSplitRatio(ratio: number): number {
  if (!Number.isFinite(ratio)) return SPLIT_RATIO_DEFAULT;
  return Math.min(SPLIT_RATIO_MAX, Math.max(SPLIT_RATIO_MIN, ratio));
}

function moveItem<T>(
  list: readonly T[],
  fromIndex: number,
  toIndex: number,
): T[] {
  if (
    fromIndex < 0 ||
    toIndex < 0 ||
    fromIndex >= list.length ||
    toIndex >= list.length ||
    fromIndex === toIndex
  ) {
    return [...list];
  }
  const next = [...list];
  const [moved] = next.splice(fromIndex, 1);
  if (moved !== undefined) next.splice(toIndex, 0, moved);
  return next;
}

/** 保持单分屏上限 25 个标签：优先保留 index 0 固定标签与当前激活标签，淘汰最早的非固定标签。 */
function enforcePaneCap(
  tabs: readonly SpaceTab[],
  activeTabId: string,
): SpaceTab[] {
  if (tabs.length <= MAX_SPACE_PANE_TABS) return [...tabs];
  const next = [...tabs];
  while (next.length > MAX_SPACE_PANE_TABS) {
    const evictIdx = next.findIndex(
      (tab) => !tab.pinned && tab.id !== activeTabId,
    );
    if (evictIdx < 0) break;
    next.splice(evictIdx, 1);
  }
  return next;
}

/** 确保 Bot Space 主分屏 index 0 永远是唯一的 pinned `home:${botId}`，绝不重复。 */
function normalizeBotPrimaryPane(
  botId: string,
  pane: SpacePaneState,
): SpacePaneState {
  const expectedHomeId = homeTabId(botId);
  const existingHome = pane.tabs.find(
    (tab) => tab.kind === 'home' || tab.id === expectedHomeId,
  );
  const pinnedHome: SpaceTab = {
    id: expectedHomeId,
    kind: 'home',
    pinned: true,
    title: existingHome?.title.trim() || 'Home',
    botId,
  };
  const seen = new Set<string>([expectedHomeId]);
  const rest: SpaceTab[] = [];
  for (const tab of pane.tabs) {
    if (tab.kind === 'home' || tab.id === expectedHomeId || seen.has(tab.id)) {
      continue;
    }
    seen.add(tab.id);
    rest.push({ ...tab, pinned: undefined });
  }
  const combined = enforcePaneCap([pinnedHome, ...rest], pane.activeTabId);
  const activeValid = combined.some((tab) => tab.id === pane.activeTabId);
  return {
    tabs: combined,
    activeTabId: activeValid ? pane.activeTabId : expectedHomeId,
  };
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

/**
 * 严格按白名单清洗 `fork` 标签页的旁路对话元数据：
 * 仅允许 `fork` 专属合法字段，拒绝空白 `id`、非有限 `sourceSeq` 以及 `file` / `pr` 等跨类型污染字段。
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

function sanitizeSpaceTab(raw: unknown): SpaceTab | null {
  if (!isRecord(raw)) return null;
  if (typeof raw.id !== 'string' || !raw.id.trim()) return null;

  // 平滑兼容历史持久化快照中残留的 delegation_peek：以目标子会话转为标准一级 session 标签，缺失时安全剔除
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
  // 持久化快照不恢复瞬态草稿与新标签启动器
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

function sanitizeSecondaryPane(raw: unknown): SpacePaneState | null {
  if (!isRecord(raw) || !Array.isArray(raw.tabs)) return null;
  const seen = new Set<string>();
  const tabs: SpaceTab[] = [];
  for (const item of raw.tabs) {
    const clean = sanitizeSpaceTab(item);
    if (!clean || clean.kind === 'home') continue;
    if (seen.has(clean.id)) continue;
    seen.add(clean.id);
    tabs.push({ ...clean, pinned: undefined });
  }
  if (tabs.length === 0) return null;
  const rawActive = typeof raw.activeTabId === 'string' ? raw.activeTabId : '';
  const capped = enforcePaneCap(tabs, rawActive);
  const activeTabId = capped.some((tab) => tab.id === rawActive)
    ? rawActive
    : (capped[0]?.id ?? '');
  return { tabs: capped, activeTabId };
}

/** 清洗恢复 Bot Spaces 快照，任何损坏输入安全回退空初始态。 */
export function sanitizeWorkbenchSpacesSnapshot(raw: unknown): {
  activeSpaceKey: SpaceKey | null;
  lastBotSpaceKey: BotSpaceKey | null;
  spacesByKey: Record<SpaceKey, BotSpaceLayout>;
  inspectorTab: InspectorTab;
} {
  const empty = {
    activeSpaceKey: null as SpaceKey | null,
    lastBotSpaceKey: null as BotSpaceKey | null,
    spacesByKey: {} as Record<SpaceKey, BotSpaceLayout>,
    inspectorTab: 'home' as InspectorTab,
  };
  if (!isRecord(raw)) return empty;

  const spacesByKey: Record<SpaceKey, BotSpaceLayout> = {};
  if (isRecord(raw.spacesByKey)) {
    for (const [key, layoutRaw] of Object.entries(raw.spacesByKey)) {
      if (!isRecord(layoutRaw) || !isRecord(layoutRaw.primary)) continue;
      if (key.startsWith('bot:')) {
        const botId = key.slice(4).trim();
        if (!botId) continue;
        const rawPrimaryTabs = Array.isArray(layoutRaw.primary.tabs)
          ? layoutRaw.primary.tabs
              .map(sanitizeSpaceTab)
              .filter((tab): tab is SpaceTab => tab !== null)
          : [];
        const rawActive =
          typeof layoutRaw.primary.activeTabId === 'string'
            ? layoutRaw.primary.activeTabId
            : homeTabId(botId);
        const primary = normalizeBotPrimaryPane(botId, {
          tabs: rawPrimaryTabs,
          activeTabId: rawActive,
        });
        // 去重：副分屏中去掉已在主分屏出现的标签
        const primaryIds = new Set(primary.tabs.map((tab) => tab.id));
        const rawSecondary = sanitizeSecondaryPane(layoutRaw.secondary);
        let secondary: SpacePaneState | null = null;
        if (rawSecondary) {
          const deduped = rawSecondary.tabs.filter(
            (tab) => !primaryIds.has(tab.id),
          );
          if (deduped.length > 0) {
            secondary = {
              tabs: deduped,
              activeTabId: deduped.some(
                (tab) => tab.id === rawSecondary.activeTabId,
              )
                ? rawSecondary.activeTabId
                : (deduped[0]?.id ?? ''),
            };
          }
        }
        const splitRatio =
          typeof layoutRaw.splitRatio === 'number'
            ? clampSplitRatio(layoutRaw.splitRatio)
            : SPLIT_RATIO_DEFAULT;
        const focusedPane: SpacePaneKey =
          secondary && layoutRaw.focusedPane === 'secondary'
            ? 'secondary'
            : 'primary';
        spacesByKey[botSpaceKey(botId)] = {
          primary,
          secondary,
          splitRatio,
          focusedPane,
        };
      }
    }
  }

  const rawActiveKey =
    typeof raw.activeSpaceKey === 'string' &&
    raw.activeSpaceKey.startsWith('bot:')
      ? (raw.activeSpaceKey as SpaceKey)
      : null;
  const activeSpaceKey =
    rawActiveKey && rawActiveKey in spacesByKey ? rawActiveKey : null;

  const rawLastBot =
    typeof raw.lastBotSpaceKey === 'string' &&
    raw.lastBotSpaceKey.startsWith('bot:')
      ? (raw.lastBotSpaceKey as BotSpaceKey)
      : null;
  const lastBotSpaceKey =
    rawLastBot && rawLastBot in spacesByKey ? rawLastBot : null;

  const inspectorTab: InspectorTab =
    raw.inspectorTab === 'chats' ||
    raw.inspectorTab === 'memory' ||
    raw.inspectorTab === 'settings'
      ? raw.inspectorTab
      : 'home';

  return {
    activeSpaceKey,
    lastBotSpaceKey,
    spacesByKey,
    inspectorTab,
  };
}

/** 构造序列化落盘快照：剥离未发草稿与运行态瞬时字段，执行单分屏 25 标签上限。 */
export function buildPersistedWorkbenchSpaces(
  state: Pick<
    WorkbenchState,
    'activeSpaceKey' | 'lastBotSpaceKey' | 'spacesByKey'
  >,
): PersistedWorkbenchSpaces {
  const cleanSpaces: Record<SpaceKey, BotSpaceLayout> = {};
  for (const [key, layout] of Object.entries(state.spacesByKey)) {
    const spaceKey = key as SpaceKey;
    const stripPane = (pane: SpacePaneState): SpaceTab[] =>
      enforcePaneCap(
        pane.tabs
          .filter((tab) => tab.kind !== 'draft' && tab.kind !== 'launcher')
          .map(({ hasActiveProcess: _ignored, ...rest }) => rest),
        pane.activeTabId,
      );

    if (spaceKey.startsWith('bot:')) {
      const botId = spaceKey.slice(4);
      const primaryTabs = stripPane(layout.primary);
      const primary = normalizeBotPrimaryPane(botId, {
        tabs: primaryTabs,
        activeTabId: layout.primary.activeTabId,
      });
      let secondary: SpacePaneState | null = null;
      if (layout.secondary) {
        const secTabs = stripPane(layout.secondary);
        if (secTabs.length > 0) {
          secondary = {
            tabs: secTabs,
            activeTabId: secTabs.some(
              (tab) => tab.id === layout.secondary?.activeTabId,
            )
              ? layout.secondary.activeTabId
              : (secTabs[0]?.id ?? ''),
          };
        }
      }
      cleanSpaces[spaceKey] = {
        primary,
        secondary,
        splitRatio: clampSplitRatio(layout.splitRatio),
        focusedPane:
          secondary && layout.focusedPane === 'secondary'
            ? 'secondary'
            : 'primary',
      };
    }
  }

  return {
    version: 2,
    activeSpaceKey: state.activeSpaceKey,
    lastBotSpaceKey: state.lastBotSpaceKey,
    spacesByKey: cleanSpaces,
    inspectorTab: 'home',
  };
}

let persistSpacesTimer: ReturnType<typeof setTimeout> | null = null;

function schedulePersistWorkbenchSpaces(state: WorkbenchState): void {
  if (persistSpacesTimer !== null) {
    clearTimeout(persistSpacesTimer);
  }
  const snapshotV3 = buildPersistedWorkbenchSpacesV3({
    activeSpaceKey: state.activeSpaceKey,
    lastBotSpaceKey: state.lastBotSpaceKey,
    spacesV3ByKey: state.spacesV3ByKey,
    inspectorTab: 'home',
  });
  persistSpacesTimer = setTimeout(() => {
    persistSpacesTimer = null;
    writeWorkbenchSpacesV3Raw(snapshotV3);
  }, SPACES_PERSIST_DEBOUNCE_MS);
}

/** 立即将待落盘的工作台状态写入本地持久化存储。 */
export function flushWorkbenchSpacesPersist(): void {
  if (persistSpacesTimer !== null) {
    clearTimeout(persistSpacesTimer);
    persistSpacesTimer = null;
  }
  const state = useWorkbenchStore.getState();
  writeWorkbenchSpacesV3Raw(
    buildPersistedWorkbenchSpacesV3({
      activeSpaceKey: state.activeSpaceKey,
      lastBotSpaceKey: state.lastBotSpaceKey,
      spacesV3ByKey: state.spacesV3ByKey,
      inspectorTab: 'home',
    }),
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
  const hydratedSpaces = hydrate
    ? hydrateWorkbenchSpacesWithV3Fallback({
        readV2Raw: readWorkbenchSpacesRaw,
        sanitizeTab: sanitizeSpaceTab,
        sanitizeV2: sanitizeWorkbenchSpacesSnapshot,
        createHomeTabFn: createHomeTab,
        defaultRatio: SPLIT_RATIO_DEFAULT,
      })
    : {
        activeSpaceKey: null,
        lastBotSpaceKey: null,
        spacesByKey: {} as Record<SpaceKey, BotSpaceLayout>,
        spacesV3ByKey: {} as Record<SpaceKey, BotSpaceV3>,
        inspectorTab: 'home' as InspectorTab,
      };
  return {
    activeSpaceKey: hydratedSpaces.activeSpaceKey,
    lastBotSpaceKey: hydratedSpaces.lastBotSpaceKey,
    spacesByKey: hydratedSpaces.spacesByKey,
    spacesV3ByKey: hydratedSpaces.spacesV3ByKey,
    homeSessionIdByBotId: {},
    selectedItemId: null,
    codeTreeOpen: false,
    codeFlash: null,
    sidebarFilter: { unreadOnly: false, showArchived: false },
    addProjectMode: 'browse',
    mcUrgentJumpSeq: 0,
    pendingItemDetailId: null,
    stageReadyNotice: null,
    closeSplitTabRequest: null,
    launcherFocusSeq: 0,
    expanded: {},
    scroll: {},
  };
}

/**
 * 工作台多 Bot Space + 每会话二叉树分屏状态 Store。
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
    spacesByKey: Record<SpaceKey, BotSpaceLayout>,
    botId: string,
    homeTitle?: string,
  ): { key: BotSpaceKey; layout: BotSpaceLayout } => {
    const key = botSpaceKey(botId);
    const existing = spacesByKey[key];
    if (existing) {
      if (homeTitle && existing.primary.tabs[0]?.title !== homeTitle) {
        const nextTabs = existing.primary.tabs.map((tab, idx) =>
          idx === 0 ? { ...tab, title: homeTitle } : tab,
        );
        return {
          key,
          layout: {
            ...existing,
            primary: { ...existing.primary, tabs: nextTabs },
          },
        };
      }
      return { key, layout: existing };
    }
    return { key, layout: createBotSpaceLayout(botId, homeTitle ?? 'Home') };
  };

  const ensureBotSpaceV3 = (
    spacesV3ByKey: Record<SpaceKey, BotSpaceV3>,
    key: SpaceKey,
  ): BotSpaceV3 => spacesV3ByKey[key] ?? createEmptyBotSpaceV3();

  const resolveActiveSessionKeyForSpace = (
    state: WorkbenchState,
    botId: string,
    layout: BotSpaceLayout,
    spaceV3: BotSpaceV3,
    explicitSessionId?: string | null,
  ): { sessionKey: string; mainTab: SpaceTab } => {
    const cleanExplicit = explicitSessionId?.trim();
    if (cleanExplicit) {
      const mainTabId = protectedMainTabIdForSessionKey(cleanExplicit);
      const existing = spaceV3.tabsById[mainTabId];
      return {
        sessionKey: cleanExplicit,
        mainTab: existing ?? {
          id: mainTabId,
          kind: 'session',
          title: cleanExplicit,
          botId,
          sessionId: cleanExplicit,
        },
      };
    }

    const activePrimary =
      layout.primary.tabs.find((t) => t.id === layout.primary.activeTabId) ??
      layout.primary.tabs[0];
    if (activePrimary?.kind === 'draft') {
      return { sessionKey: activePrimary.id, mainTab: activePrimary };
    }
    if (activePrimary?.kind === 'session' && activePrimary.sessionId) {
      return { sessionKey: activePrimary.sessionId, mainTab: activePrimary };
    }
    if (spaceV3.activeSessionId) {
      const mainTabId = protectedMainTabIdForSessionKey(
        spaceV3.activeSessionId,
      );
      const existing = spaceV3.tabsById[mainTabId];
      return {
        sessionKey: spaceV3.activeSessionId,
        mainTab: existing ?? {
          id: mainTabId,
          kind: spaceV3.activeSessionId.startsWith('home:')
            ? 'home'
            : spaceV3.activeSessionId.startsWith('draft:')
              ? 'draft'
              : 'session',
          title: 'Home',
          botId,
          ...(spaceV3.activeSessionId.startsWith('home:') ||
          spaceV3.activeSessionId.startsWith('draft:')
            ? {}
            : { sessionId: spaceV3.activeSessionId }),
        },
      };
    }

    const boundHome = state.homeSessionIdByBotId[botId];
    if (boundHome) {
      const mainTabId = `session:${boundHome}`;
      return {
        sessionKey: boundHome,
        mainTab: spaceV3.tabsById[mainTabId] ?? {
          id: mainTabId,
          kind: 'session',
          title: 'Home',
          botId,
          sessionId: boundHome,
        },
      };
    }

    const fallbackHome = activePrimary ?? createHomeTab(botId, 'Home');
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
          const prevSpace = state.spacesV3ByKey[key];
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

          const nextSpaceV3 = pruneUnreferencedSpaceV3Tabs({
            activeSessionId: nextActiveSessionId,
            layoutsBySessionId: nextLayouts,
            tabsById: nextTabs,
            focusedGroupIdBySessionId: nextFocused,
          });
          return {
            homeSessionIdByBotId: nextHomeMap,
            spacesV3ByKey: {
              ...state.spacesV3ByKey,
              [key]: nextSpaceV3,
            },
          };
        });
      },

      setSessionLayout: (spaceKey, sessionKey, nextLayout) => {
        commitSpaces((state) => {
          const prevSpace = ensureBotSpaceV3(state.spacesV3ByKey, spaceKey);
          const prevLayout = prevSpace.layoutsBySessionId[sessionKey];
          if (prevLayout === nextLayout) return null;

          const groups = listGroups(nextLayout);
          const prevFocused = prevSpace.focusedGroupIdBySessionId[sessionKey];
          const nextFocusedGroupId =
            prevFocused && groups.some((g) => g.id === prevFocused)
              ? prevFocused
              : (groups[0]?.id ?? 'g-1');

          const nextSpaceV3 = pruneUnreferencedSpaceV3Tabs({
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

          // 同步把已从所有会话布局树中彻底移除的工具标签从兼容 `spacesByKey` 摘除
          const compat = state.spacesByKey[spaceKey];
          let nextSpacesByKey = state.spacesByKey;
          if (compat && prevLayout) {
            const prevIds = collectTabIdsInLayout(prevLayout);
            const nextIds = collectTabIdsInLayout(nextLayout);
            const removedToolIds = new Set<string>();
            for (const id of prevIds) {
              if (!nextIds.has(id) && !(id in nextSpaceV3.tabsById)) {
                removedToolIds.add(id);
              }
            }
            const nextRatio =
              nextLayout.type === 'split' && nextLayout.dir === 'row'
                ? clampSplitRatio(nextLayout.ratio)
                : compat.splitRatio;
            if (removedToolIds.size > 0 || nextRatio !== compat.splitRatio) {
              const nextPrimaryTabs = compat.primary.tabs.filter(
                (t) =>
                  t.pinned || t.kind === 'home' || !removedToolIds.has(t.id),
              );
              const nextSecondaryTabs = compat.secondary
                ? compat.secondary.tabs.filter((t) => !removedToolIds.has(t.id))
                : null;
              const nextSecondary: SpacePaneState | null =
                nextSecondaryTabs && nextSecondaryTabs.length > 0
                  ? {
                      tabs: nextSecondaryTabs,
                      activeTabId: nextSecondaryTabs.some(
                        (t) => t.id === compat.secondary?.activeTabId,
                      )
                        ? (compat.secondary?.activeTabId ??
                          nextSecondaryTabs[0]?.id ??
                          '')
                        : (nextSecondaryTabs[0]?.id ?? ''),
                    }
                  : null;
              nextSpacesByKey = {
                ...state.spacesByKey,
                [spaceKey]: {
                  ...compat,
                  splitRatio: nextRatio,
                  primary: {
                    tabs: nextPrimaryTabs,
                    activeTabId: nextPrimaryTabs.some(
                      (t) => t.id === compat.primary.activeTabId,
                    )
                      ? compat.primary.activeTabId
                      : (nextPrimaryTabs[0]?.id ?? compat.primary.activeTabId),
                  },
                  secondary: nextSecondary,
                  focusedPane: nextSecondary ? compat.focusedPane : 'primary',
                },
              };
            }
          }

          return {
            spacesByKey: nextSpacesByKey,
            spacesV3ByKey: {
              ...state.spacesV3ByKey,
              [spaceKey]: nextSpaceV3,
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
          const prevSpace = ensureBotSpaceV3(state.spacesV3ByKey, spaceKey);
          const compat = state.spacesByKey[spaceKey];
          const storedLayout = prevSpace.layoutsBySessionId[sessionKey];
          const baseLayout =
            storedLayout ??
            (compat?.secondary && compat.secondary.tabs.length > 0
              ? {
                  type: 'split' as const,
                  id: 's-1',
                  dir: 'row' as const,
                  ratio: compat.splitRatio,
                  a: createSinglePaneLayout(
                    protectedMainTabIdForSessionKey(sessionKey),
                  ),
                  b: {
                    type: 'group' as const,
                    id: 'g-2',
                    tabs: compat.secondary.tabs.map((t) => t.id),
                    active:
                      compat.secondary.activeTabId ||
                      (compat.secondary.tabs[0]?.id ?? ''),
                  },
                }
              : createSinglePaneLayout(
                  protectedMainTabIdForSessionKey(sessionKey),
                ));

          const nextLayout = reorderTabInGroupInLayout(
            baseLayout,
            groupId,
            fromTabId,
            targetIndex,
          );
          if (nextLayout === baseLayout && storedLayout) {
            return null;
          }

          let nextSpacesByKey = state.spacesByKey;
          if (compat?.secondary) {
            const updatedGroup = listGroups(nextLayout).find(
              (group) => group.id === groupId,
            );
            if (
              updatedGroup &&
              updatedGroup.tabs.length === compat.secondary.tabs.length
            ) {
              const secById = new Map(
                compat.secondary.tabs.map((tab) => [tab.id, tab] as const),
              );
              const reorderedSecondary = updatedGroup.tabs
                .map((id) => secById.get(id))
                .filter((tab): tab is SpaceTab => tab !== undefined);
              if (reorderedSecondary.length === compat.secondary.tabs.length) {
                nextSpacesByKey = {
                  ...state.spacesByKey,
                  [spaceKey]: {
                    ...compat,
                    secondary: {
                      ...compat.secondary,
                      tabs: reorderedSecondary,
                    },
                  },
                };
              }
            }
          }

          return {
            spacesByKey: nextSpacesByKey,
            spacesV3ByKey: {
              ...state.spacesV3ByKey,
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
          const prevSpace = ensureBotSpaceV3(state.spacesV3ByKey, spaceKey);
          if (prevSpace.focusedGroupIdBySessionId[sessionKey] === groupId) {
            return null;
          }
          const sessionLayout = prevSpace.layoutsBySessionId[sessionKey];
          const mainTabId = protectedMainTabIdForSessionKey(sessionKey);
          const targetGroup = sessionLayout
            ? listGroups(sessionLayout).find((g) => g.id === groupId)
            : undefined;
          const nextFocusedPane: SpacePaneKey =
            targetGroup && !targetGroup.tabs.includes(mainTabId)
              ? 'secondary'
              : 'primary';
          const compat = state.spacesByKey[spaceKey];
          const nextSpacesByKey =
            compat &&
            compat.focusedPane !== nextFocusedPane &&
            (nextFocusedPane === 'primary' || compat.secondary !== null)
              ? {
                  ...state.spacesByKey,
                  [spaceKey]: {
                    ...compat,
                    focusedPane: nextFocusedPane,
                  },
                }
              : state.spacesByKey;
          return {
            spacesByKey: nextSpacesByKey,
            spacesV3ByKey: {
              ...state.spacesV3ByKey,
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
          const prevSpace = ensureBotSpaceV3(state.spacesV3ByKey, key);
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

          // 跨分屏同实体去重：若该会话已在当前工作台任一分屏打开，直接聚焦并补齐归属元数据，绝不重复建页签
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
            spacesV3ByKey: {
              ...state.spacesV3ByKey,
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
          const { layout: compatLayout } = ensureBotSpace(
            state.spacesByKey,
            botId,
          );
          const prevSpace = ensureBotSpaceV3(state.spacesV3ByKey, key);
          const mainTabId = protectedMainTabIdForSessionKey(sessionKey);
          const baseLayout =
            prevSpace.layoutsBySessionId[sessionKey] ??
            (compatLayout.secondary && compatLayout.secondary.tabs.length > 0
              ? {
                  type: 'split' as const,
                  id: 's-1',
                  dir: 'row' as const,
                  ratio: compatLayout.splitRatio,
                  a: createSinglePaneLayout(mainTabId),
                  b: {
                    type: 'group' as const,
                    id: 'g-2',
                    tabs: compatLayout.secondary.tabs.map((t) => t.id),
                    active:
                      compatLayout.secondary.activeTabId ||
                      (compatLayout.secondary.tabs[0]?.id ?? ''),
                  },
                }
              : createSinglePaneLayout(mainTabId));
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
              spacesV3ByKey: {
                ...state.spacesV3ByKey,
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
              ...(mainTabId.startsWith('session:')
                ? { sessionId: mainTabId.slice('session:'.length) }
                : {}),
            };
          }

          return {
            activeSpaceKey: key,
            lastBotSpaceKey: key,
            launcherFocusSeq: state.launcherFocusSeq + 1,
            spacesV3ByKey: {
              ...state.spacesV3ByKey,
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
          const { layout: compatLayout } = ensureBotSpace(
            state.spacesByKey,
            botId,
          );
          const prevSpace = ensureBotSpaceV3(state.spacesV3ByKey, key);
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

          // 跨分屏同实体去重：启动器选择已有 browser/file/session/terminal 实体时复用既有 tabId，避免两格重复页签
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

          const nextSpaceV3 = pruneUnreferencedSpaceV3Tabs({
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

          // 同步兼容 `spacesByKey`，确保后台进程对账与关闭桥接立即可见新工具标签
          let nextCompatLayout = compatLayout;
          if (isToolPromotion || promoted.kind === 'draft') {
            const filteredSec = (compatLayout.secondary?.tabs ?? []).filter(
              (t) => t.id !== launcherTabId && t.id !== promoted.id,
            );
            const nextSecTabs = enforcePaneCap(
              [...filteredSec, promoted],
              promoted.id,
            );
            nextCompatLayout = {
              ...compatLayout,
              secondary: { tabs: nextSecTabs, activeTabId: promoted.id },
              focusedPane: nextFocusedGroup === 'g-1' ? 'primary' : 'secondary',
            };
          } else if (promoted.kind === 'session') {
            const filteredPrimary = compatLayout.primary.tabs.filter(
              (t) => t.id !== launcherTabId && t.id !== promoted.id,
            );
            nextCompatLayout = {
              ...compatLayout,
              primary: normalizeBotPrimaryPane(botId, {
                tabs: [...filteredPrimary, promoted],
                activeTabId: compatLayout.primary.activeTabId,
              }),
            };
          }

          return {
            activeSpaceKey: key,
            lastBotSpaceKey: key,
            spacesByKey: {
              ...state.spacesByKey,
              [key]: nextCompatLayout,
            },
            spacesV3ByKey: {
              ...state.spacesV3ByKey,
              [key]: nextSpaceV3,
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
        let resolved = createBotSpaceLayout(botId, homeTitle ?? 'Home');
        commitSpaces((state) => {
          const { key, layout } = ensureBotSpace(
            state.spacesByKey,
            botId,
            homeTitle,
          );
          resolved = layout;
          if (
            state.activeSpaceKey === key &&
            state.lastBotSpaceKey === key &&
            state.spacesByKey[key] === layout
          ) {
            return null;
          }
          return {
            activeSpaceKey: key,
            lastBotSpaceKey: key,
            spacesByKey: { ...state.spacesByKey, [key]: layout },
          };
        });
        return resolved;
      },

      openHomeTab: (botId, homeTitle) => {
        let homeTab = createHomeTab(botId, homeTitle ?? 'Home');
        commitSpaces((state) => {
          const { key, layout } = ensureBotSpace(
            state.spacesByKey,
            botId,
            homeTitle,
          );
          const prevSpaceV3 = ensureBotSpaceV3(state.spacesV3ByKey, key);
          const targetId = homeTabId(botId);
          const boundHomeSession = state.homeSessionIdByBotId[botId];
          const v3SessionKey = boundHomeSession ?? targetId;
          const v3MainTabId = protectedMainTabIdForSessionKey(v3SessionKey);
          const firstTab = layout.primary.tabs[0];
          const v3AlreadyAligned =
            prevSpaceV3.activeSessionId === v3SessionKey &&
            Boolean(prevSpaceV3.layoutsBySessionId[v3SessionKey]);
          const alreadyActive =
            state.activeSpaceKey === key &&
            state.lastBotSpaceKey === key &&
            state.spacesByKey[key] === layout &&
            layout.primary.activeTabId === targetId &&
            layout.focusedPane === 'primary' &&
            firstTab?.id === targetId &&
            firstTab.pinned === true &&
            v3AlreadyAligned;
          if (alreadyActive) {
            homeTab = firstTab;
            return null;
          }
          const normalizedPrimary = normalizeBotPrimaryPane(botId, {
            ...layout.primary,
            activeTabId: targetId,
          });
          homeTab = normalizedPrimary.tabs[0] ?? homeTab;
          const nextLayout: BotSpaceLayout = {
            ...layout,
            primary: normalizedPrimary,
            focusedPane: 'primary',
          };
          const nextV3Layout =
            prevSpaceV3.layoutsBySessionId[v3SessionKey] ??
            createSinglePaneLayout(v3MainTabId);
          const nextSpaceV3: BotSpaceV3 = {
            ...prevSpaceV3,
            activeSessionId: v3SessionKey,
            layoutsBySessionId: {
              ...prevSpaceV3.layoutsBySessionId,
              [v3SessionKey]: nextV3Layout,
            },
            tabsById: {
              ...prevSpaceV3.tabsById,
              [v3MainTabId]: prevSpaceV3.tabsById[v3MainTabId] ?? {
                ...homeTab,
                id: v3MainTabId,
                kind: boundHomeSession ? 'session' : 'home',
                ...(boundHomeSession ? { sessionId: boundHomeSession } : {}),
              },
            },
            focusedGroupIdBySessionId: {
              ...prevSpaceV3.focusedGroupIdBySessionId,
              [v3SessionKey]:
                prevSpaceV3.focusedGroupIdBySessionId[v3SessionKey] ?? 'g-1',
            },
          };
          return {
            activeSpaceKey: key,
            lastBotSpaceKey: key,
            spacesByKey: { ...state.spacesByKey, [key]: nextLayout },
            spacesV3ByKey: { ...state.spacesV3ByKey, [key]: nextSpaceV3 },
          };
        });
        return homeTab;
      },

      openSessionTab: ({ botId, sessionId, title, isHome, pane }) => {
        if (isHome) {
          return get().actions.openHomeTab(botId, 'Home');
        }
        const targetId = `session:${sessionId}`;
        let resultTab: SpaceTab = {
          id: targetId,
          kind: 'session',
          title,
          botId,
          sessionId,
        };
        commitSpaces((state) => {
          const { key, layout } = ensureBotSpace(state.spacesByKey, botId);
          const prevSpaceV3 = ensureBotSpaceV3(state.spacesV3ByKey, key);
          const nextV3Layout =
            prevSpaceV3.layoutsBySessionId[sessionId] ??
            createSinglePaneLayout(targetId);
          const nextSpaceV3: BotSpaceV3 = {
            ...prevSpaceV3,
            activeSessionId: sessionId,
            layoutsBySessionId: {
              ...prevSpaceV3.layoutsBySessionId,
              [sessionId]: nextV3Layout,
            },
            tabsById: {
              ...prevSpaceV3.tabsById,
              [targetId]: resultTab,
            },
            focusedGroupIdBySessionId: {
              ...prevSpaceV3.focusedGroupIdBySessionId,
              [sessionId]:
                prevSpaceV3.focusedGroupIdBySessionId[sessionId] ?? 'g-1',
            },
          };
          const v3AlreadyAligned =
            prevSpaceV3.activeSessionId === sessionId &&
            Boolean(prevSpaceV3.layoutsBySessionId[sessionId]) &&
            prevSpaceV3.tabsById[targetId]?.title === title;

          // 1. 已在主分屏打开：原地复用并更新标题，绝不重复
          const inPrimary = layout.primary.tabs.find(
            (tab) => tab.id === targetId,
          );
          if (inPrimary) {
            const alreadyActive =
              state.activeSpaceKey === key &&
              state.lastBotSpaceKey === key &&
              state.spacesByKey[key] === layout &&
              layout.primary.activeTabId === targetId &&
              layout.focusedPane === 'primary' &&
              inPrimary.title === title &&
              inPrimary.botId === botId &&
              inPrimary.sessionId === sessionId &&
              v3AlreadyAligned;
            if (alreadyActive) {
              resultTab = inPrimary;
              return null;
            }
            const updated: SpaceTab = { ...inPrimary, title, botId, sessionId };
            resultTab = updated;
            const nextPrimary: SpacePaneState = {
              tabs: layout.primary.tabs.map((tab) =>
                tab.id === targetId ? updated : tab,
              ),
              activeTabId: targetId,
            };
            return {
              activeSpaceKey: key,
              lastBotSpaceKey: key,
              spacesByKey: {
                ...state.spacesByKey,
                [key]: {
                  ...layout,
                  primary: nextPrimary,
                  focusedPane: 'primary',
                },
              },
              spacesV3ByKey: {
                ...state.spacesV3ByKey,
                [key]: {
                  ...nextSpaceV3,
                  tabsById: { ...nextSpaceV3.tabsById, [targetId]: updated },
                },
              },
            };
          }

          // 2. 已在副分屏打开：原地复用并聚焦副分屏
          const inSecondary = layout.secondary?.tabs.find(
            (tab) => tab.id === targetId,
          );
          if (inSecondary && layout.secondary) {
            const alreadyActive =
              state.activeSpaceKey === key &&
              state.lastBotSpaceKey === key &&
              state.spacesByKey[key] === layout &&
              layout.secondary.activeTabId === targetId &&
              layout.focusedPane === 'secondary' &&
              inSecondary.title === title &&
              inSecondary.botId === botId &&
              inSecondary.sessionId === sessionId &&
              v3AlreadyAligned;
            if (alreadyActive) {
              resultTab = inSecondary;
              return null;
            }
            const updated: SpaceTab = {
              ...inSecondary,
              title,
              botId,
              sessionId,
            };
            resultTab = updated;
            const nextSecondary: SpacePaneState = {
              tabs: layout.secondary.tabs.map((tab) =>
                tab.id === targetId ? updated : tab,
              ),
              activeTabId: targetId,
            };
            return {
              activeSpaceKey: key,
              lastBotSpaceKey: key,
              spacesByKey: {
                ...state.spacesByKey,
                [key]: {
                  ...layout,
                  secondary: nextSecondary,
                  focusedPane: 'secondary',
                },
              },
              spacesV3ByKey: {
                ...state.spacesV3ByKey,
                [key]: {
                  ...nextSpaceV3,
                  tabsById: { ...nextSpaceV3.tabsById, [targetId]: updated },
                },
              },
            };
          }

          // 3. 新打开：未显式指定 pane 时一律落入左栏 primary 末尾并聚焦，绝不覆盖右分屏已获焦的工具标签
          const targetPane: SpacePaneKey = pane ?? 'primary';
          if (targetPane === 'secondary') {
            const prevSecTabs = layout.secondary?.tabs ?? [];
            const nextSecTabs = enforcePaneCap(
              [...prevSecTabs, resultTab],
              targetId,
            );
            return {
              activeSpaceKey: key,
              lastBotSpaceKey: key,
              spacesByKey: {
                ...state.spacesByKey,
                [key]: {
                  ...layout,
                  secondary: { tabs: nextSecTabs, activeTabId: targetId },
                  focusedPane: 'secondary',
                },
              },
              spacesV3ByKey: {
                ...state.spacesV3ByKey,
                [key]: nextSpaceV3,
              },
            };
          }

          const nextPrimary = normalizeBotPrimaryPane(botId, {
            tabs: [...layout.primary.tabs, resultTab],
            activeTabId: targetId,
          });
          return {
            activeSpaceKey: key,
            lastBotSpaceKey: key,
            spacesByKey: {
              ...state.spacesByKey,
              [key]: {
                ...layout,
                primary: nextPrimary,
                focusedPane: 'primary',
              },
            },
            spacesV3ByKey: {
              ...state.spacesV3ByKey,
              [key]: nextSpaceV3,
            },
          };
        });
        return resultTab;
      },

      openDraftTab: (botId, title = 'New chat', pane) => {
        const seq = nextTabSeq();
        const draftTab: SpaceTab = {
          id: `draft:${botId}:${String(seq)}`,
          kind: 'draft',
          title,
          botId,
        };
        commitSpaces((state) => {
          const { key, layout } = ensureBotSpace(state.spacesByKey, botId);
          const prevSpaceV3 = ensureBotSpaceV3(state.spacesV3ByKey, key);
          const nextSpaceV3: BotSpaceV3 = {
            ...prevSpaceV3,
            activeSessionId: draftTab.id,
            layoutsBySessionId: {
              ...prevSpaceV3.layoutsBySessionId,
              [draftTab.id]: createSinglePaneLayout(draftTab.id),
            },
            tabsById: {
              ...prevSpaceV3.tabsById,
              [draftTab.id]: draftTab,
            },
            focusedGroupIdBySessionId: {
              ...prevSpaceV3.focusedGroupIdBySessionId,
              [draftTab.id]: 'g-1',
            },
          };
          const targetPane: SpacePaneKey =
            pane ??
            (layout.secondary && layout.focusedPane === 'secondary'
              ? 'secondary'
              : 'primary');
          if (targetPane === 'secondary') {
            const prevSecTabs = layout.secondary?.tabs ?? [];
            const nextSecTabs = enforcePaneCap(
              [...prevSecTabs, draftTab],
              draftTab.id,
            );
            return {
              activeSpaceKey: key,
              lastBotSpaceKey: key,
              spacesByKey: {
                ...state.spacesByKey,
                [key]: {
                  ...layout,
                  secondary: { tabs: nextSecTabs, activeTabId: draftTab.id },
                  focusedPane: 'secondary',
                },
              },
              spacesV3ByKey: {
                ...state.spacesV3ByKey,
                [key]: nextSpaceV3,
              },
            };
          }
          const nextPrimary = normalizeBotPrimaryPane(botId, {
            tabs: [...layout.primary.tabs, draftTab],
            activeTabId: draftTab.id,
          });
          return {
            activeSpaceKey: key,
            lastBotSpaceKey: key,
            spacesByKey: {
              ...state.spacesByKey,
              [key]: {
                ...layout,
                primary: nextPrimary,
                focusedPane: 'primary',
              },
            },
            spacesV3ByKey: {
              ...state.spacesV3ByKey,
              [key]: nextSpaceV3,
            },
          };
        });
        return draftTab;
      },

      openLauncherTab: (botId, pane, title = 'New Tab') => {
        let resolvedTab: SpaceTab = {
          id: `launcher:${pane ?? 'primary'}`,
          kind: 'launcher',
          title,
          botId,
        };
        commitSpaces((state) => {
          const { key, layout } = ensureBotSpace(state.spacesByKey, botId);
          const targetPane: SpacePaneKey =
            pane ??
            (layout.secondary && layout.focusedPane === 'secondary'
              ? 'secondary'
              : 'primary');
          const launcherId = `launcher:${targetPane}`;
          resolvedTab = {
            id: launcherId,
            kind: 'launcher',
            title,
            botId,
          };

          if (targetPane === 'secondary') {
            const prevSecTabs = layout.secondary?.tabs ?? [];
            const existing = prevSecTabs.find((tab) => tab.id === launcherId);
            const returnTabId =
              layout.secondary?.activeTabId &&
              layout.secondary.activeTabId !== launcherId
                ? layout.secondary.activeTabId
                : existing?.returnTabId;
            const nextLauncher: SpaceTab = {
              ...resolvedTab,
              ...(returnTabId ? { returnTabId } : {}),
            };
            resolvedTab = nextLauncher;
            const nextSecTabs = existing
              ? prevSecTabs.map((tab) =>
                  tab.id === launcherId ? nextLauncher : tab,
                )
              : enforcePaneCap([...prevSecTabs, nextLauncher], launcherId);
            return {
              activeSpaceKey: key,
              lastBotSpaceKey: key,
              spacesByKey: {
                ...state.spacesByKey,
                [key]: {
                  ...layout,
                  secondary: { tabs: nextSecTabs, activeTabId: launcherId },
                  focusedPane: 'secondary',
                },
              },
            };
          }

          const existing = layout.primary.tabs.find(
            (tab) => tab.id === launcherId,
          );
          const returnTabId =
            layout.primary.activeTabId &&
            layout.primary.activeTabId !== launcherId
              ? layout.primary.activeTabId
              : existing?.returnTabId;
          const nextLauncher: SpaceTab = {
            ...resolvedTab,
            ...(returnTabId ? { returnTabId } : {}),
          };
          resolvedTab = nextLauncher;
          const nextPrimary = normalizeBotPrimaryPane(botId, {
            tabs: existing
              ? layout.primary.tabs.map((tab) =>
                  tab.id === launcherId ? nextLauncher : tab,
                )
              : [...layout.primary.tabs, nextLauncher],
            activeTabId: launcherId,
          });
          return {
            activeSpaceKey: key,
            lastBotSpaceKey: key,
            spacesByKey: {
              ...state.spacesByKey,
              [key]: {
                ...layout,
                primary: nextPrimary,
                focusedPane: 'primary',
              },
            },
          };
        });
        return resolvedTab;
      },

      promoteLauncherTab: (botId, launcherTabId, nextTab, options) => {
        let promoted: SpaceTab = { ...nextTab, botId };
        commitSpaces((state) => {
          const { key, layout } = ensureBotSpace(state.spacesByKey, botId);
          const primaryIdx = layout.primary.tabs.findIndex(
            (tab) => tab.id === launcherTabId,
          );
          const secIdx =
            layout.secondary?.tabs.findIndex(
              (tab) => tab.id === launcherTabId,
            ) ?? -1;
          const launcherTab =
            primaryIdx >= 0
              ? layout.primary.tabs[primaryIdx]
              : secIdx >= 0 && layout.secondary
                ? layout.secondary.tabs[secIdx]
                : undefined;
          const isToolPromotion =
            nextTab.kind === 'file' ||
            nextTab.kind === 'terminal' ||
            nextTab.kind === 'browser' ||
            nextTab.kind === 'fork' ||
            nextTab.kind === 'context';
          const inheritedSessionId = (() => {
            if (
              !isToolPromotion ||
              nextTab.sessionId ||
              !launcherTab?.returnTabId
            ) {
              return undefined;
            }
            const allTabs = [
              ...layout.primary.tabs,
              ...(layout.secondary?.tabs ?? []),
            ];
            const origin = allTabs.find(
              (tab) => tab.id === launcherTab.returnTabId,
            );
            return origin?.sessionId;
          })();
          promoted = {
            ...nextTab,
            botId,
            ...(inheritedSessionId ? { sessionId: inheritedSessionId } : {}),
          };

          // 按住 ⌘ 或点击行尾分屏小图标：在右分屏打开目标标签，同时关闭左栏尚未使用的启动器标签并还原打开启动器前的活动标签
          if (options?.targetPane === 'secondary' && primaryIdx >= 0) {
            const filteredPrimary = layout.primary.tabs.filter(
              (tab) => tab.id !== launcherTabId && tab.id !== promoted.id,
            );
            const restoredPrimaryActive =
              (launcherTab?.returnTabId &&
              filteredPrimary.some((tab) => tab.id === launcherTab.returnTabId)
                ? launcherTab.returnTabId
                : undefined) ??
              filteredPrimary[Math.max(0, primaryIdx - 1)]?.id ??
              filteredPrimary[0]?.id ??
              homeTabId(botId);
            const nextPrimary = normalizeBotPrimaryPane(botId, {
              tabs: filteredPrimary,
              activeTabId:
                layout.primary.activeTabId === launcherTabId ||
                layout.primary.activeTabId === promoted.id
                  ? restoredPrimaryActive
                  : layout.primary.activeTabId,
            });
            const prevSecTabs = (layout.secondary?.tabs ?? []).filter(
              (tab) => tab.id !== promoted.id,
            );
            const nextSecTabs = enforcePaneCap(
              [...prevSecTabs, promoted],
              promoted.id,
            );
            return {
              activeSpaceKey: key,
              lastBotSpaceKey: key,
              spacesByKey: {
                ...state.spacesByKey,
                [key]: {
                  ...layout,
                  primary: nextPrimary,
                  secondary: { tabs: nextSecTabs, activeTabId: promoted.id },
                  focusedPane: 'secondary',
                },
              },
            };
          }

          if (primaryIdx >= 0 && options?.targetPane !== 'secondary') {
            const replaced = layout.primary.tabs
              .filter(
                (tab, idx) => idx === primaryIdx || tab.id !== promoted.id,
              )
              .map((tab) => (tab.id === launcherTabId ? promoted : tab));
            const nextPrimary = normalizeBotPrimaryPane(botId, {
              tabs: replaced,
              activeTabId: promoted.id,
            });
            const nextSecondary = layout.secondary
              ? (() => {
                  const secFiltered = layout.secondary.tabs.filter(
                    (tab) => tab.id !== promoted.id,
                  );
                  if (secFiltered.length === 0) return null;
                  return {
                    tabs: secFiltered,
                    activeTabId: secFiltered.some(
                      (tab) => tab.id === layout.secondary?.activeTabId,
                    )
                      ? layout.secondary.activeTabId
                      : (secFiltered[0]?.id ?? ''),
                  };
                })()
              : null;
            return {
              activeSpaceKey: key,
              lastBotSpaceKey: key,
              spacesByKey: {
                ...state.spacesByKey,
                [key]: {
                  ...layout,
                  primary: nextPrimary,
                  secondary: nextSecondary,
                  focusedPane: 'primary',
                },
              },
            };
          }

          if (secIdx >= 0 && layout.secondary) {
            const replaced = layout.secondary.tabs
              .filter((tab, idx) => idx === secIdx || tab.id !== promoted.id)
              .map((tab) => (tab.id === launcherTabId ? promoted : tab));
            const nextPrimaryTabs = layout.primary.tabs.filter(
              (tab) => tab.id !== promoted.id,
            );
            const nextPrimary = normalizeBotPrimaryPane(botId, {
              tabs: nextPrimaryTabs,
              activeTabId:
                layout.primary.activeTabId === promoted.id
                  ? homeTabId(botId)
                  : layout.primary.activeTabId,
            });
            return {
              activeSpaceKey: key,
              lastBotSpaceKey: key,
              spacesByKey: {
                ...state.spacesByKey,
                [key]: {
                  ...layout,
                  primary: nextPrimary,
                  secondary: { tabs: replaced, activeTabId: promoted.id },
                  focusedPane: 'secondary',
                },
              },
            };
          }

          // 回退：启动器已不存在时直接在目标分屏打开
          const targetPane = options?.targetPane ?? 'primary';
          if (targetPane === 'secondary') {
            const prevSecTabs = (layout.secondary?.tabs ?? []).filter(
              (tab) => tab.id !== promoted.id,
            );
            return {
              activeSpaceKey: key,
              lastBotSpaceKey: key,
              spacesByKey: {
                ...state.spacesByKey,
                [key]: {
                  ...layout,
                  secondary: {
                    tabs: enforcePaneCap(
                      [...prevSecTabs, promoted],
                      promoted.id,
                    ),
                    activeTabId: promoted.id,
                  },
                  focusedPane: 'secondary',
                },
              },
            };
          }
          const nextPrimary = normalizeBotPrimaryPane(botId, {
            tabs: [
              ...layout.primary.tabs.filter((tab) => tab.id !== promoted.id),
              promoted,
            ],
            activeTabId: promoted.id,
          });
          return {
            activeSpaceKey: key,
            lastBotSpaceKey: key,
            spacesByKey: {
              ...state.spacesByKey,
              [key]: {
                ...layout,
                primary: nextPrimary,
                focusedPane: 'primary',
              },
            },
          };
        });
        return promoted;
      },

      promoteDraftTab: (botId, draftTabId, session) => {
        let promoted: SpaceTab | null = null;
        commitSpaces((state) => {
          const key = botSpaceKey(botId);
          const layout = state.spacesByKey[key];
          if (!layout) return null;

          const nextTab: SpaceTab = {
            id: `session:${session.sessionId}`,
            kind: 'session',
            title: session.title.trim() || 'New chat',
            botId,
            sessionId: session.sessionId,
          };

          const promoteInV3 = (prevSpace: BotSpaceV3): BotSpaceV3 => {
            const nextLayouts: Record<string, LayoutNode> = {};
            let nextFocused = { ...prevSpace.focusedGroupIdBySessionId };
            let nextTabs = { ...prevSpace.tabsById, [nextTab.id]: nextTab };

            for (const [sid, layoutNode] of Object.entries(
              prevSpace.layoutsBySessionId,
            )) {
              if (sid === draftTabId) continue;
              const renamed = renameTabIdInLayout(
                layoutNode,
                draftTabId,
                nextTab.id,
              );
              nextLayouts[sid] = renamed;
            }

            const draftLayout = prevSpace.layoutsBySessionId[draftTabId];
            if (draftLayout) {
              nextLayouts[session.sessionId] = renameTabIdInLayout(
                draftLayout,
                draftTabId,
                nextTab.id,
              );
              if (nextFocused[draftTabId]) {
                nextFocused[session.sessionId] = nextFocused[draftTabId];
                nextFocused = omitRecordKey(nextFocused, draftTabId);
              }
            } else if (!nextLayouts[session.sessionId]) {
              nextLayouts[session.sessionId] = createSinglePaneLayout(
                nextTab.id,
              );
              nextFocused[session.sessionId] = 'g-1';
            }
            nextTabs = omitRecordKey(nextTabs, draftTabId);
            return pruneUnreferencedSpaceV3Tabs({
              activeSessionId:
                prevSpace.activeSessionId === draftTabId
                  ? session.sessionId
                  : prevSpace.activeSessionId,
              layoutsBySessionId: nextLayouts,
              tabsById: nextTabs,
              focusedGroupIdBySessionId: nextFocused,
            });
          };

          const primaryIdx = layout.primary.tabs.findIndex(
            (tab) => tab.id === draftTabId,
          );
          if (primaryIdx >= 0) {
            promoted = nextTab;
            const replaced = layout.primary.tabs
              .filter((tab, idx) => idx === primaryIdx || tab.id !== nextTab.id)
              .map((tab) => (tab.id === draftTabId ? nextTab : tab));
            const nextPrimary = normalizeBotPrimaryPane(botId, {
              tabs: replaced,
              activeTabId:
                layout.primary.activeTabId === draftTabId
                  ? nextTab.id
                  : layout.primary.activeTabId,
            });
            return {
              spacesByKey: {
                ...state.spacesByKey,
                [key]: { ...layout, primary: nextPrimary },
              },
              spacesV3ByKey: {
                ...state.spacesV3ByKey,
                [key]: promoteInV3(ensureBotSpaceV3(state.spacesV3ByKey, key)),
              },
            };
          }

          if (layout.secondary) {
            const secIdx = layout.secondary.tabs.findIndex(
              (tab) => tab.id === draftTabId,
            );
            if (secIdx >= 0) {
              promoted = nextTab;
              const replaced = layout.secondary.tabs
                .filter((tab, idx) => idx === secIdx || tab.id !== nextTab.id)
                .map((tab) => (tab.id === draftTabId ? nextTab : tab));
              return {
                spacesByKey: {
                  ...state.spacesByKey,
                  [key]: {
                    ...layout,
                    secondary: {
                      tabs: replaced,
                      activeTabId:
                        layout.secondary.activeTabId === draftTabId
                          ? nextTab.id
                          : layout.secondary.activeTabId,
                    },
                  },
                },
                spacesV3ByKey: {
                  ...state.spacesV3ByKey,
                  [key]: promoteInV3(
                    ensureBotSpaceV3(state.spacesV3ByKey, key),
                  ),
                },
              };
            }
          }
          return null;
        });
        return promoted;
      },

      openToolTab: (botId, input, pane) => {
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
          const { key, layout } = ensureBotSpace(state.spacesByKey, botId);
          const prevSpaceV3 = ensureBotSpaceV3(state.spacesV3ByKey, key);
          const { sessionKey: targetSessionKey, mainTab } =
            resolveActiveSessionKeyForSpace(
              state,
              botId,
              layout,
              prevSpaceV3,
              input.sessionId ?? input.forkTab?.sourceSessionId ?? null,
            );
          const withV3 = (
            patch: Partial<WorkbenchState>,
            tabForV3: SpaceTab,
          ): Partial<WorkbenchState> => ({
            ...patch,
            spacesV3ByKey: {
              ...state.spacesV3ByKey,
              [key]: upsertToolTabInSpaceV3(
                prevSpaceV3,
                targetSessionKey,
                tabForV3,
                mainTab,
              ),
            },
          });
          const nextActiveSpaceKey = preserveSpace ? state.activeSpaceKey : key;
          const nextLastBotSpaceKey = preserveSpace
            ? state.lastBotSpaceKey
            : key;

          // 跨分屏同实体去重：优先在当前会话全部活跃分屏格中按业务实体键（及可选 reuseOrigin）查重
          const sessionV3Layout =
            prevSpaceV3.layoutsBySessionId[targetSessionKey];
          const matchedInSessionV3 = sessionV3Layout
            ? findMatchingEntityTabInLayout(
                prevSpaceV3,
                sessionV3Layout,
                resolvedTab,
                { reuseOrigin: input.reuseOrigin },
              )
            : null;
          if (matchedInSessionV3) {
            resolvedTab = mergeExistingTab(matchedInSessionV3);
            const matchedId = resolvedTab.id;
            const inPrimary = layout.primary.tabs.some(
              (tab) => tab.id === matchedId,
            );
            const inSecondary =
              layout.secondary?.tabs.some((tab) => tab.id === matchedId) ??
              false;
            let nextCompat = layout;
            if (inPrimary) {
              const filteredSec = layout.secondary
                ? layout.secondary.tabs.filter((tab) => tab.id !== matchedId)
                : null;
              nextCompat = {
                ...layout,
                primary: {
                  tabs: layout.primary.tabs.map((tab) =>
                    tab.id === matchedId ? resolvedTab : tab,
                  ),
                  activeTabId: shouldFocus
                    ? matchedId
                    : layout.primary.activeTabId,
                },
                secondary:
                  filteredSec && filteredSec.length > 0 && layout.secondary
                    ? {
                        tabs: filteredSec,
                        activeTabId: filteredSec.some(
                          (tab) => tab.id === layout.secondary?.activeTabId,
                        )
                          ? layout.secondary.activeTabId
                          : (filteredSec[0]?.id ?? ''),
                      }
                    : null,
                focusedPane: shouldFocus ? 'primary' : layout.focusedPane,
              };
            } else if (inSecondary && layout.secondary) {
              nextCompat = {
                ...layout,
                secondary: {
                  tabs: layout.secondary.tabs.map((tab) =>
                    tab.id === matchedId ? resolvedTab : tab,
                  ),
                  activeTabId: shouldFocus
                    ? matchedId
                    : layout.secondary.activeTabId,
                },
                focusedPane: shouldFocus ? 'secondary' : layout.focusedPane,
              };
            }
            return withV3(
              {
                activeSpaceKey: nextActiveSpaceKey,
                lastBotSpaceKey: nextLastBotSpaceKey,
                spacesByKey: {
                  ...state.spacesByKey,
                  [key]: nextCompat,
                },
              },
              resolvedTab,
            );
          }

          // 同源复用（browser --reuse-origin，覆盖主副两栏）
          const targetOrigin =
            input.kind === 'browser' && input.reuseOrigin
              ? extractUrlOrigin(input.url)
              : null;
          if (targetOrigin) {
            const existingOriginPrimary = layout.primary.tabs.find(
              (tab) =>
                tab.kind === 'browser' &&
                extractUrlOrigin(tab.url) === targetOrigin,
            );
            const existingOriginSecondary = layout.secondary?.tabs.find(
              (tab) =>
                tab.kind === 'browser' &&
                extractUrlOrigin(tab.url) === targetOrigin,
            );
            const existingOrigin =
              existingOriginSecondary ?? existingOriginPrimary;
            if (existingOrigin) {
              resolvedTab = mergeExistingTab(existingOrigin);
              if (existingOriginSecondary && layout.secondary) {
                return withV3(
                  {
                    activeSpaceKey: nextActiveSpaceKey,
                    lastBotSpaceKey: nextLastBotSpaceKey,
                    spacesByKey: {
                      ...state.spacesByKey,
                      [key]: {
                        ...layout,
                        secondary: {
                          tabs: layout.secondary.tabs.map((tab) =>
                            tab.id === existingOriginSecondary.id
                              ? resolvedTab
                              : tab,
                          ),
                          activeTabId: shouldFocus
                            ? resolvedTab.id
                            : layout.secondary.activeTabId,
                        },
                        focusedPane: shouldFocus
                          ? 'secondary'
                          : layout.focusedPane,
                      },
                    },
                  },
                  resolvedTab,
                );
              }
              return withV3(
                {
                  activeSpaceKey: nextActiveSpaceKey,
                  lastBotSpaceKey: nextLastBotSpaceKey,
                  spacesByKey: {
                    ...state.spacesByKey,
                    [key]: {
                      ...layout,
                      primary: {
                        tabs: layout.primary.tabs.map((tab) =>
                          tab.id === existingOrigin.id ? resolvedTab : tab,
                        ),
                        activeTabId: shouldFocus
                          ? resolvedTab.id
                          : layout.primary.activeTabId,
                      },
                      focusedPane: shouldFocus ? 'primary' : layout.focusedPane,
                    },
                  },
                },
                resolvedTab,
              );
            }
          }

          // 若同 ID 或同实体已存在于左栏或右栏，直接聚焦复用（绝不跨栏重复挂载）
          const matchPrimary = layout.primary.tabs.find(
            (tab) =>
              tab.id === computedId ||
              tabsRepresentSameEntity(tab, resolvedTab),
          );
          if (matchPrimary && pane !== 'secondary') {
            resolvedTab = mergeExistingTab(matchPrimary);
            return withV3(
              {
                activeSpaceKey: nextActiveSpaceKey,
                lastBotSpaceKey: nextLastBotSpaceKey,
                spacesByKey: {
                  ...state.spacesByKey,
                  [key]: {
                    ...layout,
                    primary: {
                      tabs: layout.primary.tabs.map((tab) =>
                        tab.id === matchPrimary.id ? resolvedTab : tab,
                      ),
                      activeTabId: shouldFocus
                        ? resolvedTab.id
                        : layout.primary.activeTabId,
                    },
                    focusedPane: shouldFocus ? 'primary' : layout.focusedPane,
                  },
                },
              },
              resolvedTab,
            );
          }
          const matchSecondary = layout.secondary?.tabs.find(
            (tab) =>
              tab.id === computedId ||
              tabsRepresentSameEntity(tab, resolvedTab),
          );
          if (matchSecondary && layout.secondary && pane !== 'primary') {
            resolvedTab = mergeExistingTab(matchSecondary);
            return withV3(
              {
                activeSpaceKey: nextActiveSpaceKey,
                lastBotSpaceKey: nextLastBotSpaceKey,
                spacesByKey: {
                  ...state.spacesByKey,
                  [key]: {
                    ...layout,
                    secondary: {
                      tabs: layout.secondary.tabs.map((tab) =>
                        tab.id === matchSecondary.id ? resolvedTab : tab,
                      ),
                      activeTabId: shouldFocus
                        ? resolvedTab.id
                        : layout.secondary.activeTabId,
                    },
                    focusedPane: shouldFocus ? 'secondary' : layout.focusedPane,
                  },
                },
              },
              resolvedTab,
            );
          }

          const targetPane: SpacePaneKey =
            pane ??
            (layout.secondary && layout.focusedPane === 'secondary'
              ? 'secondary'
              : 'primary');

          if (targetPane === 'secondary') {
            // 若原在左栏则增量合并元数据并顺滑移至右栏
            if (matchPrimary) {
              resolvedTab = mergeExistingTab(matchPrimary);
            }
            const removedId = resolvedTab.id;
            const filteredPrimary = layout.primary.tabs.filter(
              (tab) => tab.id !== removedId && tab.id !== computedId,
            );
            const nextPrimary = normalizeBotPrimaryPane(botId, {
              tabs: filteredPrimary,
              activeTabId:
                layout.primary.activeTabId === removedId ||
                layout.primary.activeTabId === computedId
                  ? homeTabId(botId)
                  : layout.primary.activeTabId,
            });
            const prevSecTabs = (layout.secondary?.tabs ?? []).filter(
              (tab) => tab.id !== removedId && tab.id !== computedId,
            );
            const nextSecActiveId =
              shouldFocus || !layout.secondary
                ? resolvedTab.id
                : layout.secondary.activeTabId;
            const nextSecTabs = enforcePaneCap(
              [...prevSecTabs, resolvedTab],
              nextSecActiveId,
            );
            return withV3(
              {
                activeSpaceKey: nextActiveSpaceKey,
                lastBotSpaceKey: nextLastBotSpaceKey,
                spacesByKey: {
                  ...state.spacesByKey,
                  [key]: {
                    ...layout,
                    primary: nextPrimary,
                    secondary: {
                      tabs: nextSecTabs,
                      activeTabId: nextSecActiveId,
                    },
                    focusedPane: shouldFocus ? 'secondary' : layout.focusedPane,
                  },
                },
              },
              resolvedTab,
            );
          }

          if (matchSecondary) {
            resolvedTab = mergeExistingTab(matchSecondary);
          }
          const nextSecondaryAfterMove = layout.secondary
            ? (() => {
                const remaining = layout.secondary.tabs.filter(
                  (tab) => tab.id !== resolvedTab.id && tab.id !== computedId,
                );
                if (remaining.length === 0) return null;
                return {
                  tabs: remaining,
                  activeTabId: remaining.some(
                    (tab) => tab.id === layout.secondary?.activeTabId,
                  )
                    ? layout.secondary.activeTabId
                    : (remaining[0]?.id ?? ''),
                };
              })()
            : null;
          const nextPrimaryActiveId = shouldFocus
            ? resolvedTab.id
            : layout.primary.activeTabId;
          const nextPrimary = normalizeBotPrimaryPane(botId, {
            tabs: [
              ...layout.primary.tabs.filter(
                (tab) => tab.id !== resolvedTab.id && tab.id !== computedId,
              ),
              resolvedTab,
            ],
            activeTabId: nextPrimaryActiveId,
          });
          return withV3(
            {
              activeSpaceKey: nextActiveSpaceKey,
              lastBotSpaceKey: nextLastBotSpaceKey,
              spacesByKey: {
                ...state.spacesByKey,
                [key]: {
                  ...layout,
                  primary: nextPrimary,
                  secondary: nextSecondaryAfterMove,
                  focusedPane: shouldFocus ? 'primary' : layout.focusedPane,
                },
              },
            },
            resolvedTab,
          );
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
        const targetPane: SpacePaneKey = options?.pane ?? 'secondary';
        let resolvedTab: SpaceTab = {
          id: targetId,
          kind: 'context',
          title,
          botId,
          ...(cleanSessionId ? { sessionId: cleanSessionId } : {}),
        };

        commitSpaces((state) => {
          const { key, layout } = ensureBotSpace(state.spacesByKey, botId);

          // 单 Bot Space 至多保留 1 个「提示词与上下文」Tab：
          // 无论从 context:bot:<id> 升级至 context:session:<sid> 还是在会话间切换，均原地复用/替换，杜绝孤儿同名双 Tab。
          const filteredPrimary = layout.primary.tabs.filter(
            (tab) => tab.kind !== 'context',
          );
          const existingPrimaryContext = layout.primary.tabs.find(
            (tab) => tab.kind === 'context',
          );
          const existingSecondaryTabs = layout.secondary?.tabs ?? [];
          const existingSecondaryIdx = existingSecondaryTabs.findIndex(
            (tab) => tab.kind === 'context',
          );
          const existingContext =
            existingSecondaryIdx >= 0
              ? existingSecondaryTabs[existingSecondaryIdx]
              : existingPrimaryContext;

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

          const prevSpaceV3 = ensureBotSpaceV3(state.spacesV3ByKey, key);
          const { sessionKey: ctxSessionKey, mainTab } =
            resolveActiveSessionKeyForSpace(
              state,
              botId,
              layout,
              prevSpaceV3,
              cleanSessionId ?? null,
            );
          let cleanedSpaceV3 = prevSpaceV3;
          for (const existingTab of Object.values(prevSpaceV3.tabsById)) {
            if (existingTab.kind === 'context' && existingTab.id !== targetId) {
              cleanedSpaceV3 = removeTabFromSpaceV3(
                cleanedSpaceV3,
                existingTab.id,
              );
            }
          }
          const nextSpaceV3 = upsertToolTabInSpaceV3(
            cleanedSpaceV3,
            ctxSessionKey,
            resolvedTab,
            mainTab,
          );

          if (targetPane === 'secondary') {
            const nextPrimary = normalizeBotPrimaryPane(botId, {
              tabs: filteredPrimary,
              activeTabId:
                existingPrimaryContext &&
                layout.primary.activeTabId === existingPrimaryContext.id
                  ? homeTabId(botId)
                  : layout.primary.activeTabId,
            });
            const secWithoutOtherContext = existingSecondaryTabs.filter(
              (tab) => tab.kind !== 'context',
            );
            const nextSecTabs =
              existingSecondaryIdx >= 0
                ? enforcePaneCap(
                    [
                      ...secWithoutOtherContext.slice(0, existingSecondaryIdx),
                      resolvedTab,
                      ...secWithoutOtherContext.slice(existingSecondaryIdx),
                    ],
                    targetId,
                  )
                : enforcePaneCap(
                    [...secWithoutOtherContext, resolvedTab],
                    targetId,
                  );
            return {
              activeSpaceKey: key,
              lastBotSpaceKey: key,
              spacesByKey: {
                ...state.spacesByKey,
                [key]: {
                  ...layout,
                  primary: nextPrimary,
                  secondary: {
                    tabs: nextSecTabs,
                    activeTabId: targetId,
                  },
                  focusedPane: 'secondary',
                },
              },
              spacesV3ByKey: {
                ...state.spacesV3ByKey,
                [key]: nextSpaceV3,
              },
            };
          }

          const secWithoutContext = existingSecondaryTabs.filter(
            (tab) => tab.kind !== 'context',
          );
          const nextSecondary =
            secWithoutContext.length > 0 && layout.secondary
              ? {
                  tabs: secWithoutContext,
                  activeTabId: secWithoutContext.some(
                    (tab) => tab.id === layout.secondary?.activeTabId,
                  )
                    ? layout.secondary.activeTabId
                    : (secWithoutContext[0]?.id ?? ''),
                }
              : null;
          const nextPrimary = normalizeBotPrimaryPane(botId, {
            tabs: [...filteredPrimary, resolvedTab],
            activeTabId: targetId,
          });
          return {
            activeSpaceKey: key,
            lastBotSpaceKey: key,
            spacesByKey: {
              ...state.spacesByKey,
              [key]: {
                ...layout,
                primary: nextPrimary,
                secondary: nextSecondary,
                focusedPane: 'primary',
              },
            },
            spacesV3ByKey: {
              ...state.spacesV3ByKey,
              [key]: nextSpaceV3,
            },
          };
        });
        return resolvedTab;
      },

      selectSpaceTab: (spaceKey, pane, tabId) => {
        commitSpaces((state) => {
          const layout = state.spacesByKey[spaceKey];
          if (!layout) return null;
          const prevSpaceV3 = state.spacesV3ByKey[spaceKey];
          const buildV3SelectPatch = (): Partial<WorkbenchState> => {
            if (!prevSpaceV3) return {};
            const targetTab =
              layout.primary.tabs.find((t) => t.id === tabId) ??
              layout.secondary?.tabs.find((t) => t.id === tabId);
            if (targetTab?.kind === 'home' && isBotSpaceKey(spaceKey)) {
              const botId = spaceKey.slice(4);
              const nextActive =
                state.homeSessionIdByBotId[botId] ?? homeTabId(botId);
              return {
                spacesV3ByKey: {
                  ...state.spacesV3ByKey,
                  [spaceKey]: { ...prevSpaceV3, activeSessionId: nextActive },
                },
              };
            }
            if (targetTab?.kind === 'session' && targetTab.sessionId) {
              return {
                spacesV3ByKey: {
                  ...state.spacesV3ByKey,
                  [spaceKey]: {
                    ...prevSpaceV3,
                    activeSessionId: targetTab.sessionId,
                  },
                },
              };
            }
            if (targetTab?.kind === 'draft') {
              return {
                spacesV3ByKey: {
                  ...state.spacesV3ByKey,
                  [spaceKey]: {
                    ...prevSpaceV3,
                    activeSessionId: targetTab.id,
                  },
                },
              };
            }
            const nextLayouts = { ...prevSpaceV3.layoutsBySessionId };
            const nextFocused = { ...prevSpaceV3.focusedGroupIdBySessionId };
            let nextActiveSession = prevSpaceV3.activeSessionId;
            let mutated = false;
            for (const [sidKey, node] of Object.entries(nextLayouts)) {
              const group = findGroupByTab(node, tabId);
              if (!group) continue;
              const updated = setActiveTabInGroup(node, group.id, tabId);
              if (updated !== node) {
                nextLayouts[sidKey] = updated;
                mutated = true;
              }
              if (nextFocused[sidKey] !== group.id) {
                nextFocused[sidKey] = group.id;
                mutated = true;
              }
              if (!nextActiveSession) {
                nextActiveSession = sidKey;
                mutated = true;
              }
            }
            if (!mutated) return {};
            return {
              spacesV3ByKey: {
                ...state.spacesV3ByKey,
                [spaceKey]: {
                  ...prevSpaceV3,
                  activeSessionId: nextActiveSession,
                  layoutsBySessionId: nextLayouts,
                  focusedGroupIdBySessionId: nextFocused,
                },
              },
            };
          };

          if (pane === 'secondary') {
            if (!layout.secondary) return null;
            if (!layout.secondary.tabs.some((tab) => tab.id === tabId)) {
              return null;
            }
            if (
              layout.secondary.activeTabId === tabId &&
              layout.focusedPane === 'secondary' &&
              state.activeSpaceKey === spaceKey
            ) {
              return null;
            }
            return {
              ...buildV3SelectPatch(),
              activeSpaceKey: spaceKey,
              ...(isBotSpaceKey(spaceKey) ? { lastBotSpaceKey: spaceKey } : {}),
              spacesByKey: {
                ...state.spacesByKey,
                [spaceKey]: {
                  ...layout,
                  secondary: { ...layout.secondary, activeTabId: tabId },
                  focusedPane: 'secondary',
                },
              },
            };
          }
          if (!layout.primary.tabs.some((tab) => tab.id === tabId)) {
            return null;
          }
          if (
            layout.primary.activeTabId === tabId &&
            layout.focusedPane === 'primary' &&
            state.activeSpaceKey === spaceKey
          ) {
            return null;
          }
          return {
            ...buildV3SelectPatch(),
            activeSpaceKey: spaceKey,
            ...(isBotSpaceKey(spaceKey) ? { lastBotSpaceKey: spaceKey } : {}),
            spacesByKey: {
              ...state.spacesByKey,
              [spaceKey]: {
                ...layout,
                primary: { ...layout.primary, activeTabId: tabId },
                focusedPane: 'primary',
              },
            },
          };
        });
      },

      setFocusedPane: (spaceKey, pane) => {
        commitSpaces((state) => {
          const layout = state.spacesByKey[spaceKey];
          if (!layout) return null;
          if (pane === 'secondary' && !layout.secondary) return null;
          if (layout.focusedPane === pane) return null;
          return {
            spacesByKey: {
              ...state.spacesByKey,
              [spaceKey]: { ...layout, focusedPane: pane },
            },
          };
        });
      },

      closeSpaceTab: (spaceKey, pane, tabId) => {
        let closedTab: SpaceTab | null = null;
        const disposedTabs: SpaceTab[] = [];
        commitSpaces((state) => {
          const layout = state.spacesByKey[spaceKey];
          const prevSpaceV3 = state.spacesV3ByKey[spaceKey];
          const prevV3Tab = prevSpaceV3?.tabsById[tabId] ?? null;
          const nextSpaceV3 = prevSpaceV3
            ? removeTabFromSpaceV3(prevSpaceV3, tabId)
            : undefined;
          const v3Removed = Boolean(
            prevV3Tab && nextSpaceV3 && !(tabId in nextSpaceV3.tabsById),
          );
          const v3Patch =
            nextSpaceV3 && nextSpaceV3 !== prevSpaceV3
              ? {
                  spacesV3ByKey: {
                    ...state.spacesV3ByKey,
                    [spaceKey]: nextSpaceV3,
                  },
                }
              : {};
          if (!layout) {
            if (v3Removed && prevV3Tab) {
              closedTab = prevV3Tab;
              disposedTabs.push(prevV3Tab);
            }
            return nextSpaceV3 && nextSpaceV3 !== prevSpaceV3 ? v3Patch : null;
          }

          if (pane === 'secondary') {
            if (!layout.secondary) {
              if (v3Removed && prevV3Tab) {
                closedTab = prevV3Tab;
                disposedTabs.push(prevV3Tab);
              }
              return nextSpaceV3 && nextSpaceV3 !== prevSpaceV3
                ? v3Patch
                : null;
            }
            const idx = layout.secondary.tabs.findIndex(
              (tab) => tab.id === tabId,
            );
            if (idx < 0) {
              if (v3Removed && prevV3Tab) {
                closedTab = prevV3Tab;
                disposedTabs.push(prevV3Tab);
              }
              return nextSpaceV3 && nextSpaceV3 !== prevSpaceV3
                ? v3Patch
                : null;
            }
            const target = layout.secondary.tabs[idx];
            if (!target || target.pinned) return null;
            closedTab = target;
            if (
              !layout.primary.tabs.some((tab) => tab.id === tabId) &&
              !(nextSpaceV3 && tabId in nextSpaceV3.tabsById)
            ) {
              disposedTabs.push(target);
            }
            const nextTabs = layout.secondary.tabs.filter(
              (tab) => tab.id !== tabId,
            );
            // 关闭右栏最后 1 个标签：自动收起恢复全宽单栏
            if (nextTabs.length === 0) {
              return {
                ...v3Patch,
                spacesByKey: {
                  ...state.spacesByKey,
                  [spaceKey]: {
                    ...layout,
                    secondary: null,
                    focusedPane: 'primary',
                  },
                },
              };
            }
            const nextActive =
              layout.secondary.activeTabId === tabId
                ? ((target.returnTabId &&
                  nextTabs.some((tab) => tab.id === target.returnTabId)
                    ? target.returnTabId
                    : undefined) ??
                  nextTabs[idx]?.id ??
                  nextTabs[idx - 1]?.id ??
                  nextTabs[0]?.id ??
                  '')
                : layout.secondary.activeTabId;
            return {
              ...v3Patch,
              spacesByKey: {
                ...state.spacesByKey,
                [spaceKey]: {
                  ...layout,
                  secondary: { tabs: nextTabs, activeTabId: nextActive },
                },
              },
            };
          }

          const idx = layout.primary.tabs.findIndex((tab) => tab.id === tabId);
          if (idx < 0) {
            if (v3Removed && prevV3Tab) {
              closedTab = prevV3Tab;
              disposedTabs.push(prevV3Tab);
            }
            return nextSpaceV3 && nextSpaceV3 !== prevSpaceV3 ? v3Patch : null;
          }
          const target = layout.primary.tabs[idx];
          // 铁律：固定 Home 标签不可关闭
          if (!target || target.pinned || target.kind === 'home') {
            return null;
          }
          closedTab = target;
          if (
            !(
              layout.secondary?.tabs.some((tab) => tab.id === tabId) ?? false
            ) &&
            !(nextSpaceV3 && tabId in nextSpaceV3.tabsById)
          ) {
            disposedTabs.push(target);
          }
          const nextTabs = layout.primary.tabs.filter(
            (tab) => tab.id !== tabId,
          );
          const nextActive =
            layout.primary.activeTabId === tabId
              ? ((target.returnTabId &&
                nextTabs.some((tab) => tab.id === target.returnTabId)
                  ? target.returnTabId
                  : undefined) ??
                nextTabs[idx]?.id ??
                nextTabs[idx - 1]?.id ??
                nextTabs[0]?.id ??
                '')
              : layout.primary.activeTabId;
          return {
            ...v3Patch,
            spacesByKey: {
              ...state.spacesByKey,
              [spaceKey]: {
                ...layout,
                primary: { tabs: nextTabs, activeTabId: nextActive },
              },
            },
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
          const layout = state.spacesByKey[spaceKey];
          const prevSpaceV3 = state.spacesV3ByKey[spaceKey];
          let nextSpaceV3 = prevSpaceV3;
          let closedInV3 = 0;
          if (prevSpaceV3) {
            let updatedV3 = prevSpaceV3;
            for (const tab of Object.values(prevSpaceV3.tabsById)) {
              if (!tab.pinned && tab.leaseId === targetLease) {
                removedById.set(tab.id, tab);
                updatedV3 = removeTabFromSpaceV3(updatedV3, tab.id);
                closedInV3 += 1;
              }
            }
            nextSpaceV3 = updatedV3;
          }
          if (!layout) {
            closedCount = closedInV3;
            return closedInV3 > 0 && nextSpaceV3
              ? {
                  spacesV3ByKey: {
                    ...state.spacesV3ByKey,
                    [spaceKey]: nextSpaceV3,
                  },
                }
              : null;
          }
          const nextPrimaryTabs = layout.primary.tabs.filter((tab) => {
            if (!tab.pinned && tab.leaseId === targetLease) {
              removedById.set(tab.id, tab);
              closedCount += 1;
              return false;
            }
            return true;
          });
          const nextSecondaryTabs = layout.secondary
            ? layout.secondary.tabs.filter((tab) => {
                if (tab.leaseId === targetLease) {
                  removedById.set(tab.id, tab);
                  closedCount += 1;
                  return false;
                }
                return true;
              })
            : null;
          if (closedCount === 0 && closedInV3 === 0) return null;
          closedCount = Math.max(closedCount, closedInV3);

          const nextPrimaryActive = nextPrimaryTabs.some(
            (t) => t.id === layout.primary.activeTabId,
          )
            ? layout.primary.activeTabId
            : (nextPrimaryTabs[0]?.id ?? layout.primary.activeTabId);

          const firstSecId = nextSecondaryTabs?.[0]?.id ?? '';
          const nextSecondary: SpacePaneState | null =
            nextSecondaryTabs && nextSecondaryTabs.length > 0
              ? {
                  tabs: nextSecondaryTabs,
                  activeTabId: nextSecondaryTabs.some(
                    (t) => t.id === layout.secondary?.activeTabId,
                  )
                    ? (layout.secondary?.activeTabId ?? firstSecId)
                    : firstSecId,
                }
              : null;

          return {
            spacesByKey: {
              ...state.spacesByKey,
              [spaceKey]: {
                ...layout,
                primary: {
                  tabs: nextPrimaryTabs,
                  activeTabId: nextPrimaryActive,
                },
                secondary: nextSecondary,
                focusedPane: nextSecondary ? layout.focusedPane : 'primary',
              },
            },
            ...(nextSpaceV3 && nextSpaceV3 !== prevSpaceV3
              ? {
                  spacesV3ByKey: {
                    ...state.spacesV3ByKey,
                    [spaceKey]: nextSpaceV3,
                  },
                }
              : {}),
          };
        });
        if (removedById.size > 0) {
          notifyWorkbenchTabDisposers([...removedById.values()], 'lease');
        }
        return closedCount;
      },

      setStageReadyNotice: (notice) => {
        set({ stageReadyNotice: notice });
      },

      dismissStageReadyNotice: (id) => {
        set((state) => {
          if (!state.stageReadyNotice) return state;
          if (id && state.stageReadyNotice.id !== id) return state;
          return { stageReadyNotice: null };
        });
      },

      jumpToStageReadyNotice: () => {
        const notice = get().stageReadyNotice;
        if (!notice) return null;
        commitSpaces((state) => {
          const layout = state.spacesByKey[notice.spaceKey];
          if (!layout) {
            return {
              activeSpaceKey: notice.spaceKey,
              lastBotSpaceKey: notice.spaceKey,
            };
          }
          if (
            notice.pane === 'secondary' &&
            layout.secondary?.tabs.some((t) => t.id === notice.tabId)
          ) {
            return {
              activeSpaceKey: notice.spaceKey,
              lastBotSpaceKey: notice.spaceKey,
              spacesByKey: {
                ...state.spacesByKey,
                [notice.spaceKey]: {
                  ...layout,
                  secondary: {
                    ...layout.secondary,
                    activeTabId: notice.tabId,
                  },
                  focusedPane: 'secondary',
                },
              },
            };
          }
          return {
            activeSpaceKey: notice.spaceKey,
            lastBotSpaceKey: notice.spaceKey,
            spacesByKey: {
              ...state.spacesByKey,
              [notice.spaceKey]: {
                ...layout,
                primary: layout.primary.tabs.some((t) => t.id === notice.tabId)
                  ? { ...layout.primary, activeTabId: notice.tabId }
                  : layout.primary,
                focusedPane: 'primary',
              },
            },
          };
        });
        set({ stageReadyNotice: null });
        return notice;
      },

      reorderSpaceTab: (spaceKey, pane, fromIndex, toIndex) => {
        commitSpaces((state) => {
          const layout = state.spacesByKey[spaceKey];
          if (!layout) return null;

          if (pane === 'secondary') {
            if (!layout.secondary) return null;
            const nextTabs = moveItem(
              layout.secondary.tabs,
              fromIndex,
              toIndex,
            );
            return {
              spacesByKey: {
                ...state.spacesByKey,
                [spaceKey]: {
                  ...layout,
                  secondary: { ...layout.secondary, tabs: nextTabs },
                },
              },
            };
          }

          // 主分屏 index 0 为固定 Home，严禁拖走或插到 Home 左侧
          const hasPinnedZero = Boolean(layout.primary.tabs[0]?.pinned);
          if (hasPinnedZero && (fromIndex === 0 || toIndex === 0)) {
            return null;
          }
          const nextTabs = moveItem(layout.primary.tabs, fromIndex, toIndex);
          return {
            spacesByKey: {
              ...state.spacesByKey,
              [spaceKey]: {
                ...layout,
                primary: { ...layout.primary, tabs: nextTabs },
              },
            },
          };
        });
      },

      moveTabAcrossPanes: (spaceKey, fromPane, tabId, toPane, insertIndex) => {
        if (!isBotSpaceKey(spaceKey)) return;
        commitSpaces((state) => {
          const layout = state.spacesByKey[spaceKey];
          if (!layout) return null;
          const sourcePane =
            fromPane === 'secondary' ? layout.secondary : layout.primary;
          if (!sourcePane) return null;
          const sourceIdx = sourcePane.tabs.findIndex(
            (tab) => tab.id === tabId,
          );
          if (sourceIdx < 0) return null;
          const moving = sourcePane.tabs[sourceIdx];
          if (!moving || moving.pinned || moving.kind === 'home') return null;

          if (fromPane === toPane) {
            const clampedTo =
              insertIndex ?? Math.max(0, sourcePane.tabs.length - 1);
            const hasPinnedZero =
              fromPane === 'primary' && Boolean(sourcePane.tabs[0]?.pinned);
            const safeTo = hasPinnedZero ? Math.max(1, clampedTo) : clampedTo;
            const reordered = moveItem(sourcePane.tabs, sourceIdx, safeTo);
            if (fromPane === 'primary') {
              return {
                spacesByKey: {
                  ...state.spacesByKey,
                  [spaceKey]: {
                    ...layout,
                    primary: { ...layout.primary, tabs: reordered },
                  },
                },
              };
            }
            return {
              spacesByKey: {
                ...state.spacesByKey,
                [spaceKey]: {
                  ...layout,
                  secondary: { ...sourcePane, tabs: reordered },
                },
              },
            };
          }

          // 跨分屏拖移：从源分屏移除并插入目标分屏
          const remainingSource = sourcePane.tabs.filter(
            (tab) => tab.id !== tabId,
          );
          const nextSourceActive =
            sourcePane.activeTabId === tabId
              ? (remainingSource[sourceIdx]?.id ??
                remainingSource[sourceIdx - 1]?.id ??
                remainingSource[0]?.id ??
                '')
              : sourcePane.activeTabId;

          if (toPane === 'secondary') {
            const prevSec = layout.secondary?.tabs ?? [];
            const nextSecTabs = [...prevSec];
            const pos =
              insertIndex !== undefined
                ? Math.max(0, Math.min(nextSecTabs.length, insertIndex))
                : nextSecTabs.length;
            nextSecTabs.splice(pos, 0, { ...moving, pinned: undefined });
            const cappedSec = enforcePaneCap(nextSecTabs, moving.id);
            return {
              spacesByKey: {
                ...state.spacesByKey,
                [spaceKey]: {
                  ...layout,
                  primary: {
                    tabs: remainingSource,
                    activeTabId: nextSourceActive,
                  },
                  secondary: { tabs: cappedSec, activeTabId: moving.id },
                  focusedPane: 'secondary',
                },
              },
            };
          }

          // secondary -> primary（绝不插到 index 0 的 Home 之前）
          const nextPrimaryTabs = [...layout.primary.tabs];
          const minIdx = nextPrimaryTabs[0]?.pinned ? 1 : 0;
          const pos =
            insertIndex !== undefined
              ? Math.max(minIdx, Math.min(nextPrimaryTabs.length, insertIndex))
              : nextPrimaryTabs.length;
          nextPrimaryTabs.splice(pos, 0, { ...moving, pinned: undefined });
          const cappedPrimary = enforcePaneCap(nextPrimaryTabs, moving.id);
          const nextSecondary: SpacePaneState | null =
            remainingSource.length === 0
              ? null
              : { tabs: remainingSource, activeTabId: nextSourceActive };

          return {
            spacesByKey: {
              ...state.spacesByKey,
              [spaceKey]: {
                ...layout,
                primary: { tabs: cappedPrimary, activeTabId: moving.id },
                secondary: nextSecondary,
                focusedPane: 'primary',
              },
            },
          };
        });
      },

      toggleSplit: (spaceKey) => {
        if (!isBotSpaceKey(spaceKey)) return;
        const botId = spaceKey.slice(4);
        commitSpaces((state) => {
          const layout = state.spacesByKey[spaceKey];
          if (!layout) return null;
          const prevSpaceV3 = ensureBotSpaceV3(state.spacesV3ByKey, spaceKey);
          const { sessionKey, mainTab } = resolveActiveSessionKeyForSpace(
            state,
            botId,
            layout,
            prevSpaceV3,
          );
          const mainTabId = protectedMainTabIdForSessionKey(sessionKey);
          const currentV3Layout =
            prevSpaceV3.layoutsBySessionId[sessionKey] ??
            createSinglePaneLayout(mainTabId);

          // 已分屏 -> 收起：折叠回单格（无损保留所有已开工具标签在主格内，不杀死 PTY）
          if (layout.secondary || countPanes(currentV3Layout) > 1) {
            const seen = new Set(layout.primary.tabs.map((tab) => tab.id));
            const merged = layout.secondary
              ? [
                  ...layout.primary.tabs,
                  ...layout.secondary.tabs.filter((tab) => !seen.has(tab.id)),
                ]
              : layout.primary.tabs;
            const activeTabId =
              layout.secondary && layout.focusedPane === 'secondary'
                ? layout.secondary.activeTabId
                : layout.primary.activeTabId;
            const nextPrimary = normalizeBotPrimaryPane(botId, {
              tabs: merged,
              activeTabId,
            });
            const collapsedLayout = compactLayoutToMaxPanes(
              currentV3Layout,
              mainTabId,
              1,
            );
            const collapsedGroupId =
              listGroups(collapsedLayout)[0]?.id ?? 'g-1';
            const collapsedV3: BotSpaceV3 = pruneUnreferencedSpaceV3Tabs({
              ...prevSpaceV3,
              layoutsBySessionId: {
                ...prevSpaceV3.layoutsBySessionId,
                [sessionKey]: collapsedLayout,
              },
              focusedGroupIdBySessionId: {
                ...prevSpaceV3.focusedGroupIdBySessionId,
                [sessionKey]: collapsedGroupId,
              },
            });
            return {
              spacesByKey: {
                ...state.spacesByKey,
                [spaceKey]: {
                  ...layout,
                  primary: nextPrimary,
                  secondary: null,
                  focusedPane: 'primary',
                },
              },
              spacesV3ByKey: {
                ...state.spacesV3ByKey,
                [spaceKey]: collapsedV3,
              },
            };
          }

          // 单栏 -> 分屏：优先把当前激活的非 Home 标签挪入右栏，否则新建快捷终端
          const primaryTabs = layout.primary.tabs;
          const activeTab = primaryTabs.find(
            (tab) => tab.id === layout.primary.activeTabId,
          );
          const candidate =
            activeTab && !activeTab.pinned && activeTab.id !== mainTabId
              ? activeTab
              : [...primaryTabs]
                  .reverse()
                  .find((tab) => !tab.pinned && tab.id !== mainTabId);

          if (candidate) {
            const idx = primaryTabs.findIndex((tab) => tab.id === candidate.id);
            const nextPrimaryTabs = primaryTabs.filter(
              (tab) => tab.id !== candidate.id,
            );
            const nextPrimaryActive =
              layout.primary.activeTabId === candidate.id
                ? (nextPrimaryTabs[idx - 1]?.id ??
                  nextPrimaryTabs[0]?.id ??
                  homeTabId(botId))
                : layout.primary.activeTabId;
            return {
              spacesByKey: {
                ...state.spacesByKey,
                [spaceKey]: {
                  ...layout,
                  primary: {
                    tabs: nextPrimaryTabs,
                    activeTabId: nextPrimaryActive,
                  },
                  secondary: {
                    tabs: [candidate],
                    activeTabId: candidate.id,
                  },
                  focusedPane: 'secondary',
                },
              },
              spacesV3ByKey: {
                ...state.spacesV3ByKey,
                [spaceKey]: upsertToolTabInSpaceV3(
                  prevSpaceV3,
                  sessionKey,
                  candidate,
                  mainTab,
                ),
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
              [spaceKey]: {
                ...layout,
                secondary: {
                  tabs: [quickTerminal],
                  activeTabId: quickTerminal.id,
                },
                focusedPane: 'secondary',
              },
            },
            spacesV3ByKey: {
              ...state.spacesV3ByKey,
              [spaceKey]: upsertToolTabInSpaceV3(
                prevSpaceV3,
                sessionKey,
                quickTerminal,
                mainTab,
              ),
            },
          };
        });
      },

      setSplitRatio: (spaceKey, ratio) => {
        commitSpaces((state) => {
          const layout = state.spacesByKey[spaceKey];
          if (!layout) return null;
          const clamped = clampSplitRatio(ratio);
          if (Math.abs(layout.splitRatio - clamped) < 0.0005) return null;
          return {
            spacesByKey: {
              ...state.spacesByKey,
              [spaceKey]: { ...layout, splitRatio: clamped },
            },
          };
        });
      },

      resetSplitRatio: (spaceKey) => {
        get().actions.setSplitRatio(spaceKey, SPLIT_RATIO_RESET);
      },

      updateSpaceTab: (spaceKey, tabId, patch) => {
        commitSpaces((state) => {
          const layout = state.spacesByKey[spaceKey];
          const prevSpaceV3 = state.spacesV3ByKey[spaceKey];
          const existingV3Tab = prevSpaceV3?.tabsById[tabId];
          const existing =
            layout?.primary.tabs.find((tab) => tab.id === tabId) ??
            layout?.secondary?.tabs.find((tab) => tab.id === tabId);
          if (!existing && !existingV3Tab) return null;
          const patchRecord = patch as Record<string, unknown>;
          const compatChanged = existing
            ? Object.keys(patchRecord).some(
                (k) =>
                  (existing as unknown as Record<string, unknown>)[k] !==
                  patchRecord[k],
              )
            : false;
          const v3Changed = existingV3Tab
            ? Object.keys(patchRecord).some(
                (k) =>
                  (existingV3Tab as unknown as Record<string, unknown>)[k] !==
                  patchRecord[k],
              )
            : false;
          if (!compatChanged && !v3Changed) return null;

          const out: Partial<WorkbenchState> = {};
          if (layout && compatChanged) {
            const apply = (tabs: SpaceTab[]): SpaceTab[] =>
              tabs.map((tab) =>
                tab.id === tabId ? { ...tab, ...patch } : tab,
              );
            out.spacesByKey = {
              ...state.spacesByKey,
              [spaceKey]: {
                ...layout,
                primary: {
                  ...layout.primary,
                  tabs: apply(layout.primary.tabs),
                },
                secondary: layout.secondary
                  ? { ...layout.secondary, tabs: apply(layout.secondary.tabs) }
                  : null,
              },
            };
          }
          if (prevSpaceV3 && existingV3Tab && v3Changed) {
            out.spacesV3ByKey = {
              ...state.spacesV3ByKey,
              [spaceKey]: {
                ...prevSpaceV3,
                tabsById: {
                  ...prevSpaceV3.tabsById,
                  [tabId]: { ...existingV3Tab, ...patch },
                },
              },
            };
          }
          return out;
        });
      },

      pruneDeletedEntities: ({ validBotIds, validSessionIds }) => {
        const prunedTabs: SpaceTab[] = [];
        commitSpaces((state) => {
          let mutated = false;
          const nextSpaces: Record<SpaceKey, BotSpaceLayout> = {};
          const prevTabsByKey = new Map<string, SpaceTab>();
          const collectPrev = (spaceKey: string, tabs: readonly SpaceTab[]) => {
            for (const tab of tabs) {
              prevTabsByKey.set(`${spaceKey}::${tab.id}`, tab);
            }
          };
          for (const [k, layout] of Object.entries(state.spacesByKey)) {
            collectPrev(k, layout.primary.tabs);
            if (layout.secondary) collectPrev(k, layout.secondary.tabs);
          }
          for (const [k, spaceV3] of Object.entries(state.spacesV3ByKey)) {
            collectPrev(k, Object.values(spaceV3.tabsById));
          }

          for (const [key, layout] of Object.entries(state.spacesByKey)) {
            const spaceKey = key as SpaceKey;
            if (isBotSpaceKey(spaceKey)) {
              const botId = spaceKey.slice(4);
              if (!validBotIds.has(botId)) {
                mutated = true;
                continue;
              }
              if (validSessionIds) {
                const filterSessions = (tabs: SpaceTab[]) =>
                  tabs.filter((tab) => {
                    if (tab.pinned || !tab.sessionId) return true;
                    return validSessionIds.has(tab.sessionId);
                  });
                const nextPrimaryTabs = filterSessions(layout.primary.tabs);
                const nextSecTabs = layout.secondary
                  ? filterSessions(layout.secondary.tabs)
                  : null;
                if (
                  nextPrimaryTabs.length !== layout.primary.tabs.length ||
                  (layout.secondary &&
                    nextSecTabs &&
                    nextSecTabs.length !== layout.secondary.tabs.length)
                ) {
                  mutated = true;
                  const primary = normalizeBotPrimaryPane(botId, {
                    tabs: nextPrimaryTabs,
                    activeTabId: layout.primary.activeTabId,
                  });
                  const secondary: SpacePaneState | null =
                    nextSecTabs && nextSecTabs.length > 0
                      ? {
                          tabs: nextSecTabs,
                          activeTabId: nextSecTabs.some(
                            (tab) => tab.id === layout.secondary?.activeTabId,
                          )
                            ? (layout.secondary?.activeTabId ??
                              nextSecTabs[0]?.id ??
                              '')
                            : (nextSecTabs[0]?.id ?? ''),
                        }
                      : null;
                  nextSpaces[spaceKey] = {
                    ...layout,
                    primary,
                    secondary,
                    focusedPane:
                      secondary && layout.focusedPane === 'secondary'
                        ? 'secondary'
                        : 'primary',
                  };
                  continue;
                }
              }
              nextSpaces[spaceKey] = layout;
            } else {
              mutated = true;
            }
          }

          const nextSpacesV3: Record<SpaceKey, BotSpaceV3> = {};
          let v3Mutated = false;
          for (const [k, spaceV3] of Object.entries(state.spacesV3ByKey)) {
            const sk = k as SpaceKey;
            if (!isBotSpaceKey(sk) || !validBotIds.has(sk.slice(4))) {
              v3Mutated = true;
              continue;
            }
            if (!validSessionIds) {
              nextSpacesV3[sk] = spaceV3;
              continue;
            }
            let spaceChanged = false;
            const nextLayouts: Record<string, LayoutNode> = {};
            const nextFocused: Record<string, string> = {};
            for (const [sessionKey, node] of Object.entries(
              spaceV3.layoutsBySessionId,
            )) {
              const isTransient =
                sessionKey.startsWith('home:') ||
                sessionKey.startsWith('draft:');
              if (!isTransient && !validSessionIds.has(sessionKey)) {
                spaceChanged = true;
                continue;
              }
              nextLayouts[sessionKey] = node;
              if (spaceV3.focusedGroupIdBySessionId[sessionKey]) {
                nextFocused[sessionKey] =
                  spaceV3.focusedGroupIdBySessionId[sessionKey];
              }
            }
            if (spaceChanged) {
              v3Mutated = true;
              nextSpacesV3[sk] = pruneUnreferencedSpaceV3Tabs({
                ...spaceV3,
                activeSessionId:
                  spaceV3.activeSessionId &&
                  !spaceV3.activeSessionId.startsWith('home:') &&
                  !spaceV3.activeSessionId.startsWith('draft:') &&
                  !validSessionIds.has(spaceV3.activeSessionId)
                    ? null
                    : spaceV3.activeSessionId,
                layoutsBySessionId: nextLayouts,
                focusedGroupIdBySessionId: nextFocused,
              });
            } else {
              nextSpacesV3[sk] = spaceV3;
            }
          }

          if (!mutated && !v3Mutated) return null;

          // 计算被彻底裁除的标签集合，用于回收关联 PTY 与浏览器保活态
          const survivingKeys = new Set<string>();
          for (const [k, layout] of Object.entries(nextSpaces)) {
            for (const tab of layout.primary.tabs) {
              survivingKeys.add(`${k}::${tab.id}`);
            }
            for (const tab of layout.secondary?.tabs ?? []) {
              survivingKeys.add(`${k}::${tab.id}`);
            }
          }
          for (const [k, spaceV3] of Object.entries(nextSpacesV3)) {
            for (const tabId of Object.keys(spaceV3.tabsById)) {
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
            spacesV3ByKey: nextSpacesV3,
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
          const layout = state.spacesByKey[key];
          const spaceV3 = state.spacesV3ByKey[key];
          if (!layout && !spaceV3) return null;
          const seenIds = new Set<string>();
          removedTabs = [];
          for (const tab of [
            ...(layout?.primary.tabs ?? []),
            ...(layout?.secondary?.tabs ?? []),
            ...Object.values(spaceV3?.tabsById ?? {}),
          ]) {
            if (!seenIds.has(tab.id)) {
              seenIds.add(tab.id);
              removedTabs.push(tab);
            }
          }
          const nextSpaces: Record<SpaceKey, BotSpaceLayout> = {};
          for (const [k, v] of Object.entries(state.spacesByKey)) {
            if (k !== key) {
              nextSpaces[k as SpaceKey] = v;
            }
          }
          const nextSpacesV3: Record<SpaceKey, BotSpaceV3> = {};
          for (const [k, v] of Object.entries(state.spacesV3ByKey)) {
            if (k !== key) {
              nextSpacesV3[k as SpaceKey] = v;
            }
          }
          return {
            activeSpaceKey:
              state.activeSpaceKey === key ? null : state.activeSpaceKey,
            lastBotSpaceKey:
              state.lastBotSpaceKey === key ? null : state.lastBotSpaceKey,
            spacesByKey: nextSpaces,
            spacesV3ByKey: nextSpacesV3,
          };
        });
        if (removedTabs.length > 0) {
          notifyWorkbenchTabDisposers(removedTabs, 'remove_space');
        }
        return removedTabs;
      },

      selectItem: (selectedItemId) => {
        set({ selectedItemId });
      },
      openPanelTab: (tab) => {
        const state = get();
        // 将工具面板请求路由到当前活跃或最近 Bot 工作台的副分屏
        const activeBotId = extractBotIdFromSpaceKey(
          state.activeSpaceKey ?? state.lastBotSpaceKey,
        );
        if (!activeBotId) return;
        const layout = state.spacesByKey[botSpaceKey(activeBotId)];
        const targetPane: SpacePaneKey = 'secondary';
        if (tab.kind === 'code') {
          const targetFile = tab.file ?? 'README.md';
          if (/\.(html|htm)$/i.test(targetFile)) {
            state.actions.openToolTab(
              activeBotId,
              {
                kind: 'browser',
                filePath: targetFile,
                title: tab.title ?? basenameOfPath(targetFile),
              },
              targetPane,
            );
          } else {
            state.actions.openToolTab(
              activeBotId,
              {
                kind: 'file',
                filePath: targetFile,
                title: tab.title ?? basenameOfPath(targetFile),
              },
              targetPane,
            );
          }
        } else if (tab.kind === 'browser') {
          const existingBrowser = [
            ...(layout?.primary.tabs ?? []),
            ...(layout?.secondary?.tabs ?? []),
          ].find((item) => item.kind === 'browser');
          state.actions.openToolTab(
            activeBotId,
            {
              kind: 'browser',
              id: existingBrowser?.id,
              browserTabId: existingBrowser?.browserTabId,
              title: existingBrowser?.title ?? tab.title ?? 'Browser',
            },
            targetPane,
          );
        } else if (tab.kind === 'terminal') {
          const existingTerm = [
            ...(layout?.primary.tabs ?? []),
            ...(layout?.secondary?.tabs ?? []),
          ].find((item) => item.kind === 'terminal');
          state.actions.openToolTab(
            activeBotId,
            {
              kind: 'terminal',
              id: existingTerm?.id,
              terminalId: existingTerm?.terminalId,
              title: existingTerm?.title ?? tab.title ?? 'Terminal',
            },
            targetPane,
          );
        } else if (tab.kind === 'fork') {
          state.actions.openToolTab(
            activeBotId,
            {
              kind: 'fork',
              id: tab.id,
              title: tab.title ?? 'btw',
              forkTab: tab,
            },
            'secondary',
          );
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
export function createDefaultBotSpaceLayout(
  botId: string,
  homeTitle = 'Home',
): BotSpaceLayout {
  return createBotSpaceLayout(botId, homeTitle);
}

export const useActiveSpaceKey = () =>
  useWorkbenchStore((s) => s.activeSpaceKey);
export const useLastBotSpaceKey = () =>
  useWorkbenchStore((s) => s.lastBotSpaceKey);
export const useSpacesByKey = () => useWorkbenchStore((s) => s.spacesByKey);
export const useSpacesV3ByKey = () => useWorkbenchStore((s) => s.spacesV3ByKey);
export const useSpaceV3 = (spaceKey: SpaceKey | null): BotSpaceV3 | null =>
  useWorkbenchStore((s) =>
    spaceKey ? (s.spacesV3ByKey[spaceKey] ?? null) : null,
  );
export const useSpaceLayout = (
  spaceKey: SpaceKey | null,
): BotSpaceLayout | null =>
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
  const hydrated = hydrateWorkbenchSpacesWithV3Fallback({
    readV2Raw: readWorkbenchSpacesRaw,
    sanitizeTab: sanitizeSpaceTab,
    sanitizeV2: sanitizeWorkbenchSpacesSnapshot,
    createHomeTabFn: createHomeTab,
    defaultRatio: SPLIT_RATIO_DEFAULT,
  });
  useWorkbenchStore.setState({
    activeSpaceKey: hydrated.activeSpaceKey,
    lastBotSpaceKey: hydrated.lastBotSpaceKey,
    spacesByKey: hydrated.spacesByKey,
    spacesV3ByKey: hydrated.spacesV3ByKey,
  });
};
export const resetWorkbenchState = () => {
  if (persistSpacesTimer !== null) {
    clearTimeout(persistSpacesTimer);
    persistSpacesTimer = null;
  }
  useWorkbenchStore.setState(createInitialWorkbenchState(false));
};
