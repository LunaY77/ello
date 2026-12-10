import {
  useInfiniteQuery,
  useQueries,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query';
import { useEffect, useMemo } from 'react';

import { useShell } from './context';
import { queryKeys } from './query-keys';

import type {
  InboxItem,
  WorkItemComment,
  WorkItemQuery,
  WorkItemStatus,
  WorkItemView,
} from '@/lib/api';

export type WorkItemScope = 'active' | 'all';

const WORK_ITEM_DELTA_ENTITIES = new Set([
  'work_item',
  'work_item_comment',
  'work_item_link',
  'work_item_dependency',
  'inbox',
]);

/**
 * 全站共享 WorkItem TanStack Query Key 工厂：
 * `MissionControlPage`、`ItemsPanel` 与 `ItemDetailView` 100% 共享此前缀，
 * 任一入口的变更或 Global Delta SSE 都能同步刷新所有缓存视图。
 */
export const workItemQueryKeys = {
  all: () => ['work-items'] as const,
  list: (query: WorkItemQuery = {}) => ['work-items', 'list', query] as const,
  infinite: (query: Omit<WorkItemQuery, 'cursor'> = {}) =>
    ['work-items', 'infinite', query] as const,
  roots: (params: {
    ownerBotId: string | null;
    q: string;
    scope: WorkItemScope;
  }) => ['work-items', 'roots', params] as const,
  doneRoots: (params: { ownerBotId: string | null; q: string }) =>
    ['work-items', 'done-roots', params] as const,
  needsYouChildren: (params: { ownerBotId: string | null; q: string }) =>
    ['work-items', 'needs-you-children', params] as const,
  children: (parentId: string) => ['work-items', 'children', parentId] as const,
  detail: (itemId: string) => ['work-items', 'detail', itemId] as const,
  comments: (itemId: string) => ['work-items', 'comments', itemId] as const,
};

export const workItemKeys = workItemQueryKeys;

/** 精确失效共享的 WorkItem 列表、详情与评论缓存。 */
export function invalidateWorkItemQueries(
  queryClient: ReturnType<typeof useQueryClient>,
  itemId?: string,
): void {
  void queryClient.invalidateQueries({ queryKey: workItemQueryKeys.all() });
  if (itemId) {
    void queryClient.invalidateQueries({
      queryKey: workItemQueryKeys.detail(itemId),
    });
    void queryClient.invalidateQueries({
      queryKey: workItemQueryKeys.comments(itemId),
    });
  }
}

/**
 * 监听 Global Delta SSE（`work_item` / `work_item_comment` / `inbox` / `reset`），
 * 与 `ChangeSyncBridge` 及变更后的主动失效形成双保险实时同步。
 */
export function useWorkItemRealtimeSync(): void {
  const shell = useShell();
  const queryClient = useQueryClient();

  useEffect(() => {
    if (!shell) return;
    return shell.onChanges((payload) => {
      if (payload === 'reset') {
        void queryClient.invalidateQueries({
          queryKey: workItemQueryKeys.all(),
        });
        return;
      }
      const touchesWorkItem = payload.some((delta) =>
        WORK_ITEM_DELTA_ENTITIES.has(delta.entity),
      );
      if (touchesWorkItem) {
        void queryClient.invalidateQueries({
          queryKey: workItemQueryKeys.all(),
        });
      }
    });
  }, [queryClient, shell]);
}

export const useWorkItemSseSync = useWorkItemRealtimeSync;

/** 通用 WorkItem 单页查询（供 Mission Control 列表 / needs_you 投影 / 终态列表复用）。 */
export function useWorkItems(query: WorkItemQuery = {}, enabled = true) {
  const shell = useShell();
  const result = useQuery({
    queryKey: workItemQueryKeys.list(query),
    enabled: enabled && shell !== null,
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('Shell not connected');
      return shell.api.listWorkItems(query, signal);
    },
  });
  return {
    ...result,
    items: result.data?.items ?? [],
    hasMore: result.data?.has_more ?? false,
    nextCursor: result.data?.next_cursor ?? null,
  };
}

/**
 * 通用 WorkItem 游标分页查询（供 `ItemsPanel` 与 `MissionControlPage` 根列表复用）：
 * 自动去重合并多页数据，失效时完整刷新全部已加载页，杜绝手写 `extraPages` 漂移。
 */
