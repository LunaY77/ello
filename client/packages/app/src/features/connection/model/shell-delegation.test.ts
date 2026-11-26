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
        (backend.seq === 0 &&
          sleeps.at(-1)?.pending.includes(EMPTY_INTERVAL) === true),
    ).toBe(true);
  });
  await shell.settled();
}

function sampleAt(index: number) {
  const line = CLAUDE_CODE_SAMPLE[index];
  if (!line) throw new Error(`missing CLAUDE_CODE_SAMPLE[${index}]`);
  return line;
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
    backend.appendRaw(child, sampleAt(0));
    backend.appendRaw(child, sampleAt(1));
    const { shell } = start(backend);
    shell.watchRaw(child);
    await live(backend, shell);
    expect(state().raw[child]).toMatchObject({ status: 'ready', lastSeq: 1 });
    expect(seqs(child)).toEqual([0, 1]);

    for (const line of CLAUDE_CODE_SAMPLE.slice(2))
      backend.appendRaw(child, line);
    await vi.waitFor(() => {
      expect(seqs(child)).toEqual([...CLAUDE_CODE_SAMPLE.keys()]);
    });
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
    backend.appendRaw(child, sampleAt(0));
    await vi.waitFor(() => {
      expect(seqs(child)).toEqual([0]);
    });
    expect(state().raw[child]?.status).toBe('ready');
  });

  it('keeps what it read on an error and retries from the same seq', async () => {
    const backend = new FakeBackend();
    const { child } = claudeChild(backend);
    backend.appendRaw(child, sampleAt(0));
    const { shell, sleep } = start(backend);
    shell.watchRaw(child);
    await live(backend, shell);
    backend.failNext((request) => request.path.endsWith('/raw'), {
      status: 500,
      code: 'A0001',
    });
    backend.appendRaw(child, sampleAt(1));
    await vi.waitFor(() => {
      expect(state().raw[child]?.status).toBe('error');
    });
    expect(seqs(child)).toEqual([0]);
    sleep.fire((ms) => ms === 1000);
    await vi.waitFor(() => {
      expect(seqs(child)).toEqual([0, 1]);
    });
    expect(state().raw[child]?.status).toBe('ready');
  });

  it('stops when the shell says there is more but last_seq does not move', async () => {
    const backend = new FakeBackend();
    const { child } = claudeChild(backend);
    backend.appendRaw(child, sampleAt(0));
    const test = createTestShell(backend);
    let reads = 0;
    const fetch: typeof backend.fetch = async (input, init) => {
      const response = await backend.fetch(input, init);
      const url =
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.href
            : input.url;
      if (!new URL(url).pathname.endsWith('/raw')) return response;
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
    await vi.waitFor(() => {
      expect(state().raw[child]?.status).toBe('error');
    });
    expect(reads).toBe(2);
  });

  it('forgets the lines when nobody watches any more', async () => {
    const backend = new FakeBackend();
    const { child } = claudeChild(backend);
    backend.appendRaw(child, sampleAt(0));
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
    await vi.waitFor(() => {
      expect(state().sessions[child]?.last_run_status).toBe('cancelled');
    });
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

describe('Shell receipts of children that never ran', () => {
  function queuedChild(backend: FakeBackend, filler = 0) {
    const parent = backend.createSession();
    backend.startRun(parent.id);
    const child = backend.delegate(parent.id, {
      agent: 'coder',
      task: '排着',
      queuedBehind: 1,
    });
    for (let index = 0; index < filler; index++)
      backend.appendItem(parent.id, {
        type: 'message',
        role: 'assistant',
        content: [{ type: 'output_text', text: `${index}` }],
      });
    return { parent: parent.id, child };
  }

  const recordReads = (backend: FakeBackend, parent: string) =>
    backend.requests.filter(
      (request) => request.path === `/v1/sessions/${parent}/records`,
    );

  it('updates a withdrawn queued child directly via session change without reading parent records again', async () => {
    const backend = new FakeBackend();
    const { parent, child } = queuedChild(backend);
    const { shell } = start(backend);
    shell.loadSessions([child]);
    await live(backend, shell);
    shell.watchReceipt(child);
    await shell.settled();
    expect(state().sessions[child]?.last_run_status).toBeNull();
    const readsBefore = recordReads(backend, parent).length;

    backend.cancelDelegation(parent, child);
    await vi.waitFor(() => {
      expect(state().sessions[child]?.last_run_status).toBe('cancelled');
    });
    await shell.settled();
    const readsAfter = recordReads(backend, parent).length;
    backend.appendItem(parent, {
      type: 'message',
      role: 'assistant',
      content: [{ type: 'output_text', text: '好' }],
    });
    await shell.settled();
    expect(recordReads(backend, parent)).toHaveLength(readsAfter);
    expect(readsAfter).toBeGreaterThanOrEqual(readsBefore);
  });

  it('does not read parent records at all when an unrun child already has last_run_status cancelled', async () => {
    const backend = new FakeBackend();
    const { parent, child } = queuedChild(backend);
    backend.cancelDelegation(parent, child);
    const { shell } = start(backend);
    shell.loadSessions([child]);
    await live(backend, shell);
    shell.watchReceipt(child);
    await shell.settled();
    expect(state().sessions[child]?.last_run_status).toBe('cancelled');
    expect(recordReads(backend, parent)).toHaveLength(0);
  });

  it('falls back to the parent receipt for an unrun child whose session still has null last_run_status', async () => {
    const backend = new FakeBackend();
    const { parent, child } = queuedChild(backend);
    const { shell } = start(backend);
    shell.loadSessions([child]);
    await live(backend, shell);
    shell.watchReceipt(child);
    await shell.settled();
    expect(state().receipts[child]).toBeUndefined();

    // 模拟未设置 last_run_status 的历史记录：仅父会话有已取消回执。
    backend.appendItem(
      parent,
      {
        type: 'message',
        role: 'user',
        content: [
          {
            type: 'input_text',
            text: `<event kind="delegation.done" time="2026-11-23 16:00 +08:00 Mon" reply="not_expected">\n[delegation call_q coder cancelled]\n</event>`,
          },
        ],
      },
      {
        input_id: 'event:9999',
        event: {
          id: 9999,
          kind: 'delegation.done',
          source: 'delegation',
          external_id: `done:${child}:call_q`,
          payload: {
            child_session_id: child,
            call_id: 'call_q',
            agent: 'coder',
            status: 'cancelled',
            final_text: null,
            error: null,
          },
        },
      },
    );
    await vi.waitFor(() => {
      expect(state().receipts[child]).toBe('cancelled');
    });
    const reads = recordReads(backend, parent).length;
    backend.appendItem(parent, {
      type: 'message',
      role: 'assistant',
      content: [{ type: 'output_text', text: '好' }],
    });
    await shell.settled();
    expect(recordReads(backend, parent)).toHaveLength(reads);
  });

  it('pages back past filler, and stops at the delegate call when there is no receipt', async () => {
    const backend = new FakeBackend();
    const { parent, child } = queuedChild(backend, 450);
    const { shell } = start(backend);
    shell.loadSessions([child]);
    await live(backend, shell);
    shell.watchReceipt(child);
    await shell.settled();
    // 450 条之前就是交出去的调用：读三页（200 + 200 + 剩下的）就到头，不再往前。
    expect(recordReads(backend, parent)).toHaveLength(3);
    expect(state().receipts[child]).toBeUndefined();
  });

  it('does not look for a receipt once the child has run', async () => {
    const backend = new FakeBackend();
    const { parent, child } = queuedChild(backend);
    backend.startQueued(child);
    const { shell } = start(backend);
    shell.loadSessions([child]);
    await live(backend, shell);
    shell.watchReceipt(child);
    await shell.settled();
    expect(recordReads(backend, parent)).toHaveLength(0);
  });
});

describe('Shell agents', () => {
  it('reads the agents once when something needs them', async () => {
    const backend = new FakeBackend();
    const { shell } = start(backend);
    await live(backend, shell);
    expect(state().agents.status).toBe('idle');
    const stop = shell.watchAgents();
    await vi.waitFor(() => {
      expect(state().agents.status).toBe('ready');
    });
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
    await vi.waitFor(() => {
      expect(state().agents.status).toBe('error');
    });
    sleep.fire((ms) => ms === 1000);
    await vi.waitFor(() => {
      expect(state().agents.status).toBe('ready');
    });
  });

  it('shows an empty catalog', async () => {
    const backend = new FakeBackend();
    backend.agents = [];
    const { shell } = start(backend);
    shell.watchAgents();
    await vi.waitFor(() => {
      expect(state().agents.status).toBe('ready');
    });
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
    await vi.waitFor(() => {
      expect(state().sessions[child]?.last_run_status).toBe('completed');
    });
    expect(state().lists['parent=root']?.ids).toEqual([parent.id]);
  });
});
