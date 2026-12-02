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

/** 侧栏工作树与 Bot 过滤偏好（纯客户端视图开关，业务数据全部来自 v2 API）。 */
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

/** 仅管理侧栏工作树/Bot 过滤偏好；工作树与 Bot 数据全部来自 v2 控制面 API。 */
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

/** 返回某个 Bot 归属的可见工作树列表（响应隐藏休眠工作树开关）。 */
export function getVisibleWorktreesForBot<T extends SidebarWorktree>(
  botId: string,
  worktrees: readonly T[],
  prefs: WorkbenchSidebarPrefs,
): T[] {
  return worktrees.filter((wt) => {
    if (wt.owner_bot_id !== botId) return false;
    if (prefs.hideSleepingWorktrees && wt.sleep_state === 'sleeping') {
      return false;
    }
    return true;
  });
}

/** 返回某个项目下的可见工作树列表（当 `hideBotWorkspaces` 开启时去重归属 Bot 的工作树）。 */
export function getVisibleWorktreesForProject<T extends SidebarWorktree>(
  projectId: string,
  worktrees: readonly T[],
  prefs: WorkbenchSidebarPrefs,
): T[] {
  return worktrees.filter((wt) => {
    if (wt.project_id !== projectId) return false;
    if (wt.is_primary) return false;
    if (prefs.hideBotWorkspaces && wt.owner_bot_id) return false;
    if (prefs.hideSleepingWorktrees && wt.sleep_state === 'sleeping') {
      return false;
    }
    return true;
  });
}
