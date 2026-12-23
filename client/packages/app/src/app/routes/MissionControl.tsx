import { useQueryClient } from '@tanstack/react-query';
import { useCallback, useEffect, useMemo, useState } from 'react';
import { useNavigate } from 'react-router';

import { usePaneActive } from '@/components/layouts';
import { paths } from '@/config/paths';
import { useAttention } from '@/features/approvals';
import {
  invalidateWorkItemQueries,
  useBots,
  useExpandedChildrenQueries,
  useWorkItemInfiniteList,
  useWorkItemRealtimeSync,
  useWorkItems,
} from '@/features/connection';
import {
  MissionControlPage,
  type MissionControlScope,
} from '@/features/mission-control';
import { useI18n } from '@/hooks/use-i18n';
import type { WorkItemView } from '@/lib/api';
import { describeError } from '@/lib/errors';
import {
  useDeckCloseSeq,
  useDeckOverlay,
  useLastClosedDeckItemId,
  useLastConsumedUrgentJumpSeq,
  useOverlaysActions,
} from '@/store/overlays';
import { useDndPrefs } from '@/store/prefs';
import { useMcUrgentJumpSeq } from '@/store/workbench';

const PAGE_SIZE = 50;

/**
 * 全局 Mission Control 路由（`/mission-control`）：
 * 接通真实 `useWorkItems` / `useWorkItemInfiniteList` / `useBots` / `useAttention` 与全局唯一 `LiveDeckOverlay`。
 */
