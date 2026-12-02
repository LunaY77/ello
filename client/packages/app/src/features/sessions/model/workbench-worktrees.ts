import { create } from 'zustand';

/** 自动发现的嵌套 Git 仓库条目。 */
export interface NestedRepo {
  relPath: string;
  name: string;
  defaultBranch: string;
  dirtyCount: number;
}

/** 工作树看板流转状态。 */
export type WorktreeStatus = 'todo' | 'in_progress' | 'in_review' | 'done';

/** 一等工作树实体：可归属 Bot 或留在项目树下，承载元数据、休眠与活跃端口。 */
export interface WorktreeItem {
  id: string;
  projectId: string;
  repoRelPath: string;
  name: string;
  displayName?: string;
  /** 用户在 Edit Details 中可选设置的短标识或自定义标记。 */
  tag?: string;
  branch: string;
  /** 非空表示该工作树由指定 Bot 创建或通过 Hand to bot 接管。 */
  ownerBotId: string | null;
  linkedSessionId?: string;
  sleeping: boolean;
  linkedPr?: string;
  notes?: string;
  livePorts: number[];
  savedPorts?: number[];
  status: WorktreeStatus;
  running: boolean;
}

/** Bot 提问权限范围声明（Who can ask）。 */
export type BotWhoCanAsk = 'only_you' | 'workspace' | 'connectors';

/** Bot 运行态与权限补充元数据（Pause 与 Mute 严格解耦）。 */
export interface BotSidebarExtra {
  paused: boolean;
  unread: boolean;
  archived: boolean;
  whoCanAsk: BotWhoCanAsk;
}

/** 侧栏工作树与 Bot 过滤偏好。 */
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
  displayName?: string;
  tag?: string;
  linkedPr?: string;
  notes?: string;
  status?: WorktreeStatus;
}

const DEFAULT_NESTED_REPOS: Record<string, NestedRepo[]> = {
  ello: [
    { relPath: '.', name: 'ello', defaultBranch: 'dev', dirtyCount: 2 },
    {
      relPath: 'ello-bench',
      name: 'ello-bench',
      defaultBranch: 'main',
      dirtyCount: 0,
    },
    {
      relPath: 'integrations/magpie',
      name: 'magpie',
      defaultBranch: 'main',
      dirtyCount: 1,
    },
  ],
  'ello-web': [
    {
      relPath: 'client/packages/app',
      name: 'app',
      defaultBranch: 'dev',
      dirtyCount: 3,
    },
    {
      relPath: 'design/tokens',
      name: 'tokens',
      defaultBranch: 'main',
      dirtyCount: 0,
    },
  ],
};

function defaultWorktrees(): WorktreeItem[] {
  return [
    {
      id: 'wt-connectors-bot',
      projectId: 'ello',
      repoRelPath: '.',
      name: 'wt-connectors-daemon',
      displayName: 'Connectors daemon',
      branch: 'refactor/5-connectors',
      ownerBotId: 'dev-lead',
      linkedSessionId: 's-wt5',
      sleeping: false,
      linkedPr: '128',
      notes: 'Split OneBot v11 and Feishu adapters with shared reconnect loop.',
      livePorts: [8765, 5173],
      status: 'in_review',
      running: true,
    },
    {
      id: 'wt-bench-eval',
      projectId: 'ello',
      repoRelPath: 'ello-bench',
      name: 'wt-dag-v4-bench',
      displayName: 'DAG v4 latency eval',
      branch: 'feat/dag-v4-bench',
      ownerBotId: null,
      sleeping: false,
      livePorts: [3000],
      notes: 'Compare O(k) pread tail read against full JSONL scan.',
      status: 'in_progress',
      running: false,
    },
    {
      id: 'wt-magpie-bridge',
      projectId: 'ello',
      repoRelPath: 'integrations/magpie',
      name: 'wt-magpie-retry',
      branch: 'fix/ws-reconnect',
      ownerBotId: 'researcher',
      sleeping: true,
      livePorts: [],
      savedPorts: [9012],
      status: 'todo',
      running: false,
    },
    {
      id: 'wt-web-finops',
      projectId: 'ello-web',
      repoRelPath: 'client/packages/app',
      name: 'wt-usage-finops',
      displayName: 'Usage FinOps tokens',
      branch: 'feat/usage-finops',
      ownerBotId: null,
      sleeping: false,
      livePorts: [6006],
      status: 'in_progress',
      running: false,
    },
  ];
}

function defaultBotExtras(): Record<string, BotSidebarExtra> {
  return {
    'dev-lead': {
      paused: false,
      unread: false,
      archived: false,
      whoCanAsk: 'workspace',
    },
    'daily-brief': {
      paused: false,
      unread: false,
      archived: false,
      whoCanAsk: 'connectors',
    },
    researcher: {
      paused: false,
      unread: false,
      archived: false,
      whoCanAsk: 'only_you',
    },
    'qa-watch': {
      paused: true,
      unread: false,
      archived: false,
      whoCanAsk: 'only_you',
    },
  };
}

