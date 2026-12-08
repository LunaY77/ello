export type PanelTabKind =
  'code' | 'browser' | 'terminal' | 'pr' | 'soul' | 'fork' | 'artifacts';

export const VALID_PANEL_TAB_KINDS: ReadonlySet<PanelTabKind> = new Set([
  'code',
  'browser',
  'terminal',
  'pr',
  'soul',
  'fork',
  'artifacts',
]);

export const WORKBENCH_TABS_STORAGE_KEY = 'ello.workbench.tabs';

/**
 * 清洗持久化的右栏 Tab 列表：静默丢弃旧版 `diff` / `items` 等已移除或非法 kind，确保零崩溃水合。
 */
export function sanitizePanelTabs(raw: unknown): PanelTab[] {
  if (!Array.isArray(raw)) return [];
  const seen = new Set<string>();
  const result: PanelTab[] = [];
  for (const entry of raw) {
    if (!entry || typeof entry !== 'object') continue;
    const candidate = entry as Record<string, unknown>;
    const id = typeof candidate.id === 'string' ? candidate.id : '';
    const kind = candidate.kind;
    if (
      !id ||
      typeof kind !== 'string' ||
      !VALID_PANEL_TAB_KINDS.has(kind as PanelTabKind)
    ) {
      continue;
    }
    if (seen.has(id)) continue;
    seen.add(id);
    result.push({
      id,
      kind: kind as PanelTabKind,
      ...(typeof candidate.file === 'string' ? { file: candidate.file } : {}),
      ...(typeof candidate.pr === 'string' ? { pr: candidate.pr } : {}),
      ...(typeof candidate.botId === 'string'
        ? { botId: candidate.botId }
        : {}),
      ...(typeof candidate.sourceSessionId === 'string'
        ? { sourceSessionId: candidate.sourceSessionId }
        : {}),
      ...(typeof candidate.sourceSeq === 'number'
        ? { sourceSeq: candidate.sourceSeq }
        : {}),
      ...(typeof candidate.sourceNodeId === 'string'
        ? { sourceNodeId: candidate.sourceNodeId }
        : {}),
      ...(typeof candidate.sideSessionId === 'string'
        ? { sideSessionId: candidate.sideSessionId }
        : {}),
      ...(typeof candidate.title === 'string'
        ? { title: candidate.title }
        : {}),
      ...(typeof candidate.excerpt === 'string'
        ? { excerpt: candidate.excerpt }
        : {}),
    });
  }
  return result;
}

/** 从 localStorage 读取并清洗右栏 Tab（若存在旧版 `kind: "diff"` 残留则静默过滤）。 */
export function hydrateWorkbenchTabs(
  storage: Pick<Storage, 'getItem'> | null = typeof window !== 'undefined'
    ? window.localStorage
    : null,
): PanelTab[] {
  if (!storage) return DEFAULT_RP_TABS;
  try {
    const raw = storage.getItem(WORKBENCH_TABS_STORAGE_KEY);
    if (!raw) return DEFAULT_RP_TABS;
    const parsed: unknown = JSON.parse(raw);
    const tabsSource =
      parsed && typeof parsed === 'object' && 'rpTabs' in parsed
        ? parsed.rpTabs
        : parsed;
    const sanitized = sanitizePanelTabs(tabsSource);
    return sanitized.length > 0 ? sanitized : DEFAULT_RP_TABS;
  } catch {
    return DEFAULT_RP_TABS;
  }
}

export type MainTabKind = 'session' | 'bot' | 'group' | 'new';

export interface MainTab {
  id: string;
  kind: MainTabKind;
  sessionId?: string;
  botId?: string;
  groupId?: string;
  title: string;
}

export type AddProjectMode = 'browse' | 'clone' | 'create';

export interface PanelTab {
  id: string;
  kind: PanelTabKind;
  file?: string;
  pr?: string;
  botId?: string;
  /** 旁路分支（btw）标签页字段。 */
  sourceSessionId?: string;
  sourceSeq?: number;
  sourceNodeId?: string;
  sideSessionId?: string;
  title?: string;
  excerpt?: string;
}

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

export interface ComposerChip {
  id: string;
  type: 'bot' | 'file' | 'image' | 'link' | 'note';
  label: string;
  botId?: string;
}

/** 工作台内存态：主区标签栏、右侧混合标签栏、会话级最大化、钻入路径、Soul 阅读/编辑模式、拆分视图、引用芯片等。 */
export interface UiWorkbenchState {
  mainTabs: MainTab[];
  activeMainTabId: string | null;
  rpMax: boolean;
  rpTabs: PanelTab[];
  activeTab: string;
  /** 右栏 Items 列表当前选中/聚焦的工作项或决策项 ID。 */
  selectedItemId: string | null;
  botDrill: BotDrillSection;
  soulMode: 'read' | 'edit';
  launcherQuery: string;
  codeTreeOpen: boolean;
  codeFlash: CodeFlashRange | null;
  split: SplitViewState | null;
  sidebarFilter: { unreadOnly: boolean; showArchived: boolean };
  addProjectMode: AddProjectMode;
  /** 每个输入区（`'__new__'` 或 `sessionId`）的引用芯片列表。 */
  composerChips: Record<string, ComposerChip[]>;
  /** ⌘⇧U 全局急跳 Mission Control 待拍板事项序列号。 */
  mcUrgentJumpSeq: number;
  /** 从 Mission Control 跳转单会话时，待右栏自动定位打开的 WorkItem ID。 */
  pendingItemDetailId: string | null;
}

export const DEFAULT_RP_TABS: PanelTab[] = [{ id: 'browser', kind: 'browser' }];

export const initialWorkbenchState: UiWorkbenchState = {
  mainTabs: [],
  activeMainTabId: null,
  rpMax: false,
  rpTabs: hydrateWorkbenchTabs(),
  activeTab: 'info',
  selectedItemId: null,
  botDrill: null,
  soulMode: 'read',
  launcherQuery: '',
  codeTreeOpen: false,
  codeFlash: null,
  split: null,
  sidebarFilter: { unreadOnly: false, showArchived: false },
  addProjectMode: 'browse',
  composerChips: {
    __new__: [
      {
        id: 'bot:dev-lead',
        type: 'bot',
        label: '@dev-lead',
        botId: 'dev-lead',
      },
    ],
  },
  mcUrgentJumpSeq: 0,
  pendingItemDetailId: null,
};
