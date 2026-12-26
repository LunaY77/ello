import { describe, expect, it, vi } from 'vitest';

import { decodeGlobalEvent, decodeSessionStreamEvent, SseParser } from './sse';

import {
  ApiClient,
  ApiError,
  isAbort,
  isAllowedBaseUrl,
  isLoopbackUrl,
  NetworkError,
  normalizeBaseUrl,
  watchChanges,
} from './index';

import { logger } from '@/lib/logger';
import { FakeBackend } from '@/testing/fake-backend';

describe('URL validation', () => {
  it('supports IPv6 loopback and reverse-proxy subpaths', () => {
    expect(isLoopbackUrl('http://[::1]:8765')).toBe(true);
    expect(isLoopbackUrl('http://127.0.0.1:8765/v1')).toBe(true);
    expect(isLoopbackUrl('http://localhost:8765/')).toBe(true);
    expect(isLoopbackUrl('http://192.168.1.2:8765')).toBe(false);

    expect(isAllowedBaseUrl('http://[::1]:8765')).toBe(true);
    expect(isAllowedBaseUrl('https://ello.example.com/proxy/ello/')).toBe(true);
    expect(isAllowedBaseUrl('https://ello.example.com/proxy/ello/v1')).toBe(
      true,
    );
    expect(normalizeBaseUrl('https://ello.example.com/proxy/ello/v1/')).toBe(
      'https://ello.example.com/proxy/ello',
    );
    expect(isAllowedBaseUrl('http://example.com')).toBe(false);
    expect(isAllowedBaseUrl('https://user:pass@example.com')).toBe(false);
  });
});

describe('ApiClient transport & errors', () => {
  it('fires onUnauthorized on 401 and propagates abort without NetworkError', async () => {
    const backend = new FakeBackend();
    const onUnauthorized = vi.fn();
    const client = new ApiClient(
      {
        baseUrl: 'http://127.0.0.1:8765',
        token: 'wrong-token',
        onUnauthorized,
      },
      backend.fetch,
    );
    await expect(client.health()).rejects.toBeInstanceOf(ApiError);
    expect(onUnauthorized).toHaveBeenCalledTimes(1);

    const controller = new AbortController();
    controller.abort(new DOMException('Aborted', 'AbortError'));
    let caught: unknown;
    try {
      await client.health(controller.signal);
    } catch (error) {
      caught = error;
    }
    expect(isAbort(caught)).toBe(true);
    expect(caught).not.toBeInstanceOf(NetworkError);
  });
});

describe('SseParser', () => {
  it('handles CRLF frames for session & global streams and warns on malformed JSON', () => {
    const warn = vi.spyOn(logger, 'warn').mockImplementation(() => {});
    const parser = new SseParser();
    const frames = parser.push(
      'id: 1\r\nevent: text.delta\r\ndata: {"seq":1,"event":"text.delta","session_id":"s1","harness":"claude","run_id":"r1","payload":{"text":"hi"},"at":"2026-12-01T00:00:00Z"}\r\n\r\n' +
        'event: text.delta\r\ndata: {bad json\r\n\r\n',
    );
    const events = frames
      .map((frame) => decodeSessionStreamEvent(frame))
      .filter((event) => event !== null);
    expect(events).toEqual([
      {
        kind: 'event',
        data: {
          seq: 1,
          event: 'text.delta',
          session_id: 's1',
          harness: 'claude',
          run_id: 'r1',
          payload: { text: 'hi' },
          at: '2026-12-01T00:00:00Z',
        },
      },
    ]);

    const globalFrames = parser.push(
      'id: 7\r\nevent: entity.changed\r\ndata: {"seq":7,"event":"entity.changed","entity":"bot","entity_id":"b1","op":"updated","revision":2,"payload":{},"scope":{},"at":"2026-12-01T00:00:00Z"}\r\n\r\n',
    );
    const firstFrame = globalFrames[0];
    if (!firstFrame) throw new Error('expected global SSE frame');
    expect(decodeGlobalEvent(firstFrame)).toEqual({
      kind: 'delta',
      data: {
        seq: 7,
        event: 'entity.changed',
        entity: 'bot',
        entity_id: 'b1',
        op: 'updated',
        revision: 2,
        payload: {},
        scope: {},
        at: '2026-12-01T00:00:00Z',
      },
    });
    expect(warn).toHaveBeenCalledTimes(1);
    warn.mockRestore();
  });
});

