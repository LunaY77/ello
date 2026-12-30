import { useQueries, useQuery, useQueryClient } from '@tanstack/react-query';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import type {
  BotConfigConnectorItem,
  BotConfigFolderOption,
  BotConfigHarnessOption,
  BotConfigMemoryFact,
  BotConfigModelOption,
  BotConfigProfile,
  BotConfigProfilePatch,
  BotConfigProjectAccessRole,
  BotConfigProjectItem,
  BotConfigProjectMemory,
  BotConfigSkillItem,
  BotConfigTidyReceipt,
  BotConfigTopicNote,
  BotConfigTransferOption,
} from '../components/bot-config-types';

import {
  buildBotConfigConnectors,
  buildTransferTargetOptions,
  computeNextAllowedSkills,
  computeNextGitHubPolicy,
  deriveTopicDescription,
  GITHUB_POLICY_VIRTUAL_CONNECTOR_ID,
  isAllowedAvatarMime,
  isRetryableBotRevisionConflict,
  KEEP_READONLY_TRANSFER_ID,
  mapBotFoldersToOptions,
  mapBotToConfigProfile,
  mapHarnessesToConfigOptions,
  mapHarnessesToModelOptions,
  mapProfilePatchToUpdateBotInput,
  mapProjectMemoryToConfigItems,
  mapProjectsToConfigItems,
  mapSkillsToConfigItems,
  mapTopicNotesToConfigItems,
  MAX_AVATAR_BYTES,
  mergeProfilePatch,
  parseMemoryIndexFacts,
  sanitizeBotAvatarRef,
  stripMdSuffix,
  validateMemoryTopicSlug,
} from './bot-config-mappers';

