import { afterEach, describe, expect, it, vi } from 'vitest';

import { Shell } from './shell';

import { ApiError, EMPTY_INTERVAL } from '@/lib/api';
import { getShellState } from '@/store/shell';
import { FakeBackend, type FakeRequest } from '@/testing/fake-backend';
import { createTestShell, TEST_BASE_URL } from '@/testing/RenderWithProviders';

const state = getShellState;

let running: Shell[] = [];
let sleeps: ReturnType<typeof createTestShell>['sleep'][] = [];

function start(backend = new FakeBackend()) {
  const test = createTestShell(backend);
  const shell = new Shell(
    { baseUrl: TEST_BASE_URL, token: backend.token },
    test.shellOptions,
  );
  running.push(shell);
  sleeps.push(test.sleep);
  shell.start();
  return { ...test, shell };
}

async function live(backend: FakeBackend, shell: Shell) {
  await vi.waitFor(() => {
    expect(state().connection.phase).toBe('live');
    expect(
      backend.pollsWaiting === 1 ||
        (backend.seq === 0 &&
          sleeps.at(-1)?.pending.includes(EMPTY_INTERVAL) === true),
    ).toBe(true);
  });
  await shell.settled();
}

const isTimers = (request: FakeRequest) =>
  request.method === 'GET' && request.path === '/v1/timers';

afterEach(() => {
  for (const shell of running) shell.stop();
  running = [];
  sleeps = [];
});

describe('Shell runs', () => {
  it('lists runs and follows run changes', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession({ title: '写周报' });
    backend.startRun(session.id);
    const { shell } = start(backend);
    shell.watchPanel('runs');
    await live(backend, shell);
    expect(state().activity.runs).toMatchObject({ status: 'ready' });
    expect(state().activity.runs.items.map((run) => run.status)).toEqual([
      'running',
    ]);

    backend.endRun(session.id);
    await vi.waitFor(() => {
      expect(state().activity.runs.items[0]?.status).toBe('completed');
    });
  });

  it('shows an empty list', async () => {
    const { shell, backend } = start();
    shell.watchPanel('runs');
    await live(backend, shell);
    expect(state().activity.runs).toMatchObject({ items: [], status: 'ready' });
  });

  it('shows the error and reads again after a failure', async () => {
    const backend = new FakeBackend();
    backend.failNext((request) => request.path === '/v1/runs', {
      status: 500,
      code: 'A0001',
    });
    const { shell, sleep } = start(backend);
    shell.watchPanel('runs');
    await vi.waitFor(() => {
      expect(state().activity.runs.status).toBe('error');
    });
    expect(state().activity.runs.error).toMatchObject({ code: 'A0001' });
    sleep.fire((ms) => ms === 1000);
    await vi.waitFor(() => {
      expect(state().activity.runs.status).toBe('ready');
    });
  });

  it('cancels a running run, and surfaces a 409 for one that ended', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const runId = backend.startRun(session.id);
    const { shell } = start(backend);
    shell.watchPanel('runs');
    await live(backend, shell);
    await shell.cancelRun(runId);
    await vi.waitFor(() => {
      expect(state().activity.runs.items[0]?.status).toBe('cancelled');
    });
    await expect(shell.cancelRun(runId)).rejects.toMatchObject({
      status: 409,
      code: 'A0006',
    });
  });
});

describe('Shell runs under a long history', () => {
  it('keeps a long-running run visible behind newer finished ones', async () => {
    const backend = new FakeBackend();
    const old = backend.createSession({ title: '跑得很久的' });
    backend.startRun(old.id);
    for (let index = 0; index < 60; index++) {
      const session = backend.createSession({ title: `短的 ${index}` });
      backend.startRun(session.id);
      backend.endRun(session.id);
    }
    const { shell } = start(backend);
    shell.watchPanel('runs');
    await live(backend, shell);
    const runs = state().activity.runs.items;
    expect(runs.filter((run) => run.status === 'running')).toHaveLength(1);
    expect(runs.some((run) => run.session_id === old.id)).toBe(true);
    expect(state().activity.runs.nextCursor).not.toBeNull();
  });
});