describe('watchChanges', () => {
  it('advances cursor via Global SSE & changes fallback before dispatching callback errors', async () => {
    const errSpy = vi.spyOn(logger, 'error').mockImplementation(() => {});
    const calls: number[] = [];
    let poll = 0;
    let resolveDone!: () => void;
    const done = new Promise<void>((resolve) => {
      resolveDone = resolve;
    });
    const watcher = watchChanges({
      client: {
        streamGlobalEvents: () => Promise.reject(new Error('sse unavailable')),
        listChanges: (params) => {
          calls.push(params?.after ?? 0);
          poll += 1;
          if (poll === 1) {
            return Promise.resolve({
              latest_seq: 5,
              resync_required: false,
              has_more: false,
              items: [],
            });
          }
          if (poll === 2) {
            return Promise.resolve({
              latest_seq: 6,
              resync_required: false,
              has_more: false,
              items: [
                {
                  seq: 6,
                  entity: 'session',
                  entity_id: 's1',
                  action: 'updated',
                  patch: {},
                  scope: {},
                  created_at: '2026-12-01T00:00:00Z',
                },
              ],
            });
          }
          watcher.stop();
          resolveDone();
          return Promise.resolve({
            latest_seq: 6,
            resync_required: false,
            has_more: false,
            items: [],
          });
        },
      },
      onDeltas: () => {
        throw new Error('downstream crash');
      },
      onReset: () => {},
      onState: () => {},
      sleep: () => Promise.resolve(),
      visibility: {
        hidden: () => false,
        subscribe: () => () => {},
      },
    });

    await done;
    expect(calls).toEqual([0, 5, 6]);
    expect(errSpy).toHaveBeenCalled();
    errSpy.mockRestore();
  });

  it('catches up missed deltas via listChanges after graceful SSE EOF even when stream opened cleanly', async () => {
    const listAfterArgs: number[] = [];
    const receivedSeqs: number[] = [];
    let streamCount = 0;
    let resolveDone!: () => void;
    const done = new Promise<void>((resolve) => {
      resolveDone = resolve;
    });

    const watcher = watchChanges({
      initialSeq: 10,
      client: {
        streamGlobalEvents: (_after, handlers) => {
          streamCount += 1;
          handlers.onOpen?.();
          if (streamCount === 1) {
            handlers.onFrame({
              kind: 'delta',
              data: {
                seq: 11,
                event: 'entity.changed',
                entity: 'work_item',
                entity_id: 'wi_11',
                op: 'updated',
                revision: 2,
                payload: {},
                scope: {},
                at: '2026-12-26T00:00:00Z',
              },
            });
            // Server closes SSE stream gracefully (EOF) without throwing.
            return Promise.resolve();
          }
          watcher.stop();
          resolveDone();
          return Promise.resolve();
        },
        listChanges: (params) => {
          listAfterArgs.push(params?.after ?? 0);
          return Promise.resolve({
            latest_seq: 12,
            resync_required: false,
            has_more: false,
            items: [
              {
                seq: 12,
                entity: 'work_item',
                entity_id: 'wi_12',
                action: 'updated',
                patch: {},
                scope: {},
                created_at: '2026-12-26T00:00:01Z',
              },
            ],
          });
        },
      },
      onDeltas: (deltas) => {
        for (const d of deltas) receivedSeqs.push(d.seq);
      },
      onReset: () => {},
      onState: () => {},
      sleep: () => Promise.resolve(),
      visibility: {
        hidden: () => false,
        subscribe: () => () => {},
      },
    });

    await done;
    expect(listAfterArgs).toEqual([11]);
    expect(receivedSeqs).toEqual([11, 12]);
  });
});

