import { afterEach, describe, expect, it, vi } from 'vitest';

import { memoryChangesFromRecords } from './dream-records';
import { Shell } from './shell';

import { ApiError, EMPTY_INTERVAL } from '@/lib/api';
import { getShellState } from '@/store/shell';
import { FakeBackend } from '@/testing/fake-backend';
import { RecordBuilder } from '@/testing/record-builder';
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

afterEach(() => {
  for (const shell of running) shell.stop();
  running = [];
  sleeps = [];
});

const content = {
  description: '喜欢的提交前缀',
  type: 'feedback',
  body: '用中文',
};

describe('Shell memory list', () => {
  it('reads topics and problems, and follows memory changes', async () => {
    const backend = new FakeBackend();
    backend.memory.seed({ name: 'owner-role', type: 'user' });
    backend.memory.setProblems([
      { file: 'broken.md', message: 'missing required field', revision: 'r1' },
    ]);
    const { shell } = start(backend);
    shell.watchMemory();
    await live(backend, shell);
    expect(state().memory.list).toMatchObject({ status: 'ready' });
    expect(state().memory.list.topics.map((topic) => topic.name)).toEqual([
      'owner-role',
    ]);
    expect(state().memory.list.problems[0]?.file).toBe('broken.md');

    backend.memory.seed({ name: 'commit-prefix', type: 'feedback' });
    await vi.waitFor(() => {
      expect(state().memory.list.topics.map((topic) => topic.name)).toEqual([
        'owner-role',
        'commit-prefix',
      ]);
    });
  });

  it('shows an empty list', async () => {
    const { shell, backend } = start();
    shell.watchMemory();
    await live(backend, shell);
    expect(state().memory.list).toMatchObject({
      status: 'ready',
      topics: [],
      problems: [],
    });
  });

  it('keeps the error and reads again after a failure', async () => {
    const backend = new FakeBackend();
    backend.failNext((request) => request.path === '/v1/memory', {
      status: 500,
      code: 'A0001',
    });
    const { shell, sleep } = start(backend);
    shell.watchMemory();
    await vi.waitFor(() => {
      expect(state().memory.list.status).toBe('error');
    });
    expect(state().memory.list.error).toMatchObject({ code: 'A0001' });
    sleep.fire((ms) => ms === 1000);
    await vi.waitFor(() => {
      expect(state().memory.list.status).toBe('ready');
    });
  });

  it('does not retry when memory is switched off in the shell', async () => {
    const backend = new FakeBackend();
    backend.memory.enabled = false;
    const { shell, sleep } = start(backend);
    shell.watchMemory();
    await vi.waitFor(() => {
      expect(state().memory.list.status).toBe('error');
    });
    expect(state().memory.list.error).toMatchObject({ code: 'B2306' });
    expect(sleep.pending).not.toContain(1000);
  });
});

