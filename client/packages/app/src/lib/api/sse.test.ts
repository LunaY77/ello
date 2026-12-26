import { describe, expect, it, vi } from 'vitest';

import { ApiClient } from './client';
import { ApiError, isAbort, NetworkError } from './errors';
import { decodeGlobalEvent, decodeSessionStreamEvent, SseParser } from './sse';
import type { GlobalStreamFrame, SessionStreamFrame } from './types';

import { logger } from '@/lib/logger';
import { FakeBackend } from '@/testing/fake-backend';

describe('SseParser', () => {
  it('joins an event split across chunks and captures id', () => {
    const parser = new SseParser();
    expect(parser.push('id: 42\nevent: text.')).toEqual([]);
    expect(parser.push('delta\ndata: {"a"')).toEqual([]);
    expect(parser.push(':1}\n')).toEqual([]);
    expect(parser.push('\n')).toEqual([
      { id: '42', event: 'text.delta', data: '{"a":1}' },
    ]);
  });

  it('returns every event in one chunk and skips comments', () => {
    const parser = new SseParser();
    expect(
      parser.push(
        ': keep-alive\n\nevent: run.state\ndata: 1\n\n: keep-alive\n\nevent: error\ndata: 2\n\nevent: x\n',
      ),
    ).toEqual([
      { id: undefined, event: 'run.state', data: '1' },
      { id: undefined, event: 'error', data: '2' },
    ]);
    expect(parser.push('data: 3\n\n')).toEqual([
      { id: undefined, event: 'x', data: '3' },
    ]);
  });

  it('handles CRLF and CR line endings split across chunks', () => {
    const parser = new SseParser();
    expect(parser.push('event: run.state\r\ndata: a\r')).toEqual([]);
    expect(parser.push('\n\r\n')).toEqual([
      { id: undefined, event: 'run.state', data: 'a' },
    ]);
    expect(parser.push('data: b\rdata: c\r\r')).toEqual([
      { id: undefined, event: 'message', data: 'b\nc' },
    ]);
  });
});

