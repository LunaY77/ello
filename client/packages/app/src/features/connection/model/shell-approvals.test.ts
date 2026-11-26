import { afterEach, describe, expect, it, vi } from 'vitest';

import { Shell } from './shell';

import { ApiError, EMPTY_INTERVAL } from '@/lib/api';
import { findApproval, getShellState } from '@/store/shell';
import { FakeBackend } from '@/testing/fake-backend';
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

function ask(backend: FakeBackend, command = 'touch a.txt') {
  const session = backend.createSession({ title: '整理文件' });
  const approval = backend.approvals.add({
    sessionId: session.id,
    tool: 'bash',
    arguments: { command },
  });
  return { session, approval };
}

afterEach(() => {
  for (const shell of running) shell.stop();
  running = [];
  sleeps = [];
});

describe('Shell approvals', () => {
  it('reads pending and history separately', async () => {
    const backend = new FakeBackend();
    const first = ask(backend, 'touch one').approval;
    const second = ask(backend, 'touch two').approval;
    backend.approvals.answer(first.id, false);
    const { shell } = start(backend);
    shell.watchApprovals();
    await live(backend, shell);
    await vi.waitFor(() => {
      expect(state().approvals.history.status).toBe('ready');
    });
    expect(state().approvals.pending.items.map((item) => item.id)).toEqual([
      second.id,
    ]);
    expect(state().approvals.history.items.map((item) => item.id)).toEqual([
      first.id,
    ]);
    expect(findApproval(state().approvals, first.id)?.status).toBe('denied');
  });

  it('shows empty lists', async () => {
    const { shell, backend } = start();
    shell.watchApprovals();
    await live(backend, shell);
    await vi.waitFor(() => {
      expect(state().approvals.pending.status).toBe('ready');
    });
    expect(state().approvals.pending.items).toEqual([]);
    expect(state().approvals.history.items).toEqual([]);
  });

  it('shows the error and reads again after a failure', async () => {
    const backend = new FakeBackend();
    backend.failNext(
      (request) =>
        request.path === '/v1/approvals' && request.query.has('status'),
      { status: 500, code: 'A0001' },
    );
    const { shell, sleep } = start(backend);
    shell.watchApprovals();
    await vi.waitFor(() => {
      expect(state().approvals.pending.status).toBe('error');
    });
    expect(state().approvals.pending.error).toMatchObject({ code: 'A0001' });
    sleep.fire((ms) => ms === 1000);
    await vi.waitFor(() => {
      expect(state().approvals.pending.status).toBe('ready');
    });
  });

  it('follows approval changes and the health count without polling', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession({ title: '整理文件' });
    const { shell } = start(backend);
    shell.watchApprovals();
    await live(backend, shell);
    const approval = backend.approvals.add({
      sessionId: session.id,
      tool: 'bash',
      arguments: { command: 'touch a.txt' },
    });
    await vi.waitFor(() => {
      expect(state().approvals.pending.items.map((item) => item.id)).toEqual([
        approval.id,
      ]);
    });
    await vi.waitFor(() => {
      expect(state().connection.health?.counts.approvals_pending).toBe(1);
    });
    // 在 App 之外（飞书）回答：单子跟着变。
    backend.approvals.answer(approval.id, true, 'feishu');
    await vi.waitFor(() => {
      expect(state().approvals.pending.items).toEqual([]);
    });
    expect(state().approvals.history.items[0]).toMatchObject({
      status: 'allowed',
      decided_via: 'feishu',
    });
    await vi.waitFor(() => {
      expect(state().connection.health?.counts.approvals_pending).toBe(0);
    });
  });

  it('moves an answered approval to history', async () => {
    const backend = new FakeBackend();
    const { approval } = ask(backend);
    const { shell } = start(backend);
    shell.watchApprovals();
    await live(backend, shell);
    await vi.waitFor(() => {
      expect(state().approvals.pending.items).toHaveLength(1);
    });
    const answered = await shell.answerApproval(approval.id, 'allow');
    expect(answered.status).toBe('allowed');
    expect(state().approvals.pending.items).toEqual([]);
    expect(state().approvals.history.items[0]?.status).toBe('allowed');
  });

  it('rereads before surfacing a 409 for one answered elsewhere', async () => {
    const backend = new FakeBackend();
    const { approval } = ask(backend);
    const { shell } = start(backend);
    shell.watchApprovals();
    await live(backend, shell);
    await vi.waitFor(() => {
      expect(state().approvals.pending.items).toHaveLength(1);
    });
    // 外壳已经被别处回答，App 还不知道：把变化通知挡住。
    backend.approvals.answer(approval.id, false, 'feishu');
    const error = await shell
      .answerApproval(approval.id, 'allow')
      .catch((reason: unknown) => reason);
    expect(error).toBeInstanceOf(ApiError);
    expect(error).toMatchObject({ status: 409, code: 'B2013' });
    // 抛出时界面已经回到真实状态。
    expect(state().approvals.pending.items).toEqual([]);
    expect(state().approvals.history.items[0]).toMatchObject({
      status: 'denied',
      decided_via: 'feishu',
    });
  });

  it('pages through history, skipping pending rows', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    for (let index = 0; index < 60; index++) {
      const item = backend.approvals.add({
        sessionId: session.id,
        tool: 'bash',
        arguments: { command: `echo ${index}` },
        record: false,
      });
      backend.approvals.answer(item.id, false);
    }
    backend.approvals.add({
      sessionId: session.id,
      tool: 'bash',
      arguments: { command: 'echo waiting' },
      record: false,
    });
    const { shell } = start(backend);
    shell.watchApprovals();
    await live(backend, shell);
    await vi.waitFor(() => {
      expect(state().approvals.history.status).toBe('ready');
    });
    const first = state().approvals.history;
    expect(first.items.every((item) => item.status === 'denied')).toBe(true);
    expect(first.nextCursor).not.toBeNull();
    await shell.loadMoreApprovalHistory();
    expect(state().approvals.history.items.length).toBeGreaterThan(
      first.items.length,
    );
    expect(state().approvals.history.items.length).toBeLessThanOrEqual(60);
  });
});
