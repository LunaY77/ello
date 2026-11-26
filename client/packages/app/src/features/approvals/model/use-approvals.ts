import { useInfiniteQuery, useQuery } from '@tanstack/react-query';

import { queryKeys, useShell } from '@/features/connection';
import type { Approval, Page } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { toPagedList, type PagedList } from '@/lib/query-list';

export interface ApprovalLists {
  pending: PagedList<Approval>;
  history: PagedList<Approval>;
  reload: () => void;
  loadMoreHistory: () => void;
}

export function findApproval(
  lists: Pick<ApprovalLists, 'pending' | 'history'>,
  id: number,
): Approval | undefined {
  return (
    lists.pending.items.find((item) => item.id === id) ??
    lists.history.items.find((item) => item.id === id)
  );
}

/** 声明“我在看审批”：使用 TanStack Query 读取待审批与历史（`exclude_status=pending`）。 */
export function useWatchApprovals(): ApprovalLists {
  const shell = useShell();

  const pendingQuery = useQuery({
    queryKey: queryKeys.approvals('pending'),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('未连接');
      return shell.api.listApprovals({ status: 'pending', limit: 200 }, signal);
    },
    enabled: shell !== null,
  });

  const historyQuery = useInfiniteQuery<
    Page<Approval>,
    Error,
    { pages: Page<Approval>[]; pageParams: (string | null)[] },
    ReturnType<typeof queryKeys.approvals>,
    string | null
  >({
    queryKey: queryKeys.approvals('history'),
    initialPageParam: null,
    queryFn: ({ pageParam, signal }) => {
      if (!shell) throw new Error('未连接');
      return shell.api.listApprovals(
        { exclude_status: 'pending', cursor: pageParam, limit: 50 },
        signal,
      );
    },
    getNextPageParam: (lastPage, _allPages, lastParam) => {
      if (!lastPage.next_cursor || lastPage.next_cursor === lastParam)
        return undefined;
      return lastPage.next_cursor;
    },
    enabled: shell !== null,
  });

  const pending: PagedList<Approval> = {
    items: pendingQuery.data?.items ?? [],
    status: pendingQuery.isError
      ? 'error'
      : pendingQuery.data
        ? 'ready'
        : 'loading',
    error: pendingQuery.error ? describeError(pendingQuery.error) : null,
    nextCursor: pendingQuery.data?.next_cursor ?? null,
    loadingMore: false,
  };

  const history = toPagedList(historyQuery);

  return {
    pending,
    history,
    reload: () => {
      void pendingQuery.refetch();
      void historyQuery.refetch();
    },
    loadMoreHistory: () => {
      if (historyQuery.hasNextPage && !historyQuery.isFetchingNextPage) {
        void historyQuery.fetchNextPage();
      }
    },
  };
}
