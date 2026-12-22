import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useCallback, useEffect, useRef, useState } from 'react';

import { queryKeys, useShell } from '@/features/connection';
import {
  ApiError,
  isAbort,
  type RecordLine,
  type RecordsPage,
} from '@/lib/api';
import { describeError, type ErrorView } from '@/lib/errors';
import { getConnectionActions } from '@/store/connection';
import { useLocale } from '@/store/prefs';

export interface TranscriptState {
  status: 'loading' | 'ready' | 'missing' | 'error';
  records: RecordLine[];
  firstSeq: number | null;
  lastSeq: number | null;
  hasMoreBefore: boolean;
  loadingOlder: boolean;
  olderError: ErrorView | null;
  error: ErrorView | null;
  loadOlder: () => Promise<void>;
  reload: () => void;
}

const MAX_OLDER_PAGES = 50;

export function useTranscript(sessionId: string): TranscriptState {
  const locale = useLocale();
  const shell = useShell();
  const queryClient = useQueryClient();
  const [loadingOlder, setLoadingOlder] = useState(false);
  const [olderError, setOlderError] = useState<ErrorView | null>(null);
  const olderPagesRef = useRef(0);

  useEffect(() => {
    olderPagesRef.current = 0;
    setLoadingOlder(false);
    setOlderError(null);
  }, [sessionId]);

  const query = useQuery({
    queryKey: queryKeys.transcript(sessionId),
    queryFn: async ({ signal }) => {
      if (!shell) throw new Error('Not connected');
      const existing = queryClient.getQueryData<RecordsPage>(
        queryKeys.transcript(sessionId),
      );
      if (existing && existing.last_seq !== null) {
        const nextPage = await shell.api.records(
          sessionId,
          { after_seq: existing.last_seq, limit: 200 },
          signal,
        );
        if (nextPage.records.length === 0) return existing;
        const seen = new Set(existing.records.map((r) => r.seq));
        const merged = [
          ...existing.records,
          ...nextPage.records.filter((r) => !seen.has(r.seq)),
        ];
        const seenItems = new Set(existing.items.map((r) => r.seq));
        const mergedItems = [
          ...existing.items,
          ...nextPage.items.filter((r) => !seenItems.has(r.seq)),
        ];
        return {
          records: merged,
          items: mergedItems,
          first_seq: existing.first_seq ?? nextPage.first_seq,
          last_seq: nextPage.last_seq ?? existing.last_seq,
          has_more_before: existing.has_more_before,
          has_more_after: nextPage.has_more_after,
          next_cursor: nextPage.next_cursor,
        };
      }
      return shell.api.records(sessionId, { limit: 200 }, signal);
    },
    enabled: shell !== null,
  });

  useEffect(() => {
    if (query.data?.records.length) {
      getConnectionActions().confirmDelivered(query.data.records);
    }
  }, [query.data]);

  const loadOlder = useCallback(async () => {
    if (!shell || loadingOlder) return;
    const current = queryClient.getQueryData<RecordsPage>(
      queryKeys.transcript(sessionId),
    );
    if (
      !current ||
      !current.has_more_before ||
      current.first_seq === null ||
      olderPagesRef.current >= MAX_OLDER_PAGES
    )
      return;
    const before = current.first_seq;
    setLoadingOlder(true);
    setOlderError(null);
    try {
      const older = await shell.api.records(
        sessionId,
        { before_seq: before, limit: 200 },
        shell.signal,
      );
      if (
        older.records.length === 0 ||
        (older.first_seq !== null && older.first_seq >= before)
      ) {
        // 游标未前进或空页：停止继续翻页，防止死循环。
        queryClient.setQueryData<RecordsPage>(
          queryKeys.transcript(sessionId),
          (prev) => (prev ? { ...prev, has_more_before: false } : prev),
        );
        return;
      }
      olderPagesRef.current += 1;
      queryClient.setQueryData<RecordsPage>(
        queryKeys.transcript(sessionId),
        (prev) => {
          if (!prev) return older;
          const seen = new Set(prev.records.map((r) => r.seq));
          const prepended = older.records.filter((r) => !seen.has(r.seq));
          const seenItems = new Set(prev.items.map((r) => r.seq));
          const prependedItems = older.items.filter(
            (r) => !seenItems.has(r.seq),
          );
          return {
            records: [...prepended, ...prev.records],
            items: [...prependedItems, ...prev.items],
            first_seq: older.first_seq ?? prev.first_seq,
            last_seq: prev.last_seq ?? older.last_seq,
            has_more_before: older.has_more_before,
            has_more_after: prev.has_more_after,
            next_cursor: prev.next_cursor,
          };
        },
      );
    } catch (error) {
      if (!isAbort(error)) {
        setOlderError(describeError(error, locale));
      }
    } finally {
      setLoadingOlder(false);
    }
  }, [shell, loadingOlder, locale, queryClient, sessionId]);

  const missing = query.error instanceof ApiError && query.error.status === 404;
  const status = missing
    ? 'missing'
    : query.isError
      ? 'error'
      : query.data
        ? 'ready'
        : 'loading';

  return {
    status,
    records: query.data?.records ?? [],
    firstSeq: query.data?.first_seq ?? null,
    lastSeq: query.data?.last_seq ?? null,
    hasMoreBefore: query.data?.has_more_before ?? false,
    loadingOlder,
    olderError,
    error: !missing && query.error ? describeError(query.error, locale) : null,
    loadOlder,
    reload: () => void query.refetch(),
  };
}