export default function MissionControlRoute() {
  const { locale } = useI18n();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const paneActive = usePaneActive();
  const dnd = useDndPrefs();
  const mcUrgentJumpSeq = useMcUrgentJumpSeq();

  const deckOverlay = useDeckOverlay();
  const deckCloseSeq = useDeckCloseSeq();
  const lastClosedDeckItemId = useLastClosedDeckItemId();
  const lastConsumedUrgentJumpSeq = useLastConsumedUrgentJumpSeq();
  const { openDeckItem, markUrgentJumpConsumed } = useOverlaysActions();

  useWorkItemRealtimeSync();

  useEffect(() => {
    if (!paneActive) return;
    invalidateWorkItemQueries(queryClient);
  }, [paneActive, queryClient]);

  const [scope, setScope] = useState<MissionControlScope>('active');
  const [debouncedQuery, setDebouncedQuery] = useState('');
  const [expandedParentIds, setExpandedParentIds] = useState<readonly string[]>(
    [],
  );

  const isSearchMode = debouncedQuery.length > 0;
  const { bots } = useBots({ include_paused: true });
  const attention = useAttention();

  const rootQuery = useWorkItemInfiniteList({
    root_only: isSearchMode ? undefined : true,
    q: debouncedQuery || undefined,
    limit: PAGE_SIZE,
  });

  // 全深度 needs_you 查询（与 useAttention 共享缓存数据），确保未展开父节点或跨页待拍板项零漏报
  const needsYouItemsQuery = useWorkItems(
    {
      status: 'needs_you',
      limit: 100,
    },
    !isSearchMode,
  );

  const doneQuery = useWorkItems(
    {
      status: 'done',
      root_only: true,
      limit: PAGE_SIZE,
    },
    scope === 'all' && !isSearchMode,
  );
  const cancelledQuery = useWorkItems(
    {
      status: 'cancelled',
      root_only: true,
      limit: PAGE_SIZE,
    },
    scope === 'all' && !isSearchMode,
  );

  // 合并 attention 与 needsYouItemsQuery 的全量 needs_you 工作项
  const mergedNeedsYouWorkItems = useMemo<WorkItemView[]>(() => {
    const byId = new Map<string, WorkItemView>();
    for (const item of attention.needsYouWorkItems) {
      byId.set(item.id, item);
    }
    for (const item of needsYouItemsQuery.items) {
      byId.set(item.id, item);
    }
    return Array.from(byId.values());
  }, [attention.needsYouWorkItems, needsYouItemsQuery.items]);

  // 合并首页根列表与全量 needs_you 根项，确保第 2+ 页根级待拍板项不被分页截断
  const allRootItems = useMemo<WorkItemView[]>(() => {
    if (isSearchMode) return rootQuery.items;
    const seen = new Set(rootQuery.items.map((it) => it.id));
    const extraUrgentRoots = mergedNeedsYouWorkItems.filter(
      (it) => !it.parent_item_id && !seen.has(it.id),
    );
    return extraUrgentRoots.length > 0
      ? [...extraUrgentRoots, ...rootQuery.items]
      : rootQuery.items;
  }, [isSearchMode, mergedNeedsYouWorkItems, rootQuery.items]);

  const needsYouChildren = useMemo<WorkItemView[]>(
    () =>
      isSearchMode
        ? []
        : mergedNeedsYouWorkItems.filter((it) => Boolean(it.parent_item_id)),
    [isSearchMode, mergedNeedsYouWorkItems],
  );

  const doneRootItems = useMemo<WorkItemView[]>(() => {
    const merged: WorkItemView[] = [];
    const seen = new Set<string>();
    for (const item of [...doneQuery.items, ...cancelledQuery.items]) {
      if (seen.has(item.id)) continue;
      seen.add(item.id);
      merged.push(item);
    }
    return merged;
  }, [cancelledQuery.items, doneQuery.items]);

  // 按需拉取带子项的根项与用户展开父节点的直接子项（2 层父子协作树）
  const childrenQueryParentIds = useMemo(() => {
    const ids = new Set<string>();
    for (const item of allRootItems) {
      if (item.progress.total > 0) {
        ids.add(item.id);
      }
    }
    for (const id of expandedParentIds) {
      ids.add(id);
    }
    return Array.from(ids).sort();
  }, [allRootItems, expandedParentIds]);

  const childrenQueries = useExpandedChildrenQueries(childrenQueryParentIds);
  const childrenCacheKey = childrenQueries
    .map((q) => String(q.dataUpdatedAt))
    .join('|');

  const childrenByParent = useMemo<Record<string, WorkItemView[]>>(() => {
    const map: Record<string, WorkItemView[]> = {};
    childrenQueryParentIds.forEach((parentId, idx) => {
      const childItems = childrenQueries[idx]?.data?.items;
      if (childItems) {
        map[parentId] = childItems;
      }
    });
    return map;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [childrenCacheKey, childrenQueryParentIds]);

  const handleLoadMore = useCallback(() => {
    if (!rootQuery.hasMore || rootQuery.isFetchingNextPage) return;
    void rootQuery.fetchNextPage();
  }, [rootQuery]);

  const handleRetry = useCallback(() => {
    void rootQuery.refetch();
    void needsYouItemsQuery.refetch();
  }, [needsYouItemsQuery, rootQuery]);

  const handleChatWithBot = useCallback(
    (botId: string) => {
      void navigate(paths.bot.getHref(botId));
    },
    [navigate],
  );

  const isInitialLoading =
    rootQuery.isLoading &&
    allRootItems.length === 0 &&
    !rootQuery.isPlaceholderData;
  const isUrgentJumpLoading =
    rootQuery.isLoading ||
    (!isSearchMode && needsYouItemsQuery.isLoading) ||
    attention.isLoading;
  const errorMessage = rootQuery.isError
    ? describeError(rootQuery.error, locale).text
    : null;
  const dndSuppressed = dnd.enabled && !dnd.allowP0Bypass;

  return (
    <MissionControlPage
      items={allRootItems}
      childrenByParent={childrenByParent}
      needsYouChildren={needsYouChildren}
      doneRootItems={doneRootItems}
      bots={bots}
      loading={isInitialLoading}
      error={errorMessage}
      onRetry={handleRetry}
      hasMore={rootQuery.hasMore}
      loadingMore={rootQuery.isFetchingNextPage}
      onLoadMore={handleLoadMore}
      paneActive={paneActive}
      dndSuppressed={dndSuppressed}
      urgentJumpSeq={mcUrgentJumpSeq}
      consumedUrgentJumpSeq={lastConsumedUrgentJumpSeq}
      onConsumeUrgentJump={markUrgentJumpConsumed}
      urgentJumpLoading={isUrgentJumpLoading}
      onOpenDeckItem={openDeckItem}
      externalDeckOpen={deckOverlay !== null}
      externalDeckCloseSeq={deckCloseSeq}
      externalLastClosedDeckItemId={lastClosedDeckItemId}
      onScopeChange={setScope}
      onDebouncedQueryChange={setDebouncedQuery}
      onExpandedParentIdsChange={setExpandedParentIds}
      onChatWithBot={handleChatWithBot}
    />
  );
}
