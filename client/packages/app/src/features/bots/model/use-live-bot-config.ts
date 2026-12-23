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
  removeMemoryFactLine,
  restoreMemoryFactLine,
  stripMdSuffix,
  TOPIC_SLUG_RE,
} from './bot-config-mappers';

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

/** Bot 权威 `MEMORY.md` 文档与强 ETag（对齐 `GET / PUT /v1/bots/{bot_id}/memory-index`）。 */
export interface LiveBotMemoryIndexDocument {
  readonly bot_id: string;
  readonly content: string;
  readonly etag: string;
  readonly updated_at: string;
}

/** 新建主题笔记输入契约。 */
export interface CreateTopicNoteInput {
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
  readonly topicNotes: readonly BotConfigTopicNote[];
  readonly projectMemories: readonly BotConfigProjectMemory[];
  readonly transferTargets: readonly BotConfigTransferOption[];
  readonly updateProfile: (patch: BotConfigProfilePatch) => void;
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
  readonly toggleSkill: (skillId: string, enabled: boolean) => void;
  readonly saveSoul: (nextContent: string) => Promise<void>;
  readonly forgetMemoryFact: (factId: string) => void;
  readonly restoreMemoryFact: (
    fact: BotConfigMemoryFact,
    index: number,
  ) => void;
  readonly tidyMemory: () => Promise<void>;
  readonly createTopicNote: (input: CreateTopicNoteInput) => Promise<void>;
  readonly saveTopicNote: (slug: string, nextContent: string) => Promise<void>;
  readonly deleteTopicNote: (slug: string) => Promise<void>;
  readonly toggleTopicLock: (slug: string, locked: boolean) => Promise<void>;
}

const MEMORY_TIDY_POLL_INTERVAL_MS = 150;
const MEMORY_TIDY_MAX_ATTEMPTS = 40;

