import {
  useInfiniteQuery,
  useQueries,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query';
import { useEffect } from 'react';

import type { MissionControlScope } from './work-item-helpers';

import { useShell } from '@/features/connection';
import type { WorkItemQuery, WorkItemStatus } from '@/lib/api';

export const workItemQueryKeys = {
  all: () => ['work-items'] as const,
  roots: (params: {
    ownerBotId: string | null;
    q: string;
    scope: MissionControlScope;
  }) => ['work-items', 'roots', params] as const,
  doneRoots: (params: { ownerBotId: string | null; q: string }) =>
    ['work-items', 'done-roots', params] as const,
  needsYouChildren: (params: { ownerBotId: string | null; q: string }) =>
    ['work-items', 'needs-you-children', params] as const,
  children: (parentId: string) => ['work-items', 'children', parentId] as const,
  detail: (itemId: string) => ['work-items', 'detail', itemId] as const,
  comments: (itemId: string) => ['work-items', 'comments', itemId] as const,
};

/**
 * 监听 Global Delta SSE（`work_item.updated` / `inbox` / `reset`），
 * 与审批决议后的主动失效形成双保险同步。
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
      const touchesWorkItem = payload.some(
        (delta) => delta.entity === 'work_item' || delta.entity === 'inbox',
      );
      if (touchesWorkItem) {
        void queryClient.invalidateQueries({
          queryKey: workItemQueryKeys.all(),
        });
      }
    });
  }, [queryClient, shell]);
}

export function useWorkItemRootsQuery(params: {
  ownerBotId: string | null;
  q: string;
  scope: MissionControlScope;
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
export function useExpandedChildrenQueries(parentIds: string[]) {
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

export const workItemKeys = workItemQueryKeys;
export const useWorkItemSseSync = useWorkItemRealtimeSync;
export const useWorkItemDetail = useWorkItemDetailQuery;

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

export function useWorkItems(query: WorkItemQuery = {}, enabled = true) {
  const shell = useShell();
  const result = useQuery({
    queryKey: [...workItemQueryKeys.all(), 'list', query] as const,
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

export function useWorkItemDetailQuery(itemId: string | null) {
  const shell = useShell();
  return useQuery({
    queryKey: workItemQueryKeys.detail(itemId ?? ''),
    enabled: shell !== null && itemId !== null,
    queryFn: ({ signal }) => {
      if (!shell || !itemId) throw new Error('Missing shell or itemId');
      return shell.api.getWorkItem(itemId, signal);
    },
  });
}

export function useWorkItemCommentsQuery(itemId: string | null) {
  const shell = useShell();
  return useInfiniteQuery({
    queryKey: workItemQueryKeys.comments(itemId ?? ''),
    enabled: shell !== null && itemId !== null,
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
}