describe('Shell timers', () => {
  it('lists timers and follows timer changes', async () => {
    const backend = new FakeBackend();
    const followup = backend.createTimer({ kind: 'followup' });
    const { shell } = start(backend);
    shell.watchPanel('timers');
    await live(backend, shell);
    expect(state().activity.timers.items.map((timer) => timer.id)).toEqual([
      followup.id,
    ]);

    backend.createTimer();
    await vi.waitFor(() => {
      expect(state().activity.timers.items).toHaveLength(2);
    });
  });

  it('shows an empty list, and an error that retries', async () => {
    const empty = start();
    empty.shell.watchPanel('timers');
    await live(empty.backend, empty.shell);
    expect(state().activity.timers).toMatchObject({
      items: [],
      status: 'ready',
    });

    const backend = new FakeBackend();
    backend.createTimer();
    backend.failNext(isTimers, { status: 503, code: 'A0004' });
    const { shell, sleep } = start(backend);
    shell.watchPanel('timers');
    await vi.waitFor(() => {
      expect(state().activity.timers.status).toBe('error');
    });
    sleep.fire((ms) => ms === 1000);
    await vi.waitFor(() => {
      expect(state().activity.timers).toMatchObject({
        status: 'ready',
        error: null,
      });
    });
  });

  it('pauses, resumes and cancels a timer', async () => {
    const backend = new FakeBackend();
    const timer = backend.createTimer({ kind: 'followup' });
    const { shell } = start(backend);
    shell.watchPanel('timers');
    await live(backend, shell);

    await shell.setTimerStatus(timer.id, 'paused');
    expect(state().activity.timers.items[0]?.status).toBe('paused');
    await shell.setTimerStatus(timer.id, 'active');
    await vi.waitFor(() => {
      expect(state().activity.timers.items[0]?.status).toBe('active');
    });
    shell.watchPanel('timerHistory');
    await shell.settled();
    await shell.deleteTimer(timer.id);
    // 取消后离开“还在生效”的列表，进入历史。
    expect(state().activity.timers.items).toEqual([]);
    expect(state().activity.timerHistory.items[0]).toMatchObject({
      status: 'cancelled',
      next_fire_at: null,
    });
    await expect(
      shell.setTimerStatus(timer.id, 'paused'),
    ).rejects.toMatchObject({ code: 'A0006' });
  });

  it('keeps live timers visible behind a long history, and pages the history', async () => {
    const backend = new FakeBackend();
    backend.createTimer({
      id: 1,
      kind: 'schedule',
      name: 'dream',
      cron: '0 4 * * *',
      created_by: 'system',
    });
    for (let id = 2; id <= 251; id++)
      backend.createTimer({ id, kind: 'followup', status: 'done' });
    const { shell } = start(backend);
    shell.watchPanel('timers');
    await live(backend, shell);
    expect(state().activity.timers.items.map((timer) => timer.id)).toEqual([1]);
    // 历史没展开时不读。
    expect(state().activity.timerHistory.items).toEqual([]);

    await shell.setTimerStatus(1, 'paused');
    expect(state().activity.timers.items[0]?.status).toBe('paused');

    shell.watchPanel('timerHistory');
    await vi.waitFor(() => {
      expect(state().activity.timerHistory.status).toBe('ready');
    });
    expect(state().activity.timerHistory.items).toHaveLength(50);
    expect(state().activity.timerHistory.nextCursor).not.toBeNull();
    for (let page = 0; page < 4; page++)
      await shell.loadMorePanel('timerHistory');
    expect(state().activity.timerHistory.items).toHaveLength(250);
    expect(state().activity.timerHistory.nextCursor).toBeNull();
  });

  it('keeps the loaded history pages when a timer changes', async () => {
    const backend = new FakeBackend();
    for (let id = 1; id <= 120; id++)
      backend.createTimer({ id, kind: 'followup', status: 'done' });
    const { shell } = start(backend);
    shell.watchPanel('timerHistory');
    await live(backend, shell);
    await shell.loadMorePanel('timerHistory');
    const before = state().activity.timerHistory.items.map((timer) => timer.id);
    expect(before).toHaveLength(100);

    // 一条新的定时器结束：changes 触发重读，已加载的两页仍在，新的那条排在最前。
    backend.createTimer({ id: 121, kind: 'followup', status: 'done' });
    await vi.waitFor(() => {
      expect(state().activity.timerHistory.items[0]?.id).toBe(121);
    });
    const after = state().activity.timerHistory.items.map((timer) => timer.id);
    // 原来最后一行被挤过页界，重读多读一页把它带回来：顺序不乱、不重复。
    expect(after.slice(0, 101)).toEqual([121, ...before]);
    expect(new Set(after).size).toBe(after.length);
    await shell.loadMorePanel('timerHistory');
    expect(state().activity.timerHistory.items).toHaveLength(121);
    expect(state().activity.timerHistory.nextCursor).toBeNull();
  });

  it.each([
    ['done first', (id: number) => (id <= 120 ? 'done' : 'cancelled')],
    ['cancelled first', (id: number) => (id <= 120 ? 'cancelled' : 'done')],
    ['interleaved', (id: number) => (id % 2 ? 'done' : 'cancelled')],
  ] as const)(
    'keeps every loaded row of both statuses after paging and a reload (%s)',
    async (_name, statusOf) => {
      const backend = new FakeBackend();
      for (let id = 1; id <= 240; id++)
        backend.createTimer({ id, kind: 'followup', status: statusOf(id) });
      const { shell } = start(backend);
      shell.watchPanel('timerHistory');
      await live(backend, shell);
      await shell.loadMorePanel('timerHistory');
      const before = state().activity.timerHistory.items.map(
        (timer) => timer.id,
      );
      expect(before).toHaveLength(200);

      backend.createTimer({ id: 241, kind: 'followup', status: 'done' });
      await vi.waitFor(() => {
        expect(state().activity.timerHistory.items[0]?.id).toBe(241);
      });
      const after = state().activity.timerHistory.items.map(
        (timer) => timer.id,
      );
      // 原来的每一行都还在（审计复现的是第 141 行丢了），新的那条在最前，不重复。
      expect(after.filter((id) => id !== 241)).toEqual(
        expect.arrayContaining(before),
      );
      expect(after[0]).toBe(241);
      expect(new Set(after).size).toBe(after.length);
      // 接着往下翻，最后一条不漏也不重复。
      while (state().activity.timerHistory.nextCursor)
        await shell.loadMorePanel('timerHistory');
      expect(
        [...state().activity.timerHistory.items.map((timer) => timer.id)].sort(
          (a, b) => a - b,
        ),
      ).toEqual(Array.from({ length: 241 }, (_, index) => index + 1));
    },
  );

  it('keeps the loaded pages of run history across a run change', async () => {
    const backend = new FakeBackend();
    for (let index = 0; index < 70; index++) {
      const session = backend.createSession();
      backend.startRun(session.id);
      backend.endRun(session.id);
    }
    const { shell } = start(backend);
    shell.watchPanel('runs');
    await live(backend, shell);
    await shell.loadMorePanel('runs');
    expect(state().activity.runs.items).toHaveLength(70);
    const session = backend.createSession();
    backend.startRun(session.id);
    await vi.waitFor(() => {
      expect(state().activity.runs.items[0]?.status).toBe('running');
    });
    expect(state().activity.runs.items).toHaveLength(71);
  });

  it('refuses to delete a system timer', async () => {
    const backend = new FakeBackend();
    const timer = backend.createTimer({ created_by: 'system' });
    const { shell } = start(backend);
    shell.watchPanel('timers');
    await live(backend, shell);
    const error: unknown = await shell
      .deleteTimer(timer.id)
      .catch((e: unknown) => e);
    expect(error).toBeInstanceOf(ApiError);
    expect(error).toMatchObject({ status: 409 });
    expect(state().activity.timers.items[0]?.status).toBe('active');
  });

  it('lists the sessions a schedule produced', async () => {
    const backend = new FakeBackend();
    const timer = backend.createTimer();
    backend.createSession({ title: '无关' });
    const { sessionId } = backend.fireTimer(timer.id);
    const { shell } = start(backend);
    shell.watchList({ timer: timer.id });
    await live(backend, shell);
    expect(state().lists[`timer=${timer.id}`]?.ids).toEqual([sessionId]);
  });
});