/**
 * 生产级 Bot 配置页实时数据与变更 Hook：
 * 将 `BotConfigView` 全部 6 个分区完整接线至真实 Go 控制面 API：
 * - 100% 乐观锁 Revision 串行化 + 同批次补丁合并 + 409 单次自愈重试；
 * - GitHub 策略双路径（`GET /v1/connectors/{cid}/github/status` + `GET/PUT /v1/connectors/github/policy`）
 *   与飞书 ACL 路径（`PUT/DELETE /v1/connectors/{cid}/bot-acl/{bot_id}`）严格分治，彻底杜绝 `mode="all"` 误删 404；
 * - `SOUL.md`、`MEMORY.md` 索引遗忘/6s 撤销与 `memory/*.md` 主题笔记全链路带 ETag/Revision 保护。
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
  const botMemoryQuery = useBotMemory(botId);
  const tidyRunsQuery = useBotMemoryTidyRuns(botId);

  const bot =
    botDetailQuery.data ?? allBots.find((item) => item.id === botId) ?? null;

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

  // 权威 MEMORY.md 索引原文与强 ETag
  const memoryIndexQuery = useQuery<LiveBotMemoryIndexDocument>({
    queryKey: queryKeys.botMemoryIndex(botId),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('Disconnected');
      return shell.api.requestJson<LiveBotMemoryIndexDocument>(
        'GET',
        `/v1/bots/${encodeURIComponent(botId)}/memory-index`,
        { signal },
      );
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

  const projectMemoryListQueries = useQueries({
    queries: linkedProjectIds.map((projectId) => ({
      queryKey: ['project', projectId, 'memory'] as const,
      queryFn: async ({ signal }: { signal: AbortSignal }) => {
        if (!shell) throw new Error('Disconnected');
        try {
          return await shell.api.requestJson<ProjectMemoryList>(
            'GET',
            `/v1/projects/${encodeURIComponent(projectId)}/memory?limit=50`,
            { signal },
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
      readonly item: MemoryTopicItem;
    }[] = [];
    linkedProjectIds.forEach((projectId, idx) => {
      const list = projectMemoryListQueries[idx]?.data;
      if (!list) return;
      const projectName = projectNameById.get(projectId) ?? projectId;
      for (const item of list.items) {
        refs.push({ projectId, projectName, item });
      }
    });
    return refs;
  }, [linkedProjectIds, projectMemoryListQueries, rawProjects]);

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
          return await shell.api.requestJson<MemoryTopicDetail>(
            'GET',
            `/v1/projects/${encodeURIComponent(ref.projectId)}/memory/${encodeURIComponent(ref.item.name)}`,
            { signal },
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

  // ---- 乐观叠加层与并发串行化引用 ----
  const [optimisticProfilePatch, setOptimisticProfilePatch] =
    useState<BotConfigProfilePatch | null>(null);
  const [optimisticAllowedSkills, setOptimisticAllowedSkills] = useState<
    readonly string[] | null
  >(null);
  const [optimisticGithubPolicy, setOptimisticGithubPolicy] =
    useState<GitHubConnectorPolicy | null>(null);

  const mountedRef = useRef(true);
  const trackedBotIdRef = useRef(botId);
  const botRef = useRef<Bot | null>(bot);
  const latestRevisionRef = useRef<number>(bot?.revision ?? 1);
  const pendingPatchRef = useRef<BotConfigProfilePatch | null>(null);
  const patchFlushingRef = useRef(false);
  const mutationQueueRef = useRef<Promise<void>>(Promise.resolve());

  const soulEtagRef = useRef<string>(soulQuery.data?.etag ?? '');
  const memoryIndexContentRef = useRef<string>(
    memoryIndexQuery.data?.content ?? '',
  );
  const memoryIndexEtagRef = useRef<string>(memoryIndexQuery.data?.etag ?? '');
  const memoryIndexQueueRef = useRef<Promise<void>>(Promise.resolve());
  const forgottenRawLineByIdRef = useRef(
    new Map<string, { readonly rawLine: string; readonly lineIndex: number }>(),
  );
  const tidyingRef = useRef(false);

  if (trackedBotIdRef.current !== botId) {
    trackedBotIdRef.current = botId;
    botRef.current = bot;
    latestRevisionRef.current = bot?.revision ?? 1;
    pendingPatchRef.current = null;
    patchFlushingRef.current = false;
    mutationQueueRef.current = Promise.resolve();
    memoryIndexQueueRef.current = Promise.resolve();
    forgottenRawLineByIdRef.current.clear();
  } else if (
    bot &&
    (!botRef.current ||
      botRef.current.id !== botId ||
      bot.revision >= botRef.current.revision)
  ) {
    botRef.current = bot;
    if (bot.revision > latestRevisionRef.current) {
      latestRevisionRef.current = bot.revision;
    }
  }

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    setOptimisticProfilePatch(null);
    setOptimisticAllowedSkills(null);
    setOptimisticGithubPolicy(null);
  }, [botId]);

  useEffect(() => {
    if (soulQuery.data?.etag !== undefined) {
      soulEtagRef.current = soulQuery.data.etag;
    }
  }, [soulQuery.data?.etag]);

  useEffect(() => {
    if (memoryIndexQuery.data) {
      memoryIndexContentRef.current = memoryIndexQuery.data.content;
      memoryIndexEtagRef.current = memoryIndexQuery.data.etag;
    }
  }, [memoryIndexQuery.data]);

  const invalidateBotQueries = useCallback(async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: queryKeys.botDetail(botId) }),
      queryClient.invalidateQueries({ queryKey: queryKeys.botsRoot() }),
      queryClient.invalidateQueries({ queryKey: queryKeys.bootstrap() }),
    ]);
  }, [botId, queryClient]);

  const invalidateMemoryQueries = useCallback(async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: queryKeys.botMemory(botId) }),
      queryClient.invalidateQueries({
        queryKey: queryKeys.botMemoryIndex(botId),
      }),
      queryClient.invalidateQueries({
        queryKey: queryKeys.botMemoryTidyRuns(botId),
      }),
      queryClient.invalidateQueries({ queryKey: queryKeys.botDetail(botId) }),
    ]);
  }, [botId, queryClient]);

  const enqueueBotRevisionMutation = useCallback(
    (execute: (currentBot: Bot, expectedRevision: number) => Promise<Bot>) => {
      const nextTask = mutationQueueRef.current.then(async () => {
        const currentBot = botRef.current;
        if (!shell || !currentBot) return;
        const expected = Math.max(
          latestRevisionRef.current,
          currentBot.revision,
        );
        try {
          const updated = await execute(currentBot, expected);
          latestRevisionRef.current = updated.revision;
          botRef.current = updated;
          await invalidateBotQueries();
        } catch (err) {
          if (err instanceof ApiError && err.status === 409) {
            try {
              const fresh = await shell.api.getBot(currentBot.id);
              latestRevisionRef.current = fresh.revision;
              botRef.current = fresh;
              const retried = await execute(fresh, fresh.revision);
              latestRevisionRef.current = retried.revision;
              botRef.current = retried;
              await invalidateBotQueries();
              return;
            } catch (retryErr) {
              if (mountedRef.current) {
                toast.error(describeError(retryErr).text);
              }
              await invalidateBotQueries();
              return;
            }
          }
          if (mountedRef.current) {
            toast.error(describeError(err).text);
          }
          await invalidateBotQueries();
        }
      });
      mutationQueueRef.current = nextTask.catch(() => undefined);
      return nextTask;
    },
    [invalidateBotQueries, shell],
  );

  // 同批次合并快速输入的 PATCH 载荷，首包零延迟立即发送，在途期间新补丁自动合并为单次后续请求
  const flushPendingProfilePatches = useCallback(() => {
    if (!shell || patchFlushingRef.current) return;
    const nextPatch = pendingPatchRef.current;
    if (!nextPatch) return;
    pendingPatchRef.current = null;
    patchFlushingRef.current = true;

    const activeShell = shell;
    const apiPatch = mapProfilePatchToUpdateBotInput(nextPatch);
    void enqueueBotRevisionMutation((currentBot, expectedRevision) =>
      activeShell.api.updateBot(currentBot.id, {
        ...apiPatch,
        expected_revision: expectedRevision,
      }),
    ).finally(() => {
      patchFlushingRef.current = false;
      if (pendingPatchRef.current) {
        flushPendingProfilePatches();
      } else if (mountedRef.current) {
        setOptimisticProfilePatch(null);
      }
    });
  }, [enqueueBotRevisionMutation, shell]);

  const updateProfile = useCallback(
    (patch: BotConfigProfilePatch) => {
      if (!shell || !botRef.current) return;
      setOptimisticProfilePatch((prev) =>
        prev ? mergeProfilePatch(prev, patch) : patch,
      );
      pendingPatchRef.current = pendingPatchRef.current
        ? mergeProfilePatch(pendingPatchRef.current, patch)
        : patch;
      flushPendingProfilePatches();
    },
    [flushPendingProfilePatches, shell],
  );

  const uploadAvatar = useCallback(
    (file?: File) => {
      if (!file) return;
      if (file.type && !file.type.startsWith('image/')) {
        toast.error(
          pick({
            zh: '仅支持上传图片格式头像',
            en: 'Only image files are supported for avatars',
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
        if (mountedRef.current && typeof reader.result === 'string') {
          updateProfile({ avatarRef: reader.result });
        }
      };
      reader.onerror = () => {
        if (mountedRef.current) {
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
    [pick, updateProfile],
  );

  const deleteBot = useCallback(
    async (transferTargetId: string) => {
      if (!shell || !botRef.current) return;
      const targetId =
        transferTargetId === KEEP_READONLY_TRANSFER_ID
          ? ''
          : transferTargetId.trim();
      try {
        if (targetId) {
          await shell.api.deleteBot(botId, {
            mode: 'hard',
            reassign_to_bot_id: targetId,
          });
        } else {
          await shell.api.requestJson<DeleteBotResult>(
            'DELETE',
            `/v1/bots/${encodeURIComponent(botId)}?mode=hard&allow_orphan_archive=true`,
          );
        }
        getWorkbenchActions().removeBotSpace(botId);
        await Promise.all([
          invalidateBotQueries(),
          queryClient.invalidateQueries({ queryKey: queryKeys.sessionsRoot() }),
        ]);
        if (mountedRef.current) {
          toast.success(pick({ zh: '已删除 Bot', en: 'Bot deleted' }));
          onDeleted?.(botId);
        }
      } catch (err) {
        if (mountedRef.current) {
          toast.error(describeError(err).text);
        }
      }
    },
    [botId, invalidateBotQueries, onDeleted, pick, queryClient, shell],
  );

  const toggleProjectGrant = useCallback(
    async (projectId: string, linked: boolean) => {
      if (!shell) return;
      try {
        if (linked) {
          await shell.api.grantBotProject(botId, projectId, 'member');
        } else {
          await shell.api.revokeBotProject(botId, projectId);
        }
        await invalidateBotQueries();
      } catch (err) {
        if (mountedRef.current) {
          toast.error(describeError(err).text);
        }
      }
    },
    [botId, invalidateBotQueries, shell],
  );

  const changeProjectAccessRole = useCallback(
    async (projectId: string, role: BotConfigProjectAccessRole) => {
      if (!shell) return;
      try {
        await shell.api.grantBotProject(botId, projectId, role);
        await invalidateBotQueries();
      } catch (err) {
        if (mountedRef.current) {
          toast.error(describeError(err).text);
        }
      }
    },
    [botId, invalidateBotQueries, shell],
  );

  // ---- 连接器双路径：GitHub 走 /v1/connectors/github/policy，飞书走 /v1/connectors/{cid}/bot-acl/{bot_id} ----
  const effectiveGithubPolicy: GitHubConnectorPolicy | null =
    optimisticGithubPolicy ?? githubPolicyQuery.data ?? null;

  const toggleConnectorAcl = useCallback(
    async (connectorId: string, allowed: boolean) => {
      if (!shell) return;
      const isGitHubTarget =
        connectorId === GITHUB_POLICY_VIRTUAL_CONNECTOR_ID ||
        (githubConnector !== null && connectorId === githubConnector.id);

      if (isGitHubTarget) {
        const previousPolicy = effectiveGithubPolicy;
        const nextPolicy = computeNextGitHubPolicy(
          previousPolicy,
          botId,
          allowed,
          allBots,
        );
        setOptimisticGithubPolicy(nextPolicy);
        try {
          const saved = await shell.api.putGitHubConnectorPolicy(nextPolicy);
          queryClient.setQueryData<GitHubConnectorPolicy>(
            ['connectors', 'github', 'policy'],
            saved,
          );
          await queryClient.invalidateQueries({
            queryKey: queryKeys.connectorsRoot(),
          });
          if (mountedRef.current) {
            setOptimisticGithubPolicy(null);
          }
        } catch (err) {
          if (mountedRef.current) {
            setOptimisticGithubPolicy(previousPolicy);
            toast.error(describeError(err).text);
          }
        }
        return;
      }

      // 飞书连接器路径：显式走 PUT / DELETE /v1/connectors/{cid}/bot-acl/{bot_id}
      try {
        if (allowed) {
          await shell.api.grantConnectorBotAcl(connectorId, botId);
        } else {
          await shell.api.revokeConnectorBotAcl(connectorId, botId);
        }
        await queryClient.invalidateQueries({
          queryKey: queryKeys.connectorsRoot(),
        });
      } catch (err) {
        if (mountedRef.current) {
          toast.error(describeError(err).text);
        }
      }
    },
    [
      allBots,
      botId,
      effectiveGithubPolicy,
      githubConnector,
      queryClient,
      shell,
    ],
  );

  const toggleSkill = useCallback(
    (skillId: string, enabled: boolean) => {
      const currentBot = botRef.current;
      if (!shell || !currentBot) return;
      const baseAllowed = optimisticAllowedSkills ?? currentBot.allowed_skills;
      const nextAllowed = computeNextAllowedSkills(
        rawSkills,
        baseAllowed,
        skillId,
        enabled,
      );
      setOptimisticAllowedSkills(nextAllowed);
      void enqueueBotRevisionMutation((activeBot, expectedRevision) =>
        shell.api.updateBot(activeBot.id, {
          allowed_skills: nextAllowed,
          expected_revision: expectedRevision,
        }),
      ).finally(() => {
        if (mountedRef.current) {
          setOptimisticAllowedSkills(null);
        }
      });
    },
    [enqueueBotRevisionMutation, optimisticAllowedSkills, rawSkills, shell],
  );

  const saveSoul = useCallback(
    async (nextContent: string) => {
      if (!shell) return;
      let etag = soulEtagRef.current;
      if (!etag) {
        const fresh = await shell.api.getBotSoul(botId);
        etag = fresh.etag;
        soulEtagRef.current = fresh.etag;
      }
      try {
        const updated = await shell.api.putBotSoul(botId, {
          content: nextContent,
          expected_etag: etag,
        });
        soulEtagRef.current = updated.etag;
        queryClient.setQueryData(queryKeys.botSoul(botId), updated);
        await Promise.all([
          queryClient.invalidateQueries({
            queryKey: queryKeys.botDetail(botId),
          }),
          queryClient.invalidateQueries({
            queryKey: queryKeys.botPromptPreview(botId),
          }),
        ]);
      } catch (err) {
        if (err instanceof ApiError && err.status === 409) {
          await queryClient.invalidateQueries({
            queryKey: queryKeys.botSoul(botId),
          });
        }
        if (mountedRef.current) {
          toast.error(describeError(err).text);
        }
        throw err;
      }
    },
    [botId, queryClient, shell],
  );

  // ---- MEMORY.md 索引遗忘与 6s 撤销（严格按队列串行更新 ETag，杜绝连点 409） ----
  const parsedMemoryEntries = useMemo(
    () => parseMemoryIndexFacts(memoryIndexQuery.data?.content ?? ''),
    [memoryIndexQuery.data?.content],
  );

  const memoryEntryById = useMemo(() => {
    const map = new Map<
      string,
      { readonly rawLine: string; readonly lineIndex: number }
    >();
    for (const entry of parsedMemoryEntries) {
      map.set(entry.fact.id, {
        rawLine: entry.rawLine,
        lineIndex: entry.lineIndex,
      });
    }
    return map;
  }, [parsedMemoryEntries]);

  const enqueueMemoryIndexWrite = useCallback(
    (computeNextContent: (currentContent: string) => string) => {
      const nextTask = memoryIndexQueueRef.current.then(async () => {
        if (!shell) return;
        let currentContent = memoryIndexContentRef.current;
        let currentEtag = memoryIndexEtagRef.current;
        if (!currentEtag) {
          const fresh = await shell.api.requestJson<LiveBotMemoryIndexDocument>(
            'GET',
            `/v1/bots/${encodeURIComponent(botId)}/memory-index`,
          );
          currentContent = fresh.content;
          currentEtag = fresh.etag;
          memoryIndexContentRef.current = fresh.content;
          memoryIndexEtagRef.current = fresh.etag;
        }
        const nextContent = computeNextContent(currentContent);
        if (nextContent === currentContent) return;
        try {
          const updated =
            await shell.api.requestJson<LiveBotMemoryIndexDocument>(
              'PUT',
              `/v1/bots/${encodeURIComponent(botId)}/memory-index`,
              {
                body: {
                  content: nextContent,
                  expected_etag: currentEtag,
                },
              },
            );
          memoryIndexContentRef.current = updated.content;
          memoryIndexEtagRef.current = updated.etag;
          queryClient.setQueryData(queryKeys.botMemoryIndex(botId), updated);
        } catch (err) {
          if (mountedRef.current) {
            toast.error(describeError(err).text);
          }
          await queryClient.invalidateQueries({
            queryKey: queryKeys.botMemoryIndex(botId),
          });
        }
      });
      memoryIndexQueueRef.current = nextTask.catch(() => undefined);
    },
    [botId, queryClient, shell],
  );

  const forgetMemoryFact = useCallback(
    (factId: string) => {
      const meta = memoryEntryById.get(factId);
      if (!meta) return;
      forgottenRawLineByIdRef.current.set(factId, meta);
      enqueueMemoryIndexWrite((currentContent) =>
        removeMemoryFactLine(currentContent, meta.rawLine, meta.lineIndex),
      );
    },
    [enqueueMemoryIndexWrite, memoryEntryById],
  );

  const restoreMemoryFact = useCallback(
    (fact: BotConfigMemoryFact) => {
      const meta = forgottenRawLineByIdRef.current.get(fact.id);
      if (!meta) return;
      forgottenRawLineByIdRef.current.delete(fact.id);
      enqueueMemoryIndexWrite((currentContent) =>
        restoreMemoryFactLine(currentContent, meta.rawLine, meta.lineIndex),
      );
    },
    [enqueueMemoryIndexWrite],
  );

  const tidyMemory = useCallback(async () => {
    if (!shell || tidyingRef.current) return;
    tidyingRef.current = true;
    try {
      const triggered = await shell.api.triggerBotMemoryTidy(botId);
      let run = await shell.api.getBotMemoryTidyRun(
        botId,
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
        run = await shell.api.getBotMemoryTidyRun(botId, triggered.tidy_run_id);
        attempts += 1;
      }
      await invalidateMemoryQueries();
      if (!mountedRef.current) return;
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
      tidyingRef.current = false;
    }
  }, [botId, invalidateMemoryQueries, pick, shell]);

  // ---- 主题笔记 CRUD（GET/PUT/DELETE /v1/bots/{id}/memory/{topic}） ----
  const createTopicNote = useCallback(
    async (input: CreateTopicNoteInput) => {
      if (!shell) return;
      const slug = stripMdSuffix(input.slug).toLowerCase();
      if (!TOPIC_SLUG_RE.test(slug)) {
        const err = new Error(
          pick({
            zh: '文件名仅允许小写字母、数字、连字符和下划线',
            en: 'Slug must use lowercase letters, digits, hyphens, or underscores',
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
      try {
        const saved = await shell.api.putBotMemoryTopic(botId, slug, {
          description: cleanDesc,
          type: input.type,
          body: cleanBody,
          maintenance: input.locked ? 'manual' : 'auto',
        });
        queryClient.setQueryData(
          queryKeys.botMemoryTopic(botId, saved.name),
          saved,
        );
        await invalidateMemoryQueries();
      } catch (err) {
        if (mountedRef.current) {
          toast.error(describeError(err).text);
        }
        throw err;
      }
    },
    [botId, invalidateMemoryQueries, pick, queryClient, shell],
  );

  const saveTopicNote = useCallback(
    async (slug: string, nextContent: string) => {
      if (!shell) return;
      const topicName = stripMdSuffix(slug);
      try {
        const existing =
          topicDetailsByName.get(topicName) ??
          (await shell.api.getBotMemoryTopic(botId, topicName));
        const cleanBody = nextContent.trim();
        if (!cleanBody) {
          const err = new Error(
            pick({ zh: '笔记正文不能为空', en: 'Note body cannot be empty' }),
          );
          toast.error(err.message);
          throw err;
        }
        const saved = await shell.api.putBotMemoryTopic(botId, topicName, {
          description: deriveTopicDescription(cleanBody, existing.description),
          type: existing.type,
          body: cleanBody,
          maintenance: existing.maintenance,
          expected_revision: existing.revision,
        });
        queryClient.setQueryData(
          queryKeys.botMemoryTopic(botId, topicName),
          saved,
        );
        await invalidateMemoryQueries();
      } catch (err) {
        if (mountedRef.current) {
          toast.error(describeError(err).text);
        }
        throw err;
      }
    },
    [
      botId,
      invalidateMemoryQueries,
      pick,
      queryClient,
      shell,
      topicDetailsByName,
    ],
  );

  const deleteTopicNote = useCallback(
    async (slug: string) => {
      if (!shell) return;
      const topicName = stripMdSuffix(slug);
      try {
        const summary = topicItems.find((item) => item.name === topicName);
        const revision =
          topicDetailsByName.get(topicName)?.revision ??
          summary?.revision ??
          (await shell.api.getBotMemoryTopic(botId, topicName)).revision;
        await shell.api.deleteBotMemoryTopic(botId, topicName, revision);
        queryClient.removeQueries({
          queryKey: queryKeys.botMemoryTopic(botId, topicName),
        });
        await invalidateMemoryQueries();
      } catch (err) {
        if (mountedRef.current) {
          toast.error(describeError(err).text);
        }
      }
    },
    [
      botId,
      invalidateMemoryQueries,
      queryClient,
      shell,
      topicDetailsByName,
      topicItems,
    ],
  );

  const toggleTopicLock = useCallback(
    async (slug: string, locked: boolean) => {
      if (!shell) return;
      const topicName = stripMdSuffix(slug);
      try {
        const existing =
          topicDetailsByName.get(topicName) ??
          (await shell.api.getBotMemoryTopic(botId, topicName));
        const updated = await shell.api.putBotMemoryTopic(botId, topicName, {
          description: existing.description,
          type: existing.type,
          body: existing.body,
          maintenance: locked ? 'manual' : 'auto',
          expected_revision: existing.revision,
        });
        queryClient.setQueryData(
          queryKeys.botMemoryTopic(botId, topicName),
          updated,
        );
        await invalidateMemoryQueries();
      } catch (err) {
        if (mountedRef.current) {
          toast.error(describeError(err).text);
        }
      }
    },
    [botId, invalidateMemoryQueries, queryClient, shell, topicDetailsByName],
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

  const connectors = useMemo(
    () =>
      buildBotConfigConnectors({
        botId,
        connectors: rawConnectors,
        githubPolicy: effectiveGithubPolicy,
        githubStatus: githubStatusQuery.data ?? null,
      }),
    [botId, rawConnectors, effectiveGithubPolicy, githubStatusQuery.data],
  );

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

  const topicNotes = useMemo(
    () => mapTopicNotesToConfigItems(topicItems, topicDetailsByName),
    [topicItems, topicDetailsByName],
  );

  const projectMemories = useMemo(
    () =>
      mapProjectMemoryToConfigItems(
        projectTopicRefs.map((ref, idx) => ({
          projectName: ref.projectName,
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
    createTopicNote,
    saveTopicNote,
    deleteTopicNote,
    toggleTopicLock,
  };
}