describe('Shell memory topic', () => {
  it('reads one topic and follows outside edits and deletes', async () => {
    const backend = new FakeBackend();
    backend.memory.seed({ name: 'owner-role', body: '第一版' });
    const { shell } = start(backend);
    shell.watchTopic('owner-role');
    await live(backend, shell);
    expect(state().memory.topics['owner-role']?.topic?.body).toBe('第一版');

    backend.memory.edit('owner-role', { body: '第二版' });
    await vi.waitFor(() => {
      expect(state().memory.topics['owner-role']?.topic?.body).toBe('第二版');
    });

    backend.memory.remove('owner-role');
    await vi.waitFor(() => {
      expect(state().memory.topics['owner-role']?.status).toBe('missing');
    });
  });

  it('marks a topic that does not exist as missing', async () => {
    const { shell, backend } = start();
    shell.watchTopic('nothing-here');
    await live(backend, shell);
    expect(state().memory.topics['nothing-here']).toMatchObject({
      status: 'missing',
      topic: null,
    });
  });

  it('creates, then updates with the revision, and puts the result in the list', async () => {
    const { shell, backend } = start();
    shell.watchMemory();
    shell.watchTopic('commit-prefix');
    await live(backend, shell);
    const created = await shell.saveMemory('commit-prefix', content, null);
    expect(backend.memory.topic('commit-prefix')?.body).toBe('用中文');
    expect(state().memory.topics['commit-prefix']?.topic?.revision).toBe(
      created.revision,
    );
    expect(state().memory.list.topics.map((topic) => topic.name)).toEqual([
      'commit-prefix',
    ]);
    const updated = await shell.saveMemory(
      'commit-prefix',
      { ...content, body: '用英文' },
      created.revision,
    );
    expect(updated.revision).not.toBe(created.revision);
    expect(backend.memory.topic('commit-prefix')?.body).toBe('用英文');
  });

  it('on a revision conflict rereads the latest version and rejects with B2302', async () => {
    const backend = new FakeBackend();
    const seeded = backend.memory.seed({ name: 'owner-role', body: '旧' });
    const { shell } = start(backend);
    shell.watchTopic('owner-role');
    await live(backend, shell);
    backend.memory.edit('owner-role', { body: 'Ello 刚改的' });
    // 模拟编辑期间还没收到变化通知：直接带旧版本保存。
    const error = await shell
      .saveMemory(
        'owner-role',
        { ...content, body: '主人写的' },
        seeded.revision,
      )
      .catch((reason: unknown) => reason);
    expect(error).toBeInstanceOf(ApiError);
    expect(error).toMatchObject({ status: 409, code: 'B2302' });
    // 外壳上的内容没被覆盖，store 里已经是最新版本。
    expect(backend.memory.topic('owner-role')?.body).toBe('Ello 刚改的');
    expect(state().memory.topics['owner-role']?.topic?.body).toBe(
      'Ello 刚改的',
    );
  });

  it('rejects invalid content with B2303 and a full memory with B2304', async () => {
    const backend = new FakeBackend();
    backend.memory.maxTopics = 1;
    backend.memory.seed({ name: 'first-one' });
    const { shell } = start(backend);
    await live(backend, shell);
    await expect(
      shell.saveMemory('bad-type', { ...content, type: 'nope' }, null),
    ).rejects.toMatchObject({ status: 400, code: 'B2303' });
    await expect(
      shell.saveMemory('second-one', content, null),
    ).rejects.toMatchObject({ status: 400, code: 'B2304' });
    await expect(
      shell.saveMemory('memory', content, null),
    ).rejects.toMatchObject({ status: 400, code: 'B2303' });
  });

  it('rejects creating a memory whose file name is already used by a broken file', async () => {
    const backend = new FakeBackend();
    backend.memory.setProblems([
      {
        file: 'broken-one.md',
        message: 'missing required field',
        revision: 'r',
      },
    ]);
    const { shell } = start(backend);
    await live(backend, shell);
    await expect(
      shell.saveMemory('broken-one', content, null),
    ).rejects.toMatchObject({ status: 409, code: 'B2302' });
    expect(backend.memory.topic('broken-one')).toBeUndefined();
  });

  it('deletes with the revision (204), and rejects a stale revision', async () => {
    const backend = new FakeBackend();
    const seeded = backend.memory.seed({ name: 'owner-role' });
    const { shell } = start(backend);
    shell.watchMemory();
    shell.watchTopic('owner-role');
    await live(backend, shell);
    backend.memory.edit('owner-role', { body: '别处改过' });
    await expect(
      shell.deleteMemory('owner-role', seeded.revision),
    ).rejects.toMatchObject({ status: 409, code: 'B2302' });
    const latest = backend.memory.topic('owner-role');
    expect(latest).toBeDefined();
    if (!latest) throw new Error('missing owner-role topic');
    await shell.deleteMemory('owner-role', latest.revision);
    expect(backend.memory.topic('owner-role')).toBeUndefined();
    expect(state().memory.topics['owner-role']?.status).toBe('missing');
    expect(state().memory.list.topics).toEqual([]);
  });

  it('reports a delete of something already gone as B2301', async () => {
    const backend = new FakeBackend();
    const seeded = backend.memory.seed({ name: 'owner-role' });
    const { shell } = start(backend);
    shell.watchMemory();
    await live(backend, shell);
    backend.memory.remove('owner-role');
    await expect(
      shell.deleteMemory('owner-role', seeded.revision),
    ).rejects.toMatchObject({ status: 404, code: 'B2301' });
    await vi.waitFor(() => {
      expect(state().memory.list.topics).toEqual([]);
    });
  });
});