import {
  extractMemoryCandidateFromInbox,
  type MemoryCandidateData,
} from '@/features/approvals';
import {
  queryKeys,
  useBotDetail,
  useBotFolders,
  useBotMemory,
  useBotMemoryTidyRuns,
  useBots,
  useBotSoul,
  useConnectors,
  useHarnesses,
  useProjects,
  useShell,
  useSkills,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import {
  ApiError,
  type Bot,
  type BotDetail,
  type DeleteBotResult,
  type GitHubConnectorPolicy,
  type GitHubConnectorStatusView,
  type MemoryTopicDetail,
  type MemoryTopicItem,
  type MemoryType,
  type ProjectMemoryList,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import type { LocalizedText } from '@/lib/i18n';
import { getWorkbenchActions } from '@/store/workbench';

/** Bot 只读派生 `MEMORY.md` 索引文档与强 ETag（对齐 `GET /v1/bots/{bot_id}/memory-index`）。 */
export interface LiveBotMemoryIndexDocument {
  readonly bot_id: string;
  readonly content: string;
  readonly etag: string;
  readonly updated_at: string;
}

/** 新建主题笔记输入契约（支持 Bot 私有记忆与已授权 `member` 项目共享记忆）。 */
export interface CreateTopicNoteInput {
  readonly scope?: 'bot' | 'project';
  readonly projectId?: string;
  readonly slug: string;
  readonly type: MemoryType;
  readonly description: string;
  readonly body: string;
  readonly locked: boolean;
}

/** `useLiveBotConfig` 返回的完整响应式视图模型与写入句柄。 */
export interface LiveBotConfigState {
  readonly status: 'loading' | 'error' | 'ready';
  readonly errorMessage: string | null;
  readonly retry: () => void;
  readonly profile: BotConfigProfile | null;
  readonly folders: readonly BotConfigFolderOption[];
  readonly harnesses: readonly BotConfigHarnessOption[];
  readonly models: readonly BotConfigModelOption[];
  readonly projects: readonly BotConfigProjectItem[];
  readonly connectors: readonly BotConfigConnectorItem[];
  readonly skills: readonly BotConfigSkillItem[];
  readonly soulContent: string;
  readonly memoryFacts: readonly BotConfigMemoryFact[];
  readonly memoryLastTidiedLabel: LocalizedText;
  readonly memoryTidyReceipt: BotConfigTidyReceipt | null;
  readonly memoryCandidates: readonly MemoryCandidateData[];
  readonly topicNotes: readonly BotConfigTopicNote[];
  readonly projectMemories: readonly BotConfigProjectMemory[];
  readonly transferTargets: readonly BotConfigTransferOption[];
  readonly updateProfile: (patch: BotConfigProfilePatch) => Promise<void>;
  readonly uploadAvatar: (file?: File) => void;
  readonly deleteBot: (transferTargetId: string) => Promise<void>;
  readonly toggleProjectGrant: (
    projectId: string,
    linked: boolean,
  ) => Promise<void>;
  readonly changeProjectAccessRole: (
    projectId: string,
    role: BotConfigProjectAccessRole,
  ) => Promise<void>;
  readonly toggleConnectorAcl: (
    connectorId: string,
    allowed: boolean,
  ) => Promise<void>;
  readonly toggleSkill: (skillId: string, enabled: boolean) => Promise<void>;
  readonly saveSoul: (nextContent: string) => Promise<void>;
  readonly forgetMemoryFact: (factId: string) => Promise<void>;
  readonly restoreMemoryFact: (
    fact: BotConfigMemoryFact,
    index: number,
  ) => Promise<void>;
  readonly tidyMemory: () => Promise<void>;
  readonly undoTidyMemory: (runId: string) => Promise<void>;
  readonly rebuildMemory: () => Promise<void>;
  readonly createTopicNote: (input: CreateTopicNoteInput) => Promise<void>;
  readonly saveTopicNote: (slug: string, nextContent: string) => Promise<void>;
  readonly archiveTopicNote: (slug: string) => Promise<void>;
  readonly restoreTopicNote: (slug: string) => Promise<void>;
  readonly deleteTopicNote: (slug: string) => Promise<void>;
  readonly toggleTopicLock: (slug: string, locked: boolean) => Promise<void>;
  readonly saveProjectMemory: (
    projectId: string,
    slug: string,
    nextContent: string,
  ) => Promise<void>;
  readonly archiveProjectMemory: (
    projectId: string,
    slug: string,
  ) => Promise<void>;
}

interface PatchWaiter {
  readonly resolve: () => void;
  readonly reject: (err: unknown) => void;
}

/** 按 `botId` 物理隔离的 Bot Revision 变更通道，彻底杜绝切换 `botId` 时的异步回包串台。 */
interface BotMutationLane {
  bot: Bot | null;
  latestRevision: number;
  queue: Promise<void>;
  pendingPatch: BotConfigProfilePatch | null;
  pendingPatchWaiters: PatchWaiter[];
  patchFlushing: boolean;
  pendingSkillOpsCount: number;
  optimisticAllowedSkills: readonly string[] | null;
}

/** 按 `botId` 隔离的 `SOUL.md` ETag 与串行保存通道，防止连按 `⌘S` 自撞 409。 */
interface SoulLane {
  etag: string;
  queue: Promise<void>;
  inFlightCount: number;
}

const MEMORY_TIDY_POLL_INTERVAL_MS = 150;
const MEMORY_TIDY_MAX_ATTEMPTS = 40;
const BOT_LIST_PAGE_SIZE = 200;
const MAX_BOT_LIST_PAGES = 100;

/**
 * 按 `cursor` 分页拉取全部未归档 Bot 列表，用于在 GitHub `mode="all"` 转 `mode="allowlist"` 时
 * 保留所有其余活跃 Bot 权限，避免单页 `limit=100` 截断导致第 101 个以后 Bot 被静默撤销授权。
 */
async function fetchAllNonArchivedBots(
  api: NonNullable<ReturnType<typeof useShell>>['api'],
): Promise<Bot[]> {
  const collected: Bot[] = [];
  const seenIds = new Set<string>();
  let cursor: string | undefined = undefined;

  for (let pageIdx = 0; pageIdx < MAX_BOT_LIST_PAGES; pageIdx += 1) {
    const page = await api.listBots({
      include_paused: true,
      include_archived: false,
      limit: BOT_LIST_PAGE_SIZE,
      ...(cursor ? { cursor } : {}),
    });
    for (const item of page.items) {
      if (!item.archived_at && !seenIds.has(item.id)) {
        seenIds.add(item.id);
        collected.push(item);
      }
    }
    if (!page.has_more || !page.next_cursor || page.next_cursor === cursor) {
      break;
    }
    cursor = page.next_cursor;
  }

  return collected;
}

/**
 * 生产级 Bot 配置页实时数据与变更 Hook：
 * 将 `BotConfigView` 全部 6 个分区完整接线至真实 Go 控制面 API：
 * - 按 `botId` 独立通道串行化所有 Revision/ETag 写入，切换 `botId` 零异步串台；
 * - 精准识别可重试版本冲突（`common.revision_conflict`），严禁盲目重试 `common.conflict` 等非版本 409；
 * - GitHub 策略双路径（全量分页 `mode="all" -> "allowlist"` + 串行队列 + 失败归 `null` 不锁死）与
 *   飞书 ACL 路径（按连接器串行队列）严格分治，杜绝双击竞态与误删 404；
 * - `SOUL.md`、`MEMORY.md` 索引遗忘/6s 撤销与 `memory/*.md` 主题笔记全链路带串行互斥与 ETag/Revision 保护。
 */
export function useLiveBotConfig(
  botId: string,
  options: { readonly onDeleted?: (deletedBotId: string) => void } = {},
): LiveBotConfigState {
  const { onDeleted } = options;
  const { pick } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();

  const botDetailQuery = useBotDetail(botId);
  const { bots: allBots } = useBots({ include_paused: true });
  const { folders: rawFolders } = useBotFolders();
  const { harnesses: rawHarnesses } = useHarnesses();
  const { projects: rawProjects } = useProjects();
  const { connectors: rawConnectors } = useConnectors();
  const { skills: rawSkills } = useSkills({ bot_id: botId }, Boolean(botId));
  const soulQuery = useBotSoul(botId);
  const botMemoryQuery = useBotMemory(botId, { includeArchived: true });
  const tidyRunsQuery = useBotMemoryTidyRuns(botId);

  const memoryCandidatesQuery = useQuery({
    queryKey: ['inbox', 'memory-candidates', 'bot', botId] as const,
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('Disconnected');
      return shell.api.listInbox(
        {
          state: 'pending',
          kind: 'memory_candidate',
          bot_id: botId,
          limit: 20,
        },
        signal,
      );
    },
    enabled: shell !== null && Boolean(botId),
    staleTime: 10_000,
  });

  const bot =
    (botDetailQuery.data?.id === botId ? botDetailQuery.data : null) ??
    allBots.find((item) => item.id === botId) ??
    null;

  // GitHub 策略独立查询（数据库尚无 kind="github" 行时也可直接读取默认 mode="all"）
  const githubPolicyQuery = useQuery<GitHubConnectorPolicy>({
    queryKey: ['connectors', 'github', 'policy'],
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('Disconnected');
      return shell.api.getGitHubConnectorPolicy(signal);
    },
    enabled: shell !== null,
    staleTime: 30_000,
  });

  const githubConnector = useMemo(
    () => rawConnectors.find((conn) => conn.kind === 'github') ?? null,
    [rawConnectors],
  );

  const githubStatusQuery = useQuery<GitHubConnectorStatusView>({
    queryKey: [
      'connectors',
      githubConnector?.id ?? '',
      'github',
      'status',
    ] as const,
    queryFn: ({ signal }) => {
      if (!shell || !githubConnector) throw new Error('Disconnected');
      return shell.api.getGitHubConnectorStatus(githubConnector.id, signal);
    },
    enabled: shell !== null && githubConnector !== null,
    staleTime: 30_000,
  });

  // 只读派生 MEMORY.md 索引原文与强 ETag
  const memoryIndexQuery = useQuery<LiveBotMemoryIndexDocument>({
    queryKey: queryKeys.botMemoryIndex(botId),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('Disconnected');
      return shell.api.getBotMemoryIndex(botId, signal);
    },
    enabled: shell !== null && Boolean(botId),
  });

  // 拉取每篇主题笔记完整 Markdown 正文（GET /v1/bots/{id}/memory/{topic}）
  const topicItems = useMemo(
    () => botMemoryQuery.data?.items ?? [],
    [botMemoryQuery.data?.items],
  );
  const topicDetailQueries = useQueries({
    queries: topicItems.map((item) => ({
      queryKey: queryKeys.botMemoryTopic(botId, item.name),
      queryFn: ({ signal }: { signal: AbortSignal }) => {
        if (!shell) throw new Error('Disconnected');
        return shell.api.getBotMemoryTopic(botId, item.name, signal);
      },
      enabled: shell !== null && Boolean(botId),
      staleTime: 30_000,
    })),
  });

  const topicDetailsByName = useMemo(() => {
    const map = new Map<string, MemoryTopicDetail>();
    topicItems.forEach((item, idx) => {
      const detail = topicDetailQueries[idx]?.data;
      if (detail) {
        map.set(item.name, detail);
      }
    });
    return map;
  }, [topicItems, topicDetailQueries]);

  // 拉取已授权项目的共享记忆清单与正文（GET /v1/projects/{project_id}/memory[/{topic}]）
  const linkedProjectIds = useMemo(() => {
    if (!bot) return [] as string[];
    const ids = new Set<string>(bot.project_ids);
    for (const grant of bot.projects) {
      ids.add(grant.project_id);
    }
    return Array.from(ids);
  }, [bot]);

  const projectAccessRoleById = useMemo(() => {
    const map = new Map<string, BotConfigProjectAccessRole>();
    if (!bot) return map;
    for (const grant of bot.projects) {
      map.set(grant.project_id, grant.access_role);
    }
    return map;
  }, [bot]);

  const projectMemoryListQueries = useQueries({
    queries: linkedProjectIds.map((projectId) => ({
      queryKey: ['project', projectId, 'memory'] as const,
      queryFn: async ({ signal }: { signal: AbortSignal }) => {
        if (!shell) throw new Error('Disconnected');
        try {
          return await shell.api.listProjectMemory(
            projectId,
            { limit: 50 },
            signal,
          );
        } catch (err) {
          if (err instanceof ApiError && err.status === 404) {
            return {
              project_id: projectId,
              items: [],
              problems: [],
              has_more: false,
            } satisfies ProjectMemoryList;
          }
          throw err;
        }
      },
      enabled: shell !== null,
      staleTime: 30_000,
    })),
  });

  const projectTopicRefs = useMemo(() => {
    const projectNameById = new Map<string, string>();
    for (const proj of rawProjects) {
      projectNameById.set(proj.id, proj.name);
    }
    const refs: {
      readonly projectId: string;
      readonly projectName: string;
      readonly writable: boolean;
      readonly item: MemoryTopicItem;
    }[] = [];
    linkedProjectIds.forEach((projectId, idx) => {
      const list = projectMemoryListQueries[idx]?.data;
      if (!list) return;
      const projectName = projectNameById.get(projectId) ?? projectId;
      const writable = projectAccessRoleById.get(projectId) === 'member';
      for (const item of list.items) {
        refs.push({ projectId, projectName, writable, item });
      }
    });
    return refs;
  }, [
    linkedProjectIds,
    projectAccessRoleById,
    projectMemoryListQueries,
    rawProjects,
  ]);

  const projectTopicDetailQueries = useQueries({
    queries: projectTopicRefs.map((ref) => ({
      queryKey: [
        'project',
        ref.projectId,
        'memory',
        'topic',
        ref.item.name,
      ] as const,
      queryFn: async ({ signal }: { signal: AbortSignal }) => {
        if (!shell) throw new Error('Disconnected');
        try {
          return await shell.api.getProjectMemoryTopic(
            ref.projectId,
            ref.item.name,
            signal,
          );
        } catch (err) {
          if (err instanceof ApiError && err.status === 404) {
            return undefined;
          }
          throw err;
        }
      },
      enabled: shell !== null,
      staleTime: 30_000,
    })),
  });

  // ---- 乐观叠加层与按 Bot/资源隔离的并发串行通道 ----
  const [optimisticProfilePatch, setOptimisticProfilePatch] =
    useState<BotConfigProfilePatch | null>(null);
  const [optimisticAllowedSkills, setOptimisticAllowedSkills] = useState<
    readonly string[] | null
  >(null);
  const [optimisticGithubPolicy, setOptimisticGithubPolicy] =
    useState<GitHubConnectorPolicy | null>(null);
  const [optimisticFeishuAcl, setOptimisticFeishuAcl] = useState<
    Readonly<Record<string, boolean>>
  >({});

  const mountedRef = useRef(true);
  const trackedBotIdRef = useRef(botId);
  const rawSkillsRef = useRef(rawSkills);
  const allBotsRef = useRef(allBots);
  rawSkillsRef.current = rawSkills;
  allBotsRef.current = allBots;

  const botLanesRef = useRef(new Map<string, BotMutationLane>());
  const soulLanesRef = useRef(new Map<string, SoulLane>());
  const topicOpsQueuesRef = useRef(new Map<string, Promise<void>>());
  const tidyingBotsRef = useRef(new Set<string>());

  const githubPolicyQueueRef = useRef<Promise<void>>(Promise.resolve());
  const githubPolicyPendingCountRef = useRef(0);
  const optimisticGithubPolicyRef = useRef<GitHubConnectorPolicy | null>(null);
  const latestGithubPolicyRef = useRef<GitHubConnectorPolicy | null>(null);

  const feishuAclQueuesRef = useRef(new Map<string, Promise<void>>());
  const feishuPendingCountsRef = useRef(new Map<string, number>());

  const getBotLane = useCallback((targetBotId: string): BotMutationLane => {
    let lane = botLanesRef.current.get(targetBotId);
    if (!lane) {
      lane = {
        bot: null,
        latestRevision: 1,
        queue: Promise.resolve(),
        pendingPatch: null,
        pendingPatchWaiters: [],
        patchFlushing: false,
        pendingSkillOpsCount: 0,
        optimisticAllowedSkills: null,
      };
      botLanesRef.current.set(targetBotId, lane);
    }
    return lane;
  }, []);

  const getSoulLane = useCallback((targetBotId: string): SoulLane => {
    let lane = soulLanesRef.current.get(targetBotId);
    if (!lane) {
      lane = {
        etag: '',
        queue: Promise.resolve(),
        inFlightCount: 0,
      };
      soulLanesRef.current.set(targetBotId, lane);
    }
    return lane;
  }, []);

  if (trackedBotIdRef.current !== botId) {
    trackedBotIdRef.current = botId;
  }

  // 仅当数据归属当前 botId 且版本号不倒退时同步到对应通道
  const activeLane = getBotLane(botId);
  if (
    bot &&
    bot.id === botId &&
    (!activeLane.bot ||
      activeLane.bot.id !== botId ||
      bot.revision >= activeLane.bot.revision)
  ) {
    activeLane.bot = bot;
    if (bot.revision > activeLane.latestRevision) {
      activeLane.latestRevision = bot.revision;
    }
  }

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    const lane = getBotLane(botId);
    setOptimisticProfilePatch(null);
    setOptimisticAllowedSkills(lane.optimisticAllowedSkills);
    setOptimisticFeishuAcl({});
  }, [botId, getBotLane]);

  useEffect(() => {
    if (githubPolicyQuery.data && githubPolicyPendingCountRef.current === 0) {
      latestGithubPolicyRef.current = githubPolicyQuery.data;
    }
  }, [githubPolicyQuery.data]);

  useEffect(() => {
    if (soulQuery.data?.etag !== undefined) {
      const soulLane = getSoulLane(botId);
      if (soulLane.inFlightCount === 0) {
        soulLane.etag = soulQuery.data.etag;
      }
    }
  }, [botId, getSoulLane, soulQuery.data?.etag]);

  const invalidateBotQueriesFor = useCallback(
    async (targetBotId: string) => {
      await Promise.all([
        queryClient.invalidateQueries({
          queryKey: queryKeys.botDetail(targetBotId),
        }),
        queryClient.invalidateQueries({ queryKey: queryKeys.botsRoot() }),
        queryClient.invalidateQueries({ queryKey: queryKeys.bootstrap() }),
      ]);
    },
    [queryClient],
  );

  const invalidateMemoryQueriesFor = useCallback(
    async (targetBotId: string) => {
      await Promise.all([
        queryClient.invalidateQueries({
          queryKey: queryKeys.botMemory(targetBotId),
        }),
        queryClient.invalidateQueries({
          queryKey: queryKeys.botMemoryIndex(targetBotId),
        }),
        queryClient.invalidateQueries({
          queryKey: queryKeys.botMemoryTidyRuns(targetBotId),
        }),
        queryClient.invalidateQueries({
          queryKey: queryKeys.botDetail(targetBotId),
        }),
      ]);
    },
    [queryClient],
  );

  const enqueueBotRevisionMutation = useCallback(
    (
      targetBotId: string,
      execute: (currentBot: Bot, expectedRevision: number) => Promise<Bot>,
    ): Promise<Bot> => {
      const activeShell = shell;
      const lane = getBotLane(targetBotId);

      const nextTask = lane.queue.then(async (): Promise<Bot> => {
        if (!activeShell) {
          throw new Error('Disconnected');
        }
        let currentBot = lane.bot;
        if (!currentBot || currentBot.id !== targetBotId) {
          const cached = queryClient.getQueryData<BotDetail>(
            queryKeys.botDetail(targetBotId),
          );
          currentBot = cached ?? (await activeShell.api.getBot(targetBotId));
          lane.bot = currentBot;
          lane.latestRevision = Math.max(
            lane.latestRevision,
            currentBot.revision,
          );
        }
        const expected = Math.max(lane.latestRevision, currentBot.revision);

        const commitUpdated = async (updated: Bot): Promise<Bot> => {
          lane.latestRevision = Math.max(lane.latestRevision, updated.revision);
          lane.bot = updated;
          queryClient.setQueryData<BotDetail | undefined>(
            queryKeys.botDetail(targetBotId),
            (prev) => (prev ? { ...prev, ...updated } : prev),
          );
          await invalidateBotQueriesFor(targetBotId);
          return updated;
        };

        try {
          const updated = await execute(currentBot, expected);
          return await commitUpdated(updated);
        } catch (err) {
          if (isRetryableBotRevisionConflict(err)) {
            try {
              const fresh = await activeShell.api.getBot(targetBotId);
              lane.latestRevision = fresh.revision;
              lane.bot = fresh;
              const retried = await execute(fresh, fresh.revision);
              return await commitUpdated(retried);
            } catch (retryErr) {
              if (mountedRef.current) {
                toast.error(describeError(retryErr).text);
              }
              await invalidateBotQueriesFor(targetBotId).catch(() => undefined);
              throw retryErr;
            }
          }
          if (mountedRef.current) {
            toast.error(describeError(err).text);
          }
          await invalidateBotQueriesFor(targetBotId).catch(() => undefined);
          throw err;
        }
      });

      lane.queue = nextTask.then(
        () => undefined,
        () => undefined,
      );
      return nextTask;
    },
    [getBotLane, invalidateBotQueriesFor, queryClient, shell],
  );

  // 同批次合并快速输入的 PATCH 载荷，首包零延迟立即发送，在途期间新补丁自动合并为单次后续请求
  const flushPendingProfilePatchesFor = useCallback(
    (targetBotId: string) => {
      const activeShell = shell;
      const lane = getBotLane(targetBotId);
      if (!activeShell || lane.patchFlushing) return;
      const nextPatch = lane.pendingPatch;
      if (!nextPatch) return;

      lane.pendingPatch = null;
      const batchWaiters = lane.pendingPatchWaiters;
      lane.pendingPatchWaiters = [];
      lane.patchFlushing = true;

      const apiPatch = mapProfilePatchToUpdateBotInput(nextPatch);
      void enqueueBotRevisionMutation(
        targetBotId,
        (currentBot, expectedRevision) =>
          activeShell.api.updateBot(currentBot.id, {
            ...apiPatch,
            expected_revision: expectedRevision,
          }),
      ).then(
        () => {
          for (const waiter of batchWaiters) {
            waiter.resolve();
          }
          lane.patchFlushing = false;
          if (lane.pendingPatch) {
            flushPendingProfilePatchesFor(targetBotId);
          } else if (
            mountedRef.current &&
            trackedBotIdRef.current === targetBotId
          ) {
            setOptimisticProfilePatch(null);
          }
        },
        (err: unknown) => {
          for (const waiter of batchWaiters) {
            waiter.reject(err);
          }
          lane.patchFlushing = false;
          if (lane.pendingPatch) {
            flushPendingProfilePatchesFor(targetBotId);
          } else if (
            mountedRef.current &&
            trackedBotIdRef.current === targetBotId
          ) {
            setOptimisticProfilePatch(null);
          }
        },
      );
    },
    [enqueueBotRevisionMutation, getBotLane, shell],
  );

  const updateProfileForBot = useCallback(
    (targetBotId: string, patch: BotConfigProfilePatch): Promise<void> => {
      const lane = getBotLane(targetBotId);
      if (!shell || !lane.bot || lane.bot.id !== targetBotId) {
        return Promise.reject(new Error('Bot is not ready'));
      }
      if (mountedRef.current && trackedBotIdRef.current === targetBotId) {
        setOptimisticProfilePatch((prev) =>
          prev ? mergeProfilePatch(prev, patch) : patch,
        );
      }
      lane.pendingPatch = lane.pendingPatch
        ? mergeProfilePatch(lane.pendingPatch, patch)
        : patch;

      return new Promise<void>((resolve, reject) => {
        lane.pendingPatchWaiters.push({ resolve, reject });
        flushPendingProfilePatchesFor(targetBotId);
      });
    },
    [flushPendingProfilePatchesFor, getBotLane, shell],
  );

  const updateProfile = useCallback(
    (patch: BotConfigProfilePatch): Promise<void> =>
      updateProfileForBot(botId, patch),
    [botId, updateProfileForBot],
  );

  const uploadAvatar = useCallback(
    (file?: File) => {
      if (!file) return;
      const targetBotId = trackedBotIdRef.current;
      if (!file.type || !isAllowedAvatarMime(file.type)) {
        toast.error(
          pick({
            zh: '仅支持 PNG、JPEG、WebP 或 GIF 位图头像',
            en: 'Only PNG, JPEG, WebP, or GIF avatar images are supported',
          }),
        );
        return;
      }
      if (file.size <= 0) {
        toast.error(
          pick({
            zh: '头像文件不能为空',
            en: 'Avatar file cannot be empty',
          }),
        );
        return;
      }
      if (file.size > MAX_AVATAR_BYTES) {
        toast.error(
          pick({
            zh: '头像文件不能超过 2 MB',
            en: 'Avatar image must be 2 MB or smaller',
          }),
        );
        return;
      }
      const reader = new FileReader();
      reader.onload = () => {
        if (!mountedRef.current || trackedBotIdRef.current !== targetBotId) {
          return;
        }
        const sanitized =
          typeof reader.result === 'string'
            ? sanitizeBotAvatarRef(reader.result)
            : null;
        if (!sanitized) {
          toast.error(
            pick({
              zh: '头像文件内容不受支持或格式无效',
              en: 'Unsupported or invalid avatar image payload',
            }),
          );
          return;
        }
        void updateProfileForBot(targetBotId, { avatarRef: sanitized }).catch(
          () => undefined,
        );
      };
      reader.onerror = () => {
        if (mountedRef.current && trackedBotIdRef.current === targetBotId) {
          toast.error(
            pick({
              zh: '读取头像文件失败',
              en: 'Failed to read avatar file',
            }),
          );
        }
      };
      reader.readAsDataURL(file);
    },
    [pick, updateProfileForBot],
  );

  const deleteBot = useCallback(
    async (transferTargetId: string) => {
      const targetBotId = botId;
      const lane = getBotLane(targetBotId);
      if (!shell || !lane.bot) return;
      const targetId =
        transferTargetId === KEEP_READONLY_TRANSFER_ID
          ? ''
          : transferTargetId.trim();
      try {
        if (targetId) {
          await shell.api.deleteBot(targetBotId, {
            mode: 'hard',
            reassign_to_bot_id: targetId,
          });
        } else {
          await shell.api.requestJson<DeleteBotResult>(
            'DELETE',
            `/v1/bots/${encodeURIComponent(targetBotId)}?mode=hard&allow_orphan_archive=true`,
          );
        }
        getWorkbenchActions().removeBotSpace(targetBotId);
        // 仅在仍停留于被删 Bot 配置视图时触发路由退出，防止请求在途切页后反向劫持当前路由
        if (mountedRef.current && trackedBotIdRef.current === targetBotId) {
          toast.success(pick({ zh: '已删除 Bot', en: 'Bot deleted' }));
          onDeleted?.(targetBotId);
        }
        await queryClient.cancelQueries({
          queryKey: queryKeys.botDetail(targetBotId),
        });
        queryClient.removeQueries({
          queryKey: queryKeys.botDetail(targetBotId),
          type: 'inactive',
        });
        await Promise.all([
          queryClient.invalidateQueries({ queryKey: queryKeys.botsRoot() }),
          queryClient.invalidateQueries({ queryKey: queryKeys.bootstrap() }),
          queryClient.invalidateQueries({ queryKey: queryKeys.botFolders() }),
          queryClient.invalidateQueries({ queryKey: queryKeys.sessionsRoot() }),
        ]);
      } catch (err) {
        if (mountedRef.current) {
          toast.error(describeError(err).text);
        }
        throw err;
      }
    },
    [botId, getBotLane, onDeleted, pick, queryClient, shell],
  );

  const toggleProjectGrant = useCallback(
    async (projectId: string, linked: boolean) => {
      const targetBotId = botId;
      if (!shell) throw new Error('Disconnected');
      try {
        if (linked) {
          await shell.api.grantBotProject(targetBotId, projectId, 'member');
        } else {
          await shell.api.revokeBotProject(targetBotId, projectId);
        }
        await invalidateBotQueriesFor(targetBotId);
      } catch (err) {
        if (mountedRef.current) {
          toast.error(describeError(err).text);
        }
        throw err;
      }
    },
    [botId, invalidateBotQueriesFor, shell],
  );

  const changeProjectAccessRole = useCallback(
    async (projectId: string, role: BotConfigProjectAccessRole) => {
      const targetBotId = botId;
      if (!shell) throw new Error('Disconnected');
      try {
        await shell.api.grantBotProject(targetBotId, projectId, role);
        await invalidateBotQueriesFor(targetBotId);
      } catch (err) {
        if (mountedRef.current) {
          toast.error(describeError(err).text);
        }
        throw err;
      }
    },
    [botId, invalidateBotQueriesFor, shell],
  );

  // ---- 连接器双路径：GitHub 走 /v1/connectors/github/policy，飞书走 /v1/connectors/{cid}/bot-acl/{bot_id} ----
  const effectiveGithubPolicy: GitHubConnectorPolicy | null =
    optimisticGithubPolicy ?? githubPolicyQuery.data ?? null;

  const toggleConnectorAcl = useCallback(
    (connectorId: string, allowed: boolean): Promise<void> => {
      const targetBotId = botId;
      const activeShell = shell;
      if (!activeShell) return Promise.reject(new Error('Disconnected'));

      const isGitHubTarget =
        connectorId === GITHUB_POLICY_VIRTUAL_CONNECTOR_ID ||
        (githubConnector !== null && connectorId === githubConnector.id);

      if (isGitHubTarget) {
        githubPolicyPendingCountRef.current += 1;
        const previewBase =
          optimisticGithubPolicyRef.current ??
          queryClient.getQueryData<GitHubConnectorPolicy>([
            'connectors',
            'github',
            'policy',
          ]) ??
          latestGithubPolicyRef.current ??
          null;
        const previewPolicy = computeNextGitHubPolicy(
          previewBase,
          targetBotId,
          allowed,
          allBotsRef.current,
        );
        optimisticGithubPolicyRef.current = previewPolicy;
        setOptimisticGithubPolicy(previewPolicy);

        const task = githubPolicyQueueRef.current.then(async () => {
          try {
            const currentPolicy =
              queryClient.getQueryData<GitHubConnectorPolicy>([
                'connectors',
                'github',
                'policy',
              ]) ??
              latestGithubPolicyRef.current ??
              (await activeShell.api.getGitHubConnectorPolicy());

            // 从 mode="all" 切关闭单个 Bot 转 allowlist 时，按 cursor 翻页拉取全量未归档 Bot，
            // 防止受限于缓存或 limit=100 截断而误删第 101 个以后 Bot 的权限。
            const botsForAllowlist =
              !allowed && currentPolicy.mode === 'all'
                ? await fetchAllNonArchivedBots(activeShell.api)
                : allBotsRef.current;

            const nextPolicy = computeNextGitHubPolicy(
              currentPolicy,
              targetBotId,
              allowed,
              botsForAllowlist,
            );
            const saved =
              await activeShell.api.putGitHubConnectorPolicy(nextPolicy);
            latestGithubPolicyRef.current = saved;
            queryClient.setQueryData<GitHubConnectorPolicy>(
              ['connectors', 'github', 'policy'],
              saved,
            );
            await queryClient.invalidateQueries({
              queryKey: queryKeys.connectorsRoot(),
            });
          } catch (err) {
            if (mountedRef.current) {
              toast.error(describeError(err).text);
            }
            await Promise.all([
              queryClient.invalidateQueries({
                queryKey: ['connectors', 'github', 'policy'],
              }),
              queryClient.invalidateQueries({
                queryKey: queryKeys.connectorsRoot(),
              }),
            ]).catch(() => undefined);
            throw err;
          } finally {
            githubPolicyPendingCountRef.current = Math.max(
              0,
              githubPolicyPendingCountRef.current - 1,
            );
            if (githubPolicyPendingCountRef.current === 0) {
              optimisticGithubPolicyRef.current = null;
              if (mountedRef.current) {
                setOptimisticGithubPolicy(null);
              }
            }
          }
        });

        githubPolicyQueueRef.current = task.then(
          () => undefined,
          () => undefined,
        );
        return task;
      }

      // 飞书连接器路径：按连接器+Bot 串行排队调用 PUT / DELETE /v1/connectors/{cid}/bot-acl/{bot_id}
      const opKey = `${connectorId}\0${targetBotId}`;
      feishuPendingCountsRef.current.set(
        opKey,
        (feishuPendingCountsRef.current.get(opKey) ?? 0) + 1,
      );
      if (mountedRef.current && trackedBotIdRef.current === targetBotId) {
        setOptimisticFeishuAcl((prev) => ({ ...prev, [connectorId]: allowed }));
      }

      const prevQueue =
        feishuAclQueuesRef.current.get(opKey) ?? Promise.resolve();
      const task = prevQueue.then(async () => {
        try {
          if (allowed) {
            await activeShell.api.grantConnectorBotAcl(
              connectorId,
              targetBotId,
            );
          } else {
            await activeShell.api.revokeConnectorBotAcl(
              connectorId,
              targetBotId,
            );
          }
          await queryClient.invalidateQueries({
            queryKey: queryKeys.connectorsRoot(),
          });
        } catch (err) {
          if (mountedRef.current) {
            toast.error(describeError(err).text);
          }
          await queryClient
            .invalidateQueries({
              queryKey: queryKeys.connectorsRoot(),
            })
            .catch(() => undefined);
          throw err;
        } finally {
          const remaining = Math.max(
            0,
            (feishuPendingCountsRef.current.get(opKey) ?? 1) - 1,
          );
          if (remaining === 0) {
            feishuPendingCountsRef.current.delete(opKey);
            if (mountedRef.current && trackedBotIdRef.current === targetBotId) {
              setOptimisticFeishuAcl((prev) => {
                if (!(connectorId in prev)) return prev;
                return Object.fromEntries(
                  Object.entries(prev).filter(([key]) => key !== connectorId),
                );
              });
            }
          } else {
            feishuPendingCountsRef.current.set(opKey, remaining);
          }
        }
      });

      feishuAclQueuesRef.current.set(
        opKey,
        task.then(
          () => undefined,
          () => undefined,
        ),
      );
      return task;
    },
    [botId, githubConnector, queryClient, shell],
  );

  const toggleSkill = useCallback(
    (skillId: string, enabled: boolean): Promise<void> => {
      const targetBotId = botId;
      const activeShell = shell;
      const lane = getBotLane(targetBotId);
      const currentBot = lane.bot;
      if (!activeShell || !currentBot || currentBot.id !== targetBotId) {
        return Promise.reject(new Error('Bot is not ready'));
      }

      lane.pendingSkillOpsCount += 1;
      const nextOptimistic = computeNextAllowedSkills(
        rawSkillsRef.current,
        lane.optimisticAllowedSkills ?? currentBot.allowed_skills,
        skillId,
        enabled,
      );
      lane.optimisticAllowedSkills = nextOptimistic;
      if (mountedRef.current && trackedBotIdRef.current === targetBotId) {
        setOptimisticAllowedSkills(nextOptimistic);
      }

      // 在串行回调与 409 重试内均基于最新权威 activeBot.allowed_skills 做增量差集计算，防止丢改与覆写并发更新
      return enqueueBotRevisionMutation(
        targetBotId,
        (activeBot, expectedRevision) => {
          const nextAllowed = computeNextAllowedSkills(
            rawSkillsRef.current,
            activeBot.allowed_skills,
            skillId,
            enabled,
          );
          return activeShell.api.updateBot(activeBot.id, {
            allowed_skills: nextAllowed,
            expected_revision: expectedRevision,
          });
        },
      )
        .then(() => undefined)
        .finally(() => {
          lane.pendingSkillOpsCount = Math.max(
            0,
            lane.pendingSkillOpsCount - 1,
          );
          if (lane.pendingSkillOpsCount === 0) {
            lane.optimisticAllowedSkills = null;
            if (mountedRef.current && trackedBotIdRef.current === targetBotId) {
              setOptimisticAllowedSkills(null);
            }
          }
        });
    },
    [botId, enqueueBotRevisionMutation, getBotLane, shell],
  );

  const saveSoul = useCallback(
    (nextContent: string): Promise<void> => {
      const targetBotId = botId;
      const activeShell = shell;
      if (!activeShell) return Promise.reject(new Error('Disconnected'));
      const soulLane = getSoulLane(targetBotId);
      soulLane.inFlightCount += 1;

      const task = soulLane.queue.then(async () => {
        try {
          let etag = soulLane.etag;
          if (!etag) {
            const fresh = await activeShell.api.getBotSoul(targetBotId);
            etag = fresh.etag;
            soulLane.etag = fresh.etag;
          }
          const updated = await activeShell.api.putBotSoul(targetBotId, {
            content: nextContent,
            expected_etag: etag,
          });
          soulLane.etag = updated.etag;
          queryClient.setQueryData(queryKeys.botSoul(targetBotId), updated);
          await Promise.all([
            queryClient.invalidateQueries({
              queryKey: queryKeys.botDetail(targetBotId),
            }),
            queryClient.invalidateQueries({
              queryKey: queryKeys.botPromptPreview(targetBotId),
            }),
          ]);
        } catch (err) {
          if (err instanceof ApiError && err.status === 409) {
            soulLane.etag = '';
            await queryClient
              .invalidateQueries({
                queryKey: queryKeys.botSoul(targetBotId),
              })
              .catch(() => undefined);
          }
          if (mountedRef.current) {
            toast.error(describeError(err).text);
          }
          throw err;
        } finally {
          soulLane.inFlightCount = Math.max(0, soulLane.inFlightCount - 1);
        }
      });

      soulLane.queue = task.then(
        () => undefined,
        () => undefined,
      );
      return task;
    },
    [botId, getSoulLane, queryClient, shell],
  );

  // ---- MEMORY.md 只读派生索引：点击遗忘/归档直接调用真实 archive / restore API ----
  const parsedMemoryEntries = useMemo(
    () => parseMemoryIndexFacts(memoryIndexQuery.data?.content ?? ''),
    [memoryIndexQuery.data?.content],
  );

  const enqueueTopicOp = useCallback(
    (
      targetBotId: string,
      topicName: string,
      operation: () => Promise<void>,
    ): Promise<void> => {
      const key = `${targetBotId}\0${topicName}`;
      const prev = topicOpsQueuesRef.current.get(key) ?? Promise.resolve();
      const next = prev.then(operation);
      topicOpsQueuesRef.current.set(
        key,
        next.then(
          () => undefined,
          () => undefined,
        ),
      );
      return next;
    },
    [],
  );

  const archiveTopicNote = useCallback(
    (slug: string): Promise<void> => {
      const targetBotId = botId;
      const activeShell = shell;
      if (!activeShell) return Promise.reject(new Error('Disconnected'));
      const topicName = stripMdSuffix(slug);

      return enqueueTopicOp(targetBotId, topicName, async () => {
        try {
          const cachedDetail = queryClient.getQueryData<MemoryTopicDetail>(
            queryKeys.botMemoryTopic(targetBotId, topicName),
          );
          const summary = topicItems.find((item) => item.name === topicName);
          const revision = cachedDetail?.revision ?? summary?.revision;
          const archived = await activeShell.api.archiveBotMemoryTopic(
            targetBotId,
            topicName,
            revision ? { expected_revision: revision } : {},
          );
          queryClient.setQueryData(
            queryKeys.botMemoryTopic(targetBotId, topicName),
            archived,
          );
          await invalidateMemoryQueriesFor(targetBotId);
        } catch (err) {
          if (mountedRef.current) {
            toast.error(describeError(err).text);
          }
          throw err;
        }
      });
    },
    [
      botId,
      enqueueTopicOp,
      invalidateMemoryQueriesFor,
      queryClient,
      shell,
      topicItems,
    ],
  );

  const restoreTopicNote = useCallback(
    (slug: string): Promise<void> => {
      const targetBotId = botId;
      const activeShell = shell;
      if (!activeShell) return Promise.reject(new Error('Disconnected'));
      const topicName = stripMdSuffix(slug);

      return enqueueTopicOp(targetBotId, topicName, async () => {
        try {
          const cachedDetail = queryClient.getQueryData<MemoryTopicDetail>(
            queryKeys.botMemoryTopic(targetBotId, topicName),
          );
          const summary = topicItems.find((item) => item.name === topicName);
          const revision = cachedDetail?.revision ?? summary?.revision;
          const restored = await activeShell.api.restoreBotMemoryTopic(
            targetBotId,
            topicName,
            revision ? { expected_revision: revision } : {},
          );
          queryClient.setQueryData(
            queryKeys.botMemoryTopic(targetBotId, topicName),
            restored,
          );
          await invalidateMemoryQueriesFor(targetBotId);
        } catch (err) {
          if (mountedRef.current) {
            toast.error(describeError(err).text);
          }
          throw err;
        }
      });
    },
    [
      botId,
      enqueueTopicOp,
      invalidateMemoryQueriesFor,
      queryClient,
      shell,
      topicItems,
    ],
  );

  const forgetMemoryFact = useCallback(
    (factId: string): Promise<void> => {
      const entry = parsedMemoryEntries.find((item) => item.fact.id === factId);
      const slug = entry?.fact.topicSlug;
      if (!slug) {
        return Promise.resolve();
      }
      return archiveTopicNote(slug);
    },
    [archiveTopicNote, parsedMemoryEntries],
  );

  const restoreMemoryFact = useCallback(
    (fact: BotConfigMemoryFact): Promise<void> => {
      if (!fact.topicSlug) {
        return Promise.resolve();
      }
      return restoreTopicNote(fact.topicSlug);
    },
    [restoreTopicNote],
  );

  const rebuildMemory = useCallback(async () => {
    const targetBotId = botId;
    if (!shell) return;
    try {
      const res = await shell.api.rebuildBotMemory(targetBotId);
      await invalidateMemoryQueriesFor(targetBotId);
      if (mountedRef.current && trackedBotIdRef.current === targetBotId) {
        toast.success(
          pick({
            zh: `已重建记忆索引（${res.topics_indexed} 篇专题，${res.chunks_indexed} 个检索块）`,
            en: `Rebuilt memory index (${res.topics_indexed} topics, ${res.chunks_indexed} chunks)`,
          }),
        );
      }
    } catch (err) {
      if (mountedRef.current) {
        toast.error(describeError(err).text);
      }
    }
  }, [botId, invalidateMemoryQueriesFor, pick, shell]);

  const tidyMemory = useCallback(async () => {
    const targetBotId = botId;
    if (!shell || tidyingBotsRef.current.has(targetBotId)) return;
    tidyingBotsRef.current.add(targetBotId);
    try {
      const triggered = await shell.api.triggerBotMemoryTidy(targetBotId);
      let run = await shell.api.getBotMemoryTidyRun(
        targetBotId,
        triggered.tidy_run_id,
      );
      let attempts = 0;
      while (
        mountedRef.current &&
        run.status === 'running' &&
        attempts < MEMORY_TIDY_MAX_ATTEMPTS
      ) {
        await new Promise<void>((resolve) => {
          window.setTimeout(resolve, MEMORY_TIDY_POLL_INTERVAL_MS);
        });
        run = await shell.api.getBotMemoryTidyRun(
          targetBotId,
          triggered.tidy_run_id,
        );
        attempts += 1;
      }
      await invalidateMemoryQueriesFor(targetBotId);
      if (!mountedRef.current || trackedBotIdRef.current !== targetBotId) {
        return;
      }
      if (run.status === 'failed') {
        toast.error(
          pick({ zh: '整理记忆索引失败', en: 'Memory index tidy failed' }),
        );
      } else {
        toast.success(
          pick({
            zh: `已整理记忆（扫描 ${run.sessions_scanned} 次会话，更新 ${run.changes_count} 处）`,
            en: `Memory tidied (${run.sessions_scanned} sessions, ${run.changes_count} changes)`,
          }),
        );
      }
    } catch (err) {
      if (mountedRef.current) {
        toast.error(describeError(err).text);
      }
    } finally {
      tidyingBotsRef.current.delete(targetBotId);
    }
  }, [botId, invalidateMemoryQueriesFor, pick, shell]);

  const undoTidyMemory = useCallback(
    async (runId: string) => {
      const targetBotId = botId;
      if (!shell || !runId.trim()) return;
      try {
        await shell.api.undoBotMemoryTidy(targetBotId, runId, 'full');
        await invalidateMemoryQueriesFor(targetBotId);
        if (mountedRef.current && trackedBotIdRef.current === targetBotId) {
          toast.success(
            pick({
              zh: '已撤销本次记忆整理',
              en: 'Reverted memory tidy run',
            }),
          );
        }
      } catch (err) {
        if (mountedRef.current) {
          toast.error(describeError(err).text);
        }
      }
    },
    [botId, invalidateMemoryQueriesFor, pick, shell],
  );

  const createTopicNote = useCallback(
    async (input: CreateTopicNoteInput) => {
      const targetBotId = botId;
      if (!shell) throw new Error('Disconnected');
      const slugCheck = validateMemoryTopicSlug(input.slug);
      if (!slugCheck.ok) {
        const err = new Error(
          slugCheck.reason === 'reserved'
            ? pick({
                zh: '该主题名称为系统保留字，请更换其他文件名',
                en: 'This topic name is reserved; please choose another slug',
              })
            : pick({
                zh: '文件名需为 1–64 位小写字母、数字、连字符或下划线，且以字母或数字开头',
                en: 'Slug must be 1–64 lowercase ASCII characters ([a-z0-9_-]) starting with a letter or digit',
              }),
        );
        toast.error(err.message);
        throw err;
      }
      const cleanBody = input.body.trim();
      const cleanDesc = deriveTopicDescription(cleanBody, input.description);
      if (!cleanBody) {
        const err = new Error(
          pick({ zh: '笔记正文不能为空', en: 'Note body is required' }),
        );
        toast.error(err.message);
        throw err;
      }
      if (input.scope === 'project' && input.projectId) {
        const targetProjectId = input.projectId;
        await enqueueTopicOp(
          `proj:${targetProjectId}`,
          slugCheck.slug,
          async () => {
            try {
              const saved = await shell.api.putProjectMemoryTopic(
                targetProjectId,
                slugCheck.slug,
                {
                  description: cleanDesc,
                  type: input.type,
                  body: cleanBody,
                  maintenance: input.locked ? 'manual' : 'auto',
                },
              );
              queryClient.setQueryData(
                ['project', targetProjectId, 'memory', 'topic', saved.name],
                saved,
              );
              await queryClient.invalidateQueries({
                queryKey: ['project', targetProjectId, 'memory'],
              });
            } catch (err) {
              if (mountedRef.current) {
                toast.error(describeError(err).text);
              }
              throw err;
            }
          },
        );
        return;
      }
      await enqueueTopicOp(targetBotId, slugCheck.slug, async () => {
        try {
          const saved = await shell.api.putBotMemoryTopic(
            targetBotId,
            slugCheck.slug,
            {
              description: cleanDesc,
              type: input.type,
              body: cleanBody,
              maintenance: input.locked ? 'manual' : 'auto',
            },
          );
          queryClient.setQueryData(
            queryKeys.botMemoryTopic(targetBotId, saved.name),
            saved,
          );
          await invalidateMemoryQueriesFor(targetBotId);
        } catch (err) {
          if (mountedRef.current) {
            toast.error(describeError(err).text);
          }
          throw err;
        }
      });
    },
    [
      botId,
      enqueueTopicOp,
      invalidateMemoryQueriesFor,
      pick,
      queryClient,
      shell,
    ],
  );

  const saveProjectMemory = useCallback(
    (projectId: string, slug: string, nextContent: string): Promise<void> => {
      const activeShell = shell;
      if (!activeShell) return Promise.reject(new Error('Disconnected'));
      const topicName = stripMdSuffix(slug);

      return enqueueTopicOp(`proj:${projectId}`, topicName, async () => {
        try {
          const cleanBody = nextContent.trim();
          if (!cleanBody) {
            const err = new Error(
              pick({ zh: '笔记正文不能为空', en: 'Note body cannot be empty' }),
            );
            toast.error(err.message);
            throw err;
          }
          const existing =
            queryClient.getQueryData<MemoryTopicDetail>([
              'project',
              projectId,
              'memory',
              'topic',
              topicName,
            ]) ??
            (await activeShell.api.getProjectMemoryTopic(projectId, topicName));
          const saved = await activeShell.api.putProjectMemoryTopic(
            projectId,
            topicName,
            {
              description: deriveTopicDescription(
                cleanBody,
                existing.description,
              ),
              type: existing.type,
              body: cleanBody,
              maintenance: existing.maintenance,
              expected_revision: existing.revision,
            },
          );
          queryClient.setQueryData(
            ['project', projectId, 'memory', 'topic', topicName],
            saved,
          );
          await queryClient.invalidateQueries({
            queryKey: ['project', projectId, 'memory'],
          });
        } catch (err) {
          if (err instanceof ApiError && err.status === 409) {
            await queryClient
              .invalidateQueries({
                queryKey: ['project', projectId, 'memory', 'topic', topicName],
              })
              .catch(() => undefined);
          }
          if (mountedRef.current) {
            toast.error(describeError(err).text);
          }
          throw err;
        }
      });
    },
    [enqueueTopicOp, pick, queryClient, shell],
  );

  const archiveProjectMemory = useCallback(
    (projectId: string, slug: string): Promise<void> => {
      const activeShell = shell;
      if (!activeShell) return Promise.reject(new Error('Disconnected'));
      const topicName = stripMdSuffix(slug);

      return enqueueTopicOp(`proj:${projectId}`, topicName, async () => {
        try {
          const existing =
            queryClient.getQueryData<MemoryTopicDetail>([
              'project',
              projectId,
              'memory',
              'topic',
              topicName,
            ]) ??
            (await activeShell.api.getProjectMemoryTopic(projectId, topicName));
          await activeShell.api.archiveProjectMemoryTopic(
            projectId,
            topicName,
            { expected_revision: existing.revision },
          );
          await queryClient.invalidateQueries({
            queryKey: ['project', projectId, 'memory'],
          });
        } catch (err) {
          if (err instanceof ApiError && err.status === 409) {
            await queryClient
              .invalidateQueries({
                queryKey: ['project', projectId, 'memory', 'topic', topicName],
              })
              .catch(() => undefined);
          }
          if (mountedRef.current) {
            toast.error(describeError(err).text);
          }
          throw err;
        }
      });
    },
    [enqueueTopicOp, queryClient, shell],
  );

  const saveTopicNote = useCallback(
    (slug: string, nextContent: string): Promise<void> => {
      const targetBotId = botId;
      const activeShell = shell;
      if (!activeShell) return Promise.reject(new Error('Disconnected'));
      const topicName = stripMdSuffix(slug);

      return enqueueTopicOp(targetBotId, topicName, async () => {
        try {
          const cleanBody = nextContent.trim();
          if (!cleanBody) {
            const err = new Error(
              pick({ zh: '笔记正文不能为空', en: 'Note body cannot be empty' }),
            );
            toast.error(err.message);
            throw err;
          }
          const existing =
            queryClient.getQueryData<MemoryTopicDetail>(
              queryKeys.botMemoryTopic(targetBotId, topicName),
            ) ??
            (await activeShell.api.getBotMemoryTopic(targetBotId, topicName));

          const saved = await activeShell.api.putBotMemoryTopic(
            targetBotId,
            topicName,
            {
              description: deriveTopicDescription(
                cleanBody,
                existing.description,
              ),
              type: existing.type,
              body: cleanBody,
              maintenance: existing.maintenance,
              expected_revision: existing.revision,
            },
          );
          queryClient.setQueryData(
            queryKeys.botMemoryTopic(targetBotId, topicName),
            saved,
          );
          await invalidateMemoryQueriesFor(targetBotId);
        } catch (err) {
          if (err instanceof ApiError && err.status === 409) {
            await queryClient
              .invalidateQueries({
                queryKey: queryKeys.botMemoryTopic(targetBotId, topicName),
              })
              .catch(() => undefined);
          }
          if (mountedRef.current) {
            toast.error(describeError(err).text);
          }
          throw err;
        }
      });
    },
    [
      botId,
      enqueueTopicOp,
      invalidateMemoryQueriesFor,
      pick,
      queryClient,
      shell,
    ],
  );

  const deleteTopicNote = useCallback(
    (slug: string): Promise<void> => {
      const targetBotId = botId;
      const activeShell = shell;
      if (!activeShell) return Promise.reject(new Error('Disconnected'));
      const topicName = stripMdSuffix(slug);

      return enqueueTopicOp(targetBotId, topicName, async () => {
        try {
          const cachedDetail = queryClient.getQueryData<MemoryTopicDetail>(
            queryKeys.botMemoryTopic(targetBotId, topicName),
          );
          const summary = topicItems.find((item) => item.name === topicName);
          const revision =
            cachedDetail?.revision ??
            summary?.revision ??
            (await activeShell.api.getBotMemoryTopic(targetBotId, topicName))
              .revision;
          await activeShell.api.deleteBotMemoryTopic(
            targetBotId,
            topicName,
            revision,
          );
          queryClient.removeQueries({
            queryKey: queryKeys.botMemoryTopic(targetBotId, topicName),
          });
          await invalidateMemoryQueriesFor(targetBotId);
        } catch (err) {
          if (mountedRef.current) {
            toast.error(describeError(err).text);
          }
          throw err;
        }
      });
    },
    [
      botId,
      enqueueTopicOp,
      invalidateMemoryQueriesFor,
      queryClient,
      shell,
      topicItems,
    ],
  );

  const toggleTopicLock = useCallback(
    (slug: string, locked: boolean): Promise<void> => {
      const targetBotId = botId;
      const activeShell = shell;
      if (!activeShell) return Promise.reject(new Error('Disconnected'));
      const topicName = stripMdSuffix(slug);

      return enqueueTopicOp(targetBotId, topicName, async () => {
        try {
          const existing =
            queryClient.getQueryData<MemoryTopicDetail>(
              queryKeys.botMemoryTopic(targetBotId, topicName),
            ) ??
            (await activeShell.api.getBotMemoryTopic(targetBotId, topicName));
          const updated = await activeShell.api.putBotMemoryTopic(
            targetBotId,
            topicName,
            {
              description: existing.description,
              type: existing.type,
              body: existing.body,
              maintenance: locked ? 'manual' : 'auto',
              expected_revision: existing.revision,
            },
          );
          queryClient.setQueryData(
            queryKeys.botMemoryTopic(targetBotId, topicName),
            updated,
          );
          await invalidateMemoryQueriesFor(targetBotId);
        } catch (err) {
          if (err instanceof ApiError && err.status === 409) {
            await queryClient
              .invalidateQueries({
                queryKey: queryKeys.botMemoryTopic(targetBotId, topicName),
              })
              .catch(() => undefined);
          }
          if (mountedRef.current) {
            toast.error(describeError(err).text);
          }
          throw err;
        }
      });
    },
    [botId, enqueueTopicOp, invalidateMemoryQueriesFor, queryClient, shell],
  );

  // ---- 派生展示视图模型 ----
  const profile = useMemo<BotConfigProfile | null>(() => {
    if (!bot) return null;
    const base = mapBotToConfigProfile(bot);
    return optimisticProfilePatch
      ? { ...base, ...optimisticProfilePatch }
      : base;
  }, [bot, optimisticProfilePatch]);

  const folders = useMemo(
    () => mapBotFoldersToOptions(rawFolders),
    [rawFolders],
  );

  const harnesses = useMemo(
    () => mapHarnessesToConfigOptions(rawHarnesses, profile?.defaultHarnessId),
    [rawHarnesses, profile?.defaultHarnessId],
  );

  const models = useMemo(
    () => mapHarnessesToModelOptions(rawHarnesses, bot),
    [rawHarnesses, bot],
  );

  const projects = useMemo(
    () => mapProjectsToConfigItems(rawProjects, bot),
    [rawProjects, bot],
  );

  const connectors = useMemo(() => {
    const base = buildBotConfigConnectors({
      botId,
      connectors: rawConnectors,
      githubPolicy: effectiveGithubPolicy,
      githubStatus: githubStatusQuery.data ?? null,
    });
    if (Object.keys(optimisticFeishuAcl).length === 0) {
      return base;
    }
    return base.map((item) => {
      if (item.kind === 'feishu' && item.id in optimisticFeishuAcl) {
        return {
          ...item,
          allowed: optimisticFeishuAcl[item.id] ?? item.allowed,
        };
      }
      return item;
    });
  }, [
    botId,
    rawConnectors,
    effectiveGithubPolicy,
    githubStatusQuery.data,
    optimisticFeishuAcl,
  ]);

  const skills = useMemo(() => {
    const allowedSkills = optimisticAllowedSkills ?? bot?.allowed_skills ?? [];
    return mapSkillsToConfigItems(rawSkills, allowedSkills);
  }, [rawSkills, optimisticAllowedSkills, bot?.allowed_skills]);

  const memoryFacts = useMemo(
    () => parsedMemoryEntries.map((entry) => entry.fact),
    [parsedMemoryEntries],
  );

  const latestTidyRun =
    tidyRunsQuery.data?.items[0] ??
    botMemoryQuery.data?.latest_tidy_run ??
    null;

  const memoryTidyReceipt = useMemo<BotConfigTidyReceipt | null>(() => {
    if (
      !latestTidyRun ||
      latestTidyRun.status !== 'completed' ||
      Boolean(latestTidyRun.undone_at)
    ) {
      return null;
    }
    const addedCount = latestTidyRun.diff_summary.adds.length;
    const updatedCount = latestTidyRun.diff_summary.updates.length;
    const deletedCount = latestTidyRun.diff_summary.deletes.length;
    const skippedCount = latestTidyRun.diff_summary.skipped.length;
    if (
      latestTidyRun.changes_count <= 0 &&
      addedCount === 0 &&
      updatedCount === 0 &&
      deletedCount === 0 &&
      skippedCount === 0
    ) {
      return null;
    }
    return {
      runId: latestTidyRun.id,
      addedCount,
      updatedCount,
      deletedCount,
      skippedCount,
      sessionsScanned: latestTidyRun.sessions_scanned,
    };
  }, [latestTidyRun]);

  const memoryLastTidiedLabel = useMemo<LocalizedText>(() => {
    if (latestTidyRun) {
      return {
        zh: `只读事实索引 · 共 ${memoryFacts.length} 条 · 最近整理扫描 ${latestTidyRun.sessions_scanned} 次会话`,
        en: `Read-only fact index · ${memoryFacts.length} facts · Last tidy scanned ${latestTidyRun.sessions_scanned} sessions`,
      };
    }
    return {
      zh: `只读事实索引 · 共 ${memoryFacts.length} 条`,
      en: `Read-only fact index · ${memoryFacts.length} facts`,
    };
  }, [latestTidyRun, memoryFacts.length]);

  const memoryCandidates = useMemo<readonly MemoryCandidateData[]>(() => {
    const items = memoryCandidatesQuery.data?.items ?? [];
    if (items.length === 0) return [];
    const projectNameById = new Map(rawProjects.map((p) => [p.id, p.name]));
    return items.map((item) => {
      const payload =
        typeof item.payload === 'object'
          ? (item.payload as Record<string, unknown>)
          : {};
      const pid =
        typeof payload.project_id === 'string' ? payload.project_id : '';
      return extractMemoryCandidateFromInbox(item, {
        botName: bot?.name ?? botId,
        projectName: pid ? (projectNameById.get(pid) ?? pid) : null,
      });
    });
  }, [bot?.name, botId, memoryCandidatesQuery.data?.items, rawProjects]);

  const topicNotes = useMemo(
    () => mapTopicNotesToConfigItems(topicItems, topicDetailsByName),
    [topicItems, topicDetailsByName],
  );

  const projectMemories = useMemo(
    () =>
      mapProjectMemoryToConfigItems(
        projectTopicRefs.map((ref, idx) => ({
          projectId: ref.projectId,
          projectName: ref.projectName,
          writable: ref.writable,
          item: ref.item,
          detail: projectTopicDetailQueries[idx]?.data,
        })),
      ),
    [projectTopicRefs, projectTopicDetailQueries],
  );

  const transferTargets = useMemo(
    () => buildTransferTargetOptions(allBots, botId),
    [allBots, botId],
  );

  const retry = useCallback(() => {
    void Promise.all([
      botDetailQuery.refetch(),
      soulQuery.refetch(),
      botMemoryQuery.refetch(),
      memoryIndexQuery.refetch(),
      githubPolicyQuery.refetch(),
    ]);
  }, [
    botDetailQuery,
    botMemoryQuery,
    githubPolicyQuery,
    memoryIndexQuery,
    soulQuery,
  ]);

  const status: LiveBotConfigState['status'] = profile
    ? 'ready'
    : botDetailQuery.isError
      ? 'error'
      : 'loading';

  const errorMessage = botDetailQuery.isError
    ? describeError(botDetailQuery.error).text
    : null;

  return {
    status,
    errorMessage,
    retry,
    profile,
    folders,
    harnesses,
    models,
    projects,
    connectors,
    skills,
    soulContent: soulQuery.data?.content ?? '',
    memoryFacts,
    memoryLastTidiedLabel,
    memoryTidyReceipt,
    memoryCandidates,
    topicNotes,
    projectMemories,
    transferTargets,
    updateProfile,
    uploadAvatar,
    deleteBot,
    toggleProjectGrant,
    changeProjectAccessRole,
    toggleConnectorAcl,
    toggleSkill,
    saveSoul,
    forgetMemoryFact,
    restoreMemoryFact,
    tidyMemory,
    undoTidyMemory,
    rebuildMemory,
    createTopicNote,
    saveTopicNote,
    archiveTopicNote,
    restoreTopicNote,
    deleteTopicNote,
    toggleTopicLock,
    saveProjectMemory,
    archiveProjectMemory,
  };
}
