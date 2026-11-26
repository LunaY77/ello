import { afterEach, describe, expect, it, vi } from 'vitest';

import { MAX_RETRIES, READ_TIMEOUT, Shell, STREAM_IDLE } from './shell';

import { EMPTY_INTERVAL, type Fetch } from '@/lib/api';
import { getShellState, ROOT_LIST } from '@/store/shell';
import { FakeBackend, type FakeRequest } from '@/testing/fake-backend';
import { createTestShell, TEST_BASE_URL } from '@/testing/RenderWithProviders';

/** 长轮询请求自带的超时：wait 秒数加 10 秒。退避与后台节流的时长都和它不同。 */
const POLL_TIMEOUTS = new Set([10_000, 35_000]);
const backoff = (ms: number) =>
  !POLL_TIMEOUTS.has(ms) &&
  ms !== EMPTY_INTERVAL &&
  ms !== READ_TIMEOUT &&
  ms !== STREAM_IDLE &&
  ms < 60_000;

const isChanges = (request: FakeRequest) => request.path === '/v1/changes';
const isMessages = (request: FakeRequest) =>
  request.method === 'POST' && request.path.endsWith('/messages');

let running: Shell[] = [];
let sleeps: ReturnType<typeof createTestShell>['sleep'][] = [];

function start(backend = new FakeBackend(), fetch?: Fetch) {
  const test = createTestShell(backend);
  const shell = new Shell(
    { baseUrl: TEST_BASE_URL, token: backend.token },
    { ...test.shellOptions, ...(fetch ? { fetch } : {}) },
  );
  running.push(shell);
  sleeps.push(test.sleep);
  shell.start();
  return { ...test, shell };
}

/**
 * App 已连通、读完了在看的资源，并且下一次长轮询挂在外壳上
 * （外壳从没有过变化、seq 为 0 时是在等 EMPTY_INTERVAL 后再问）。
 */
async function live(backend: FakeBackend, shell: Shell) {
  await vi.waitFor(() => {
    expect(getShellState().connection.phase).toBe('live');
    expect(
      backend.pollsWaiting === 1 ||
        (backend.seq === 0 &&
          sleeps.at(-1)?.pending.includes(EMPTY_INTERVAL) === true),
    ).toBe(true);
  });
  await shell.settled();
}

const state = getShellState;
const list = () => state().lists[ROOT_LIST];
const transcript = (id: string) => state().transcripts[id];

afterEach(() => {
  for (const shell of running) shell.stop();
  running = [];
  sleeps = [];
});

