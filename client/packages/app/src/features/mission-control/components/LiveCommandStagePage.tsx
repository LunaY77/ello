import { useQueries, useQueryClient } from '@tanstack/react-query';
import { useCallback, useEffect, useMemo } from 'react';
import { toast } from 'sonner';

import {
  buildCommandStageFormations,
  buildCommandStageTriageEntries,
  buildStandbySpecialistRoster,
  type CommandStageChildTrack,
  type CommandStageFormation,
  type CommandStageStandbyBot,
} from './command-stage-helpers';
import { CommandStagePage } from './CommandStagePage';

import { paths } from '@/config/paths';
import {
  buildAttentionDeckQueueOrder,
  useAttention,
} from '@/features/approvals';
import {
  invalidateWorkItemQueries,
  queryKeys,
  useBots,
  useSessions,
  useShell,
  useWorkItemInfiniteList,
  useWorkItemRealtimeSync,
  useWorkItems,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { useNow } from '@/hooks/use-now';
import type {
  ListeningPort,
  SessionDelegationView,
  WorkItemView,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import { navigateTo, navigateWithViewTransition } from '@/lib/navigation';
import {
  getOverlaysActions,
  useLastConsumedUrgentJumpSeq,
  useOverlaysActions,
} from '@/store/overlays';
import { getWorkbenchActions, useMcUrgentJumpSeq } from '@/store/workbench';

const STAGE_ITEMS_LIMIT = 60;
const MAX_DELEGATION_QUERIES = 12;
const MAX_PORT_QUERIES = 8;

/**
 * 全局指挥舞台实时容器（挂载于 `/` 唯一首页）：
 * - 统一消费全端唯一 `useAttention()`（6 类 `pending` 阻塞）、`useBots()`、`useSessions()`、
 *   全状态 `WorkItem`（推进中 / 已完成 / 已取消）、活跃委派树与 worktree 预览端口；
 * - 彻底消灭空大卡与 0 消息「主对话 · 暂无消息」废卡，点击拍板行直开全局一叠 `LiveDeckOverlay`。
 */
export function LiveCommandStagePage() {
  const { locale, pick } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();
  const nowMs = useNow(true, 30_000);

  const { openDeckItem, markUrgentJumpConsumed } = useOverlaysActions();
  const mcUrgentJumpSeq = useMcUrgentJumpSeq();
  const lastConsumedUrgentJumpSeq = useLastConsumedUrgentJumpSeq();

  useWorkItemRealtimeSync();

  const { bots } = useBots({ include_paused: true });
  const { sessions } = useSessions({
    include_home: true,
    include_archived: false,
    limit: 200,
  });
  const attention = useAttention();

  const itemsQuery = useWorkItemInfiniteList({ limit: STAGE_ITEMS_LIMIT });
  const doneQuery = useWorkItems({ status: 'done', limit: STAGE_ITEMS_LIMIT });
  const cancelledQuery = useWorkItems({
    status: 'cancelled',
    limit: STAGE_ITEMS_LIMIT,
  });

  const botsById = useMemo(
    () => new Map(bots.map((bot) => [bot.id, bot])),
    [bots],
  );
  const sessionsById = useMemo(
    () => new Map(sessions.map((s) => [s.id, s])),
    [sessions],
  );

  // 合并活跃、已完成与已取消工作项（按 ID 去重），确保 4 档状态 Tab 实时精准
  const mergedWorkItems = useMemo<WorkItemView[]>(() => {
    const byId = new Map<string, WorkItemView>();
    for (const item of attention.needsYouWorkItems) {
      byId.set(item.id, item);
    }
    for (const item of itemsQuery.items) {
      byId.set(item.id, item);
    }
    for (const item of doneQuery.items) {
      if (!byId.has(item.id)) byId.set(item.id, item);
    }
    for (const item of cancelledQuery.items) {
      if (!byId.has(item.id)) byId.set(item.id, item);
    }
    return Array.from(byId.values());
  }, [
    attention.needsYouWorkItems,
    cancelledQuery.items,
    doneQuery.items,
    itemsQuery.items,
  ]);

  // 收集活跃编队（含带子提问的已完成编队）关联会话 ID，并行拉取 depth=1 委派树
  const trackedSessionIds = useMemo(() => {
    const ids: string[] = [];
    const seen = new Set<string>();
    for (const item of mergedWorkItems) {
      const sid = item.session_id;
      if (!sid || seen.has(sid)) continue;
      if (
        item.status === 'cancelled' ||
        (item.status === 'done' && (item.pending_child_asks_count ?? 0) === 0)
      ) {
        continue;
      }
      seen.add(sid);
      ids.push(sid);
      if (ids.length >= MAX_DELEGATION_QUERIES) break;
    }
    return ids;
  }, [mergedWorkItems]);

  const delegationQueries = useQueries({
    queries: trackedSessionIds.map((sid) => ({
      queryKey: queryKeys.sessionDelegations(sid),
      enabled: shell !== null,
      staleTime: 10_000,
      queryFn: ({ signal }: { signal: AbortSignal }) => {
        if (!shell) throw new Error('Disconnected');
        return shell.api.listSessionDelegations(sid, signal);
      },
    })),
  });

  const nestedSessionIds = useMemo(() => {
    const ids: string[] = [];
    const seen = new Set<string>(trackedSessionIds);
    for (let i = 0; i < trackedSessionIds.length; i += 1) {
      const items = delegationQueries[i]?.data?.items ?? [];
      for (const dlg of items) {
        if (
          dlg.sub_worker_count > 0 &&
          dlg.session_id &&
          !seen.has(dlg.session_id)
        ) {
          seen.add(dlg.session_id);
          ids.push(dlg.session_id);
          if (ids.length >= MAX_DELEGATION_QUERIES) return ids;
        }
      }
    }
    return ids;
  }, [delegationQueries, trackedSessionIds]);

  const nestedDelegationQueries = useQueries({
    queries: nestedSessionIds.map((sid) => ({
      queryKey: queryKeys.sessionDelegations(sid),
      enabled: shell !== null,
      staleTime: 10_000,
      queryFn: ({ signal }: { signal: AbortSignal }) => {
        if (!shell) throw new Error('Disconnected');
        return shell.api.listSessionDelegations(sid, signal);
      },
    })),
  });

  const delegationsBySessionId = useMemo(() => {
    const map = new Map<string, readonly SessionDelegationView[]>();
    for (let i = 0; i < trackedSessionIds.length; i += 1) {
      const sid = trackedSessionIds[i];
      const data = delegationQueries[i]?.data;
      if (sid && data?.items) {
        map.set(sid, data.items);
      }
    }
    for (let i = 0; i < nestedSessionIds.length; i += 1) {
      const sid = nestedSessionIds[i];
      const data = nestedDelegationQueries[i]?.data;
      if (sid && data?.items) {
        map.set(sid, data.items);
      }
    }
    return map;
  }, [
    delegationQueries,
    nestedDelegationQueries,
    nestedSessionIds,
    trackedSessionIds,
  ]);

  // 收集活跃编队关联的 worktree_id，并行拉取活跃预览端口
  const trackedWorktreeIds = useMemo(() => {
    const ids: string[] = [];
    const seen = new Set<string>();
    for (const item of mergedWorkItems) {
      if (item.status === 'cancelled') continue;
      const linkedSession = item.session_id
        ? sessionsById.get(item.session_id)
        : undefined;
      const wtId = item.worktree_id ?? linkedSession?.worktree_id ?? null;
      if (!wtId || seen.has(wtId)) continue;
      seen.add(wtId);
      ids.push(wtId);
      if (ids.length >= MAX_PORT_QUERIES) break;
    }
    return ids;
  }, [mergedWorkItems, sessionsById]);

  const portQueries = useQueries({
    queries: trackedWorktreeIds.map((wtId) => ({
      queryKey: queryKeys.worktreePorts(wtId),
      enabled: shell !== null,
      staleTime: 10_000,
      queryFn: ({ signal }: { signal: AbortSignal }) => {
        if (!shell) throw new Error('Disconnected');
        return shell.api.listWorktreePorts(wtId, false, signal);
      },
    })),
  });

  const portsByWorktreeId = useMemo(() => {
    const map = new Map<string, readonly ListeningPort[]>();
    for (let i = 0; i < trackedWorktreeIds.length; i += 1) {
      const wtId = trackedWorktreeIds[i];
      const data = portQueries[i]?.data;
      if (wtId && data?.items) {
        map.set(wtId, data.items);
      }
    }
    return map;
  }, [portQueries, trackedWorktreeIds]);

  const deckQueueOrder = useMemo(
    () => buildAttentionDeckQueueOrder(attention.items),
    [attention.items],
  );

  // 响应 ⌘⇧U 紧急拍板急跳信号
  useEffect(() => {
    if (mcUrgentJumpSeq <= lastConsumedUrgentJumpSeq) return;
    if (attention.isLoading) return;
    markUrgentJumpConsumed(mcUrgentJumpSeq);
    const firstTarget = deckQueueOrder[0];
    if (firstTarget) {
      openDeckItem(firstTarget, deckQueueOrder);
    }
  }, [
    attention.isLoading,
    deckQueueOrder,
    lastConsumedUrgentJumpSeq,
    markUrgentJumpConsumed,
    mcUrgentJumpSeq,
    openDeckItem,
  ]);

  const triageEntries = useMemo(
    () =>
      buildCommandStageTriageEntries({
        items: attention.items,
        botsById,
        sessionsById,
        nowMs,
        locale,
      }),
    [attention.items, botsById, locale, nowMs, sessionsById],
  );

  const formations = useMemo(
    () =>
      buildCommandStageFormations({
        workItems: mergedWorkItems,
        botsById,
        sessions,
        delegationsBySessionId,
        portsByWorktreeId,
        attentionItems: attention.items,
        locale,
      }),
    [
      attention.items,
      botsById,
      delegationsBySessionId,
      locale,
      mergedWorkItems,
      portsByWorktreeId,
      sessions,
    ],
  );

  const standbyBots = useMemo(
    () =>
      buildStandbySpecialistRoster({
        bots,
        sessions,
        formations,
      }),
    [bots, formations, sessions],
  );

  const handleOpenDeck = useCallback(
    (targetId: string) => {
      openDeckItem(targetId, deckQueueOrder);
    },
    [deckQueueOrder, openDeckItem],
  );

  const handleOpenFormation = useCallback(
    (formation: CommandStageFormation) => {
      openDeckItem(formation.id, deckQueueOrder);
    },
    [deckQueueOrder, openDeckItem],
  );

  const handleOpenPreview = useCallback(
    (formation: CommandStageFormation) => {
      if (formation.sessionId) {
        const previewUrl = formation.previewUrl ?? undefined;
        getWorkbenchActions().openToolTab(formation.ownerBotId, {
          kind: 'browser',
          sessionId: formation.sessionId,
          ...(formation.workItem.worktree_id
            ? { worktreeId: formation.workItem.worktree_id }
            : {}),
          ...(previewUrl ? { url: previewUrl } : {}),
          reuseOrigin: true,
        });
        if (previewUrl) {
          getOverlaysActions().requestBrowserNavigate(previewUrl);
        }
        navigateWithViewTransition(paths.session.getHref(formation.sessionId));
        return;
      }
      openDeckItem(formation.id, deckQueueOrder);
    },
    [deckQueueOrder, openDeckItem],
  );

  const handleOpenDiff = useCallback(
    (formation: CommandStageFormation) => {
      if (formation.sessionId) {
        getWorkbenchActions().openToolTab(formation.ownerBotId, {
          kind: 'file',
          sessionId: formation.sessionId,
          ...(formation.workItem.worktree_id
            ? { worktreeId: formation.workItem.worktree_id }
            : {}),
          viewMode: 'diff',
        });
        navigateWithViewTransition(paths.session.getHref(formation.sessionId));
        return;
      }
      openDeckItem(formation.id, deckQueueOrder);
    },
    [deckQueueOrder, openDeckItem],
  );

  const handleUpdateFormationStatus = useCallback(
    async (
      formation: CommandStageFormation,
      nextStatus: 'done' | 'cancelled',
    ) => {
      if (!shell) return;
      try {
        await shell.api.patchWorkItem(formation.id, {
          status: nextStatus,
          expected_revision: formation.workItem.revision,
        });
        invalidateWorkItemQueries(queryClient, formation.id);
        toast.success(
          nextStatus === 'done'
            ? pick({ zh: '已标记为完成', en: 'Marked as done' })
            : pick({ zh: '已取消任务', en: 'Task cancelled' }),
        );
      } catch (err: unknown) {
        toast.error(describeError(err, locale).text);
      }
    },
    [locale, pick, queryClient, shell],
  );

  const handleOpenChildTrack = useCallback(
    (child: CommandStageChildTrack, parent: CommandStageFormation) => {
      if (child.pendingDeckTargetId) {
        openDeckItem(child.pendingDeckTargetId, deckQueueOrder);
        return;
      }
      if (child.sessionId) {
        navigateWithViewTransition(paths.session.getHref(child.sessionId));
        return;
      }
      openDeckItem(parent.id, deckQueueOrder);
    },
    [deckQueueOrder, openDeckItem],
  );

  const handleOpenStandbyBot = useCallback((bot: CommandStageStandbyBot) => {
    if (bot.targetSessionId) {
      navigateWithViewTransition(paths.session.getHref(bot.targetSessionId));
      return;
    }
    navigateTo(paths.newChat.getHref(bot.id), false, { explicitNew: true });
  }, []);

  const handleRetry = useCallback(() => {
    void itemsQuery.refetch();
    void doneQuery.refetch();
    void cancelledQuery.refetch();
  }, [cancelledQuery, doneQuery, itemsQuery]);

  const errorMessage = itemsQuery.isError
    ? describeError(itemsQuery.error, locale).text
    : null;
  const isInitialLoading = itemsQuery.isLoading && mergedWorkItems.length === 0;

  return (
    <CommandStagePage
      triageEntries={triageEntries}
      formations={formations}
      standbyBots={standbyBots}
      loading={isInitialLoading}
      error={errorMessage}
      onRetry={handleRetry}
      onOpenDeck={handleOpenDeck}
      onOpenFormation={handleOpenFormation}
      onOpenPreview={handleOpenPreview}
      onOpenDiff={handleOpenDiff}
      onMarkFormationDone={(formation) => {
        void handleUpdateFormationStatus(formation, 'done');
      }}
      onCancelFormation={(formation) => {
        void handleUpdateFormationStatus(formation, 'cancelled');
      }}
      onOpenChildTrack={handleOpenChildTrack}
      onOpenStandbyBot={handleOpenStandbyBot}
      now={nowMs}
    />
  );
}
