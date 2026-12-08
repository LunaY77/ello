export type PanelTabKind =
  | 'code'
  | 'diff'
  | 'browser'
  | 'terminal'
  | 'pr'
  | 'soul'
  | 'fork'
  | 'items'
  | 'artifacts';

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
}

export const DEFAULT_RP_TABS: PanelTab[] = [
  { id: 'diff', kind: 'diff' },
  { id: 'browser', kind: 'browser' },
];

export const initialWorkbenchState: UiWorkbenchState = {
  mainTabs: [],
  activeMainTabId: null,
  rpMax: false,
  rpTabs: DEFAULT_RP_TABS,
  activeTab: 'info',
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
};