export interface WorkbenchWorktreesStore {
  nestedRepos: Record<string, NestedRepo[]>;
  worktrees: WorktreeItem[];
  botExtras: Record<string, BotSidebarExtra>;
  prefs: WorkbenchSidebarPrefs;
  handoffLog: {
    id: string;
    targetName: string;
    toBotId: string;
    instruction?: string;
    at: string;
  }[];
  toggleHideBotWorkspaces: () => void;
  toggleHidePausedBots: () => void;
  toggleHideSleepingWorktrees: () => void;
  createWorktrees: (input: CreateWorktreesInput) => WorktreeItem[];
  updateWorktreeDetails: (
    worktreeId: string,
    patch: WorktreeDetailsPatch,
  ) => void;
  toggleWorktreeSleep: (worktreeId: string) => void;
  handWorktreeToBot: (
    worktreeId: string,
    targetBotId: string,
    instruction?: string,
  ) => void;
  recordHandoff: (
    targetName: string,
    toBotId: string,
    instruction?: string,
  ) => void;
  toggleBotPaused: (botId: string) => void;
  toggleBotUnread: (botId: string) => void;
  setBotWhoCanAsk: (botId: string, whoCanAsk: BotWhoCanAsk) => void;
  archiveBot: (botId: string) => void;
  hardDeleteBot: (botId: string, reassignToBotId: string) => void;
  reset: () => void;
}

const DEFAULT_PREFS: WorkbenchSidebarPrefs = {
  hideBotWorkspaces: true,
  hidePausedBots: false,
  hideSleepingWorktrees: false,
};

const FALLBACK_EXTRA: BotSidebarExtra = {
  paused: false,
  unread: false,
  archived: false,
  whoCanAsk: 'only_you',
};

let seq = 1;

