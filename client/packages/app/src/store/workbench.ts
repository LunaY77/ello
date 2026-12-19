import { create } from 'zustand';

import {
  DEFAULT_RP_TABS,
  getPrefsActions,
  getPrefsState,
  hydrateWorkbenchTabs,
  readWorkbenchSpacesRaw,
  sanitizePanelTabs,
  subscribePrefs,
  VALID_PANEL_TAB_KINDS,
  WORKBENCH_SPACES_STORAGE_KEY,
  WORKBENCH_TABS_STORAGE_KEY,
  writeWorkbenchSpacesRaw,
  type PanelTab,
  type PanelTabKind,
} from './prefs';

import { setLruRecord } from '@/utils/lru';

export {
  DEFAULT_RP_TABS,
  hydrateWorkbenchTabs,
  sanitizePanelTabs,
  VALID_PANEL_TAB_KINDS,
  WORKBENCH_SPACES_STORAGE_KEY,
  WORKBENCH_TABS_STORAGE_KEY,
  type PanelTab,
  type PanelTabKind,
};

export const MAX_EXPANDED = 500;
export const MAX_SCROLL = 200;

/** Bot Spaces v2 常量：单分屏持久化上限、分屏比例范围与默认比例、防抖延迟。 */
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

export type MainTabKind = 'session' | 'bot' | 'new';

export interface MainTab {
  id: string;
  kind: MainTabKind;
  sessionId?: string;
  botId?: string;
  title: string;
}

export type AddProjectMode = 'browse' | 'clone' | 'create';

export type BotDrillSection =
  | 'agent'
  | 'perm'
  | 'computer'
  | 'connectors'
  | 'projects'
  | 'who_can_ask'
  | 'tools'
  | 'skills'
  | 'soul'
  | 'memory'
  | null;

export interface SplitViewState {
  sessionId: string;
  direction: 'right' | 'down';
}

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

export interface WorkbenchState {
  // ---- Bot Spaces v2 一等状态 ----
  activeSpaceKey: SpaceKey | null;
  lastBotSpaceKey: BotSpaceKey | null;
  spacesByKey: Record<SpaceKey, BotSpaceLayout>;
  /** 右侧四切页（`Home` / `Chats` / `Memory` / `Settings`）。 */
  inspectorTab: InspectorTab;

  // ---- 兼容过渡与界面辅助态 ----
  mainTabs: MainTab[];
  activeMainTabId: string | null;
  rpMax: boolean;
  rpTabs: PanelTab[];
  activeTab: string;
  selectedItemId: string | null;
  /** 右栏当前聚焦的独立收件箱决策项 ID（`inb_...`），与 `selectedItemId` 互斥。 */
  selectedInboxId: string | null;
  botDrill: BotDrillSection;
  soulMode: 'read' | 'edit';
  launcherQuery: string;
  codeTreeOpen: boolean;
  codeFlash: CodeFlashRange | null;
  split: SplitViewState | null;
  sidebarFilter: { unreadOnly: boolean; showArchived: boolean };
  addProjectMode: AddProjectMode;
  /** ⌘⇧U 全局急跳 Mission Control 待拍板事项序列号。 */
  mcUrgentJumpSeq: number;
  /** 从 Mission Control 跳转单会话时，待右栏自动定位打开的 WorkItem ID。 */
  pendingItemDetailId: string | null;
  /** 跨 Space 后台铺场完成顶部非打断轻提示条（焦点礼仪）。 */
  stageReadyNotice: StageReadyNotice | null;
  /** 视图展开记忆（有界 LRU，上限 500）。 */
  expanded: Record<string, boolean>;
  /** 会话滚动位置记忆（有界 LRU，上限 200）。 */
  scroll: Record<string, number>;
}

export interface WorkbenchActions {
  // ---- Bot Spaces v2 核心操作 ----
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
  setInspectorTab: (tab: InspectorTab) => void;