describe('Shell outbox', () => {
  it('lists proactive messages and the ones needing a look', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    backend.addOutbox({ session_id: session.id });
    backend.addOutbox({
      session_id: session.id,
      kind: 'reply',
      status: 'uncertain',
    });
    backend.addOutbox({ session_id: session.id, status: 'dead' });
    const { shell } = start(backend);
    shell.watchPanel('proactive');
    shell.watchPanel('attention');
    await live(backend, shell);
    expect(state().activity.proactive.items.map((row) => row.id)).toEqual([
      3, 1,
    ]);
    expect(state().activity.attention.items.map((row) => row.id)).toEqual([
      3, 2,
    ]);
  });

  it('shows empty lists', async () => {
    const { shell, backend } = start();
    shell.watchPanel('proactive');
    shell.watchPanel('attention');
    await live(backend, shell);
    expect(state().activity.proactive).toMatchObject({
      items: [],
      status: 'ready',
    });
    expect(state().activity.attention).toMatchObject({
      items: [],
      status: 'ready',
    });
  });

  it('reads the outbox of an open session and follows outbox changes', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const { shell } = start(backend);
    shell.openSession(session.id);
    await live(backend, shell);
    expect(state().sessionOutbox[session.id]).toMatchObject({
      items: [],
      status: 'ready',
    });

    const row = backend.addOutbox({ session_id: session.id });
    await vi.waitFor(() => {
      expect(state().sessionOutbox[session.id]?.items.map((r) => r.id)).toEqual(
        [row.id],
      );
    });
  });

  it('keeps the conversation when the session outbox cannot be read', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    backend.failNext((request) => request.path.endsWith('/outbox'), {
      status: 500,
      code: 'A0001',
    });
    const { shell, sleep } = start(backend);
    shell.openSession(session.id);
    await vi.waitFor(() => {
      expect(state().sessionOutbox[session.id]?.status).toBe('error');
    });
    expect(state().transcripts[session.id]?.status).toBe('ready');
    sleep.fire((ms) => ms === 1000);
    await vi.waitFor(() => {
      expect(state().sessionOutbox[session.id]?.status).toBe('ready');
    });
  });

  it('resolves an uncertain row and moves it out of the attention list', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const row = backend.addOutbox({
      session_id: session.id,
      status: 'uncertain',
    });
    const { shell } = start(backend);
    shell.watchPanel('attention');
    shell.openSession(session.id);
    await live(backend, shell);
    expect(state().activity.attention.items).toHaveLength(1);

    await shell.resolveOutbox(row.id, 'mark_sent');
    expect(state().activity.attention.items).toEqual([]);
    expect(state().sessionOutbox[session.id]?.items[0]?.status).toBe('sent');
    await expect(
      shell.resolveOutbox(row.id, 'mark_sent'),
    ).rejects.toMatchObject({ status: 409, code: 'A0006' });
  });

  it('updates the delivery counts in health when the outbox changes', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const { shell } = start(backend);
    await live(backend, shell);
    backend.addOutbox({ session_id: session.id, status: 'uncertain' });
    await vi.waitFor(() => {
      expect(state().connection.health?.counts.outbox_uncertain).toBe(1);
    });
  });
});

