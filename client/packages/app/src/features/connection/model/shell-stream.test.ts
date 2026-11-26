import { afterEach, describe, expect, it, vi } from 'vitest';

import { Shell, STREAM_IDLE } from './shell';

import { EMPTY_INTERVAL } from '@/lib/api';
import { getShellState } from '@/store/shell';
import { FakeBackend, type FakeRequest } from '@/testing/fake-backend';
import type { ManualSleep } from '@/testing/manual-time';
import { createTestShell, TEST_BASE_URL } from '@/testing/RenderWithProviders';

const isStream = (request: FakeRequest) => request.path.endsWith('/stream');
const isRecords = (request: FakeRequest) => request.path.endsWith('/records');

let running: Shell[] = [];

function start(backend: FakeBackend) {
  const test = createTestShell(backend);
  const shell = new Shell(
    { baseUrl: TEST_BASE_URL, token: backend.token },
    test.shellOptions,
  );
  running.push(shell);
  shell.start();
  return { ...test, shell };
}

/** 连通、读完、长轮询挂着、打开的会话连上了逐字流。 */
async function live(
  backend: FakeBackend,
  shell: Shell,
  sleep: ManualSleep,
  ...sessions: string[]
) {
  await vi.waitFor(() => {
    expect(getShellState().connection.phase).toBe('live');
    expect(
      backend.pollsWaiting === 1 ||
        (backend.seq === 0 && sleep.pending.includes(EMPTY_INTERVAL)),
    ).toBe(true);
    for (const id of sessions) expect(backend.streamConnections(id)).toBe(1);
  });
  await shell.settled();
}

const drafts = (id: string) => getShellState().drafts[id] ?? [];
const texts = (id: string) =>
  drafts(id).map((draft) =>
    draft.items.map((item) => `${item.kind}:${item.text}`).join('|'),
  );

function answer(backend: FakeBackend, id: string, text: string) {
  backend.appendItem(id, {
    type: 'message',
    role: 'assistant',
    content: [{ type: 'output_text', text }],
  });
}

afterEach(() => {
  for (const shell of running) shell.stop();
  running = [];
});

