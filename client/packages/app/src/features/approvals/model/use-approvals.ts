import { useInbox } from '@/features/connection';
import type { InboxItem } from '@/lib/api';
import { describeError } from '@/lib/errors';
import type { PagedList } from '@/lib/query-list';

export interface ApprovalLists {
  pending: PagedList<InboxItem>;
  history: PagedList<InboxItem>;
  reload: () => void;
  loadMoreHistory: () => void;
}

export function findApproval(
  lists: Pick<ApprovalLists, 'pending' | 'history'>,
  id: string,
): InboxItem | undefined {
  return (
    lists.pending.items.find((item) => item.id === id) ??
    lists.history.items.find((item) => item.id === id)
  );
}

/** 读取统一收件箱中的审批与决策项（待处理与已处理历史，含 cmd / browser_write / computer_foreground / choice）。 */
export function useWatchApprovals(): ApprovalLists {
  const pendingQuery = useInbox({ state: 'pending', limit: 100 });
  const historyQuery = useInbox({ limit: 100 });

  const pending: PagedList<InboxItem> = {
    items: pendingQuery.items,
    status: pendingQuery.isError
      ? 'error'
      : pendingQuery.data
        ? 'ready'
        : 'loading',
    error: pendingQuery.error ? describeError(pendingQuery.error) : null,
    nextCursor: pendingQuery.data?.pages.at(-1)?.next_cursor ?? null,
    loadingMore: pendingQuery.isFetchingNextPage,
  };

  const history: PagedList<InboxItem> = {
    items: historyQuery.items.filter((item) => item.state !== 'pending'),
    status: historyQuery.isError
      ? 'error'
      : historyQuery.data
        ? 'ready'
        : 'loading',
    error: historyQuery.error ? describeError(historyQuery.error) : null,
    nextCursor: historyQuery.data?.pages.at(-1)?.next_cursor ?? null,
    loadingMore: historyQuery.isFetchingNextPage,
  };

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
