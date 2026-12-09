export const SIDEBAR_WIDTH = { min: 200, max: 360, default: 252 } as const;
export const RIGHT_PANEL_WIDTH = { min: 320, max: 760, default: 440 } as const;

export type SidebarSortMode = 'recent' | 'activity' | 'manual';

export interface TeamFolder {
  id: string;
  name: string;
  botIds: string[];
  collapsed: boolean;
}

/** 布局：左侧栏与右侧辅助栏的宽度、收起状态、Bot 分组排序及冷启动恢复路由（不持久化 railSection）。 */
export interface PrefsLayoutState {
  /** width 以 14px 根字号为基准，200..360。 */
  sidebar: { collapsed: boolean; width: number };
  /** 右侧辅助栏：width 320..760；最大化状态已迁至会话级内存态 `ui.rpMax`。 */
  rightPanel: { open: boolean; maximized: boolean; width: number };
  lastActiveRoute: string | null;
  sidebarSort: SidebarSortMode;
  pinnedBotIds: string[];
  manualBotOrder: string[];
  /** 仅存本地 UI 折叠态（真实群实体已迁至 `/v1/bot-groups`）。 */
  collapsedGroupIds: string[];
  teamFolders: TeamFolder[];
}

export const initialLayoutState: PrefsLayoutState = {
  sidebar: { collapsed: false, width: SIDEBAR_WIDTH.default },
  rightPanel: {
    open: true,
    maximized: false,
    width: RIGHT_PANEL_WIDTH.default,
  },
  lastActiveRoute: null,
  sidebarSort: 'recent',
  pinnedBotIds: [],
  manualBotOrder: [],
  collapsedGroupIds: [],
  teamFolders: [],
};
