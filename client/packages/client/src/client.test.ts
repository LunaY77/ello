import { afterEach, describe, expect, it, vi } from 'vitest';
import { ElloClient } from './client.js';
import { ClientError, ConnectError, RpcError } from './errors.js';
import { initialSessionState, reduceSession } from './state/session.js';
import type { SessionState } from './state/types.js';
import { FakeServer, fixture, settle, stream } from '../test/fake-connector.js';

const create = fixture('methods/session.create.json');
const subscribe = fixture('methods/session.subscribe.json');
const read = fixture('methods/session.read.json');
const SESSION = create.response.result.session_id as string;

function comparable(state: SessionState) {
  return {
    records: state.records.filter((r) => r.seq >= 1),
    entries: state.entries.map((e) => (e.kind === 'response' ? { ...e, liveId: null, timings: null } : e)),
    tools: state.tools,
    params: state.params,
    status: state.status,
    queue: state.queue,
    usage: state.usage,
  };
}

async function connected(server = new FakeServer(), options: Partial<ConstructorParameters<typeof ElloClient>[0]> = {}) {
  const client = new ElloClient({ connector: server.connector, ...options });
  await client.connect();
  return { client, server };
}

afterEach(() => {
  vi.useRealTimers();
});

describe('connection', () => {
  it('handshakes and reads server.info', async () => {
    const { client, server } = await connected();
    const state = client.getSnapshot();
    expect(state.connection).toEqual({ status: 'connected' });
    expect(state.handshake?.daemon_id).toBe(fixture('methods/handshake.json').response.result.daemon_id);
    expect(state.server?.default_agent).toBe('test');
    expect(server.requests.map((r) => r.method)).toEqual(['handshake', 'server.info']);
    expect(server.requests[0]!.params).toEqual({ protocol_version: 1 });
    await client.close();
  });

  it('keeps the transport error code when the first connect fails', async () => {
    const server = new FakeServer();
    server.failNextConnect(Object.assign(new Error('no socket'), { code: 'ENOENT' }));
    const client = new ElloClient({ connector: server.connector });
    const error = await client.connect().catch((e: unknown) => e);
    expect(error).toBeInstanceOf(ConnectError);
    expect((error as ConnectError).failure).toEqual({ kind: 'transport', code: 'ENOENT', message: 'no socket' });
    expect(client.getSnapshot().connection.status).toBe('unavailable');
  });

  it('a rejected handshake is unavailable and is not retried', async () => {
    const server = new FakeServer();
    server.on('handshake', () => ({ error: { code: 'A0010', message: 'old', data: { protocol_version: 2 } } }));
    const client = new ElloClient({ connector: server.connector });
    const error = (await client.connect().catch((e: unknown) => e)) as ConnectError;
    expect(error.failure).toMatchObject({ kind: 'rejected', error: { code: 'A0010', data: { protocol_version: 2 } } });
    expect(client.getSnapshot().connection.status).toBe('unavailable');
  });

  it('times out a handshake that never answers', async () => {
    const server = new FakeServer();
    server.on('handshake', () => 'hang');
    const client = new ElloClient({ connector: server.connector, connectTimeoutMs: 20 });
    const error = (await client.connect().catch((e: unknown) => e)) as ConnectError;
    expect(error.failure).toEqual({ kind: 'timeout' });
  });

  it('backs off 250 ms … 10 s and resubscribes as restarted when the daemon changed', async () => {
    vi.useFakeTimers();
    const server = new FakeServer();
    server.on('session.create', () => ({ result: create.response.result }));
    server.on('session.subscribe', () => ({ result: create.response.result }));
    server.on('session.read', () => ({ result: { records: [], displays: {}, summaries: {}, has_more: false } }));
    const { client } = await connected(server);
    await client.createSession({ cwd: '/workspace' }, { history: 0 });
    const epoch = client.getSnapshot().sessions[SESSION]!.epoch;
    const delays: number[] = [];
    for (let i = 0; i < 7; i++) server.failNextConnect(Object.assign(new Error('down'), { code: 'ECONNREFUSED' }));
    server.disconnect();
    expect(client.getSnapshot().sessions[SESSION]!.sync).toBe('stale');
    server.on('handshake', () => ({ result: { ...fixture('methods/handshake.json').response.result, daemon_id: 'other' } }));
    for (let i = 0; i < 8; i++) {
      const connection = client.getSnapshot().connection;
      expect(connection.status).toBe('reconnecting');
      const delay = connection.status === 'reconnecting' ? connection.retryAt - Date.now() : 0;
      delays.push(delay);
      await vi.advanceTimersByTimeAsync(delay);
    }
    expect(delays).toEqual([250, 500, 1000, 2000, 4000, 8000, 10000, 10000]);
    await vi.advanceTimersByTimeAsync(0);
    const session = client.getSnapshot().sessions[SESSION]!;
    expect(client.getSnapshot().connection.status).toBe('connected');
    expect(session.resync).toBe('restarted');
    expect(session.epoch).not.toBe(epoch);
    await client.close();
    expect(vi.getTimerCount()).toBe(0);
  });

  it('closes on an invalid frame and the in-flight request is lost', async () => {
    const { client, server } = await connected();
    server.on('model.list', () => 'hang');
    const pending = client.request('model.list', {});
    server.push('not json');
    await expect(pending).rejects.toMatchObject({ kind: 'lost' });
    expect(server.closes.at(-1)?.code).toBe(1002);
    expect(client.getSnapshot().connection.status).toBe('reconnecting');
    await client.close();
  });

  it('with reconnect false a disconnect is final', async () => {
    const { client, server } = await connected(new FakeServer(), { reconnect: false });
    server.disconnect(1001);
    expect(client.getSnapshot().connection).toEqual({ status: 'closed', failure: { kind: 'closed', code: 1001, reason: '' } });
  });
});