/** 管理工作树层次、嵌套子仓、去重开关与 Bot 暂停/移交/归档状态。 */
export const useWorkbenchWorktreesStore = create<WorkbenchWorktreesStore>(
  (set) => ({
    nestedRepos: structuredClone(DEFAULT_NESTED_REPOS),
    worktrees: defaultWorktrees(),
    botExtras: defaultBotExtras(),
    prefs: { ...DEFAULT_PREFS },
    handoffLog: [],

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

    createWorktrees: (input) => {
      const slug = input.name
        .trim()
        .toLowerCase()
        .replace(/[^a-z0-9-_]+/g, '-')
        .replace(/^-+|-+$/g, '');
      const safeName = slug || `wt-${seq}`;
      const created: WorktreeItem[] = input.repos.map((repoRelPath) => {
        const id = `wt-created-${seq++}`;
        const suffix =
          input.repos.length > 1 && repoRelPath !== '.'
            ? ` (${repoRelPath.split('/').pop() ?? repoRelPath})`
            : '';
        return {
          id,
          projectId: input.projectId,
          repoRelPath,
          name: safeName,
          displayName: `${input.name.trim()}${suffix}`,
          branch: `${input.baseBranch.trim() || 'feat'}/${safeName}`,
          ownerBotId: input.ownerBotId,
          sleeping: false,
          livePorts: [],
          status: 'todo',
          running: false,
        };
      });
      set((state) => ({
        worktrees: [...created, ...state.worktrees],
      }));
      return created;
    },

    updateWorktreeDetails: (worktreeId, patch) => {
      set((state) => ({
        worktrees: state.worktrees.map((wt) => {
          if (wt.id !== worktreeId) return wt;
          return {
            ...wt,
            displayName:
              patch.displayName !== undefined
                ? patch.displayName.trim() || undefined
                : wt.displayName,
            tag:
              patch.tag !== undefined ? patch.tag.trim() || undefined : wt.tag,
            linkedPr:
              patch.linkedPr !== undefined
                ? patch.linkedPr.trim().replace(/^#/, '') || undefined
                : wt.linkedPr,
            notes:
              patch.notes !== undefined
                ? patch.notes.trim() || undefined
                : wt.notes,
            status: patch.status ?? wt.status,
          };
        }),
      }));
    },

    toggleWorktreeSleep: (worktreeId) => {
      set((state) => ({
        worktrees: state.worktrees.map((wt) => {
          if (wt.id !== worktreeId) return wt;
          if (!wt.sleeping) {
            return {
              ...wt,
              sleeping: true,
              running: false,
              savedPorts: wt.livePorts,
              livePorts: [],
            };
          }
          return {
            ...wt,
            sleeping: false,
            livePorts: wt.savedPorts ?? wt.livePorts,
            savedPorts: undefined,
          };
        }),
      }));
    },

    handWorktreeToBot: (worktreeId, targetBotId, instruction) => {
      set((state) => {
        const target = state.worktrees.find((wt) => wt.id === worktreeId);
        return {
          worktrees: state.worktrees.map((wt) =>
            wt.id === worktreeId ? { ...wt, ownerBotId: targetBotId } : wt,
          ),
          handoffLog: [
            {
              id: `ho-${seq++}`,
              targetName: target?.displayName ?? target?.name ?? worktreeId,
              toBotId: targetBotId,
              instruction: instruction?.trim() || undefined,
              at: new Date().toISOString(),
            },
            ...state.handoffLog,
          ],
        };
      });
    },

    recordHandoff: (targetName, toBotId, instruction) => {
      set((state) => ({
        handoffLog: [
          {
            id: `ho-${seq++}`,
            targetName,
            toBotId,
            instruction: instruction?.trim() || undefined,
            at: new Date().toISOString(),
          },
          ...state.handoffLog,
        ],
      }));
    },

    toggleBotPaused: (botId) => {
      set((state) => {
        const current = state.botExtras[botId] ?? FALLBACK_EXTRA;
        return {
          botExtras: {
            ...state.botExtras,
            [botId]: { ...current, paused: !current.paused },
          },
        };
      });
    },

    toggleBotUnread: (botId) => {
      set((state) => {
        const current = state.botExtras[botId] ?? FALLBACK_EXTRA;
        return {
          botExtras: {
            ...state.botExtras,
            [botId]: { ...current, unread: !current.unread },
          },
        };
      });
    },

    setBotWhoCanAsk: (botId, whoCanAsk) => {
      set((state) => {
        const current = state.botExtras[botId] ?? FALLBACK_EXTRA;
        return {
          botExtras: {
            ...state.botExtras,
            [botId]: { ...current, whoCanAsk },
          },
        };
      });
    },

    archiveBot: (botId) => {
      set((state) => {
        const current = state.botExtras[botId] ?? FALLBACK_EXTRA;
        return {
          botExtras: {
            ...state.botExtras,
            [botId]: { ...current, paused: true, archived: true },
          },
        };
      });
    },

    hardDeleteBot: (botId, reassignToBotId) => {
      set((state) => {
        const nextExtras = { ...state.botExtras };
        const { [botId]: _removed, ...restExtras } = nextExtras;
        return {
          botExtras: restExtras,
          worktrees: state.worktrees.map((wt) =>
            wt.ownerBotId === botId
              ? { ...wt, ownerBotId: reassignToBotId }
              : wt,
          ),
        };
      });
    },

    reset: () => {
      set({
        nestedRepos: structuredClone(DEFAULT_NESTED_REPOS),
        worktrees: defaultWorktrees(),
        botExtras: defaultBotExtras(),
        prefs: { ...DEFAULT_PREFS },
        handoffLog: [],
      });
    },
  }),
);

/** 返回某个 Bot 归属的可见工作树列表（响应隐藏休眠工作树开关）。 */
export function getVisibleWorktreesForBot(
  botId: string,
  worktrees: readonly WorktreeItem[],
  prefs: WorkbenchSidebarPrefs,
): WorktreeItem[] {
  return worktrees.filter((wt) => {
    if (wt.ownerBotId !== botId) return false;
    if (prefs.hideSleepingWorktrees && wt.sleeping) return false;
    return true;
  });
}

/** 返回某个项目下的可见工作树列表（当 hideBotWorkspaces 开启时去重归属 Bot 的工作树）。 */
export function getVisibleWorktreesForProject(
  projectId: string,
  worktrees: readonly WorktreeItem[],
  prefs: WorkbenchSidebarPrefs,
): WorktreeItem[] {
  return worktrees.filter((wt) => {
    if (wt.projectId !== projectId) return false;
    if (prefs.hideBotWorkspaces && wt.ownerBotId !== null) return false;
    if (prefs.hideSleepingWorktrees && wt.sleeping) return false;
    return true;
  });
}

/** 获取项目下自动发现的嵌套 Git 仓库；未知项目默认返回根仓本身。 */
export function getNestedReposForProject(
  projectId: string,
  projectName: string,
  nestedRepos: Record<string, NestedRepo[]>,
): NestedRepo[] {
  const known = nestedRepos[projectId];
  if (known && known.length > 0) return known;
  return [
    {
      relPath: '.',
      name: projectName,
      defaultBranch: 'main',
      dirtyCount: 0,
    },
  ];
}

/** 获取指定 Bot 的扩展状态。 */
export function getBotExtra(
  botExtras: Record<string, BotSidebarExtra>,
  botId: string,
): BotSidebarExtra {
  return botExtras[botId] ?? FALLBACK_EXTRA;
}
