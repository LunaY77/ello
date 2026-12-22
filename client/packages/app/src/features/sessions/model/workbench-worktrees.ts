import { create } from 'zustand';

import type {
  BootstrapWorktreeSummary,
  KanbanStatus,
  Worktree,
} from '@/lib/api';

/** 工作树看板流转状态（对齐 OpenAPI `KanbanStatus`）。 */
export type WorktreeStatus = KanbanStatus;

/** 侧栏展示的轻量 Worktree 摘要（兼容 `BootstrapWorktreeSummary` 与完整 `Worktree`）。 */
export type SidebarWorktree = Pick<
  BootstrapWorktreeSummary,
  | 'id'
  | 'project_id'
  | 'name'
  | 'display_name'
  | 'emoji'
  | 'branch'
  | 'path'
  | 'is_primary'
  | 'owner_bot_id'
  | 'kanban_status'
  | 'sleep_state'
  | 'revision'
> &
  Partial<Pick<Worktree, 'repo_rel_path' | 'pr_url' | 'notes_md'>>;

/** 侧栏工作树与 Bot 过滤偏好（纯客户端视图开关，业务数据全部来自控制面 API）。 */
export interface WorkbenchSidebarPrefs {
  /** 默认开启：归属 Bot 的工作树仅在对应 Bot 下展示，不在项目树重复出现。 */
  hideBotWorkspaces: boolean;
  hidePausedBots: boolean;
  hideSleepingWorktrees: boolean;
}

export interface CreateWorktreesInput {
  projectId: string;
  repos: readonly string[];
  name: string;
  baseBranch: string;
  ownerBotId: string | null;
}

export interface WorktreeDetailsPatch {
  display_name?: string | null;
  emoji?: string | null;
  pr_url?: string | null;
  notes_md?: string | null;
  kanban_status?: KanbanStatus;
}

export interface WorkbenchWorktreesStore {
  prefs: WorkbenchSidebarPrefs;
  toggleHideBotWorkspaces: () => void;
  toggleHidePausedBots: () => void;
  toggleHideSleepingWorktrees: () => void;
  reset: () => void;
}

const DEFAULT_PREFS: WorkbenchSidebarPrefs = {
  hideBotWorkspaces: true,
  hidePausedBots: false,
  hideSleepingWorktrees: false,
};

/** 仅管理侧栏工作树/Bot 过滤偏好；工作树与 Bot 数据全部来自控制面 API。 */
export const useWorkbenchWorktreesStore = create<WorkbenchWorktreesStore>(
  (set) => ({
    prefs: { ...DEFAULT_PREFS },

    toggleHideBotWorkspaces: () => {
      set((state) => ({
        prefs: {
          ...state.prefs,
          hideBotWorkspaces: !state.prefs.hideBotWorkspaces,
        },
      }));
    },

    toggleHidePausedBots: () => {
      set((state) => ({
        prefs: {
          ...state.prefs,
          hidePausedBots: !state.prefs.hidePausedBots,
        },
      }));
    },

    toggleHideSleepingWorktrees: () => {
      set((state) => ({
        prefs: {
          ...state.prefs,
          hideSleepingWorktrees: !state.prefs.hideSleepingWorktrees,
        },
      }));
    },

    reset: () => {
      set({
        prefs: { ...DEFAULT_PREFS },
      });
    },
  }),
);