describe('Shell instructions', () => {
  it('reads both files, saves one with its revision, and follows outside edits', async () => {
    const backend = new FakeBackend();
    backend.memory.setInstruction('agents_md', '# 规则');
    const { shell } = start(backend);
    shell.watchInstructions();
    await live(backend, shell);
    expect(state().memory.instructions.files?.agents_md.text).toBe('# 规则');
    expect(state().memory.instructions.files?.ello_md).toEqual({
      text: '',
      revision: null,
    });

    const saved = await shell.saveInstruction('ello_md', '回答末尾加 ✅', null);
    expect(saved.revision).not.toBeNull();
    expect(state().memory.instructions.files?.ello_md.text).toBe(
      '回答末尾加 ✅',
    );

    backend.memory.setInstruction('ello_md', '别处改的');
    await vi.waitFor(() => {
      expect(state().memory.instructions.files?.ello_md.text).toBe('别处改的');
    });
  });

  it('rejects a stale revision with B2302 and rereads', async () => {
    const backend = new FakeBackend();
    const { shell } = start(backend);
    shell.watchInstructions();
    await live(backend, shell);
    backend.memory.setInstruction('ello_md', '别处先写的');
    await expect(
      shell.saveInstruction('ello_md', '我写的', null),
    ).rejects.toMatchObject({ status: 409, code: 'B2302' });
    expect(backend.memory.instruction('ello_md').text).toBe('别处先写的');
    expect(state().memory.instructions.files?.ello_md.text).toBe('别处先写的');
  });
});

/** 一个 dream 会话：开始运行，写下若干记忆调用，结束。 */
function dreamSession(
  backend: FakeBackend,
  timerId: number,
  calls: { name: string; args: unknown; output: string; outcome?: 'failed' }[],
) {
  const session = backend.createSession({
    timer_id: timerId,
    timer_name: 'dream',
    title: '整理记忆',
  });
  backend.startRun(session.id);
  calls.forEach((call, index) => {
    backend.toolCall(
      session.id,
      {
        call_id: `c${session.id.slice(-4)}${index}`,
        name: call.name,
        arguments: JSON.stringify(call.args),
      },
      call.output,
      { outcome: call.outcome ?? 'success' },
    );
  });
  backend.endRun(session.id);
  return session;
}