describe('decodeGlobalEvent & decodeSessionStreamEvent', () => {
  it('decodes global delta and resync_required frames', () => {
    expect(
      decodeGlobalEvent({
        id: '9',
        event: 'entity.changed',
        data: JSON.stringify({
          seq: 9,
          event: 'entity.changed',
          entity: 'bot',
          entity_id: 'bot_1',
          op: 'updated',
          revision: 3,
          payload: { paused: true },
          scope: { bot_id: 'bot_1' },
          at: '2026-12-02T08:00:00Z',
        }),
      }),
    ).toEqual({
      kind: 'delta',
      data: {
        seq: 9,
        event: 'entity.changed',
        entity: 'bot',
        entity_id: 'bot_1',
        op: 'updated',
        revision: 3,
        payload: { paused: true },
        scope: { bot_id: 'bot_1' },
        at: '2026-12-02T08:00:00Z',
      },
    });

    expect(
      decodeGlobalEvent({
        event: 'resync_required',
        data: JSON.stringify({
          event: 'resync_required',
          reason: 'cursor_evicted',
          requested_seq: 1,
          oldest_available_seq: 100,
          latest_seq: 200,
          at: '2026-12-02T08:00:00Z',
        }),
      }),
    ).toEqual({
      kind: 'resync',
      data: {
        event: 'resync_required',
        reason: 'cursor_evicted',
        requested_seq: 1,
        oldest_available_seq: 100,
        latest_seq: 200,
        at: '2026-12-02T08:00:00Z',
      },
    });
  });

  it('decodes Global SSE entity.changed op: state_changed with zero logger warnings', () => {
    const warnSpy = vi.spyOn(logger, 'warn').mockImplementation(() => {});
    try {
      const decoded = decodeGlobalEvent({
        id: '15',
        event: 'entity.changed',
        data: JSON.stringify({
          seq: 15,
          event: 'entity.changed',
          entity: 'inbox',
          entity_id: 'inb_01',
          op: 'state_changed',
          revision: 2,
          payload: { state: 'resolved', outcome: 'selected' },
          scope: { bot_id: 'bot_1', session_id: 's_1' },
          at: '2026-12-19T00:00:00Z',
        }),
      });
      expect(decoded).toEqual({
        kind: 'delta',
        data: {
          seq: 15,
          event: 'entity.changed',
          entity: 'inbox',
          entity_id: 'inb_01',
          op: 'state_changed',
          revision: 2,
          payload: { state: 'resolved', outcome: 'selected' },
          scope: { bot_id: 'bot_1', session_id: 's_1' },
          at: '2026-12-19T00:00:00Z',
        },
      });
      expect(warnSpy).not.toHaveBeenCalled();
    } finally {
      warnSpy.mockRestore();
    }
  });

  it('decodes Global SSE op: command (workbench.command) and op: navigate (ui.navigate) with zero warnings', () => {
    const warnSpy = vi.spyOn(logger, 'warn').mockImplementation(() => {});
    try {
      const cmd = decodeGlobalEvent({
        id: '16',
        event: 'workbench.command',
        data: JSON.stringify({
          seq: 16,
          event: 'workbench.command',
          entity: 'workbench',
          entity_id: 'cmd_16',
          op: 'command',
          payload: { command_id: 'cmd_16', action: 'open_tab' },
          scope: { bot_id: 'bot_1' },
          at: '2026-12-26T00:00:00Z',
        }),
      });
      expect(cmd).toEqual({
        kind: 'delta',
        data: {
          seq: 16,
          event: 'workbench.command',
          entity: 'workbench',
          entity_id: 'cmd_16',
          op: 'command',
          payload: { command_id: 'cmd_16', action: 'open_tab' },
          scope: { bot_id: 'bot_1' },
          at: '2026-12-26T00:00:00Z',
        },
      });

      const nav = decodeGlobalEvent({
        id: '17',
        event: 'ui.navigate',
        data: JSON.stringify({
          seq: 17,
          event: 'ui.navigate',
          entity: 'workbench',
          entity_id: 'nav_17',
          op: 'navigate',
          payload: {
            request_id: 'nav_17',
            target_type: 'work_item',
            target_id: 'item_1',
            focus: false,
            at: '2026-12-26T00:00:01Z',
          },
          scope: { bot_id: 'bot_1' },
          at: '2026-12-26T00:00:01Z',
        }),
      });
      expect(nav).toEqual({
        kind: 'delta',
        data: {
          seq: 17,
          event: 'ui.navigate',
          entity: 'workbench',
          entity_id: 'nav_17',
          op: 'navigate',
          payload: {
            request_id: 'nav_17',
            target_type: 'work_item',
            target_id: 'item_1',
            focus: false,
            at: '2026-12-26T00:00:01Z',
          },
          scope: { bot_id: 'bot_1' },
          at: '2026-12-26T00:00:01Z',
        },
      });
      expect(warnSpy).not.toHaveBeenCalled();
    } finally {
      warnSpy.mockRestore();
    }
  });

  it('decodes multiplexed session stream events and rejects malformed frames', () => {
    expect(
      decodeSessionStreamEvent({
        id: '1',
        event: 'text.delta',
        data: JSON.stringify({
          seq: 1,
          event: 'text.delta',
          session_id: 's1',
          harness: 'claude',
          run_id: 'r1',
          payload: { text: '你好' },
          at: '2026-12-02T08:00:00Z',
        }),
      }),
    ).toEqual({
      kind: 'event',
      data: {
        seq: 1,
        event: 'text.delta',
        session_id: 's1',
        harness: 'claude',
        run_id: 'r1',
        payload: { text: '你好' },
        at: '2026-12-02T08:00:00Z',
      },
    });

    const bad = [
      { event: 'text.delta', data: 'not json' },
      { event: 'text.delta', data: '{}' },
      {
        event: 'unknown.event',
        data: JSON.stringify({
          seq: 1,
          event: 'unknown.event',
          session_id: 's1',
          harness: 'claude',
          at: '2026-12-02T08:00:00Z',
        }),
      },
    ];
    for (const frame of bad) {
      expect(decodeSessionStreamEvent(frame)).toBeNull();
    }
  });
});