export function useWorkItemInfiniteList(
  query: Omit<WorkItemQuery, 'cursor'> = {},
  enabled = true,
) {
  const shell = useShell();
  const result = useInfiniteQuery({
    queryKey: workItemQueryKeys.infinite(query),
    enabled: enabled && shell !== null,
    initialPageParam: null as string | null,
    queryFn: ({ pageParam, signal }) => {
      if (!shell) throw new Error('Shell not connected');
      return shell.api.listWorkItems(
        {
          ...query,
          cursor: pageParam ?? undefined,
        },
        signal,
      );
    },
    getNextPageParam: (lastPage) =>
      lastPage.has_more ? (lastPage.next_cursor ?? undefined) : undefined,
  });

  const items = useMemo<WorkItemView[]>(() => {
    const pages = result.data?.pages;
    if (!pages) return [];
    const merged: WorkItemView[] = [];
    const seen = new Set<string>();
    for (const page of pages) {
      for (const entry of page.items) {
        if (seen.has(entry.id)) continue;
        seen.add(entry.id);
        merged.push(entry);
      }
    }
    return merged;
  }, [result.data?.pages]);

  return {
    ...result,
    items,
    hasMore: result.hasNextPage,
  };
}

export function useWorkItemRootsQuery(params: {
  ownerBotId: string | null;
  q: string;
  scope: WorkItemScope;
}) {
  const shell = useShell();
  const trimmedQ = params.q.trim();
  const isSearchMode = trimmedQ.length > 0;

  return useInfiniteQuery({
    queryKey: workItemQueryKeys.roots({
      ownerBotId: params.ownerBotId,
      q: trimmedQ,
      scope: params.scope,
    }),
    enabled: shell !== null,
    initialPageParam: null as string | null,
    queryFn: ({ pageParam, signal }) => {
      if (!shell) throw new Error('Shell not connected');
      const query: WorkItemQuery = {
        limit: 50,
        cursor: pageParam ?? undefined,
        owner_bot_id: params.ownerBotId ?? undefined,
        q: trimmedQ || undefined,
        // 搜索态不传 root_only，允许命中子项并由列表作为孤儿项平铺附 `↳ Parent`
        ...(isSearchMode ? {} : { root_only: true }),
      };
      return shell.api.listWorkItems(query, signal);
    },
    getNextPageParam: (lastPage) =>
      lastPage.has_more ? (lastPage.next_cursor ?? undefined) : undefined,
  });
}

/** 展开 Done 分组时懒加载终态根项（`done` + `cancelled` 键集分页）。 */
export function useDoneRootItemsQuery(params: {
  ownerBotId: string | null;
  q: string;
  enabled: boolean;
}) {
  const shell = useShell();
  const trimmedQ = params.q.trim();

  const makeStatusQuery = (
    status: Extract<WorkItemStatus, 'done' | 'cancelled'>,
  ) => ({
    queryKey: [
      ...workItemQueryKeys.doneRoots({
        ownerBotId: params.ownerBotId,
        q: trimmedQ,
      }),
      status,
    ] as const,
    enabled: shell !== null && params.enabled,
    initialPageParam: null as string | null,
    queryFn: ({
      pageParam,
      signal,
    }: {
      pageParam: string | null;
      signal: AbortSignal;
    }) => {
      if (!shell) throw new Error('Shell not connected');
      return shell.api.listWorkItems(
        {
          root_only: true,
          status,
          owner_bot_id: params.ownerBotId ?? undefined,
          q: trimmedQ || undefined,
          cursor: pageParam ?? undefined,
          limit: 50,
        },
        signal,
      );
    },
    getNextPageParam: (lastPage: {
      has_more: boolean;
      next_cursor?: string | null;
    }) => (lastPage.has_more ? (lastPage.next_cursor ?? undefined) : undefined),
  });

  const doneQuery = useInfiniteQuery(makeStatusQuery('done'));
  const cancelledQuery = useInfiniteQuery(makeStatusQuery('cancelled'));

  return { doneQuery, cancelledQuery };
}

/**
 * 零审批漏报辅助查询：拉取 `status=needs_you`（含 `depth 2` 子项），
 * 确保即使父项尚未展开也能立即在 `Needs you` 顶部投影直达行。
 */