describe('Shell dream runs', () => {
  it('lists recent dream sessions with what each wrote and deleted', async () => {
    const backend = new FakeBackend();
    const timer = backend.createTimer({
      created_by: 'system',
      name: 'dream',
      cron: '0 4 * * *',
    });
    dreamSession(backend, timer.id, [
      { name: 'memory_read', args: { name: 'a-one' }, output: '...' },
      {
        name: 'memory_write',
        args: { name: 'a-one', description: 'd', type: 'user', body: 'b' },
        output: 'Updated memory a-one (rev x).',
      },
      {
        name: 'memory_delete',
        args: { name: 'dup-one', expected_revision: 'r' },
        output: 'Deleted memory dup-one.',
      },
      {
        name: 'memory_write',
        args: { name: 'rejected-one' },
        output: 'failed',
        outcome: 'failed',
      },
    ]);
    const { shell } = start(backend);
    shell.watchDream(timer.id);
    await live(backend, shell);
    await vi.waitFor(() => {
      expect(state().memory.dream.runs).toHaveLength(1);
    });
    await vi.waitFor(() => {
      expect(state().memory.dream.runs[0]?.detail).toBe('ready');
    });
    expect(state().memory.dream.runs[0]).toMatchObject({
      writes: [{ name: 'a-one', operation: 'updated' }],
      deletes: ['dup-one'],
      running: false,
    });
  });

  it('shows a new dream session when the timer fires, without polling', async () => {
    const backend = new FakeBackend();
    const timer = backend.createTimer({ created_by: 'system', name: 'dream' });
    const { shell } = start(backend);
    shell.watchDream(timer.id);
    await live(backend, shell);
    expect(state().memory.dream).toMatchObject({ status: 'ready', runs: [] });
    dreamSession(backend, timer.id, [
      {
        name: 'memory_write',
        args: { name: 'new-one' },
        output: 'Created memory new-one (rev y).',
      },
    ]);
    await vi.waitFor(() => {
      expect(state().memory.dream.runs[0]?.writes).toEqual([
        { name: 'new-one', operation: 'created' },
      ]);
    });
  });

  it('reads a finished session’s records only once', async () => {
    const backend = new FakeBackend();
    const timer = backend.createTimer({ created_by: 'system', name: 'dream' });
    const session = dreamSession(backend, timer.id, []);
    const { shell } = start(backend);
    shell.watchDream(timer.id);
    await live(backend, shell);
    await vi.waitFor(() => {
      expect(state().memory.dream.runs[0]?.detail).toBe('ready');
    });
    const reads = () =>
      backend.requests.filter(
        (request) => request.path === `/v1/sessions/${session.id}/records`,
      ).length;
    const before = reads();
    backend.createSession();
    await shell.settled();
    shell.reloadDream();
    await shell.settled();
    expect(reads()).toBe(before);
  });

  it('keeps a failed list read as an error', async () => {
    const backend = new FakeBackend();
    const timer = backend.createTimer({ created_by: 'system', name: 'dream' });
    backend.failNext(
      (request) =>
        request.path === '/v1/sessions' && request.query.has('timer'),
      { status: 500, code: 'A0001' },
    );
    const { shell } = start(backend);
    shell.watchDream(timer.id);
    await vi.waitFor(() => {
      expect(state().memory.dream.status).toBe('error');
    });
  });
});

describe('memoryChangesFromRecords', () => {
  const calls = (build: (builder: RecordBuilder) => RecordBuilder) =>
    memoryChangesFromRecords(build(new RecordBuilder('s-dream')).build());

  it('ignores calls without a result and calls of other tools', () => {
    const result = calls((builder) =>
      builder
        .call('w1', 'memory_write', { name: 'unfinished-one' })
        .call('r1', 'memory_read', { name: 'read-only' })
        .result('r1', 'text'),
    );
    expect(result).toEqual({ writes: [], deletes: [] });
  });

  it('a write then a delete counts only as a delete, and the reverse only as a write', () => {
    const result = calls((builder) =>
      builder
        .call('w1', 'memory_write', { name: 'gone-one' })
        .result('w1', 'Created memory gone-one (rev a).')
        .call('d1', 'memory_delete', { name: 'gone-one' })
        .result('d1', 'Deleted memory gone-one.')
        .call('d2', 'memory_delete', { name: 'back-one' })
        .result('d2', 'Deleted memory back-one.')
        .call('w2', 'memory_write', { name: 'back-one' })
        .result('w2', 'Created memory back-one (rev b).'),
    );
    expect(result).toEqual({
      writes: [{ name: 'back-one', operation: 'created' }],
      deletes: ['gone-one'],
    });
  });

  it('reads the operation from the structured result first', () => {
    const result = calls((builder) =>
      builder
        .call('w1', 'memory_write', { name: 'some-one' })
        .result('w1', 'ok', { operation: 'updated' }),
    );
    expect(result.writes).toEqual([{ name: 'some-one', operation: 'updated' }]);
  });
});