describe('Shell stream', () => {
  it('builds drafts from full, delta, discard and end', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    backend.startRun(session.id);
    backend.streamDelta(session.id, 'reasoning', '先想');
    const { shell, sleep } = start(backend);
    shell.openSession(session.id);
    await live(backend, shell, sleep, session.id);
    // 连上时已有草稿：full 给出全文。
    await vi.waitFor(() => {
      expect(texts(session.id)).toEqual(['reasoning:先想']);
    });

    backend.streamDelta(session.id, 'reasoning', '一想');
    backend.streamDelta(session.id, 'text', '你');
    backend.streamDelta(session.id, 'text', '好');
    backend.streamDelta(session.id, 'text', '另一段', 1);
    await vi.waitFor(() => {
      expect(texts(session.id)).toEqual([
        'reasoning:先想一想|text:你好|text:另一段',
      ]);
    });

    // 模型请求重试：草稿清空，重新开始。
    backend.streamDiscard(session.id);
    await vi.waitFor(() => {
      expect(drafts(session.id)).toEqual([]);
    });
    backend.streamDelta(session.id, 'text', '重来');
    await vi.waitFor(() => {
      expect(texts(session.id)).toEqual(['text:重来']);
    });
    expect(drafts(session.id)[0]?.ended).toBe(false);
  });

  it('re-reads the records on end and then removes the draft', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    backend.startRun(session.id);
    const { shell, sleep } = start(backend);
    shell.openSession(session.id);
    await live(backend, shell, sleep, session.id);

    // 记录的读取挂住，好看清 end 之后、记录回来之前的状态。
    const gate = backend.hold(isRecords);
    backend.streamDelta(session.id, 'text', '整理好了');
    await vi.waitFor(() => {
      expect(texts(session.id)).toEqual(['text:整理好了']);
    });
    const reads = backend.requests.filter(isRecords).length;
    answer(backend, session.id, '整理好了。');
    backend.streamEnd(session.id);
    await vi.waitFor(() => {
      expect(drafts(session.id)[0]?.ended).toBe(true);
    });
    await vi.waitFor(() => {
      expect(backend.requests.filter(isRecords).length).toBeGreaterThan(reads);
    });
    expect(
      backend.requests.filter(isRecords).at(-1)?.query.get('after'),
    ).not.toBeNull();
    expect(drafts(session.id)).toHaveLength(1);
    gate.release();
    await vi.waitFor(() => {
      expect(drafts(session.id)).toEqual([]);
    });
    await shell.settled();
    const last = getShellState().transcripts[session.id]?.records.at(-1);
    expect(last?.kind === 'item' && last.data.item.type).toBe('message');
  });

  it('keeps the draft when the records arrive before end, and starts a new draft after end', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const runId = backend.startRun(session.id);
    const { shell, sleep } = start(backend);
    shell.openSession(session.id);
    await live(backend, shell, sleep, session.id);

    backend.streamDelta(session.id, 'text', '第一次');
    await vi.waitFor(() => {
      expect(texts(session.id)).toEqual(['text:第一次']);
    });
    // 记录先到（changes 通知），end 还没来：草稿留着，界面那一侧负责不重复显示。
    answer(backend, session.id, '第一次请求的回答');
    await vi.waitFor(() => {
      expect(
        getShellState().transcripts[session.id]?.records.at(-1)?.kind,
      ).toBe('item');
    });
    await shell.settled();
    expect(texts(session.id)).toEqual(['text:第一次']);

    backend.streamEnd(session.id);
    // 同一个 run_id 的下一次模型请求：新草稿，不接在旧的后面。
    backend.streamDelta(session.id, 'text', '第二次');
    await vi.waitFor(() => {
      expect(texts(session.id)).toEqual(['text:第二次']);
    });
    const [draft] = drafts(session.id);
    expect(draft).toMatchObject({ runId, ended: false });
  });

  it('disconnects the old stream when switching sessions or stopping', async () => {
    const backend = new FakeBackend();
    const first = backend.createSession();
    const second = backend.createSession();
    backend.startRun(first.id);
    const { shell, sleep } = start(backend);
    const close = shell.openSession(first.id);
    await live(backend, shell, sleep, first.id);
    backend.streamDelta(first.id, 'text', '一半');
    await vi.waitFor(() => {
      expect(texts(first.id)).toEqual(['text:一半']);
    });

    close();
    shell.openSession(second.id);
    await vi.waitFor(() => {
      expect(backend.streamConnections(first.id)).toBe(0);
      expect(backend.streamConnections(second.id)).toBe(1);
    });
    expect(drafts(first.id)).toEqual([]);
    // 断开的流不再重连。
    expect(sleep.fire((ms) => ms === 1000)).toBe(0);
    await shell.settled();
    expect(backend.streamConnections(first.id)).toBe(0);

    shell.stop();
    await vi.waitFor(() => {
      expect(backend.streamConnections(second.id)).toBe(0);
    });
  });

  it('reconnects with backoff after the stream drops and recovers from full', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    backend.startRun(session.id);
    const { shell, sleep } = start(backend);
    shell.openSession(session.id);
    await live(backend, shell, sleep, session.id);
    backend.streamDelta(session.id, 'text', '前半');
    await vi.waitFor(() => {
      expect(texts(session.id)).toEqual(['text:前半']);
    });

    backend.failNext(isStream, 'network');
    backend.dropStreams(session.id);
    // 断开：旧草稿清掉，1 秒后重连；重连失败，2 秒后再连。
    await vi.waitFor(() => {
      expect(sleep.pending).toContain(1000);
    });
    expect(drafts(session.id)).toEqual([]);
    backend.streamDelta(session.id, 'text', '后半');
    sleep.fire((ms) => ms === 1000);
    await vi.waitFor(() => {
      expect(sleep.pending).toContain(2000);
    });
    sleep.fire((ms) => ms === 2000);
    await vi.waitFor(() => {
      expect(backend.streamConnections(session.id)).toBe(1);
    });
    await vi.waitFor(() => {
      expect(texts(session.id)).toEqual(['text:前半后半']);
    });
    expect(backend.requests.filter(isStream)).toHaveLength(3);

    // 连上之后退避复位：再断一次，又从 1 秒开始。
    backend.dropStreams(session.id);
    await vi.waitFor(() => {
      expect(sleep.pending).toContain(1000);
    });
  });

  it('treats a stream with no data for too long as dropped', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const { shell, sleep } = start(backend);
    shell.openSession(session.id);
    await live(backend, shell, sleep, session.id);
    // 心跳会重置计时：到期的是新的那一个。
    backend.heartbeat();
    await vi.waitFor(() => {
      expect(sleep.pending.filter((ms) => ms === STREAM_IDLE)).toHaveLength(1);
    });
    expect(sleep.fire((ms) => ms === STREAM_IDLE)).toBe(1);
    await vi.waitFor(() => {
      expect(backend.streamConnections(session.id)).toBe(0);
    });
    await vi.waitFor(() => {
      expect(sleep.pending).toContain(1000);
    });
    sleep.fire((ms) => ms === 1000);
    await vi.waitFor(() => {
      expect(backend.streamConnections(session.id)).toBe(1);
    });
  });

  it('stops everything on 401 and does not reconnect', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const { shell, sleep } = start(backend);
    shell.openSession(session.id);
    await live(backend, shell, sleep, session.id);
    backend.failNext(isStream, { status: 401, code: 'A0009' });
    backend.dropStreams(session.id);
    await vi.waitFor(() => {
      expect(sleep.pending).toContain(1000);
    });
    sleep.fire((ms) => ms === 1000);
    await vi.waitFor(() => {
      expect(getShellState().connection).toMatchObject({
        phase: 'unauthorized',
        error: { code: 'A0009' },
      });
    });
    const streams = backend.requests.filter(isStream).length;
    sleep.fire();
    await shell.settled();
    expect(backend.requests.filter(isStream)).toHaveLength(streams);
    expect(backend.streamConnections(session.id)).toBe(0);
    expect(backend.pollsWaiting).toBe(0);
  });

  it('gives up on a session that no longer exists', async () => {
    const backend = new FakeBackend();
    const { shell, sleep } = start(backend);
    shell.openSession('missing');
    await live(backend, shell, sleep);
    await vi.waitFor(() => {
      expect(backend.requests.filter(isStream)).toHaveLength(1);
    });
    await shell.settled();
    expect(sleep.pending.filter((ms) => ms === 1000)).toEqual([]);
    expect(getShellState().transcripts.missing?.status).toBe('missing');
  });

  it('reconnects right away when everything is reloaded', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const { shell, sleep } = start(backend);
    shell.openSession(session.id);
    await live(backend, shell, sleep, session.id);
    backend.failNext(isStream, 'network');
    backend.failNext(isStream, 'network');
    backend.dropStreams(session.id);
    await vi.waitFor(() => {
      expect(sleep.pending).toContain(1000);
    });
    sleep.fire((ms) => ms === 1000);
    await vi.waitFor(() => {
      expect(sleep.pending).toContain(2000);
    });
    sleep.fire((ms) => ms === 2000);
    await vi.waitFor(() => {
      expect(sleep.pending).toContain(4000);
    });
    // 长轮询断了一次又恢复：重读全部在看的资源，逐字流不等 4 秒的退避，马上重连。
    backend.failNext((request) => request.path === '/v1/changes', 'network');
    backend.releasePolls();
    await vi.waitFor(() => {
      expect(getShellState().connection.phase).toBe('offline');
    });
    expect(sleep.fire((ms) => ms === 1000)).toBe(1);
    await vi.waitFor(() => {
      expect(backend.streamConnections(session.id)).toBe(1);
    });
    expect(sleep.pending).not.toContain(4000);
  });
});
