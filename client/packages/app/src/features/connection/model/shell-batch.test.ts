import { afterEach, describe, expect, it, vi } from 'vitest';

import { Shell } from './shell';

import { EMPTY_INTERVAL } from '@/lib/api';
import { getShellState } from '@/store/shell';
import { FakeBackend, type FakeRequest } from '@/testing/fake-backend';
import { createTestShell, TEST_BASE_URL } from '@/testing/RenderWithProviders';

const state = getShellState;

let running: Shell[] = [];
let sleeps: ReturnType<typeof createTestShell>['sleep'][] = [];

function start(backend: FakeBackend) {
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

const isChanges = (request: FakeRequest) => request.path === '/v1/changes';
const label = (request: FakeRequest) =>
  `${request.method} ${request.path}${request.query.size ? `?${request.query.toString()}` : ''}`;

afterEach(() => {
  for (const shell of running) shell.stop();
  running = [];
  sleeps = [];
});

describe('Shell reads per batch of changes', () => {
  it('reads a session once per batch of changes, however many changes name it', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession({ title: '跟进' });
    const timer = backend.createTimer({
      kind: 'followup',
      session_id: session.id,
    });
    const sessionId = session.id;
    const { shell } = start(backend);
    shell.watchList({ parent: 'root' });
    shell.openSession(sessionId);
    shell.watchPanel('runs');
    shell.watchPanel('timers');
    await live(backend, shell);

    const before = backend.requests.length;
    backend.fireTimer(timer.id);
    await vi.waitFor(() => {
      expect(state().activity.runs.items[0]?.status).toBe('running');
    });
    await shell.settled();
    await live(backend, shell);
    backend.endRun(sessionId);
    await vi.waitFor(() => {
      expect(state().activity.runs.items[0]?.status).toBe('completed');
    });
    await shell.settled();
    await live(backend, shell);
    const reads = backend.requests
      .slice(before)
      .filter((request) => !isChanges(request))
      .map(label);
    // 触发和结束各是一批变化；每一批里会话和它的记录各读一次（会话变化与运行变化指向同一个会话）。
    expect(
      reads.filter((read) => read === `GET /v1/sessions/${sessionId}`),
    ).toHaveLength(2);
    expect(
      reads.filter((read) => read.includes(`/sessions/${sessionId}/records`)),
    ).toHaveLength(2);
    // 一次跟进从触发到结束，除长轮询外共 12 个请求（合并前是 16 个）。
    expect(reads).toHaveLength(12);
  });
});

describe('Shell panels shared by several views', () => {
  const isTimers = (request: FakeRequest) =>
    request.method === 'GET' && request.path === '/v1/timers';

  it('does not read a panel again when another view starts watching it', async () => {
    const backend = new FakeBackend();
    backend.createTimer();
    const { shell } = start(backend);
    const stopFirst = shell.watchPanel('timers');
    await live(backend, shell);
    const reads = backend.requests.filter(isTimers).length;
    expect(reads).toBeGreaterThan(0);

    const stopSecond = shell.watchPanel('timers');
    await shell.settled();
    expect(backend.requests.filter(isTimers)).toHaveLength(reads);

    // 其中一个不看了，另一个还在看：数据照常跟着变化更新。
    stopFirst();
    backend.createTimer({ kind: 'followup' });
    await vi.waitFor(() => {
      expect(state().activity.timers.items).toHaveLength(2);
    });
    stopSecond();

    // 全都不看之后再看，是新的一次读取。
    const before = backend.requests.filter(isTimers).length;
    shell.watchPanel('timers');
    await shell.settled();
    expect(backend.requests.filter(isTimers).length).toBeGreaterThan(before);
  });

  it('reads again when the shared panel is in an error state', async () => {
    const backend = new FakeBackend();
    backend.createTimer();
    backend.failNext(isTimers, { status: 500, code: 'A0001' });
    const { shell } = start(backend);
    shell.watchPanel('timers');
    await vi.waitFor(() => {
      expect(state().activity.timers.status).toBe('error');
    });
    shell.watchPanel('timers');
    await vi.waitFor(() => {
      expect(state().activity.timers.status).toBe('ready');
    });
  });
});
