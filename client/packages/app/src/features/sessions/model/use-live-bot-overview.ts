import { useQueryClient } from '@tanstack/react-query';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import type {
  BotOverviewLoadState,
  BotOverviewProfile,
  BotOverviewTab,
  BotOverviewWorkItem,
  SessionThumbnailItem,
} from '../components/overview/bot-overview-types';

import {
  mapBotToOverviewProfile,
  mapSessionsToThumbnails,
  mapWorkItemsToOverview,
  mergeBotWorkItems,
  type SessionOptimisticPatch,
} from './bot-overview-mappers';

import { useAttention } from '@/features/approvals';
import {
  invalidateWorkItemQueries,
  queryKeys,
  useBootstrapWorktrees,
  useBotDetail,
  useBots,
  useSessions,
  useShell,
  useWorkItemRealtimeSync,
  useWorkItems,
} from '@/features/connection';
import { resolveDefaultSessionWorkspace } from '@/features/session';
import { useI18n } from '@/hooks/use-i18n';
import type { Bot, Session } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { botSpaceKey, getWorkbenchActions } from '@/store/workbench';

const EMPTY_OPTIMISTIC_MAP: ReadonlyMap<string, SessionOptimisticPatch> =
  new Map<string, SessionOptimisticPatch>();
const EMPTY_PENDING_SET: ReadonlySet<string> = new Set<string>();

export interface UseLiveBotOverviewOptions {
  /** 当前展示的页签，用于按页签精准判断错误态。 */
  readonly activeTab?: BotOverviewTab;
  /** 新建会话成功后回调（由页面导航至 `/s/:sessionId`）。 */
  readonly onSessionCreated?: (sessionId: string) => void;
}

export interface LiveBotOverviewState {
  readonly loadState: BotOverviewLoadState;
  readonly errorMessage: string | null;
  readonly bot: BotOverviewProfile;
  readonly sessions: readonly SessionThumbnailItem[];
  readonly items: readonly BotOverviewWorkItem[];
  readonly totalSessionCount?: number;
  readonly totalQuietCount?: number;
  readonly isCreatingSession: boolean;
  readonly pendingSessionIds: ReadonlySet<string>;
  readonly retry: () => void;
  readonly loadMoreSessions: () => void;
  readonly createSession: () => Promise<string | null>;
  readonly renameSession: (
    sessionId: string,
    nextTitle: string,
  ) => Promise<void>;
  readonly archiveSession: (
    sessionId: string,
    archived: boolean,
  ) => Promise<void>;
  readonly deleteSession: (sessionId: string) => Promise<void>;
  readonly togglePaused: (nextPaused: boolean) => Promise<void>;
}

/**
 * 生产级 Bot 概览页实时数据与变更 Hook：
 * - 对接真实 Go 控制面 `GET /v1/bots/{id}`、`GET /v1/sessions`、`POST/PATCH/DELETE /v1/sessions`、
 *   `GET /v1/items?owner_bot_id=` / `?origin_bot_id=` 与全局 `useAttention()`；
 * - 通过 `trackedBotIdRef` 与按 `botId` 分桶的乐观状态表，彻底防止切换 `botId` 时的异步回包串台；
 * - 对新建、重命名、归档与关闭删除提供防连击互斥锁与失败即时回滚。
 */
