import type {
  InfiniteData,
  UseInfiniteQueryResult,
} from '@tanstack/react-query';

import type { Page } from '@/lib/api';
import { describeError, type ErrorView } from '@/lib/errors';

export interface PagedList<T> {
  items: T[];
  status: 'loading' | 'ready' | 'error';
  error: ErrorView | null;
  nextCursor: string | null;
  loadingMore: boolean;
}

export function toPagedList<T>(
  query: UseInfiniteQueryResult<InfiniteData<Page<T>, string | null>>,
): PagedList<T> {
  const pages = query.data?.pages ?? [];
  const items = pages.flatMap((page) => page.items);
  const lastPage = pages[pages.length - 1];
  return {
    items,
    status: query.isError ? 'error' : query.data ? 'ready' : 'loading',
    error: query.error ? describeError(query.error) : null,
    nextCursor: lastPage?.next_cursor ?? null,
    loadingMore: query.isFetchingNextPage,
  };
}
