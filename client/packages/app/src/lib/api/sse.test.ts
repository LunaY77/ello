import { describe, expect, it } from 'vitest';

import { ApiClient } from './client';
import { ApiError, isAbort, NetworkError } from './errors';
import { decodeStreamEvent, SseParser } from './sse';
import type { StreamEvent } from './types';

import { FakeBackend } from '@/testing/fake-backend';

describe('SseParser', () => {
  it('joins an event split across chunks', () => {
    const parser = new SseParser();
    expect(parser.push('event: del')).toEqual([]);
    expect(parser.push('ta\ndata: {"a"')).toEqual([]);
    expect(parser.push(':1}\n')).toEqual([]);
    expect(parser.push('\n')).toEqual([{ event: 'delta', data: '{"a":1}' }]);
  });

  it('returns every event in one chunk and skips comments', () => {
    const parser = new SseParser();
    expect(
      parser.push(
        ': keep-alive\n\nevent: end\ndata: 1\n\n: keep-alive\n\nevent: discard\ndata: 2\n\nevent: x\n',
      ),
    ).toEqual([
      { event: 'end', data: '1' },
      { event: 'discard', data: '2' },
    ]);
    expect(parser.push('data: 3\n\n')).toEqual([{ event: 'x', data: '3' }]);
  });

  it('handles CRLF and CR line endings, also split between chunks', () => {
    const parser = new SseParser();
    expect(parser.push('event: end\r\ndata: a\r')).toEqual([]);
    expect(parser.push('\n\r\n')).toEqual([{ event: 'end', data: 'a' }]);
    expect(parser.push('data: b\rdata: c\r\r')).toEqual([
      { event: 'message', data: 'b\nc' },
    ]);
  });

  it('drops a leading BOM, keeps data without a space and ignores events without data', () => {
    const parser = new SseParser();
    expect(parser.push('\uFEFFevent: end\n\nevent:end\ndata:x\n\n')).toEqual([
      { event: 'end', data: 'x' },
    ]);
  });
});

describe('decodeStreamEvent', () => {
  it('decodes the four events', () => {
    expect(
      decodeStreamEvent({
        event: 'full',
        data: '{"event":"full","run_id":"r","items":[{"kind":"text","item_index":0,"text":"你好"}]}',
      }),
    ).toEqual({
      event: 'full',
      run_id: 'r',
      items: [{ kind: 'text', item_index: 0, text: '你好' }],
    });
    expect(
      decodeStreamEvent({
        event: 'delta',
        data: '{"run_id":"r","kind":"reasoning","item_index":1,"text":"想"}',
      }),
    ).toEqual({
      event: 'delta',
      run_id: 'r',
      kind: 'reasoning',
      item_index: 1,
      text: '想',
    });
    expect(
      decodeStreamEvent({ event: 'discard', data: '{"run_id":"r"}' }),
    ).toEqual({ event: 'discard', run_id: 'r' });
    expect(decodeStreamEvent({ event: 'end', data: '{"run_id":"r"}' })).toEqual(
      { event: 'end', run_id: 'r' },
    );
  });

  it('rejects unknown events and malformed data', () => {
    const bad = [
      { event: 'message', data: '{"run_id":"r"}' },
      { event: 'end', data: 'not json' },
      { event: 'end', data: '{}' },
      {
        event: 'delta',
        data: '{"run_id":"r","kind":"tool","item_index":0,"text":"x"}',
      },
      {
        event: 'delta',
        data: '{"run_id":"r","kind":"text","item_index":-1,"text":"x"}',
      },
      { event: 'full', data: '{"run_id":"r","items":[{"kind":"text"}]}' },
    ];
    for (const frame of bad) expect(decodeStreamEvent(frame)).toBeNull();
  });
});

describe('ApiClient.stream', () => {
  const client = (backend: FakeBackend) =>
    new ApiClient(
      { baseUrl: 'http://127.0.0.1:8765', token: backend.token },
      backend.fetch,
    );

  it('reads events with the bearer token until the shell closes the stream', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    backend.startRun(session.id);
    backend.streamDelta(session.id, 'text', '已有');
    const events: StreamEvent[] = [];
    let data = 0;
    const done = client(backend).stream(
      session.id,
      { onEvent: (event) => events.push(event), onData: () => data++ },
      new AbortController().signal,
    );
    await expect.poll(() => events.length).toBe(1);
    expect(backend.requests.at(-1)).toMatchObject({
      path: `/v1/sessions/${session.id}/stream`,
      authorization: `Bearer ${backend.token}`,
    });
    // 一个事件拆成两块，后面跟一个心跳和不认识的事件。
    const firstEvent = events[0];
    if (!firstEvent) throw new Error('missing first event');
    backend.streamRaw(session.id, 'event: delta\ndata: {"run_id":"');
    backend.streamRaw(
      session.id,
      `${firstEvent.run_id}","kind":"text","item_index":0,"text":"新"}\n\n: keep-alive\n\nevent: hello\ndata: {}\n\n`,
    );
    backend.heartbeat();
    backend.streamEnd(session.id);
    await expect.poll(() => events.length).toBe(3);
    backend.dropStreams(session.id, false);
    await done;
    expect(events.map((event) => event.event)).toEqual([
      'full',
      'delta',
      'end',
    ]);
    expect(data).toBeGreaterThanOrEqual(4);
  });

  it('throws ApiError for 404 and 401, NetworkError when dropped, AbortError when cancelled', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const noop = { onEvent: () => undefined };
    const signal = () => new AbortController().signal;
    await expect(
      client(backend).stream('missing', noop, signal()),
    ).rejects.toMatchObject({ status: 404, code: 'B2001' });
    const wrong = new ApiClient(
      { baseUrl: 'http://127.0.0.1:8765', token: 'wrong' },
      backend.fetch,
    );
    const rejected = await wrong
      .stream(session.id, noop, signal())
      .catch((error: unknown) => error);
    expect(rejected).toBeInstanceOf(ApiError);
    expect((rejected as ApiError).unauthorized).toBe(true);

    const dropped = client(backend).stream(session.id, noop, signal());
    await expect.poll(() => backend.streamConnections(session.id)).toBe(1);
    backend.dropStreams(session.id);
    await expect(dropped).rejects.toBeInstanceOf(NetworkError);

    const controller = new AbortController();
    const cancelled = client(backend).stream(
      session.id,
      noop,
      controller.signal,
    );
    await expect.poll(() => backend.streamConnections(session.id)).toBe(1);
    controller.abort();
    const error = await cancelled.catch((reason: unknown) => reason);
    expect(isAbort(error)).toBe(true);
    expect(backend.streamConnections(session.id)).toBe(0);
  });
});