export function useLiveBotOverview(
  botId: string,
  options: UseLiveBotOverviewOptions = {},
): LiveBotOverviewState {
  const { activeTab = 'chats', onSessionCreated } = options;
  const { locale, pick } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();

  const trackedBotIdRef = useRef(botId);
  trackedBotIdRef.current = botId;
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  // 按 botId 物理分桶的 Map 乐观补丁与防连击集合，彻底免疫原型键（toString/constructor/__proto__）并防止切换 botId 串台
  const [optimisticByBot, setOptimisticByBot] = useState<
    ReadonlyMap<string, ReadonlyMap<string, SessionOptimisticPatch>>
  >(() => new Map());
  // 按 `${botId}:${sessionId}` 隔离的写操作防连击互斥锁
  const inFlightKeysRef = useRef(new Set<string>());
  const [pendingByBot, setPendingByBot] = useState<
    ReadonlyMap<string, ReadonlySet<string>>
  >(() => new Map());
  // 按 botId 隔离的新建会话防连击互斥锁
  const creatingBotsRef = useRef(new Set<string>());
  const [creatingBots, setCreatingBots] = useState<ReadonlySet<string>>(
    () => new Set(),
  );
  // 暂停/恢复防连击锁
  const togglingPausedRef = useRef(new Set<string>());

  useWorkItemRealtimeSync();

  const botDetailQuery = useBotDetail(botId);
  const { bots: allBots } = useBots({ include_paused: true });
  const worktrees = useBootstrapWorktrees();
  const sessionsQuery = useSessions({
    bot_id: botId,
    include_home: true,
    include_archived: true,
    limit: 100,
  });
  const ownedItemsQuery = useWorkItems(
    { owner_bot_id: botId, limit: 200 },
    Boolean(botId),
  );
  const originItemsQuery = useWorkItems(
    { origin_bot_id: botId, limit: 200 },
    Boolean(botId),
  );
  const attention = useAttention(Boolean(botId));

  const botsById = useMemo(() => {
    const map = new Map<string, Bot>();
    for (const item of allBots) {
      map.set(item.id, item);
    }
    if (botDetailQuery.data?.id) {
      map.set(botDetailQuery.data.id, botDetailQuery.data);
    }
    return map;
  }, [allBots, botDetailQuery.data]);

  const rawBot =
    (botDetailQuery.data?.id === botId ? botDetailQuery.data : null) ??
    allBots.find((item) => item.id === botId) ??
    null;

  const rawSessions = sessionsQuery.sessions;
  const sessionsById = useMemo(() => {
    const map = new Map<string, Session>();
    for (const session of rawSessions) {
      map.set(session.id, session);
    }
    return map;
  }, [rawSessions]);

  const activeOptimisticPatches =
    optimisticByBot.get(botId) ?? EMPTY_OPTIMISTIC_MAP;
  const pendingSessionIds = pendingByBot.get(botId) ?? EMPTY_PENDING_SET;
  const isCreatingSession = creatingBots.has(botId);

  const sessions = useMemo(
    () =>
      mapSessionsToThumbnails({
        botId,
        sessions: rawSessions,
        botsById,
        pendingInbox: attention.pendingInbox,
        needsYouWorkItems: attention.needsYouWorkItems,
        optimisticPatches: activeOptimisticPatches,
      }),
    [
      activeOptimisticPatches,
      attention.needsYouWorkItems,
      attention.pendingInbox,
      botId,
      botsById,
      rawSessions,
    ],
  );

  const mergedWorkItems = useMemo(
    () =>
      mergeBotWorkItems(
        botId,
        ownedItemsQuery.items,
        originItemsQuery.items,
        attention.needsYouWorkItems,
      ),
    [
      attention.needsYouWorkItems,
      botId,
      originItemsQuery.items,
      ownedItemsQuery.items,
    ],
  );

  const items = useMemo(
    () =>
      mapWorkItemsToOverview(mergedWorkItems, {
        sessionsById,
        attentionItems: attention.items,
      }),
    [attention.items, mergedWorkItems, sessionsById],
  );

  const bot: BotOverviewProfile = useMemo(() => {
    if (rawBot) {
      return mapBotToOverviewProfile(rawBot);
    }
    return {
      id: botId,
      name: botId,
      role: null,
      avatar: null,
      paused: false,
    };
  }, [botId, rawBot]);

  const setOptimisticPatch = useCallback(
    (
      targetBotId: string,
      sessionId: string,
      patch: SessionOptimisticPatch | null,
    ) => {
      if (!mountedRef.current) return;
      setOptimisticByBot((prev) => {
        const existingBotMap = prev.get(targetBotId);
        if (patch === null) {
          if (!existingBotMap?.has(sessionId)) return prev;
          const nextOuter = new Map(prev);
          const nextInner = new Map(existingBotMap);
          nextInner.delete(sessionId);
          if (nextInner.size === 0) {
            nextOuter.delete(targetBotId);
          } else {
            nextOuter.set(targetBotId, nextInner);
          }
          return nextOuter;
        }
        const nextOuter = new Map(prev);
        const nextInner = new Map(existingBotMap ?? []);
        nextInner.set(sessionId, {
          ...nextInner.get(sessionId),
          ...patch,
        });
        nextOuter.set(targetBotId, nextInner);
        return nextOuter;
      });
    },
    [],
  );

  const markSessionPending = useCallback(
    (targetBotId: string, sessionId: string, pending: boolean) => {
      const lockKey = `${targetBotId}:${sessionId}`;
      if (pending) {
        inFlightKeysRef.current.add(lockKey);
      } else {
        inFlightKeysRef.current.delete(lockKey);
      }
      if (!mountedRef.current) return;
      setPendingByBot((prev) => {
        const nextOuter = new Map(prev);
        const nextSet = new Set(prev.get(targetBotId) ?? []);
        if (pending) {
          nextSet.add(sessionId);
        } else {
          nextSet.delete(sessionId);
        }
        if (nextSet.size === 0) {
          nextOuter.delete(targetBotId);
        } else {
          nextOuter.set(targetBotId, nextSet);
        }
        return nextOuter;
      });
    },
    [],
  );

  const createSession = useCallback(async (): Promise<string | null> => {
    const targetBotId = botId;
    if (!shell || !targetBotId) return null;
    if (creatingBotsRef.current.has(targetBotId)) {
      return null;
    }

    creatingBotsRef.current.add(targetBotId);
    setCreatingBots(new Set(creatingBotsRef.current));

    try {
      const workspace = rawBot
        ? resolveDefaultSessionWorkspace({ bot: rawBot, worktrees })
        : { projectId: null, worktreeId: null };
      const created = await shell.api.createSession({
        bot_id: targetBotId,
        project_id: workspace.projectId,
        worktree_id: workspace.worktreeId,
        session_kind: 'project',
        title: '',
      });
      await queryClient.invalidateQueries({
        queryKey: queryKeys.sessionsRoot(),
      });

      // 切换 botId 或页面已卸载后严禁串台打开旧 Bot 的新会话
      if (mountedRef.current && trackedBotIdRef.current === targetBotId) {
        getWorkbenchActions().openSessionTab({
          botId: targetBotId,
          sessionId: created.id,
          title: created.title.trim() || pick({ zh: '新会话', en: 'New chat' }),
        });
        onSessionCreated?.(created.id);
      }
      return created.id;
    } catch (err: unknown) {
      if (mountedRef.current && trackedBotIdRef.current === targetBotId) {
        toast.error(describeError(err, locale).text);
      }
      return null;
    } finally {
      creatingBotsRef.current.delete(targetBotId);
      if (mountedRef.current) {
        setCreatingBots(new Set(creatingBotsRef.current));
      }
    }
  }, [
    botId,
    locale,
    onSessionCreated,
    pick,
    queryClient,
    rawBot,
    shell,
    worktrees,
  ]);

  const renameSession = useCallback(
    async (sessionId: string, nextTitle: string): Promise<void> => {
      const targetBotId = botId;
      const trimmed = nextTitle.trim();
      if (!shell || !trimmed) return;

      const targetSession = sessionsById.get(sessionId);
      if (!targetSession || targetSession.bot_id !== targetBotId) return;
      if (targetSession.title.trim() === trimmed) return;

      const lockKey = `${targetBotId}:${sessionId}`;
      if (inFlightKeysRef.current.has(lockKey)) return;

      markSessionPending(targetBotId, sessionId, true);
      setOptimisticPatch(targetBotId, sessionId, { title: trimmed });

      try {
        await shell.api.patchSession(sessionId, {
          title: trimmed,
          expected_revision: targetSession.revision,
        });
        getWorkbenchActions().updateSpaceTab(
          botSpaceKey(targetBotId),
          `session:${sessionId}`,
          { title: trimmed },
        );
        await Promise.all([
          queryClient.invalidateQueries({ queryKey: queryKeys.sessionsRoot() }),
          queryClient.invalidateQueries({
            queryKey: queryKeys.session(sessionId),
          }),
        ]);
        setOptimisticPatch(targetBotId, sessionId, null);
      } catch (err: unknown) {
        setOptimisticPatch(targetBotId, sessionId, null);
        const message = describeError(err, locale).text;
        if (mountedRef.current && trackedBotIdRef.current === targetBotId) {
          toast.error(message);
        }
        throw new Error(message, { cause: err });
      } finally {
        markSessionPending(targetBotId, sessionId, false);
      }
    },
    [
      botId,
      locale,
      markSessionPending,
      queryClient,
      sessionsById,
      setOptimisticPatch,
      shell,
    ],
  );

  const archiveSession = useCallback(
    async (sessionId: string, archived: boolean): Promise<void> => {
      const targetBotId = botId;
      if (!shell) return;

      const targetSession = sessionsById.get(sessionId);
      if (
        !targetSession ||
        targetSession.bot_id !== targetBotId ||
        targetSession.session_kind === 'home'
      ) {
        return;
      }

      const lockKey = `${targetBotId}:${sessionId}`;
      if (inFlightKeysRef.current.has(lockKey)) return;

      markSessionPending(targetBotId, sessionId, true);
      setOptimisticPatch(targetBotId, sessionId, { archived });

      try {
        await shell.api.patchSession(sessionId, {
          archived,
          expected_revision: targetSession.revision,
        });
        await Promise.all([
          queryClient.invalidateQueries({ queryKey: queryKeys.sessionsRoot() }),
          queryClient.invalidateQueries({
            queryKey: queryKeys.session(sessionId),
          }),
          queryClient.invalidateQueries({ queryKey: queryKeys.botsRoot() }),
        ]);
        setOptimisticPatch(targetBotId, sessionId, null);
      } catch (err: unknown) {
        setOptimisticPatch(targetBotId, sessionId, null);
        if (mountedRef.current && trackedBotIdRef.current === targetBotId) {
          toast.error(describeError(err, locale).text);
        }
      } finally {
        markSessionPending(targetBotId, sessionId, false);
      }
    },
    [
      botId,
      locale,
      markSessionPending,
      queryClient,
      sessionsById,
      setOptimisticPatch,
      shell,
    ],
  );

  const deleteSession = useCallback(
    async (sessionId: string): Promise<void> => {
      const targetBotId = botId;
      if (!shell) return;

      const targetSession = sessionsById.get(sessionId);
      if (
        !targetSession ||
        targetSession.bot_id !== targetBotId ||
        targetSession.session_kind === 'home'
      ) {
        return;
      }

      const lockKey = `${targetBotId}:${sessionId}`;
      if (inFlightKeysRef.current.has(lockKey)) return;

      markSessionPending(targetBotId, sessionId, true);
      setOptimisticPatch(targetBotId, sessionId, { deleted: true });

      try {
        await shell.api.deleteSession(sessionId);
        const wb = getWorkbenchActions();
        wb.closeSpaceTab(
          botSpaceKey(targetBotId),
          'primary',
          `session:${sessionId}`,
        );
        wb.closeSpaceTab(
          botSpaceKey(targetBotId),
          'secondary',
          `session:${sessionId}`,
        );
        await Promise.all([
          queryClient.invalidateQueries({ queryKey: queryKeys.sessionsRoot() }),
          queryClient.invalidateQueries({ queryKey: queryKeys.botsRoot() }),
        ]);
        setOptimisticPatch(targetBotId, sessionId, null);
      } catch (err: unknown) {
        setOptimisticPatch(targetBotId, sessionId, null);
        if (mountedRef.current && trackedBotIdRef.current === targetBotId) {
          toast.error(describeError(err, locale).text);
        }
      } finally {
        markSessionPending(targetBotId, sessionId, false);
      }
    },
    [
      botId,
      locale,
      markSessionPending,
      queryClient,
      sessionsById,
      setOptimisticPatch,
      shell,
    ],
  );

  const togglePaused = useCallback(
    async (nextPaused: boolean): Promise<void> => {
      const targetBotId = botId;
      if (!shell || !rawBot) return;
      if (togglingPausedRef.current.has(targetBotId)) return;

      togglingPausedRef.current.add(targetBotId);
      try {
        if (nextPaused) {
          await shell.api.pauseBot(targetBotId, rawBot.revision);
        } else {
          await shell.api.resumeBot(targetBotId, rawBot.revision);
        }
        await Promise.all([
          queryClient.invalidateQueries({
            queryKey: queryKeys.botDetail(targetBotId),
          }),
          queryClient.invalidateQueries({ queryKey: queryKeys.botsRoot() }),
        ]);
      } catch (err: unknown) {
        if (mountedRef.current && trackedBotIdRef.current === targetBotId) {
          toast.error(describeError(err, locale).text);
        }
      } finally {
        togglingPausedRef.current.delete(targetBotId);
      }
    },
    [botId, locale, queryClient, rawBot, shell],
  );

  const loadMoreSessions = useCallback(() => {
    if (!sessionsQuery.hasNextPage || sessionsQuery.isFetchingNextPage) return;
    void sessionsQuery.fetchNextPage();
  }, [sessionsQuery]);

  const retry = useCallback(() => {
    void botDetailQuery.refetch();
    void sessionsQuery.refetch();
    void ownedItemsQuery.refetch();
    void originItemsQuery.refetch();
    invalidateWorkItemQueries(queryClient);
  }, [
    botDetailQuery,
    originItemsQuery,
    ownedItemsQuery,
    queryClient,
    sessionsQuery,
  ]);

  // 页面整体状态机：先判连接与 Bot 详情，再按当前切页判会话/任务加载与报错
  let loadState: BotOverviewLoadState = 'ready';
  let errorMessage: string | null = null;

  if (!shell) {
    loadState = 'loading';
  } else if (botDetailQuery.isError && !botDetailQuery.data) {
    loadState = 'error';
    errorMessage = describeError(botDetailQuery.error, locale).text;
  } else if (botDetailQuery.isLoading) {
    loadState = 'loading';
  } else if (
    activeTab === 'chats' &&
    sessionsQuery.isError &&
    !sessionsQuery.data
  ) {
    loadState = 'error';
    errorMessage = describeError(sessionsQuery.error, locale).text;
  } else if (activeTab === 'chats' && sessionsQuery.isLoading) {
    loadState = 'loading';
  } else if (
    activeTab === 'items' &&
    items.length === 0 &&
    (ownedItemsQuery.isError || originItemsQuery.isError)
  ) {
    loadState = 'error';
    const itemsError = ownedItemsQuery.error ?? originItemsQuery.error;
    errorMessage = describeError(itemsError, locale).text;
  } else if (
    activeTab === 'items' &&
    items.length === 0 &&
    (ownedItemsQuery.isLoading || originItemsQuery.isLoading)
  ) {
    loadState = 'loading';
  }

  const firstPageTotal = sessionsQuery.data?.pages[0]?.total;
  const unloadedCount =
    sessionsQuery.hasNextPage && typeof firstPageTotal === 'number'
      ? Math.max(0, firstPageTotal - rawSessions.length)
      : 0;
  const loadedNonArchivedCount = sessions.filter((s) => !s.archived).length;
  const loadedQuietCount = sessions.filter(
    (s) => !s.archived && s.kind !== 'home' && s.state === 'quiet',
  ).length;
  const totalSessionCount =
    unloadedCount > 0 ? loadedNonArchivedCount + unloadedCount : undefined;
  const totalQuietCount =
    unloadedCount > 0 ? loadedQuietCount + unloadedCount : undefined;

  return {
    loadState,
    errorMessage,
    bot,
    sessions,
    items,
    totalSessionCount,
    totalQuietCount,
    isCreatingSession,
    pendingSessionIds,
    retry,
    loadMoreSessions,
    createSession,
    renameSession,
    archiveSession,
    deleteSession,
    togglePaused,
  };
}