  // ---- 兼容现有调用方的适配操作 ----
  openMainTab: (tab: MainTab) => void;
  closeMainTab: (tabId: string) => void;
  setActiveMainTab: (tabId: string | null) => void;
  reorderMainTabs: (fromIndex: number, toIndex: number) => void;
  setRpMax: (maximized: boolean) => void;
  toggleRpMax: () => void;
  setActiveTab: (tabId: string) => void;
  selectItem: (itemId: string | null) => void;
  selectInbox: (inboxId: string | null) => void;
  setRpTabs: (tabs: PanelTab[]) => void;
  openPanelTab: (tab: PanelTab) => void;
  openNewTerminalTab: () => PanelTab;
  closePanelTab: (tabId: string, hasPinnedInfo?: boolean) => void;
  reorderRpTabs: (fromIndex: number, toIndex: number) => void;
  openLauncher: () => void;
  setLauncherQuery: (query: string) => void;
  setBotDrill: (drill: BotDrillSection) => void;
  setSoulMode: (mode: 'read' | 'edit') => void;
  setCodeTreeOpen: (open: boolean) => void;
  toggleCodeTree: () => void;
  setCodeFlash: (flash: CodeFlashRange | null) => void;
  setSplit: (split: SplitViewState | null) => void;
  toggleUnreadFilter: () => void;
  toggleArchivedFilter: () => void;
  setAddProjectMode: (mode: AddProjectMode) => void;
  requestMcUrgentJump: () => void;
  setPendingItemDetailId: (itemId: string | null) => void;
  setExpanded: (key: string, value: boolean) => void;
  setScroll: (key: string, top: number) => void;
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

function sanitizeSpaceTab(raw: unknown): SpaceTab | null {
  if (!isRecord(raw)) return null;
  if (typeof raw.id !== 'string' || !raw.id.trim()) return null;
  if (
    typeof raw.kind !== 'string' ||
    !VALID_SPACE_TAB_KINDS.has(raw.kind as SpaceTabKind)
  ) {
    return null;
  }
  const kind = raw.kind as SpaceTabKind;
  // 持久化快照不恢复瞬态草稿与新标签启动器
  if (kind === 'draft' || kind === 'launcher') return null;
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

/** 从 `ello.workbench.spaces.v2` 清洗恢复 Bot Spaces v2 快照，任何损坏输入安全回退空初始态。 */
export function sanitizeWorkbenchSpacesSnapshot(
  raw: unknown,
): Pick<
  WorkbenchState,
  'activeSpaceKey' | 'lastBotSpaceKey' | 'spacesByKey' | 'inspectorTab'
> {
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
    'activeSpaceKey' | 'lastBotSpaceKey' | 'spacesByKey' | 'inspectorTab'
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
    inspectorTab: state.inspectorTab,
  };
}

let persistSpacesTimer: ReturnType<typeof setTimeout> | null = null;

function schedulePersistWorkbenchSpaces(state: WorkbenchState): void {
  if (persistSpacesTimer !== null) {
    clearTimeout(persistSpacesTimer);
  }
  const snapshot = buildPersistedWorkbenchSpaces(state);
  persistSpacesTimer = setTimeout(() => {
    persistSpacesTimer = null;
    writeWorkbenchSpacesRaw(snapshot);
  }, SPACES_PERSIST_DEBOUNCE_MS);
}

/** 立即将待落盘的 Bot Spaces v2 状态写入 `ello.workbench.spaces.v2`（供测试与 `beforeunload` 使用）。 */
export function flushWorkbenchSpacesPersist(): void {
  if (persistSpacesTimer !== null) {
    clearTimeout(persistSpacesTimer);
    persistSpacesTimer = null;
  }
  const state = useWorkbenchStore.getState();
  writeWorkbenchSpacesRaw(buildPersistedWorkbenchSpaces(state));
}

function persistRpTabs(tabs: PanelTab[]): void {
  getPrefsActions().setWorkbenchTabs(tabs);
}

function basenameOfPath(filePath: string): string {
  const normalized = filePath.replace(/\/+$/, '');
  const parts = normalized.split('/');
  return parts[parts.length - 1] || filePath;
}

function createInitialWorkbenchState(hydrate = true): WorkbenchState {
  const hydratedSpaces = hydrate
    ? sanitizeWorkbenchSpacesSnapshot(readWorkbenchSpacesRaw())
    : {
        activeSpaceKey: null,
        lastBotSpaceKey: null,
        spacesByKey: {} as Record<SpaceKey, BotSpaceLayout>,
        inspectorTab: 'home' as InspectorTab,
      };
  return {
    ...hydratedSpaces,
    mainTabs: [],
    activeMainTabId: null,
    rpMax: false,
    rpTabs: [...getPrefsState().workbenchTabs],
    activeTab: 'info',
    selectedItemId: null,
    selectedInboxId: null,
    botDrill: null,
    soulMode: 'read',
    launcherQuery: '',
    codeTreeOpen: false,
    codeFlash: null,
    split: null,
    sidebarFilter: { unreadOnly: false, showArchived: false },
    addProjectMode: 'browse',
    mcUrgentJumpSeq: 0,
    pendingItemDetailId: null,
    stageReadyNotice: null,
    expanded: {},
    scroll: {},
  };
}

/**
 * 工作台扁平多 Space + Split 状态 Store（Bot Spaces v2）。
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

  return {
    ...createInitialWorkbenchState(true),
    actions: {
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
          const targetId = homeTabId(botId);
          const firstTab = layout.primary.tabs[0];
          const alreadyActive =
            state.activeSpaceKey === key &&
            state.lastBotSpaceKey === key &&
            state.spacesByKey[key] === layout &&
            layout.primary.activeTabId === targetId &&
            layout.focusedPane === 'primary' &&
            firstTab?.id === targetId &&
            firstTab.pinned === true;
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
          return {
            activeSpaceKey: key,
            lastBotSpaceKey: key,
            spacesByKey: { ...state.spacesByKey, [key]: nextLayout },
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
              inPrimary.sessionId === sessionId;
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
              inSecondary.sessionId === sessionId;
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
        set({ launcherQuery: '' });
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
        set({ launcherQuery: '' });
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
        const computedId =
          input.id ??
          (input.kind === 'terminal'
            ? `term:${terminalId ?? String(seq)}`
            : input.kind === 'browser'
              ? filePath
                ? `browser:file:${filePath}`
                : `browser:${browserTabId ?? String(seq)}`
              : input.kind === 'fork'
                ? `fork:${String(seq)}`
                : input.kind === 'context'
                  ? contextTabId(botId, input.sessionId)
                  : `file:${filePath ?? 'README.md'}`);
        const computedTitle =
          input.title?.trim() ||
          (input.kind === 'terminal'
            ? 'Terminal'
            : input.kind === 'browser'
              ? filePath
                ? basenameOfPath(filePath)
                : 'Browser'
              : input.kind === 'fork'
                ? 'btw'
                : input.kind === 'context'
                  ? '提示词与上下文'
                  : basenameOfPath(filePath ?? 'Files'));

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
          ...(input.forkTab ? { forkTab: input.forkTab } : {}),
        };

        const mergeExistingTab = (existing: SpaceTab): SpaceTab => ({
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
          ...(input.viewMode !== undefined ? { viewMode: input.viewMode } : {}),
          ...(input.revealLine !== undefined
            ? { revealLine: input.revealLine }
            : {}),
          ...(input.leaseId !== undefined ? { leaseId: input.leaseId } : {}),
          ...(input.allowedLocalRoot !== undefined
            ? { allowedLocalRoot: input.allowedLocalRoot }
            : {}),
        });

        commitSpaces((state) => {
          const { key, layout } = ensureBotSpace(state.spacesByKey, botId);
          const nextActiveSpaceKey = preserveSpace ? state.activeSpaceKey : key;
          const nextLastBotSpaceKey = preserveSpace
            ? state.lastBotSpaceKey
            : key;

          // 同源复用（browser --reuse-origin）
          const targetOrigin =
            input.kind === 'browser' && input.reuseOrigin
              ? extractUrlOrigin(input.url)
              : null;
          if (targetOrigin) {
            const existingSecondaryOrigin = layout.secondary?.tabs.find(
              (tab) =>
                tab.kind === 'browser' &&
                extractUrlOrigin(tab.url) === targetOrigin,
            );
            if (existingSecondaryOrigin && layout.secondary) {
              resolvedTab = mergeExistingTab(existingSecondaryOrigin);
              return {
                activeSpaceKey: nextActiveSpaceKey,
                lastBotSpaceKey: nextLastBotSpaceKey,
                spacesByKey: {
                  ...state.spacesByKey,
                  [key]: {
                    ...layout,
                    secondary: {
                      tabs: layout.secondary.tabs.map((tab) =>
                        tab.id === existingSecondaryOrigin.id
                          ? resolvedTab
                          : tab,
                      ),
                      activeTabId: shouldFocus
                        ? resolvedTab.id
                        : layout.secondary.activeTabId,
                    },
                    focusedPane: shouldFocus ? 'secondary' : layout.focusedPane,
                  },
                },
              };
            }
          }

          // 若同 ID（如指定文件 `file:README.md` 或 `preview:...`）已存在于左栏或右栏，直接聚焦复用
          const matchPrimary = layout.primary.tabs.find(
            (tab) => tab.id === computedId,
          );
          if (matchPrimary && pane !== 'secondary') {
            resolvedTab = mergeExistingTab(matchPrimary);
            return {
              activeSpaceKey: nextActiveSpaceKey,
              lastBotSpaceKey: nextLastBotSpaceKey,
              spacesByKey: {
                ...state.spacesByKey,
                [key]: {
                  ...layout,
                  primary: {
                    tabs: layout.primary.tabs.map((tab) =>
                      tab.id === computedId ? resolvedTab : tab,
                    ),
                    activeTabId: shouldFocus
                      ? computedId
                      : layout.primary.activeTabId,
                  },
                  focusedPane: shouldFocus ? 'primary' : layout.focusedPane,
                },
              },
            };
          }
          const matchSecondary = layout.secondary?.tabs.find(
            (tab) => tab.id === computedId,
          );
          if (matchSecondary && layout.secondary && pane !== 'primary') {
            resolvedTab = mergeExistingTab(matchSecondary);
            return {
              activeSpaceKey: nextActiveSpaceKey,
              lastBotSpaceKey: nextLastBotSpaceKey,
              spacesByKey: {
                ...state.spacesByKey,
                [key]: {
                  ...layout,
                  secondary: {
                    tabs: layout.secondary.tabs.map((tab) =>
                      tab.id === computedId ? resolvedTab : tab,
                    ),
                    activeTabId: shouldFocus
                      ? computedId
                      : layout.secondary.activeTabId,
                  },
                  focusedPane: shouldFocus ? 'secondary' : layout.focusedPane,
                },
              },
            };
          }

          const targetPane: SpacePaneKey =
            pane ??
            (layout.secondary && layout.focusedPane === 'secondary'
              ? 'secondary'
              : 'primary');

          if (targetPane === 'secondary') {
            // 若原在左栏则顺滑移至右栏
            const filteredPrimary = layout.primary.tabs.filter(
              (tab) => tab.id !== computedId,
            );
            const nextPrimary = normalizeBotPrimaryPane(botId, {
              tabs: filteredPrimary,
              activeTabId:
                layout.primary.activeTabId === computedId
                  ? homeTabId(botId)
                  : layout.primary.activeTabId,
            });
            const prevSecTabs = (layout.secondary?.tabs ?? []).filter(
              (tab) => tab.id !== computedId,
            );
            const nextSecActiveId =
              shouldFocus || !layout.secondary
                ? resolvedTab.id
                : layout.secondary.activeTabId;
            const nextSecTabs = enforcePaneCap(
              [...prevSecTabs, resolvedTab],
              nextSecActiveId,
            );
            return {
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
            };
          }

          const nextPrimaryActiveId = shouldFocus
            ? resolvedTab.id
            : layout.primary.activeTabId;
          const nextPrimary = normalizeBotPrimaryPane(botId, {
            tabs: [...layout.primary.tabs, resolvedTab],
            activeTabId: nextPrimaryActiveId,
          });
          return {
            activeSpaceKey: nextActiveSpaceKey,
            lastBotSpaceKey: nextLastBotSpaceKey,
            spacesByKey: {
              ...state.spacesByKey,
              [key]: {
                ...layout,
                primary: nextPrimary,
                focusedPane: shouldFocus ? 'primary' : layout.focusedPane,
              },
            },
          };
        });
        return resolvedTab;
      },

      openContextTab: (botId, options) => {
        const cleanSessionId = options?.sessionId?.trim() || undefined;
        const targetId = contextTabId(botId, cleanSessionId);
        const title = options?.title?.trim() || '提示词与上下文';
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
          };
        });
        return resolvedTab;
      },

      selectSpaceTab: (spaceKey, pane, tabId) => {
        commitSpaces((state) => {
          const layout = state.spacesByKey[spaceKey];
          if (!layout) return null;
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
        commitSpaces((state) => {
          const layout = state.spacesByKey[spaceKey];
          if (!layout) return null;

          if (pane === 'secondary') {
            if (!layout.secondary) return null;
            const idx = layout.secondary.tabs.findIndex(
              (tab) => tab.id === tabId,
            );
            if (idx < 0) return null;
            const target = layout.secondary.tabs[idx];
            if (!target || target.pinned) return null;
            closedTab = target;
            const nextTabs = layout.secondary.tabs.filter(
              (tab) => tab.id !== tabId,
            );
            // 关闭右栏最后 1 个标签：自动收起恢复全宽单栏
            if (nextTabs.length === 0) {
              return {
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
          if (idx < 0) return null;
          const target = layout.primary.tabs[idx];
          // 铁律：固定 Home 标签不可关闭
          if (!target || target.pinned || target.kind === 'home') {
            return null;
          }
          closedTab = target;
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
            spacesByKey: {
              ...state.spacesByKey,
              [spaceKey]: {
                ...layout,
                primary: { tabs: nextTabs, activeTabId: nextActive },
              },
            },
          };
        });
        return closedTab;
      },

      closeTabsByLease: (spaceKey, leaseId) => {
        const targetLease = leaseId.trim();
        if (!targetLease) return 0;
        let closedCount = 0;
        commitSpaces((state) => {
          const layout = state.spacesByKey[spaceKey];
          if (!layout) return null;
          const nextPrimaryTabs = layout.primary.tabs.filter((tab) => {
            if (!tab.pinned && tab.leaseId === targetLease) {
              closedCount += 1;
              return false;
            }
            return true;
          });
          const nextSecondaryTabs = layout.secondary
            ? layout.secondary.tabs.filter((tab) => {
                if (tab.leaseId === targetLease) {
                  closedCount += 1;
                  return false;
                }
                return true;
              })
            : null;
          if (closedCount === 0) return null;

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
          };
        });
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

          // 已分屏 -> 收起：将右栏标签无损并回左栏末尾
          if (layout.secondary) {
            const seen = new Set(layout.primary.tabs.map((tab) => tab.id));
            const merged = [
              ...layout.primary.tabs,
              ...layout.secondary.tabs.filter((tab) => !seen.has(tab.id)),
            ];
            const activeTabId =
              layout.focusedPane === 'secondary'
                ? layout.secondary.activeTabId
                : layout.primary.activeTabId;
            const nextPrimary = normalizeBotPrimaryPane(botId, {
              tabs: merged,
              activeTabId,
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
            };
          }

          // 单栏 -> 分屏：优先把当前激活的非 Home 标签（或最后一个非 Home 标签）挪入右栏，否则新建快捷终端
          const primaryTabs = layout.primary.tabs;
          const activeTab = primaryTabs.find(
            (tab) => tab.id === layout.primary.activeTabId,
          );
          const candidate =
            activeTab && !activeTab.pinned
              ? activeTab
              : [...primaryTabs].reverse().find((tab) => !tab.pinned);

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
          if (!layout) return null;
          const existing =
            layout.primary.tabs.find((tab) => tab.id === tabId) ??
            layout.secondary?.tabs.find((tab) => tab.id === tabId);
          if (!existing) return null;
          const patchRecord = patch as Record<string, unknown>;
          const existingRecord = existing as unknown as Record<string, unknown>;
          const changed = Object.keys(patchRecord).some(
            (k) => existingRecord[k] !== patchRecord[k],
          );
          if (!changed) return null;
          const apply = (tabs: SpaceTab[]): SpaceTab[] =>
            tabs.map((tab) => (tab.id === tabId ? { ...tab, ...patch } : tab));
          const nextPrimaryTabs = apply(layout.primary.tabs);
          const nextSecondary = layout.secondary
            ? { ...layout.secondary, tabs: apply(layout.secondary.tabs) }
            : null;
          return {
            spacesByKey: {
              ...state.spacesByKey,
              [spaceKey]: {
                ...layout,
                primary: { ...layout.primary, tabs: nextPrimaryTabs },
                secondary: nextSecondary,
              },
            },
          };
        });
      },

      pruneDeletedEntities: ({ validBotIds, validSessionIds }) => {
        commitSpaces((state) => {
          let mutated = false;
          const nextSpaces: Record<SpaceKey, BotSpaceLayout> = {};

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
                    if (tab.kind !== 'session' || !tab.sessionId) return true;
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

          if (!mutated) return null;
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
      },

      removeBotSpace: (botId) => {
        const key = botSpaceKey(botId);
        let removedTabs: SpaceTab[] = [];
        commitSpaces((state) => {
          const layout = state.spacesByKey[key];
          if (!layout) return null;
          removedTabs = [
            ...layout.primary.tabs,
            ...(layout.secondary?.tabs ?? []),
          ];
          const nextSpaces: Record<SpaceKey, BotSpaceLayout> = {};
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
        return removedTabs;
      },

      setInspectorTab: (inspectorTab) => {
        commitSpaces((state) =>
          state.inspectorTab === inspectorTab ? null : { inspectorTab },
        );
      },

      // ---- 兼容旧调用方（平滑桥接至 Bot Spaces v2 + 精简右侧栏） ----
      openMainTab: (tab) => {
        set((state) => {
          const existing = state.mainTabs.find((item) => item.id === tab.id);
          if (existing) {
            const unchanged =
              existing.kind === tab.kind &&
              existing.title === tab.title &&
              existing.sessionId === tab.sessionId &&
              existing.botId === tab.botId;
            if (unchanged && state.activeMainTabId === tab.id) return state;
            const nextTabs = unchanged
              ? state.mainTabs
              : state.mainTabs.map((item) =>
                  item.id === tab.id ? { ...item, ...tab } : item,
                );
            return { mainTabs: nextTabs, activeMainTabId: tab.id };
          }
          return {
            mainTabs: [...state.mainTabs, tab],
            activeMainTabId: tab.id,
          };
        });
      },
      closeMainTab: (tabId) => {
        set((state) => {
          const idx = state.mainTabs.findIndex((item) => item.id === tabId);
          if (idx < 0) return state;
          const nextTabs = state.mainTabs.filter((item) => item.id !== tabId);
          if (state.activeMainTabId !== tabId) return { mainTabs: nextTabs };
          const fallback = nextTabs[idx] ?? nextTabs[idx - 1] ?? null;
          return {
            mainTabs: nextTabs,
            activeMainTabId: fallback ? fallback.id : null,
          };
        });
      },
      setActiveMainTab: (activeMainTabId) => {
        set({ activeMainTabId });
      },
      reorderMainTabs: (fromIndex, toIndex) => {
        set((state) => ({
          mainTabs: moveItem(state.mainTabs, fromIndex, toIndex),
        }));
      },
      setRpMax: (rpMax) => {
        set({ rpMax });
      },
      toggleRpMax: () => {
        set((state) => ({ rpMax: !state.rpMax }));
      },
      setActiveTab: (tabId) => {
        const nextInspector: InspectorTab | null =
          tabId === 'info' || tabId === 'items'
            ? 'home'
            : tabId === 'memory' || tabId === 'soul'
              ? 'memory'
              : tabId === 'settings'
                ? 'settings'
                : null;
        set((state) => ({
          activeTab: tabId,
          botDrill: null,
          ...(nextInspector ? { inspectorTab: nextInspector } : {}),
          ...(nextInspector && state.inspectorTab !== nextInspector ? {} : {}),
        }));
      },
      selectItem: (selectedItemId) => {
        set(() => ({
          selectedItemId,
          ...(selectedItemId
            ? {
                selectedInboxId: null,
                inspectorTab: 'home' as const,
                botDrill: null,
              }
            : {}),
        }));
      },
      selectInbox: (selectedInboxId) => {
        set(() => ({
          selectedInboxId,
          ...(selectedInboxId
            ? {
                selectedItemId: null,
                pendingItemDetailId: null,
                inspectorTab: 'home' as const,
                botDrill: null,
              }
            : {}),
        }));
      },
      setRpTabs: (tabs) => {
        const sanitized = sanitizePanelTabs(tabs);
        persistRpTabs(sanitized);
        set({ rpTabs: sanitized });
      },
      openPanelTab: (tab) => {
        const state = get();
        // Bot Spaces v2：工具类面板调用自动路由到当前激活 Bot Space 主工作区一等标签页
        const activeBotId = extractBotIdFromSpaceKey(
          state.activeSpaceKey ?? state.lastBotSpaceKey,
        );
        if (activeBotId) {
          const layout = state.spacesByKey[botSpaceKey(activeBotId)];
          // 从对话内点击文件引用 / Continue in terminal / Fork / 浏览器批注跳转时，在右侧分屏并排打开，不挤走正在阅读的对话
          const targetPane: SpacePaneKey = 'secondary';
          if (
            tab.kind !== 'soul' &&
            !layout?.secondary &&
            typeof window !== 'undefined' &&
            window.innerWidth > 0 &&
            window.innerWidth < 1200
          ) {
            getPrefsActions().setRightPanelOpen(false, { instant: true });
          }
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
          } else if (tab.kind === 'soul') {
            state.actions.setInspectorTab('memory');
          }
        }

        const prevTabs = get().rpTabs;
        const exists = prevTabs.some((item) => item.id === tab.id);
        const nextTabs = exists ? prevTabs : [...prevTabs, tab];
        set({ rpTabs: nextTabs, activeTab: tab.id, botDrill: null });
        if (!exists) persistRpTabs(nextTabs);
      },
      openNewTerminalTab: () => {
        const stateBefore = get();
        const activeBotId = extractBotIdFromSpaceKey(
          stateBefore.activeSpaceKey ?? stateBefore.lastBotSpaceKey,
        );
        if (activeBotId) {
          const layout = stateBefore.spacesByKey[botSpaceKey(activeBotId)];
          stateBefore.actions.openToolTab(
            activeBotId,
            { kind: 'terminal' },
            layout?.secondary ? 'secondary' : undefined,
          );
        }

        let created: PanelTab = {
          id: 'terminal:1',
          kind: 'terminal',
          title: 'Terminal 1',
        };
        let nextTabsToPersist: PanelTab[] = [];
        set((state) => {
          let maxSeq = 0;
          for (const tab of state.rpTabs) {
            if (tab.kind !== 'terminal') continue;
            const match = /^terminal:(\d+)$/.exec(tab.id);
            maxSeq = match?.[1]
              ? Math.max(maxSeq, Number.parseInt(match[1], 10))
              : Math.max(maxSeq, 1);
          }
          const nextSeq = maxSeq + 1;
          created = {
            id: `terminal:${String(nextSeq)}`,
            kind: 'terminal',
            title: `Terminal ${String(nextSeq)}`,
          };
          nextTabsToPersist = [...state.rpTabs, created];
          return {
            rpTabs: nextTabsToPersist,
            activeTab: created.id,
            botDrill: null,
          };
        });
        persistRpTabs(nextTabsToPersist);
        return created;
      },
      closePanelTab: (tabId, hasPinnedInfo = true) => {
        const state = get();
        const idx = state.rpTabs.findIndex((item) => item.id === tabId);
        if (idx < 0) return;
        const nextTabs = state.rpTabs.filter((item) => item.id !== tabId);
        if (state.activeTab !== tabId) {
          set({ rpTabs: nextTabs });
        } else {
          const fallback = nextTabs[idx] ?? nextTabs[idx - 1];
          set({
            rpTabs: nextTabs,
            activeTab: fallback
              ? fallback.id
              : hasPinnedInfo
                ? 'info'
                : 'launcher',
          });
        }
        persistRpTabs(nextTabs);
      },
      reorderRpTabs: (fromIndex, toIndex) => {
        const nextTabs = moveItem(get().rpTabs, fromIndex, toIndex);
        set({ rpTabs: nextTabs });
        persistRpTabs(nextTabs);
      },
      openLauncher: () => {
        set({ activeTab: 'launcher', launcherQuery: '', botDrill: null });
      },
      setLauncherQuery: (launcherQuery) => {
        set({ launcherQuery });
      },
      setBotDrill: (botDrill) => {
        set((state) => {
          if (state.botDrill === botDrill) return state;
          const nextInspector: InspectorTab | undefined =
            botDrill === 'soul' || botDrill === 'memory'
              ? 'memory'
              : botDrill !== null
                ? 'settings'
                : undefined;
          return {
            botDrill,
            ...(nextInspector ? { inspectorTab: nextInspector } : {}),
            soulMode: botDrill === 'soul' ? 'read' : state.soulMode,
          };
        });
      },
      setSoulMode: (soulMode) => {
        set({ soulMode });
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
      setSplit: (split) => {
        set({ split });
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
        set(() => ({
          pendingItemDetailId,
          ...(pendingItemDetailId ? { selectedInboxId: null } : {}),
        }));
      },
      setExpanded: (key, value) => {
        set((state) => ({
          expanded: setLruRecord(state.expanded, key, value, MAX_EXPANDED),
        }));
      },
      setScroll: (key, top) => {
        set((state) => ({
          scroll: setLruRecord(state.scroll, key, top, MAX_SCROLL),
        }));
      },
    },
  };
});

// 当 `prefs` 从 localStorage 完成 rehydrate 或外部更新时，保持 `workbench.rpTabs` 自动对齐。
subscribePrefs((state, prevState) => {
  if (state.workbenchTabs !== prevState.workbenchTabs) {
    useWorkbenchStore.setState({ rpTabs: [...state.workbenchTabs] });
  }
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
export const useSpaceLayout = (
  spaceKey: SpaceKey | null,
): BotSpaceLayout | null =>
  useWorkbenchStore((s) =>
    spaceKey ? (s.spacesByKey[spaceKey] ?? null) : null,
  );
export const useInspectorTab = () => useWorkbenchStore((s) => s.inspectorTab);

export const useMainTabs = () => useWorkbenchStore((s) => s.mainTabs);
export const useActiveMainTabId = () =>
  useWorkbenchStore((s) => s.activeMainTabId);
export const useRpMax = () => useWorkbenchStore((s) => s.rpMax);
export const useRpTabs = () => useWorkbenchStore((s) => s.rpTabs);
export const useActiveTab = () => useWorkbenchStore((s) => s.activeTab);
export const useSelectedItemId = () =>
  useWorkbenchStore((s) => s.selectedItemId);
export const useSelectedInboxId = () =>
  useWorkbenchStore((s) => s.selectedInboxId);
export const useBotDrill = () => useWorkbenchStore((s) => s.botDrill);
export const useSoulMode = () => useWorkbenchStore((s) => s.soulMode);
export const useLauncherQuery = () => useWorkbenchStore((s) => s.launcherQuery);
export const useCodeTreeOpen = () => useWorkbenchStore((s) => s.codeTreeOpen);
export const useCodeFlash = () => useWorkbenchStore((s) => s.codeFlash);
export const useSplitView = () => useWorkbenchStore((s) => s.split);
export const useSidebarFilter = () => useWorkbenchStore((s) => s.sidebarFilter);
export const useAddProjectMode = () =>
  useWorkbenchStore((s) => s.addProjectMode);
export const useMcUrgentJumpSeq = () =>
  useWorkbenchStore((s) => s.mcUrgentJumpSeq);
export const usePendingItemDetailId = () =>
  useWorkbenchStore((s) => s.pendingItemDetailId);
export const useStageReadyNotice = () =>
  useWorkbenchStore((s) => s.stageReadyNotice);
export const useExpanded = (key: string) =>
  useWorkbenchStore((s) => s.expanded[key]);
export const useScrollPosition = (key: string) =>
  useWorkbenchStore((s) => s.scroll[key]);
export const useWorkbenchActions = () => useWorkbenchStore((s) => s.actions);

export const getWorkbenchState = (): WorkbenchStore =>
  useWorkbenchStore.getState();
export const getWorkbenchActions = (): WorkbenchActions =>
  useWorkbenchStore.getState().actions;
export const patchWorkbenchState = (patch: Partial<WorkbenchState>) => {
  useWorkbenchStore.setState(patch);
};
export const rehydrateWorkbenchSpaces = () => {
  const hydrated = sanitizeWorkbenchSpacesSnapshot(readWorkbenchSpacesRaw());
  useWorkbenchStore.setState(hydrated);
};
export const resetWorkbenchState = () => {
  if (persistSpacesTimer !== null) {
    clearTimeout(persistSpacesTimer);
    persistSpacesTimer = null;
  }
  useWorkbenchStore.setState(createInitialWorkbenchState(false));
};