describe('Desktop v2 contract query & normalization', () => {
  it('forwards origin_bot_id/live on listSessions and around_seq/run_id/has_more_before/after on records', async () => {
    const requestedUrls: string[] = [];
    const stubFetch: typeof fetch = (input) => {
      const url =
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url;
      requestedUrls.push(url);
      if (url.includes('/v1/sessions/sess_1/records')) {
        return Promise.resolve(
          new Response(
            JSON.stringify({
              items: [
                {
                  node_id: 'node_5',
                  seq: 5,
                  kind: 'item',
                  role: 'assistant',
                  run_id: 'run_42',
                  created_at: '2026-12-22T00:00:00Z',
                  data: {
                    type: 'item',
                    item: {
                      type: 'message',
                      role: 'assistant',
                      content: [
                        { type: 'output_text', text: 'Anchored reply' },
                      ],
                    },
                  },
                },
              ],
              has_more: true,
              has_more_before: true,
              has_more_after: false,
            }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          ),
        );
      }
      return Promise.resolve(
        new Response(
          JSON.stringify({
            items: [],
            has_more: false,
            total: 0,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        ),
      );
    };

    const client = new ApiClient(
      { baseUrl: 'http://127.0.0.1:8765', token: 'tok' },
      stubFetch,
    );

    await client.listSessions({
      bot_id: 'bot_dev',
      origin_bot_id: 'bot_lead',
      live: true,
      include_home: false,
    });
    expect(requestedUrls[0]).toContain('bot_id=bot_dev');
    expect(requestedUrls[0]).toContain('origin_bot_id=bot_lead');
    expect(requestedUrls[0]).toContain('live=true');
    expect(requestedUrls[0]).toContain('include_home=false');

    const page = await client.records('sess_1', {
      around_seq: 5,
      before_limit: 10,
      after_limit: 15,
    });
    expect(requestedUrls[1]).toContain('around_seq=5');
    expect(requestedUrls[1]).toContain('before_limit=10');
    expect(requestedUrls[1]).toContain('after_limit=15');
    expect(page.has_more_before).toBe(true);
    expect(page.has_more_after).toBe(false);
    expect(page.records[0]?.run_id).toBe('run_42');
  });

  it('honors explicit has_more_before/has_more_after across default, before_seq, after_seq, and around_seq modes while preserving fallback when omitted', async () => {
    const { normalizeRecordsPage } = await import('./domains/sessions');
    const baseResp = {
      items: [],
      has_more: true,
      next_cursor: null,
    };

    // 1. Default forward load ({ limit: 200 }) where backend explicitly returns
    //    has_more_before: false, has_more_after: true MUST NOT invert flags.
    const defaultExplicit = normalizeRecordsPage(
      { ...baseResp, has_more_before: false, has_more_after: true },
      { limit: 200 },
    );
    expect(defaultExplicit.has_more_before).toBe(false);
    expect(defaultExplicit.has_more_after).toBe(true);

    // 2. before_seq explicit flags
    const beforeExplicit = normalizeRecordsPage(
      { ...baseResp, has_more_before: true, has_more_after: false },
      { before_seq: 50, limit: 20 },
    );
    expect(beforeExplicit.has_more_before).toBe(true);
    expect(beforeExplicit.has_more_after).toBe(false);

    // 3. after_seq explicit flags
    const afterExplicit = normalizeRecordsPage(
      { ...baseResp, has_more_before: false, has_more_after: true },
      { after_seq: 50, limit: 20 },
    );
    expect(afterExplicit.has_more_before).toBe(false);
    expect(afterExplicit.has_more_after).toBe(true);

    // 4. around_seq explicit flags
    const aroundExplicit = normalizeRecordsPage(
      { ...baseResp, has_more_before: true, has_more_after: true },
      { around_seq: 50, before_limit: 10, after_limit: 10 },
    );
    expect(aroundExplicit.has_more_before).toBe(true);
    expect(aroundExplicit.has_more_after).toBe(true);

    // 5. Fallback when response omits has_more_before/has_more_after at runtime
    const omittedResp = baseResp as unknown as Parameters<
      typeof normalizeRecordsPage
    >[0];
    expect(normalizeRecordsPage(omittedResp, { limit: 200 })).toMatchObject({
      has_more_before: true,
      has_more_after: false,
    });
    expect(normalizeRecordsPage(omittedResp, { after_seq: 10 })).toMatchObject({
      has_more_before: false,
      has_more_after: true,
    });
    expect(normalizeRecordsPage(omittedResp, { around_seq: 10 })).toMatchObject(
      {
        has_more_before: false,
        has_more_after: false,
      },
    );
  });

  it('supports total, origin_bot_id, live, and around_seq in FakeBackend', async () => {
    const backend = new FakeBackend();
    const sLive = backend.addSession({
      id: 'sess_fake_live',
      title: 'Live Delegated',
      origin_bot_id: 'bot_origin_lead',
      unread_count: 2,
      muted: false,
    });
    backend.addSession({
      id: 'sess_fake_idle',
      title: 'Idle Session',
      unread_count: 0,
      muted: false,
    });
    for (let i = 1; i <= 5; i += 1) {
      backend.appendItem(
        sLive.id,
        i % 2 === 1
          ? {
              type: 'message',
              role: 'user',
              content: [{ type: 'input_text', text: `turn ${i}` }],
            }
          : {
              type: 'message',
              role: 'assistant',
              content: [{ type: 'output_text', text: `turn ${i}` }],
            },
      );
    }

    const client = new ApiClient(
      { baseUrl: 'http://127.0.0.1:8765', token: backend.token },
      backend.fetch,
    );
    const all = await client.listSessions({});
    expect(all.total).toBe(2);

    const liveTrue = await client.listSessions({ live: true });
    const liveFalse = await client.listSessions({ live: false });
    expect(liveTrue.total).toBe(1);
    expect(liveTrue.items[0]?.id).toBe('sess_fake_live');
    expect(liveFalse.total).toBe(1);
    expect(liveFalse.items[0]?.id).toBe('sess_fake_idle');

    const byOrigin = await client.listSessions({
      origin_bot_id: 'bot_origin_lead',
    });
    expect(byOrigin.total).toBe(1);
    expect(byOrigin.items[0]?.id).toBe('sess_fake_live');

    const aroundPage = await client.records(sLive.id, {
      around_seq: 3,
      before_limit: 1,
      after_limit: 1,
    });
    expect(aroundPage.records.map((r) => r.seq)).toEqual([2, 3, 4]);
    expect(aroundPage.has_more_before).toBe(true);
    expect(aroundPage.has_more_after).toBe(true);
  });
});