export function useNeedsYouChildrenQuery(params: {
  ownerBotId: string | null;
  q: string;
}) {
  const shell = useShell();
  const trimmedQ = params.q.trim();

  return useQuery({
    queryKey: workItemQueryKeys.needsYouChildren({
      ownerBotId: params.ownerBotId,
      q: trimmedQ,
    }),
    enabled: shell !== null,
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('Shell not connected');
      return shell.api.listWorkItems(
        {
          status: 'needs_you',
          owner_bot_id: params.ownerBotId ?? undefined,
          q: trimmedQ || undefined,
          limit: 100,
        },
        signal,
      );
    },
  });
}

/** 懒加载已展开父项的直接子项（`limit=100`，不受 `Active | All` 隐藏已完成子项）。 */
export function useExpandedChildrenQueries(parentIds: readonly string[]) {
  const shell = useShell();

  return useQueries({
    queries: parentIds.map((parentId) => ({
      queryKey: workItemQueryKeys.children(parentId),
      enabled: shell !== null,
      queryFn: ({ signal }: { signal: AbortSignal }) => {
        if (!shell) throw new Error('Shell not connected');
        return shell.api.listWorkItems(
          { parent_item_id: parentId, limit: 100 },
          signal,
        );
      },
    })),
  });
}

/** 单条 WorkItem 详情查询（含 `children` 与最新 `links`/`progress`）。 */
export function useWorkItemDetailQuery(itemId: string | null, enabled = true) {
  const shell = useShell();
  return useQuery({
    queryKey: workItemQueryKeys.detail(itemId ?? ''),
    enabled: enabled && shell !== null && itemId !== null,
    queryFn: ({ signal }) => {
      if (!shell || !itemId) throw new Error('Missing shell or itemId');
      return shell.api.getWorkItem(itemId, signal);
    },
  });
}

export const useWorkItemDetail = useWorkItemDetailQuery;

/** 单条 WorkItem 评论时间线游标分页查询。 */
export function useWorkItemCommentsQuery(
  itemId: string | null,
  enabled = true,
) {
  const shell = useShell();
  const result = useInfiniteQuery({
    queryKey: workItemQueryKeys.comments(itemId ?? ''),
    enabled: enabled && shell !== null && itemId !== null,
    initialPageParam: null as string | null,
    queryFn: ({ pageParam, signal }) => {
      if (!shell || !itemId) throw new Error('Missing shell or itemId');
      return shell.api.listWorkItemComments(
        itemId,
        { cursor: pageParam ?? undefined, limit: 50 },
        signal,
      );
    },
    getNextPageParam: (lastPage) =>
      lastPage.has_more ? (lastPage.next_cursor ?? undefined) : undefined,
  });

  const comments = useMemo<WorkItemComment[]>(() => {
    const pages = result.data?.pages;
    if (!pages) return [];
    const merged: WorkItemComment[] = [];
    const seen = new Set<string>();
    for (const page of pages) {
      for (const entry of page.items) {
        if (seen.has(entry.id)) continue;
        seen.add(entry.id);
        merged.push(entry);
      }
    }
    return merged;
  }, [result.data?.pages]);

  return {
    ...result,
    comments,
    hasMore: result.hasNextPage,
  };
}

/** 查询关联在 WorkItem 上的待审批 Inbox 项，仅保留 `state === 'pending'` 条目。 */
export function useWorkItemPendingInboxQueries(
  inboxIds: readonly string[],
): InboxItem[] {
  const shell = useShell();
  const results = useQueries({
    queries: inboxIds.map((id) => ({
      queryKey: queryKeys.inboxItem(id),
      enabled: shell !== null && id.length > 0,
      queryFn: ({ signal }: { signal: AbortSignal }) => {
        if (!shell) throw new Error('Shell not connected');
        return shell.api.getInboxItem(id, signal).catch(() => null);
      },
    })),
  });

  const pendingKey = results
    .map((r) => `${r.data?.id ?? ''}:${r.data?.state ?? ''}:${r.dataUpdatedAt}`)
    .join('|');

  return useMemo(() => {
    const items: InboxItem[] = [];
    for (const res of results) {
      if (res.data && res.data.state === 'pending') {
        items.push(res.data);
      }
    }
    return items;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [pendingKey]);
}
