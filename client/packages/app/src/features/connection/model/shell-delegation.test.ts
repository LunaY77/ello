import { afterEach, describe, expect, it, vi } from 'vitest';

import { Shell } from './shell';

import { EMPTY_INTERVAL } from '@/lib/api';
import { getShellState } from '@/store/shell';
import { CLAUDE_CODE_SAMPLE } from '@/testing/claude-code-sample';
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
        (backend.seq === 0 && sleeps.at(-1)!.pending.includes(EMPTY_INTERVAL)),
    ).toBe(true);
  });
  await shell.settled();
}

function claudeChild(backend: FakeBackend) {
  const parent = backend.createSession({ title: '父会话' });
  backend.startRun(parent.id);
  const child = backend.delegate(parent.id, {
    agent: 'claude-coder',
    task: '读 source.txt',
  });
  backend.endRun(parent.id);
  return { parent: parent.id, child };
}

const seqs = (id: string) => state().raw[id]?.lines.map((line) => line.seq);

afterEach(() => {
  for (const shell of running) shell.stop();
  running = [];
  sleeps = [];
});

describe('Shell raw records', () => {
  it('reads from the start, then follows new lines by seq without duplicates or gaps', async () => {
    const backend = new FakeBackend();
    const { child } = claudeChild(backend);
    backend.appendRaw(child, CLAUDE_CODE_SAMPLE[0]!);
    backend.appendRaw(child, CLAUDE_CODE_SAMPLE[1]!);
    const { shell } = start(backend);
    shell.watchRaw(child);
    await live(backend, shell);
    expect(state().raw[child]).toMatchObject({ status: 'ready', lastSeq: 1 });
    expect(seqs(child)).toEqual([0, 1]);

    for (const line of CLAUDE_CODE_SAMPLE.slice(2))
      backend.appendRaw(child, line);
    await vi.waitFor(() =>
      expect(seqs(child)).toEqual([...CLAUDE_CODE_SAMPLE.keys()]),
    );
    const reads = backend.requests.filter((request) =>
      request.path.endsWith('/raw'),
    );
    // 续取从读到的最后一行之后开始。
    expect(reads.at(-1)?.query.get('after')).not.toBe('-1');
  });

  it('pages through a long run in one read', async () => {
    const backend = new FakeBackend();
    const { child } = claudeChild(backend);
    for (let index = 0; index < 450; index++)
      backend.appendRaw(child, { type: 'stream_event', index });
    const { shell } = start(backend);
    shell.watchRaw(child);
    await live(backend, shell);
    expect(seqs(child)).toHaveLength(450);
    expect(new Set(seqs(child)).size).toBe(450);
    expect(state().raw[child]?.lastSeq).toBe(449);
  });

  it('shows "missing" before the harness wrote anything, then picks up the first line', async () => {
    const backend = new FakeBackend();
    const { child } = claudeChild(backend);
    const { shell } = start(backend);
    shell.watchRaw(child);
    await live(backend, shell);
    expect(state().raw[child]?.status).toBe('missing');
    backend.appendRaw(child, CLAUDE_CODE_SAMPLE[0]!);
    await vi.waitFor(() => expect(seqs(child)).toEqual([0]));
    expect(state().raw[child]?.status).toBe('ready');
  });

  it('keeps what it read on an error and retries from the same seq', async () => {
    const backend = new FakeBackend();
    const { child } = claudeChild(backend);
    backend.appendRaw(child, CLAUDE_CODE_SAMPLE[0]!);
    const { shell, sleep } = start(backend);
    shell.watchRaw(child);
    await live(backend, shell);
    backend.failNext((request) => request.path.endsWith('/raw'), {
      status: 500,
      code: 'A0001',
    });
    backend.appendRaw(child, CLAUDE_CODE_SAMPLE[1]!);
    await vi.waitFor(() => expect(state().raw[child]?.status).toBe('error'));
    expect(seqs(child)).toEqual([0]);
    sleep.fire((ms) => ms === 1000);
    await vi.waitFor(() => expect(seqs(child)).toEqual([0, 1]));
    expect(state().raw[child]?.status).toBe('ready');
  });

  it('stops when the shell says there is more but last_seq does not move', async () => {
    const backend = new FakeBackend();
    const { child } = claudeChild(backend);
    backend.appendRaw(child, CLAUDE_CODE_SAMPLE[0]!);
    const test = createTestShell(backend);
    let reads = 0;
    const fetch: typeof backend.fetch = async (input, init) => {
      const response = await backend.fetch(input, init);
      if (!new URL(String(input)).pathname.endsWith('/raw')) return response;
      reads++;
      const body = (await response.json()) as Record<string, unknown>;
      return new Response(
        JSON.stringify({
          ...body,
          lines: [],
          last_seq: 0,
          has_more_after: true,
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    };
    const shell = new Shell(
      { baseUrl: TEST_BASE_URL, token: backend.token },
      { ...test.shellOptions, fetch },
    );
    running.push(shell);
    sleeps.push(test.sleep);
    shell.start();
    shell.watchRaw(child);
    await vi.waitFor(() => expect(state().raw[child]?.status).toBe('error'));
    expect(reads).toBe(2);
  });

  it('forgets the lines when nobody watches any more', async () => {
    const backend = new FakeBackend();
    const { child } = claudeChild(backend);
    backend.appendRaw(child, CLAUDE_CODE_SAMPLE[0]!);
    const { shell } = start(backend);
    const stop = shell.watchRaw(child);
    await live(backend, shell);
    expect(seqs(child)).toEqual([0]);
    stop();
    expect(state().raw[child]).toBeUndefined();
  });
});

describe('Shell cancelSession', () => {
  it('cancels a running child; the parent gets the receipt', async () => {
    const backend = new FakeBackend();
    const parent = backend.createSession();
    backend.startRun(parent.id);
    const child = backend.delegate(parent.id, {
      agent: 'coder',
      task: 'sleep 60',
    });
    backend.endRun(parent.id);
    const { shell } = start(backend);
    shell.openSession(child);
    shell.openSession(parent.id);
    await live(backend, shell);
    expect(state().sessions[child]?.running_run_id).not.toBeNull();

    await expect(shell.cancelSession(child)).resolves.toBe(true);
    await vi.waitFor(() =>
      expect(state().sessions[child]?.last_run_status).toBe('cancelled'),
    );
    await vi.waitFor(() => {
      const last = state().transcripts[parent.id]?.records.at(-1);
      expect(
        last?.kind === 'item' && last.data.meta.event?.payload.status,
      ).toBe('cancelled');
    });
    // 已经停了：外壳回 `cancelled: false`。
    await expect(shell.cancelSession(child)).resolves.toBe(false);
  });

  it('surfaces errors', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const { shell } = start(backend);
    await live(backend, shell);
    backend.failNext((request) => request.path.endsWith('/cancel'), {
      status: 500,
      code: 'A0001',
    });
    await expect(shell.cancelSession(session.id)).rejects.toMatchObject({
      code: 'A0001',
    });
  });
});

describe('Shell agents', () => {
  it('reads the agents once when something needs them', async () => {
    const backend = new FakeBackend();
    const { shell } = start(backend);
    await live(backend, shell);
    expect(state().agents.status).toBe('idle');
    const stop = shell.watchAgents();
    await vi.waitFor(() => expect(state().agents.status).toBe('ready'));
    expect(state().agents.byName.coder?.harness).toBe('native');
    expect(state().agents.byName['claude-coder']?.harness).toBe('claude-code');
    shell.watchAgents();
    await shell.settled();
    expect(
      backend.requests.filter((request) => request.path === '/v1/agents'),
    ).toHaveLength(1);
    stop();
  });

  it('retries after a failure', async () => {
    const backend = new FakeBackend();
    backend.failNext((request) => request.path === '/v1/agents', 'network');
    const { shell, sleep } = start(backend);
    shell.watchAgents();
    await vi.waitFor(() => expect(state().agents.status).toBe('error'));
    sleep.fire((ms) => ms === 1000);
    await vi.waitFor(() => expect(state().agents.status).toBe('ready'));
  });

  it('shows an empty catalog', async () => {
    const backend = new FakeBackend();
    backend.agents = [];
    const { shell } = start(backend);
    shell.watchAgents();
    await vi.waitFor(() => expect(state().agents.status).toBe('ready'));
    expect(state().agents.byName).toEqual({});
  });
});

describe('Shell child lists', () => {
  it('lists the children of a parent and follows their changes', async () => {
    const backend = new FakeBackend();
    const parent = backend.createSession();
    backend.startRun(parent.id);
    const child = backend.delegate(parent.id, {
      agent: 'coder',
      task: '写 note.txt',
    });
    const { shell } = start(backend);
    shell.watchList({ parent: 'root' });
    shell.watchList({ parent: parent.id });
    await live(backend, shell);
    expect(state().lists['parent=root']?.ids).toEqual([parent.id]);
    expect(state().lists[`parent=${parent.id}`]?.ids).toEqual([child]);
    backend.endRun(parent.id);
    backend.finishDelegation(child, 'completed', 'hello');
    await vi.waitFor(() =>
      expect(state().sessions[child]?.last_run_status).toBe('completed'),
    );
    expect(state().lists['parent=root']?.ids).toEqual([parent.id]);
  });
});