describe('Shell activity and 401', () => {
  it('stops reading and reports the token as rejected when an action gets 401', async () => {
    const backend = new FakeBackend();
    const timer = backend.createTimer();
    const { shell } = start(backend);
    shell.watchPanel('timers');
    await live(backend, shell);
    backend.failNext((request) => request.method === 'PATCH', {
      status: 401,
      code: 'A0009',
    });
    await expect(
      shell.setTimerStatus(timer.id, 'paused'),
    ).rejects.toBeInstanceOf(ApiError);
    expect(state().connection.phase).toBe('unauthorized');
  });

  it('drops activity data when the connection restarts', async () => {
    const backend = new FakeBackend();
    backend.createTimer();
    const { shell } = start(backend);
    shell.watchPanel('timers');
    await live(backend, shell);
    expect(state().activity.timers.items).toHaveLength(1);
    state().beginConnection();
    expect(state().activity.timers.items).toEqual([]);
  });
});

describe('Shell paging with a stalled cursor', () => {
  it('stops and reports an error instead of reading until the timeout', async () => {
    const backend = new FakeBackend();
    for (let id = 1; id <= 5; id++)
      backend.createTimer({ id, kind: 'followup', status: 'paused' });
    const test = createTestShell(backend);
    let timerReads = 0;
    // 外壳返回的游标原地不动：每次都是 `stuck`。
    const fetch: typeof backend.fetch = async (input, init) => {
      const rawUrl =
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.href
            : input.url;
      const url = new URL(rawUrl);
      if (url.pathname !== '/v1/timers') return backend.fetch(input, init);
      timerReads++;
      url.searchParams.delete('cursor');
      const response = await backend.fetch(url.href, init);
      const body = (await response.json()) as Record<string, unknown>;
      return new Response(JSON.stringify({ ...body, next_cursor: 'stuck' }), {
        status: response.status,
        headers: { 'Content-Type': 'application/json' },
      });
    };
    const shell = new Shell(
      { baseUrl: TEST_BASE_URL, token: backend.token },
      { ...test.shellOptions, fetch },
    );
    running.push(shell);
    sleeps.push(test.sleep);
    shell.start();
    shell.watchPanel('timers');
    await vi.waitFor(() => {
      expect(state().activity.timers.status).toBe('error');
    });
    expect(state().activity.timers.error?.text).toBe(
      '外壳返回的翻页游标没有前进',
    );
    // active 第一页、第二页（游标停滞）就停下，没有一直读下去。
    expect(timerReads).toBe(2);
  });
});