describe('requests', () => {
  it('maps error responses and rejects oversized frames without sending them', async () => {
    const { client, server } = await connected();
    server.on('session.delete', () => ({ error: { code: 'B2001', message: 'not found', data: null } }));
    const error = (await client.request('session.delete', { session_id: 'x' }).catch((e: unknown) => e)) as RpcError;
    expect(error).toBeInstanceOf(RpcError);
    expect([error.code, error.method]).toEqual(['B2001', 'session.delete']);
    const before = server.requests.length;
    const big = 'a'.repeat(32 * 1024 * 1024);
    await expect(client.submit(SESSION, big)).rejects.toMatchObject({ kind: 'frame_too_large' });
    expect(server.requests.length).toBe(before);
    await client.close();
  });

  it('aborting a request ignores its late response', async () => {
    const { client, server } = await connected();
    let answer: (() => void) | null = null;
    server.on('model.list', () => new Promise((resolve) => (answer = () => resolve({ result: { models: [], roles: {} } }))));
    const controller = new AbortController();
    const pending = client.request('model.list', {}, { signal: controller.signal });
    await settle();
    controller.abort(new DOMException('stop', 'AbortError'));
    await expect(pending).rejects.toMatchObject({ name: 'AbortError' });
    answer!();
    await settle();
    await client.close();
  });

  it('requests fail fast when not connected and after close', async () => {
    const client = new ElloClient({ connector: new FakeServer().connector });
    await expect(client.request('model.list', {})).rejects.toMatchObject({ kind: 'not_connected' });
    await client.close();
    await expect(client.request('model.list', {})).rejects.toBeInstanceOf(ClientError);
  });

  it('a submit in flight during a disconnect is resent once with the same input id', async () => {
    vi.useFakeTimers();
    const server = new FakeServer();
    let first = true;
    server.on('session.input', () => (first ? ((first = false), 'hang') : { result: {} }));
    const { client } = await connected(server);
    const submitted = client.submit(SESSION, 'hello', { inputId: 'fixed' });
    await vi.advanceTimersByTimeAsync(0);
    server.disconnect();
    await vi.advanceTimersByTimeAsync(300);
    await submitted;
    expect(server.sent('session.input').map((p) => p.input_id)).toEqual(['fixed', 'fixed']);
    await client.close();
  });
});

