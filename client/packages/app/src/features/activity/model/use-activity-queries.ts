import {
  useInfiniteQuery,
  useQuery,
  type InfiniteData,
  type QueryKey,
} from '@tanstack/react-query';

import { queryKeys, useShell } from '@/features/connection';
import type { OutboxRow, Page, Run, Session, Timer } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { toPagedList, type PagedList } from '@/lib/query-list';

function usePagedQuery<T>(
  key: QueryKey,
  fetcher: (cursor: string | null, signal: AbortSignal) => Promise<Page<T>>,
  enabled = true,
) {
  const shell = useShell();
  const query = useInfiniteQuery<
    Page<T>,
    Error,
    InfiniteData<Page<T>, string | null>,
    QueryKey,
    string | null
  >({
    queryKey: key,
    initialPageParam: null,
    queryFn: ({ pageParam, signal }) => fetcher(pageParam, signal),
    getNextPageParam: (lastPage, _allPages, lastParam) => {
      if (!lastPage.next_cursor || lastPage.next_cursor === lastParam)
        return undefined;
      return lastPage.next_cursor;
    },
    enabled: shell !== null && enabled,
  });

  return {
    list: toPagedList(query),
    reload: () => void query.refetch(),
    loadMore: () => {
      if (query.hasNextPage && !query.isFetchingNextPage) {
        void query.fetchNextPage();
      }
    },
  };
}

export function useRunsQuery() {
  const shell = useShell();
  return usePagedQuery<Run>(queryKeys.runs({}), (cursor, signal) => {
    if (!shell) throw new Error('未连接');
    return shell.api.listRuns({ cursor, limit: 50 }, signal);
  });
}

export function useTimersQuery(enabled = true) {
  const shell = useShell();
  return usePagedQuery<Timer>(
    queryKeys.timersPaged({ status: 'active,paused' }),
    (cursor, signal) => {
      if (!shell) throw new Error('未连接');
      return shell.api.listTimers(
        { status: 'active,paused', cursor, limit: 50 },
        signal,
      );
    },
    enabled,
  );
}

export function useTimerHistoryQuery(enabled: boolean) {
  const shell = useShell();
  return usePagedQuery<Timer>(
    queryKeys.timersPaged({ status: 'done,cancelled' }),
    (cursor, signal) => {
      if (!shell) throw new Error('未连接');
      return shell.api.listTimers(
        { status: 'done,cancelled', cursor, limit: 50 },
        signal,
      );
    },
    enabled,
  );
}

export function useProactiveOutboxQuery() {
  const shell = useShell();
  return usePagedQuery<OutboxRow>(
    queryKeys.outbox({ kind: 'proactive' }),
    (cursor, signal) => {
      if (!shell) throw new Error('未连接');
      return shell.api.listOutbox(
        { kind: 'proactive', cursor, limit: 50 },
        signal,
      );
    },
  );
}

export function useAttentionOutboxQuery(): PagedList<OutboxRow> {
  const shell = useShell();
  const uncertain = useQuery({
    queryKey: queryKeys.outbox({ status: 'uncertain' }),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('未连接');
      return shell.api.listOutbox({ status: 'uncertain', limit: 50 }, signal);
    },
    enabled: shell !== null,
  });
  const dead = useQuery({
    queryKey: queryKeys.outbox({ status: 'dead' }),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('未连接');
      return shell.api.listOutbox({ status: 'dead', limit: 50 }, signal);
    },
    enabled: shell !== null,
  });
  const items = [
    ...(uncertain.data?.items ?? []),
    ...(dead.data?.items ?? []),
  ].sort((a, b) => b.id - a.id);
  const error = uncertain.error ?? dead.error;
  return {
    items,
    status: error ? 'error' : uncertain.data && dead.data ? 'ready' : 'loading',
    error: error ? describeError(error) : null,
    nextCursor: null,
    loadingMore: false,
  };
}

export function useTimerSessionsQuery(timerId: number, enabled: boolean) {
  const shell = useShell();
  return usePagedQuery<Session>(
    queryKeys.sessions({ timer: timerId }),
    (cursor, signal) => {
      if (!shell) throw new Error('未连接');
      return shell.api.listSessions(
        { timer: timerId, cursor, limit: 50 },
        signal,
      );
    },
    enabled,
  );
}

export function useSessionQuery(sessionId: string | null) {
  const shell = useShell();
  return useQuery({
    queryKey: queryKeys.session(sessionId ?? ''),
    queryFn: ({ signal }) => {
      if (!shell || !sessionId) throw new Error('未连接');
      return shell.api.getSession(sessionId, signal);
    },
    enabled: shell !== null && sessionId !== null,
  });
}
