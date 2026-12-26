import { QueryClient } from '@tanstack/react-query';
import { describe, expect, it, vi } from 'vitest';

import {
  fetchTranscriptRecords,
  MAX_CATCHUP_AFTER_PAGES,
} from './use-transcript';

import {
  getTranscriptResyncEpoch,
  markAllTranscriptsFullResync,
  markTranscriptFullResync,
  queryKeys,
} from '@/features/connection';
import type {
  RecordItem,
  RecordLine,
  RecordsPage,
  RecordsQuery,
} from '@/lib/api';

function makeRecord(seq: number, text = `msg-${seq}`): RecordLine {
  return {
    seq,
    node_id: `nd_${seq}`,
    parent_node_id: seq > 1 ? `nd_${seq - 1}` : null,
    run_id: 'run_1',
    created_at: '2026-12-26T00:00:00Z',
    kind: 'item',
    data: {
      item: {
        type: 'message',
        role: 'assistant',
        content: [{ type: 'output_text', text }],
      },
      meta: { at: '2026-12-26T00:00:00Z' },
    },
  } as unknown as RecordLine;
}

function makePage(
  seqs: number[],
  opts: { hasMoreBefore?: boolean; hasMoreAfter?: boolean } = {},
): RecordsPage {
  const records = seqs.map((seq) => makeRecord(seq));
  return {
    records,
    items: records as unknown as RecordItem[],
    first_seq: seqs[0] ?? null,
    last_seq: seqs[seqs.length - 1] ?? null,
    has_more_before: opts.hasMoreBefore ?? false,
    has_more_after: opts.hasMoreAfter ?? false,
    next_cursor: null,
  };
}

describe('fetchTranscriptRecords', () => {
  it('paginates through has_more_after pages until caught up without gaps', async () => {
    const sessionId = 'sess_catchup';
    const queryClient = new QueryClient();
    queryClient.setQueryData(
      queryKeys.transcript(sessionId),
      makePage([1, 2, 3], { hasMoreBefore: true }),
    );

    const calls: RecordsQuery[] = [];
    const api = {
      records: vi.fn((_sid: string, query: RecordsQuery = {}) => {
        calls.push(query);
        if (query.after_seq === 3) {
          return Promise.resolve(makePage([4, 5], { hasMoreAfter: true }));
        }
        if (query.after_seq === 5) {
          return Promise.resolve(makePage([6, 7], { hasMoreAfter: true }));
        }
        if (query.after_seq === 7) {
          return Promise.resolve(makePage([8], { hasMoreAfter: false }));
        }
        return Promise.resolve(makePage([]));
      }),
    };

    const result = await fetchTranscriptRecords(api, queryClient, sessionId);
    expect(calls).toEqual([
      { after_seq: 3, limit: 200 },
      { after_seq: 5, limit: 200 },
      { after_seq: 7, limit: 200 },
    ]);
    expect(result.records.map((r) => r.seq)).toEqual([1, 2, 3, 4, 5, 6, 7, 8]);
    expect(result.first_seq).toBe(1);
    expect(result.last_seq).toBe(8);
    expect(result.has_more_before).toBe(true);
    expect(result.has_more_after).toBe(false);
  });

  it('stops cleanly at MAX_CATCHUP_AFTER_PAGES and on non-advancing cursor', async () => {
    const sessionId = 'sess_bounded';
    const queryClient = new QueryClient();
    queryClient.setQueryData(queryKeys.transcript(sessionId), makePage([1]));

    let pageNum = 1;
    const boundedApi = {
      records: vi.fn(() => {
        pageNum += 1;
        return Promise.resolve(makePage([pageNum], { hasMoreAfter: true }));
      }),
    };

    const bounded = await fetchTranscriptRecords(
      boundedApi,
      queryClient,
      sessionId,
    );
    expect(boundedApi.records).toHaveBeenCalledTimes(MAX_CATCHUP_AFTER_PAGES);
    expect(bounded.has_more_after).toBe(true);
    expect(bounded.last_seq).toBe(1 + MAX_CATCHUP_AFTER_PAGES);

    // Non-advancing cursor stops immediately instead of looping
    queryClient.setQueryData(queryKeys.transcript(sessionId), makePage([10]));
    const stuckApi = {
      records: vi.fn(() =>
        Promise.resolve(makePage([10], { hasMoreAfter: true })),
      ),
    };
    const stuck = await fetchTranscriptRecords(
      stuckApi,
      queryClient,
      sessionId,
    );
    expect(stuckApi.records).toHaveBeenCalledTimes(1);
    expect(stuck.last_seq).toBe(10);
  });

  it('resets baseline with a full fetch on resync_required instead of incremental after_seq', async () => {
    const sessionId = 'sess_resync';
    const queryClient = new QueryClient();
    queryClient.setQueryData(
      queryKeys.transcript(sessionId),
      makePage([1, 2, 3, 4, 5]),
    );

    markTranscriptFullResync(queryClient, sessionId);
    expect(getTranscriptResyncEpoch(queryClient, sessionId)).toBe(1);

    const calls: RecordsQuery[] = [];
    const api = {
      records: vi.fn((_sid: string, query: RecordsQuery = {}) => {
        calls.push(query);
        return Promise.resolve(
          makePage([101, 102], { hasMoreBefore: true, hasMoreAfter: false }),
        );
      }),
    };

    const result = await fetchTranscriptRecords(api, queryClient, sessionId);
    expect(calls).toEqual([{ limit: 200 }]);
    expect(result.records.map((r) => r.seq)).toEqual([101, 102]);
    expect(result.first_seq).toBe(101);
    expect(result.last_seq).toBe(102);
    expect(getTranscriptResyncEpoch(queryClient, sessionId)).toBe(0);

    // Global resync marks every cached transcript for full baseline replacement
    queryClient.setQueryData(queryKeys.transcript(sessionId), result);
    queryClient.setQueryData(
      queryKeys.transcript('sess_other'),
      makePage([10, 11]),
    );
    markAllTranscriptsFullResync(queryClient);
    expect(getTranscriptResyncEpoch(queryClient, sessionId)).toBeGreaterThan(0);
    expect(getTranscriptResyncEpoch(queryClient, 'sess_other')).toBeGreaterThan(
      0,
    );
  });

  it('preserves newer resync mark if another resync arrives while full baseline fetch is in flight', async () => {
    const sessionId = 'sess_resync_race';
    const queryClient = new QueryClient();
    queryClient.setQueryData(queryKeys.transcript(sessionId), makePage([1, 2]));

    markTranscriptFullResync(queryClient, sessionId);
    const deferred: { resolve?: (page: RecordsPage) => void } = {};
    const api = {
      records: vi.fn(
        () =>
          new Promise<RecordsPage>((resolve) => {
            deferred.resolve = resolve;
          }),
      ),
    };

    const pending = fetchTranscriptRecords(api, queryClient, sessionId);
    // Second resync arrives while first baseline fetch is in flight
    markTranscriptFullResync(queryClient, sessionId);
    expect(getTranscriptResyncEpoch(queryClient, sessionId)).toBe(2);

    deferred.resolve?.(makePage([20, 21]));
    await pending;
    // Epoch 2 must stay intact so the subsequent refetch still runs full baseline sync
    expect(getTranscriptResyncEpoch(queryClient, sessionId)).toBe(2);
  });
});