describe('Shell', () => {
  it('reads the list and records, then follows changes from the long poll', async () => {
    const backend = new FakeBackend();
    const older = backend.createSession({ title: '旧的' });
    const newer = backend.createSession({ title: '新的' });
    backend.startRun(newer.id);
    const { shell } = start(backend);
    shell.watchList({ parent: 'root' });
    shell.openSession(newer.id);
    await live(backend, shell);

    expect(list()?.ids).toEqual([newer.id, older.id]);
    expect(state().sessions[newer.id]?.running_run_id).not.toBeNull();
    expect(transcript(newer.id)?.records.map((line) => line.kind)).toEqual([
      'session.created',
      'run.started',
    ]);

    backend.appendItem(newer.id, {
      type: 'message',
      role: 'assistant',
      content: [{ type: 'output_text', text: '好的' }],
    });
    backend.endRun(newer.id);
    await vi.waitFor(() => {
      expect(transcript(newer.id)?.records.at(-1)?.kind).toBe('run.ended');
    });
    await shell.settled();
    expect(state().sessions[newer.id]?.running_run_id).toBeNull();
    // 追新内容用 after=lastSeq，不重读整页。
    const reads = backend.requests.filter((request) =>
      request.path.endsWith('/records'),
    );
    expect(reads.at(-1)?.query.get('after')).not.toBeNull();
  });

  it('shows an empty list and an empty transcript', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const { shell } = start(backend);
    shell.watchList({ parent: 'root' });
    await live(backend, shell);
    shell.openSession(session.id);
    await shell.settled();
    expect(list()).toMatchObject({ ids: [session.id], status: 'ready' });
    expect(transcript(session.id)).toMatchObject({
      status: 'ready',
      records: [],
      hasMoreBefore: false,
    });

    const empty = start(new FakeBackend());
    empty.shell.watchList({ parent: 'root' });
    await live(empty.backend, empty.shell);
    expect(list()).toMatchObject({
      ids: [],
      status: 'ready',
      nextCursor: null,
    });
  });

  it('polls a brand-new shell slowly and reloads once something happens', async () => {
    const backend = new FakeBackend();
    const { shell, sleep } = start(backend);
    shell.watchList({ parent: 'root' });
    await live(backend, shell);
    expect(backend.seq).toBe(0);
    expect(list()?.ids).toEqual([]);
    const session = backend.createSession({ title: '第一个' });
    expect(sleep.fire((ms) => ms === EMPTY_INTERVAL)).toBe(1);
    await vi.waitFor(() => {
      expect(list()?.ids).toEqual([session.id]);
    });
    await live(backend, shell);
    expect(backend.pollsWaiting).toBe(1);
  });

  it('pages the session list and older records', async () => {
    const backend = new FakeBackend();
    for (let index = 0; index < 60; index++) backend.createSession();
    const long = backend.createSession({ title: '很长' });
    for (let index = 0; index < 250; index++)
      backend.appendItem(long.id, {
        type: 'message',
        role: 'assistant',
        content: [{ type: 'output_text', text: `第 ${index} 条` }],
      });
    const { shell } = start(backend);
    shell.watchList({ parent: 'root' });
    shell.openSession(long.id);
    await live(backend, shell);

    expect(list()?.ids).toHaveLength(50);
    expect(list()?.nextCursor).not.toBeNull();
    await shell.loadMoreSessions({ parent: 'root' });
    expect(list()?.ids).toHaveLength(61);
    expect(new Set(list()?.ids).size).toBe(61);
    expect(list()?.nextCursor).toBeNull();

    expect(transcript(long.id)).toMatchObject({
      firstSeq: 51,
      lastSeq: 250,
      hasMoreBefore: true,
    });
    await shell.loadOlder(long.id);
    expect(transcript(long.id)).toMatchObject({
      firstSeq: 0,
      lastSeq: 250,
      hasMoreBefore: false,
    });
    expect(transcript(long.id)?.records.map((line) => line.seq)).toEqual(
      Array.from({ length: 251 }, (_, index) => index),
    );
  });

  it('backs off when the shell goes away and reloads everything on recovery', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const { shell, sleep } = start(backend);
    shell.openSession(session.id);
    await live(backend, shell);

    backend.mode = 'down';
    backend.releasePolls();
    await vi.waitFor(() => {
      expect(state().connection).toMatchObject({
        phase: 'offline',
        reason: 'network',
        attempt: 1,
        retryIn: 1000,
        everLive: true,
      });
    });
    // 第二次失败：退避翻倍。
    expect(sleep.fire((ms) => ms === 1000)).toBe(1);
    await vi.waitFor(() => {
      expect(state().connection).toMatchObject({ attempt: 2, retryIn: 2000 });
    });

    // 断线期间外壳上发生的事。
    backend.mode = 'up';
    backend.startRun(session.id);
    expect(sleep.fire(backoff)).toBe(1);
    await live(backend, shell);
    expect(state().connection).toMatchObject({ attempt: 0, error: null });
    expect(transcript(session.id)?.records.at(-1)?.kind).toBe('run.started');
    expect(state().sessions[session.id]?.running_run_id).not.toBeNull();
  });

  it('treats a long poll with no response as a network error', async () => {
    const backend = new FakeBackend();
    backend.createSession();
    const { shell, sleep } = start(backend);
    await live(backend, shell);
    // 外壳收下了请求却一直不回：wait 加 10 秒后按断线处理。
    expect(sleep.fire((ms) => ms === 35_000)).toBe(1);
    await vi.waitFor(() => {
      expect(state().connection).toMatchObject({
        phase: 'offline',
        reason: 'network',
      });
    });
    expect(backend.pollsWaiting).toBe(0);
  });

  it('reloads the watched resources when the cursor has expired', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const { shell } = start(backend);
    shell.watchList({ parent: 'root' });
    shell.openSession(session.id);
    await live(backend, shell);

    // 下一次长轮询停在外壳门口；这期间 changes 表被清理。
    const gate = backend.hold(isChanges);
    backend.releasePolls();
    await vi.waitFor(() => {
      expect(backend.requests.filter(isChanges).length).toBeGreaterThanOrEqual(
        3,
      );
    });
    const before = backend.requests.length;
    const added = backend.createSession({ title: '清理期间新建的' });
    backend.startRun(session.id);
    backend.pruneChanges();
    gate.release();

    await vi.waitFor(() => {
      expect(list()?.ids).toContain(added.id);
    });
    await shell.settled();
    expect(transcript(session.id)?.records.at(-1)?.kind).toBe('run.started');
    const after = backend.requests.slice(before);
    expect(after.some((request) => request.path === '/v1/sessions')).toBe(true);
    expect(state().connection.phase).toBe('live');
  });

  it('stops on 401 and waits for a new token', async () => {
    const backend = new FakeBackend();
    const { sleep } = start(backend, (input, init) =>
      backend.fetch(input, {
        ...init,
        headers: { Authorization: 'Bearer wrong' },
      }),
    );
    await vi.waitFor(() => {
      expect(state().connection).toMatchObject({
        phase: 'unauthorized',
        error: { code: 'A0009' },
      });
    });
    // 不再重试。
    expect(sleep.pending.filter(backoff)).toEqual([]);
  });

  it('reports 503 as the shell being unavailable', async () => {
    const backend = new FakeBackend();
    backend.mode = 'unavailable';
    const { sleep } = start(backend);
    await vi.waitFor(() => {
      expect(state().connection).toMatchObject({
        phase: 'offline',
        reason: 'unavailable',
        everLive: false,
        error: { code: 'B2011' },
      });
    });
    backend.mode = 'up';
    sleep.fire(backoff);
    await vi.waitFor(() => {
      expect(state().connection.phase).toBe('live');
    });
  });

  it('marks a message to a child session as rejected', async () => {
    const backend = new FakeBackend();
    const parent = backend.createSession();
    const child = backend.createSession({
      parent_id: parent.id,
      parent_call_id: 'call_1',
      agent: 'worker',
    });
    const { shell } = start(backend);
    await live(backend, shell);
    const clientId = shell.send(child.id, '你好');
    await vi.waitFor(() => {
      expect(state().outgoing[clientId]).toMatchObject({
        status: 'rejected',
        error: { code: 'A0006' },
      });
    });
    expect(backend.events()).toEqual([]);
  });

  it('retries a failed send with the same client_id without duplicating it', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    // 第一次：外壳收下了，响应却丢在路上。
    let lose = true;
    const fetch: Fetch = async (input, init) => {
      const response = await backend.fetch(input, init);
      if (lose && init?.method === 'POST') {
        lose = false;
        throw new TypeError('Failed to fetch');
      }
      return response;
    };
    const { shell } = start(backend, fetch);
    shell.openSession(session.id);
    await live(backend, shell);

    const clientId = shell.send(session.id, '明早提醒我');
    await vi.waitFor(() => {
      expect(state().outgoing[clientId]?.status).toBe('failed');
    });
    expect(backend.events()).toHaveLength(1);

    await shell.retry(clientId);
    expect(state().outgoing[clientId]).toMatchObject({
      status: 'queued',
      eventId: 1,
    });
    const posts = backend.requests.filter(isMessages);
    expect(
      posts.map((request) => (request.body as { client_id: string }).client_id),
    ).toEqual([clientId, clientId]);
    expect(backend.events()).toHaveLength(1);

    // 记录里出现这条输入之后，待发的那一条消失。
    backend.startRun(session.id);
    backend.deliver(session.id);
    await vi.waitFor(() => {
      expect(state().outgoing[clientId]).toBeUndefined();
    });
  });

  it('keeps a failed send retryable after a network error', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    backend.failNext(isMessages, 'network');
    const { shell } = start(backend);
    await live(backend, shell);
    const clientId = shell.send(session.id, '你好');
    await vi.waitFor(() => {
      expect(state().outgoing[clientId]?.status).toBe('failed');
    });
    expect(backend.events()).toEqual([]);
    await shell.retry(clientId);
    expect(state().outgoing[clientId]?.status).toBe('queued');
    expect(backend.events()).toHaveLength(1);
  });

  it('shows a queued message as not processed when its event failed without reaching the records', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const { shell } = start(backend);
    shell.openSession(session.id);
    await live(backend, shell);
    const clientId = shell.send(session.id, '你好');
    await vi.waitFor(() => {
      expect(state().outgoing[clientId]?.status).toBe('queued');
    });
    // 运行没开始就失败了（例如模型来源无效）：记录里不会出现这条输入。
    const eventId = state().outgoing[clientId]?.eventId;
    if (eventId == null) throw new Error('missing eventId');
    backend.failEvent(eventId, 'C1002');
    await vi.waitFor(() => {
      expect(state().outgoing[clientId]).toMatchObject({
        status: 'dropped',
        error: { code: 'C1002' },
      });
    });
    expect(
      backend.requests.some((request) => request.path === '/v1/events/1'),
    ).toBe(true);
  });

  it('removes a queued message whose event is done', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const { shell } = start(backend);
    shell.openSession(session.id);
    await live(backend, shell);
    const clientId = shell.send(session.id, '你好');
    await vi.waitFor(() => {
      expect(state().outgoing[clientId]?.status).toBe('queued');
    });
    backend.startRun(session.id);
    backend.deliver(session.id);
    backend.endRun(session.id);
    await vi.waitFor(() => {
      expect(state().outgoing[clientId]).toBeUndefined();
    });
  });

  it('keeps a queued message as it was while the confirming re-read of the records fails', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    // 外壳回答“事件失败了”之后，读记录一直失败，直到测试放开。
    let armed = false;
    let blocked = true;
    let failures = 0;
    const flaky: Fetch = async (input, init) => {
      const url = String(input instanceof Request ? input.url : input);
      if (armed && blocked && url.includes('/records')) {
        failures += 1;
        throw new TypeError('Failed to fetch');
      }
      const response = await backend.fetch(input, init);
      if (url.includes('/events/') && response.ok)
        armed =
          ((await response.clone().json()) as { status: string }).status ===
          'failed';
      return response;
    };
    const { shell, sleep } = start(backend, flaky);
    shell.openSession(session.id);
    await live(backend, shell);
    const clientId = shell.send(session.id, '你好');
    await vi.waitFor(() => {
      expect(state().outgoing[clientId]?.status).toBe('queued');
    });
    const eventId = state().outgoing[clientId]?.eventId;
    if (eventId == null) throw new Error('missing eventId');
    backend.failEvent(eventId, 'C1002');
    // 事件已经失败，但确认用的那次读记录失败了：不能当成“记录里没有”。
    await vi.waitFor(() => {
      expect(failures).toBeGreaterThan(0);
    });
    await shell.settled();
    expect(state().outgoing[clientId]?.status).toBe('queued');
    // 读记录恢复之后再查一次，这时才确定没被处理。
    blocked = false;
    sleep.fire((ms) => ms === 1000);
    await vi.waitFor(() => {
      expect(state().outgoing[clientId]).toMatchObject({
        status: 'dropped',
        error: { code: 'C1002' },
      });
    });
  });

  it('re-reads the session a run belongs to without re-reading the list', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const { shell } = start(backend);
    shell.watchList({ parent: 'root' });
    await live(backend, shell);
    const lists = () =>
      backend.requests.filter((request) => request.path === '/v1/sessions')
        .length;
    const before = lists();
    backend.startRun(session.id);
    await vi.waitFor(() => {
      expect(state().sessions[session.id]?.running_run_id).not.toBeNull();
    });
    await shell.settled();
    expect(lists()).toBe(before);
  });

  it('creates a session with the first message', async () => {
    const backend = new FakeBackend();
    const { shell } = start(backend);
    shell.watchList({ parent: 'root' });
    await live(backend, shell);
    const { clientId, session } = await shell.sendNew('帮我整理 inbox');
    expect(session).not.toBeNull();
    if (!session) throw new Error('missing session');
    expect(state().outgoing[clientId]).toMatchObject({
      status: 'queued',
      sessionId: session.id,
    });
    await vi.waitFor(() => {
      expect(list()?.ids).toEqual([session.id]);
    });
  });

  it('throttles the long poll while hidden and resumes when visible', async () => {
    const backend = new FakeBackend();
    backend.createSession();
    const { shell, sleep, visibility } = start(backend);
    await live(backend, shell);
    visibility.set(true);
    backend.createSession();
    await vi.waitFor(() => {
      expect(sleep.pending).toContain(60_000);
    });
    expect(backend.pollsWaiting).toBe(0);
    visibility.set(false);
    await live(backend, shell);
  });

  it('aborts every request when stopped', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const { shell } = start(backend);
    await live(backend, shell);
    const gate = backend.hold((request) => request.path.endsWith('/records'));
    shell.openSession(session.id);
    await vi.waitFor(() => {
      expect(
        backend.requests.some((request) => request.path.endsWith('/records')),
      ).toBe(true);
    });
    shell.stop();
    await vi.waitFor(() => {
      expect(backend.pollsWaiting).toBe(0);
    });
    gate.release();
    await shell.settled();
    expect(transcript(session.id)?.status).not.toBe('ready');
  });

  it('retries a failed re-read until the data appears, even with no further changes', async () => {
    const backend = new FakeBackend();
    backend.createSession({ title: '已有' });
    const { shell, sleep } = start(backend);
    shell.watchList({ parent: 'root' });
    await live(backend, shell);

    const isDetail = (request: FakeRequest) =>
      request.method === 'GET' && /^\/v1\/sessions\/[^/]+$/.test(request.path);
    backend.failNext(isDetail, { status: 500, code: 'A0001' });
    backend.failNext(isDetail, 'network');
    const created = backend.createSession({ title: '新来的' });
    // 两次重读都失败；之后外壳再没有变化。
    await vi.waitFor(() => {
      expect(sleep.pending).toContain(1000);
    });
    expect(list()?.ids).not.toContain(created.id);
    sleep.fire((ms) => ms === 1000);
    await vi.waitFor(() => {
      expect(sleep.pending).toContain(2000);
    });
    expect(list()?.ids).not.toContain(created.id);
    sleep.fire((ms) => ms === 2000);
    await vi.waitFor(() => {
      expect(list()?.ids).toContain(created.id);
    });
    await shell.settled();
    // 成功之后不再重试。
    expect(sleep.pending.filter(backoff)).toEqual([]);
  });

  it('caps the pending re-reads when session details keep failing', async () => {
    const backend = new FakeBackend();
    backend.createSession({ title: '已有' });
    const isDetail = (path: string) => /^\/v1\/sessions\/[^/]+$/.test(path);
    let detailReads = 0;
    const failing: Fetch = (input, init) => {
      const url =
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.href
            : input.url;
      if (!isDetail(new URL(url).pathname)) return backend.fetch(input, init);
      detailReads += 1;
      return Promise.resolve(
        Response.json(
          { error: { code: 'A0001', message: 'boom' } },
          { status: 500 },
        ),
      );
    };
    const { shell, sleep } = start(backend, failing);
    shell.watchList({ parent: 'root' });
    await live(backend, shell);

    const total = MAX_RETRIES + 10;
    const details = () => detailReads;
    let newest = '';
    for (let index = 0; index < total; index++) {
      newest = backend.createSession().id;
      await vi.waitFor(() => {
        expect(details()).toBe(index + 1);
      });
    }
    await shell.settled();
    const lists = backend.requests.filter(
      (request) => request.path === '/v1/sessions',
    ).length;

    // 一轮重试只重读登记上限内的会话，超出的改为重读列表。
    expect(sleep.fire((ms) => ms === 1000)).toBe(1);
    await vi.waitFor(() => {
      expect(sleep.pending).toContain(2000);
    });
    await shell.settled();
    expect(details()).toBe(total + MAX_RETRIES);
    expect(
      backend.requests.filter((request) => request.path === '/v1/sessions')
        .length,
    ).toBe(lists + 1);
    expect(list()?.ids).toContain(newest);
  });

  it('drops pending re-reads of a session nobody looks at any more', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const { shell, sleep } = start(backend);
    await live(backend, shell);
    const isDetail = (request: FakeRequest) =>
      request.method === 'GET' && request.path === `/v1/sessions/${session.id}`;
    backend.failNext(isDetail, { status: 500, code: 'A0001' });
    const close = shell.openSession(session.id);
    await vi.waitFor(() => {
      expect(sleep.pending).toContain(1000);
    });
    await shell.settled();
    close();
    const before = backend.requests.filter(isDetail).length;

    sleep.fire((ms) => ms === 1000);
    await shell.settled();
    expect(backend.requests.filter(isDetail).length).toBe(before);
    expect(sleep.pending.filter(backoff)).toEqual([]);
  });

  it('stops every re-read and retry once a re-read gets 401', async () => {
    const backend = new FakeBackend();
    backend.createSession({ title: '已有' });
    const { shell, sleep } = start(backend);
    shell.watchList({ parent: 'root' });
    await live(backend, shell);
    const isDetail = (request: FakeRequest) =>
      request.method === 'GET' && /^\/v1\/sessions\/[^/]+$/.test(request.path);
    backend.failNext(isDetail, { status: 500, code: 'A0001' });
    backend.failNext(isDetail, { status: 401, code: 'A0009' });
    backend.createSession();
    await vi.waitFor(() => {
      expect(sleep.pending).toContain(1000);
    });

    // 重试拿到 401：进入“token 被拒”，长轮询也停下。
    sleep.fire((ms) => ms === 1000);
    await vi.waitFor(() => {
      expect(state().connection).toMatchObject({
        phase: 'unauthorized',
        error: { code: 'A0009' },
      });
    });
    await shell.settled();
    expect(sleep.pending.filter(backoff)).toEqual([]);
    expect(backend.pollsWaiting).toBe(0);

    // 之后的变化不再触发任何读取。
    const before = backend.requests.length;
    shell.reloadList({ parent: 'root' });
    await shell.settled();
    expect(backend.requests.length).toBe(before);
  });

  it('stops everything when paging the list or older records gets 401', async () => {
    const page = async (which: 'list' | 'records') => {
      const backend = new FakeBackend();
      for (let index = 0; index < 60; index++) backend.createSession();
      const long = backend.createSession();
      for (let index = 0; index < 250; index++)
        backend.appendItem(long.id, {
          type: 'message',
          role: 'assistant',
          content: [{ type: 'output_text', text: `第 ${index} 条` }],
        });
      const { shell, sleep } = start(backend);
      shell.watchList({ parent: 'root' });
      shell.openSession(long.id);
      await live(backend, shell);
      backend.failNext(
        (request) =>
          which === 'list'
            ? request.path === '/v1/sessions' && request.query.has('cursor')
            : request.query.has('before'),
        { status: 401, code: 'A0009' },
      );
      if (which === 'list') await shell.loadMoreSessions({ parent: 'root' });
      else await shell.loadOlder(long.id);
      expect(state().connection).toMatchObject({
        phase: 'unauthorized',
        error: { code: 'A0009' },
      });
      await shell.settled();
      expect(backend.pollsWaiting).toBe(0);
      expect(sleep.pending.filter(backoff)).toEqual([]);
      const before = backend.requests.length;
      shell.reloadList({ parent: 'root' });
      shell.reloadSession(long.id);
      await shell.settled();
      expect(backend.requests.length).toBe(before);
    };
    await page('list');
    await page('records');
  });

  it('treats a re-read with no response as failed and retries it', async () => {
    const backend = new FakeBackend();
    backend.createSession({ title: '已有' });
    const { shell, sleep } = start(backend);
    shell.watchList({ parent: 'root' });
    await live(backend, shell);
    let held = 0;
    const gate = backend.hold(
      (request) =>
        request.method === 'GET' &&
        /^\/v1\/sessions\/[^/]+$/.test(request.path) &&
        held++ === 0,
    );
    const created = backend.createSession({ title: '挂住的' });
    await vi.waitFor(() => {
      expect(sleep.pending).toContain(READ_TIMEOUT);
    });
    expect(sleep.pending).not.toContain(1000);

    // 超时之后按失败处理：登记重试，下一轮读到。
    expect(sleep.fire((ms) => ms === READ_TIMEOUT)).toBe(1);
    await vi.waitFor(() => {
      expect(sleep.pending).toContain(1000);
    });
    sleep.fire((ms) => ms === 1000);
    await vi.waitFor(() => {
      expect(state().sessions[created.id]?.title).toBe('挂住的');
    });
    await shell.settled();
    expect(sleep.pending.filter(backoff)).toEqual([]);
    expect(sleep.pending).not.toContain(READ_TIMEOUT);
    gate.release();
  });

  it('can page older records again after a page request was cancelled', async () => {
    const backend = new FakeBackend();
    const long = backend.createSession({ title: '很长' });
    for (let index = 0; index < 250; index++)
      backend.appendItem(long.id, {
        type: 'message',
        role: 'assistant',
        content: [{ type: 'output_text', text: `第 ${index} 条` }],
      });
    const { shell } = start(backend);
    let close = shell.openSession(long.id);
    await live(backend, shell);

    const isOlder = (request: FakeRequest) =>
      request.path.endsWith('/records') && request.query.has('before');
    const gate = backend.hold(isOlder);
    const paging = shell.loadOlder(long.id);
    await vi.waitFor(() => {
      expect(transcript(long.id)?.loadingOlder).toBe(true);
    });
    // 翻页中切到别的会话：请求被取消。
    close();
    await paging;
    gate.release();
    expect(transcript(long.id)?.loadingOlder).toBe(false);

    close = shell.openSession(long.id);
    await shell.settled();
    await shell.loadOlder(long.id);
    expect(transcript(long.id)).toMatchObject({
      firstSeq: 0,
      hasMoreBefore: false,
      loadingOlder: false,
    });
    close();
  });

  it('can load more sessions again after a page request was cancelled', async () => {
    const backend = new FakeBackend();
    for (let index = 0; index < 60; index++) backend.createSession();
    const { shell } = start(backend);
    let release = shell.watchList({ parent: 'root' });
    await live(backend, shell);

    const gate = backend.hold(
      (request) =>
        request.path === '/v1/sessions' && request.query.has('cursor'),
    );
    const paging = shell.loadMoreSessions({ parent: 'root' });
    await vi.waitFor(() => {
      expect(list()?.loadingMore).toBe(true);
    });
    release();
    await paging;
    gate.release();
    expect(list()?.loadingMore).toBe(false);

    release = shell.watchList({ parent: 'root' });
    await shell.settled();
    await shell.loadMoreSessions({ parent: 'root' });
    expect(list()?.ids).toHaveLength(60);
    release();
  });

  it('cancels a transcript read when the view goes away', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const { shell } = start(backend);
    await live(backend, shell);
    const gate = backend.hold((request) => request.path.endsWith('/records'));
    const close = shell.openSession(session.id);
    await vi.waitFor(() => {
      expect(
        backend.requests.some((request) => request.path.endsWith('/records')),
      ).toBe(true);
    });
    close();
    gate.release();
    await shell.settled();
    expect(transcript(session.id)?.status).not.toBe('ready');
    // 长轮询不受影响。
    expect(backend.pollsWaiting).toBe(1);
  });
});