describe('ApiClient streams', () => {
  const client = (backend: FakeBackend) =>
    new ApiClient(
      { baseUrl: 'http://127.0.0.1:8765', token: backend.token },
      backend.fetch,
    );

  it('streams Per-Session Multiplexed SSE events with bearer auth and closes cleanly', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession();
    backend.startRun(session.id, 'run-1');

    const frames: SessionStreamFrame[] = [];
    const controller = new AbortController();
    const done = client(backend).streamSession(
      session.id,
      { onFrame: (frame) => frames.push(frame) },
      controller.signal,
    );

    await expect.poll(() => backend.streamConnections(session.id)).toBe(1);
    backend.emitSessionEvent(session.id, 'text.delta', { text: '你好' });
    backend.emitSessionEvent(session.id, 'run.state', { status: 'completed' });
    await expect.poll(() => frames.length).toBeGreaterThanOrEqual(2);

    controller.abort();
    const err = await done.catch((e: unknown) => e);
    expect(isAbort(err)).toBe(true);
    expect(backend.streamConnections(session.id)).toBe(0);
  });

  it('streams Global Delta SSE events and throws ApiError/NetworkError/AbortError appropriately', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession();
    const frames: GlobalStreamFrame[] = [];
    const controller = new AbortController();

    const stream = client(backend).streamGlobalEvents(
      undefined,
      { onFrame: (frame) => frames.push(frame) },
      controller.signal,
    );
    await expect.poll(() => backend.globalSubscribers).toBe(1);
    backend.addSession({ title: '新会话' });
    await expect.poll(() => frames.length).toBeGreaterThanOrEqual(1);
    controller.abort();
    await stream.catch(() => {});

    // 404 for missing session
    await expect(
      client(backend).streamSession(
        'missing',
        { onFrame: () => {} },
        new AbortController().signal,
      ),
    ).rejects.toBeInstanceOf(ApiError);

    // 401 for wrong token
    const wrong = new ApiClient(
      { baseUrl: 'http://127.0.0.1:8765', token: 'wrong' },
      backend.fetch,
    );
    const rejected = await wrong
      .streamSession(
        session.id,
        { onFrame: () => {} },
        new AbortController().signal,
      )
      .catch((e: unknown) => e);
    expect(rejected).toBeInstanceOf(ApiError);
    expect((rejected as ApiError).unauthorized).toBe(true);

    // NetworkError when stream drops abruptly
    const dropped = client(backend).streamSession(
      session.id,
      { onFrame: () => {} },
      new AbortController().signal,
    );
    await expect.poll(() => backend.streamConnections(session.id)).toBe(1);
    backend.dropStreams(session.id, true);
    await expect(dropped).rejects.toBeInstanceOf(NetworkError);
  });

  it('sends client=gui query parameter on streamGlobalEvents with and without after cursor', async () => {
    const requestedUrls: string[] = [];
    const stubFetch: typeof fetch = (input) => {
      const url =
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url;
      requestedUrls.push(url);
      return Promise.resolve(
        new Response(
          new ReadableStream({
            start(controller) {
              controller.close();
            },
          }),
          {
            status: 200,
            headers: { 'Content-Type': 'text/event-stream' },
          },
        ),
      );
    };
    const api = new ApiClient(
      { baseUrl: 'http://127.0.0.1:8765', token: 'tok' },
      stubFetch,
    );
    await api.streamGlobalEvents(
      undefined,
      { onFrame: () => {} },
      new AbortController().signal,
    );
    await api.streamGlobalEvents(
      25,
      { onFrame: () => {} },
      new AbortController().signal,
    );
    expect(requestedUrls).toEqual([
      'http://127.0.0.1:8765/v1/events/stream?client=gui',
      'http://127.0.0.1:8765/v1/events/stream?client=gui&after=25',
    ]);
  });
});
