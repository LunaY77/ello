import { useQueryClient } from '@tanstack/react-query';
import { useCallback, useEffect, useMemo, useState } from 'react';
import { useNavigate } from 'react-router';

import { usePaneActive } from '@/components/layouts';
import { paths } from '@/config/paths';
import { useAttention } from '@/features/approvals';
import {
  invalidateWorkItemQueries,
  useBots,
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

  const isSearchMode = debouncedQuery.length > 0;
  const { bots } = useBots({ include_paused: true });
  const attention = useAttention();

  const itemsQuery = useWorkItemInfiniteList({
    q: debouncedQuery || undefined,
    limit: PAGE_SIZE,
  });

  // 全量 needs_you 查询（与 useAttention 共享缓存数据），确保跨页待拍板项零漏报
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
      limit: PAGE_SIZE,
    },
    scope === 'all' && !isSearchMode,
  );
  const cancelledQuery = useWorkItems(
    {
      status: 'cancelled',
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

  // 合并首页全量扁平列表与全量 needs_you 项，确保第 2+ 页待拍板项不被分页截断
  const allFlatItems = useMemo<WorkItemView[]>(() => {
    if (isSearchMode) return itemsQuery.items;
    const seen = new Set(itemsQuery.items.map((it) => it.id));
    const extraUrgentItems = mergedNeedsYouWorkItems.filter(
      (it) => !seen.has(it.id),
    );
    return extraUrgentItems.length > 0
      ? [...extraUrgentItems, ...itemsQuery.items]
      : itemsQuery.items;
  }, [isSearchMode, itemsQuery.items, mergedNeedsYouWorkItems]);

  const doneItems = useMemo<WorkItemView[]>(() => {
    const merged: WorkItemView[] = [];
    const seen = new Set<string>();
    for (const item of [...doneQuery.items, ...cancelledQuery.items]) {
      if (seen.has(item.id)) continue;
      seen.add(item.id);
      merged.push(item);
    }
    return merged;
  }, [cancelledQuery.items, doneQuery.items]);

  const handleLoadMore = useCallback(() => {
    if (!itemsQuery.hasMore || itemsQuery.isFetchingNextPage) return;
    void itemsQuery.fetchNextPage();
  }, [itemsQuery]);

  const handleRetry = useCallback(() => {
    void itemsQuery.refetch();
    void needsYouItemsQuery.refetch();
  }, [itemsQuery, needsYouItemsQuery]);

  const handleChatWithBot = useCallback(
    (botId: string) => {
      void navigate(paths.bot.getHref(botId));
    },
    [navigate],
  );

  const isInitialLoading =
    itemsQuery.isLoading &&
    allFlatItems.length === 0 &&
    !itemsQuery.isPlaceholderData;
  const isUrgentJumpLoading =
    itemsQuery.isLoading ||
    (!isSearchMode && needsYouItemsQuery.isLoading) ||
    attention.isLoading;
  const errorMessage = itemsQuery.isError
    ? describeError(itemsQuery.error, locale).text
    : null;
  const dndSuppressed = dnd.enabled && !dnd.allowP0Bypass;

  return (
    <MissionControlPage
      items={allFlatItems}
      doneRootItems={doneItems}
      bots={bots}
      loading={isInitialLoading}
      error={errorMessage}
      onRetry={handleRetry}
      hasMore={itemsQuery.hasMore}
      loadingMore={itemsQuery.isFetchingNextPage}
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
      onChatWithBot={handleChatWithBot}
    />
  );
}
