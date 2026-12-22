import { useInbox } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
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
  const { locale } = useI18n();
  const pendingQuery = useInbox({ state: 'pending', limit: 100 });
  const historyQuery = useInbox({ limit: 100 });

  const pending: PagedList<InboxItem> = {
    items: pendingQuery.items,
    status: pendingQuery.isError
      ? 'error'
      : pendingQuery.data
        ? 'ready'
        : 'loading',
    error: pendingQuery.error
      ? describeError(pendingQuery.error, locale)
      : null,
    nextCursor: pendingQuery.data?.pages.at(-1)?.next_cursor ?? null,
    loadingMore: pendingQuery.isFetchingNextPage,
  };

  const history: PagedList<InboxItem> = {
    // 保留 choice 与 soul_edit 项（即便在 pendingQuery 先于 historyQuery 刷新的竞态窗口中仍为 pending），
    // 由 live-approvals.ts 统一按 ID 去重合并，防止对话流中的提示条或 Diff 卡短暂消失闪烁。
    items: historyQuery.items.filter(
      (item) =>
        item.state !== 'pending' ||
        item.kind === 'choice' ||
        (item.kind as string) === 'soul_edit',
    ),
    status: historyQuery.isError
      ? 'error'
      : historyQuery.data
        ? 'ready'
        : 'loading',
    error: historyQuery.error
      ? describeError(historyQuery.error, locale)
      : null,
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
