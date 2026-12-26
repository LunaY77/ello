import {
  useQuery,
  useQueryClient,
  type QueryClient,
} from '@tanstack/react-query';
import { useCallback, useEffect, useRef, useState } from 'react';

import {
  clearTranscriptFullResync,
  getTranscriptResyncEpoch,
  queryKeys,
  useShell,
} from '@/features/connection';
import {
  ApiError,
  isAbort,
  type ApiClient,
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

/** 增量 `after_seq` 分页追平的安全上限（单页 200 条，最多连续追平 20 页），防止异常响应触发死循环。 */
export const MAX_CATCHUP_AFTER_PAGES = 20;

/**
 * 拉取会话 Transcript 记录页：
 * - 若收到过 `resync_required`（resync 纪元 > 0），强制跳过增量游标拉取最新全量基线页并替换缓存；
 * - 常规刷新时从 `existing.last_seq` 增量追平，并在 `has_more_after === true` 时有界循环翻页直到追齐，
 *   防止断网重连期间新增超过单页 200 条记录时产生中间断层丢失。
 */
export async function fetchTranscriptRecords(
  api: Pick<ApiClient, 'records'>,
  queryClient: QueryClient,
  sessionId: string,
  signal?: AbortSignal,
): Promise<RecordsPage> {
  const resyncEpoch = getTranscriptResyncEpoch(queryClient, sessionId);
  const existing = queryClient.getQueryData<RecordsPage>(
    queryKeys.transcript(sessionId),
  );

  if (resyncEpoch === 0 && existing && existing.last_seq !== null) {
    let cursor = existing.last_seq;
    let firstSeq = existing.first_seq;
    let lastSeq = existing.last_seq;
    let hasMoreAfter = false;
    let nextCursor = existing.next_cursor;
    let appendedAny = false;
    let merged = existing.records;
    let mergedItems = existing.items;
    const seen = new Set(existing.records.map((r) => r.seq));
    const seenItems = new Set(existing.items.map((r) => r.seq));

    for (let page = 0; page < MAX_CATCHUP_AFTER_PAGES; page += 1) {
      const nextPage = await api.records(
        sessionId,
        { after_seq: cursor, limit: 200 },
        signal,
      );
      if (nextPage.records.length === 0) {
        hasMoreAfter = false;
        nextCursor = nextPage.next_cursor;
        break;
      }
      const freshRecords = nextPage.records.filter((r) => !seen.has(r.seq));
      for (const r of freshRecords) seen.add(r.seq);
      const freshItems = nextPage.items.filter((r) => !seenItems.has(r.seq));
      for (const r of freshItems) seenItems.add(r.seq);

      if (freshRecords.length > 0 || freshItems.length > 0) {
        if (!appendedAny) {
          merged = [...existing.records, ...freshRecords];
          mergedItems = [...existing.items, ...freshItems];
          appendedAny = true;
        } else {
          merged.push(...freshRecords);
          mergedItems.push(...freshItems);
        }
      }

      firstSeq = firstSeq ?? nextPage.first_seq;
      nextCursor = nextPage.next_cursor;
      const candidateLastSeq =
        nextPage.last_seq ??
        nextPage.records[nextPage.records.length - 1]?.seq ??
        cursor;
      if (candidateLastSeq <= cursor) {
        // 游标未前进：立即终止追平翻页，防止服务端异常响应触发死循环。
        hasMoreAfter = false;
        break;
      }
      lastSeq = candidateLastSeq;
      cursor = candidateLastSeq;
      hasMoreAfter = nextPage.has_more_after;
      if (!nextPage.has_more_after) {
        break;
      }
    }

    if (!appendedAny) return existing;
    return {
      records: merged,
      items: mergedItems,
      first_seq: firstSeq,
      last_seq: lastSeq,
      has_more_before: existing.has_more_before,
      has_more_after: hasMoreAfter,
      next_cursor: nextCursor,
    };
  }

  const freshPage = await api.records(sessionId, { limit: 200 }, signal);
  if (resyncEpoch > 0) {
    clearTranscriptFullResync(queryClient, sessionId, resyncEpoch);
  }
  return freshPage;
}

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
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('Not connected');
      return fetchTranscriptRecords(shell.api, queryClient, sessionId, signal);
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