describe('sessions', () => {
  it('a replayed stream equals the snapshot plus one read of all records', async () => {
    const frames = stream('tools');
    const server = new FakeServer();
    server.on('session.create', () => ({ result: frames[0].result }));
    const { client } = await connected(server);
    await client.createSession({ cwd: '/workspace' }, { history: 0 });
    for (const frame of frames.slice(1)) server.push(frame);
    await settle();
    const live = client.getSnapshot().sessions[SESSION]!;
    let rebuilt = initialSessionState(subscribe.response.result, { epoch: 1, resync: null, at: 0 });
    rebuilt = reduceSession(rebuilt, { type: 'page', page: read.response.result });
    expect(comparable(live)).toEqual(comparable(rebuilt));
    expect(live.entries.map((e) => e.kind)).toEqual(['params', 'input', 'response', 'response', 'run']);
    await client.close();
  });

  it('installs the snapshot, the pages and the buffered events at once', async () => {
    const frames = stream('tools');
    const server = new FakeServer();
    server.on('session.subscribe', () => ({ result: { ...frames[0].result, seq: 1 } }));
    server.on('session.read', () => {
      // 事件在 read 完成之前到达：先进入缓冲。
      for (const frame of frames.slice(2, 5)) server.push(frame);
      return { result: { records: [], displays: {}, summaries: {}, has_more: false } };
    });
    const { client } = await connected(server);
    const seen: number[] = [];
    client.subscribe(() => seen.push(client.getSnapshot().sessions[SESSION]?.revision ?? -1));
    await client.openSession(SESSION);
    await settle();
    expect(seen.filter((r) => r >= 0)[0]).toBe(frames[4].params.revision);
    await client.close();
  });

  it('a record gap resubscribes and pruning allows exactly one skipped seq', async () => {
    const snapshot = { ...create.response.result, seq: 3, revision: 5 };
    const server = new FakeServer();
    server.on('session.subscribe', () => ({ result: snapshot }));
    server.on('session.read', () => ({ result: { records: [], displays: {}, summaries: {}, has_more: false } }));
    const { client } = await connected(server);
    await client.openSession(SESSION, { history: 0 });
    const record = (seq: number, revision: number) => ({
      jsonrpc: '2.0',
      method: 'session.event',
      params: {
        session_id: SESSION,
        revision,
        body: { type: 'record', record: { seq, kind: 'run.started', data: { run_id: 'r', at: '2026-01-01T00:00:00Z' } } },
      },
    });
    const pruned = {
      jsonrpc: '2.0',
      method: 'session.event',
      params: { session_id: SESSION, revision: 6, body: { type: 'context.pruned', run_id: 'r', tokens_before: 10, tokens_after: 5, pruned: 1 } },
    };
    server.push(pruned);
    server.push(record(5, 7)); // 跳过的 4 是不发布的 prune 记录
    await settle();
    expect(client.getSnapshot().sessions[SESSION]!.seq).toBe(5);
    server.push(record(7, 8));
    await settle();
    expect(server.sent('session.subscribe').length).toBe(2);
    expect(client.getSnapshot().sessions[SESSION]!.resync).toBe('gap');
    await client.close();
  });

  it('a deleted session becomes gone and a draining daemon keeps it stale', async () => {
    const server = new FakeServer();
    server.on('session.subscribe', () => ({ result: create.response.result }));
    const { client } = await connected(server);
    await client.openSession(SESSION, { history: 0 });
    server.on('session.subscribe', () => ({ error: { code: 'B2011', message: 'draining', data: null } }));
    server.push({ jsonrpc: '2.0', method: 'session.unsubscribed', params: { session_id: SESSION, reason: 'overflow' } });
    await settle();
    expect(client.getSnapshot().sessions[SESSION]!.sync).toBe('stale');
    server.on('session.subscribe', () => ({ error: { code: 'B2001', message: 'gone', data: null } }));
    server.push({ jsonrpc: '2.0', method: 'session.unsubscribed', params: { session_id: SESSION, reason: 'session_closed' } });
    await settle();
    const session = client.getSnapshot().sessions[SESSION]!;
    expect([session.sync, session.error?.code]).toEqual(['gone', 'B2001']);
    await client.close();
  });

  it('switching sessions drops events of the old one', async () => {
    const other = { ...create.response.result, session_id: 'other' };
    const server = new FakeServer();
    server.on('session.subscribe', (params) => ({ result: params.session_id === 'other' ? other : create.response.result }));
    const { client } = await connected(server);
    await client.openSession(SESSION, { history: 0 });
    const first = client.getSnapshot().sessions[SESSION]!.epoch;
    await client.switchSession(SESSION, { sessionId: 'other' }, { history: 0 });
    expect(client.getSnapshot().sessions[SESSION]).toBeUndefined();
    expect(client.getSnapshot().sessions.other!.epoch).toBeGreaterThan(first);
    expect(server.sent('session.unsubscribe')).toEqual([{ session_id: SESSION }]);
    await client.close();
  });

  it('session list follows session.changed within the filter', async () => {
    const summary = fixture('methods/session.list.json').response.result.items[0];
    const server = new FakeServer();
    server.on('session.list', () => ({ result: { items: [summary], next_cursor: null } }));
    const { client } = await connected(server);
    await client.loadSessions({ cwd: summary.cwd });
    const changed = (s: unknown) => server.push({ jsonrpc: '2.0', method: 'session.changed', params: { session_id: 'n', summary: s } });
    changed({ ...summary, id: 'n', updated_at: '2030-01-01T00:00:00Z' });
    await settle();
    expect(client.getSnapshot().sessionList.items.map((s) => s.id)).toEqual(['n', summary.id]);
    changed({ ...summary, id: 'n', cwd: '/elsewhere' });
    await settle();
    expect(client.getSnapshot().sessionList.items.map((s) => s.id)).toEqual([summary.id]);
    server.push({ jsonrpc: '2.0', method: 'session.changed', params: { session_id: summary.id, summary: null } });
    await settle();
    expect(client.getSnapshot().sessionList.items).toEqual([]);
    await client.close();
  });
});
