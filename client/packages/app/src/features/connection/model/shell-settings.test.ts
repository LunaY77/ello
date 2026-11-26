import { afterEach, describe, expect, it, vi } from 'vitest';

import { HEALTH_REFRESH, Shell } from './shell';

import { EMPTY_INTERVAL, type Change } from '@/lib/api';
import { getShellState } from '@/store/shell';
import {
  brokenModels,
  FakeBackend,
  healthyModels,
} from '@/testing/fake-backend';
import { createTestShell, TEST_BASE_URL } from '@/testing/RenderWithProviders';

const state = getShellState;

let running: Shell[] = [];
let sleeps: ReturnType<typeof createTestShell>['sleep'][] = [];

function start(backend = new FakeBackend(), healthRefresh = 0) {
  const test = createTestShell(backend);
  const shell = new Shell(
    { baseUrl: TEST_BASE_URL, token: backend.token },
    { ...test.shellOptions, healthRefresh },
  );
  running.push(shell);
  sleeps.push(test.sleep);
  shell.start();
  return { ...test, shell };
}

/** 连上、长轮询进入等待（全新外壳 seq 为 0 时是空闲间隔的轮询）。 */
async function live(shell: Shell, backend?: FakeBackend) {
  await vi.waitFor(() => {
    expect(state().connection.phase).toBe('live');
    if (backend)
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

describe('Shell models', () => {
  it('reads the model source once when something needs it', async () => {
    const backend = new FakeBackend();
    const { shell } = start(backend);
    await live(shell);
    expect(state().models.status).toBe('idle');
    const stop = shell.watchModels();
    await vi.waitFor(() => {
      expect(state().models.status).toBe('ready');
    });
    expect(state().models.source?.primary).toBe('demo-model');
    expect(state().models.source?.models).toHaveLength(2);
    stop();
  });

  it('keeps the last source when a later read fails, and reads again after the next health update', async () => {
    const backend = new FakeBackend();
    const sid = backend.createSession().id;
    const { shell } = start(backend);
    await live(shell, backend);
    shell.watchModels();
    await vi.waitFor(() => {
      expect(state().models.status).toBe('ready');
    });

    backend.modelSource = brokenModels();
    backend.addOutbox({ session_id: sid });
    await vi.waitFor(() => {
      expect(state().models.source?.ok).toBe(false);
    });
    expect(state().connection.health?.status).toBe('degraded');
    expect(state().connection.health?.model_source.ok).toBe(false);
  });

  it('retries a failed first read', async () => {
    const backend = new FakeBackend();
    backend.failNext((request) => request.path === '/v1/models', 'network');
    const { shell, sleep } = start(backend);
    await live(shell);
    shell.watchModels();
    await vi.waitFor(() => {
      expect(state().models.status).toBe('error');
    });
    sleep.fire((ms) => ms === 1000);
    await vi.waitFor(() => {
      expect(state().models.status).toBe('ready');
    });
  });

  it('refreshes health and models immediately on a models change without waiting for the timer', async () => {
    const backend = new FakeBackend();
    backend.createSession();
    const { shell, sleep } = start(backend, HEALTH_REFRESH);
    await live(shell, backend);
    shell.watchModels();
    await vi.waitFor(() => {
      expect(state().models.status).toBe('ready');
    });
    const beforeModels = backend.requests.filter(
      (request) => request.path === '/v1/models',
    ).length;

    // 降级：不触发 15 秒定时器，直接靠 entity='models' 立即刷新健康与模型页。
    backend.setModelSource(brokenModels());
    await vi.waitFor(() => {
      expect(state().connection.health?.status).toBe('degraded');
      expect(state().connection.health?.model_source.ok).toBe(false);
      expect(state().models.source?.ok).toBe(false);
    });
    await shell.settled();
    expect(
      backend.requests.filter((request) => request.path === '/v1/models'),
    ).toHaveLength(beforeModels + 1);
    expect(sleep.pending).toContain(HEALTH_REFRESH);

    // 恢复：同样立即刷新。
    backend.setModelSource(healthyModels());
    await vi.waitFor(() => {
      expect(state().connection.health?.status).toBe('ok');
      expect(state().models.source?.ok).toBe(true);
    });
  });

  it('refreshes only health on a models change when nobody watches models', async () => {
    const backend = new FakeBackend();
    backend.createSession();
    const { shell } = start(backend, 0);
    await live(shell, backend);
    expect(state().connection.health?.status).toBe('ok');

    backend.setModelSource(brokenModels());
    await vi.waitFor(() => {
      expect(state().connection.health?.status).toBe('degraded');
    });
    await shell.settled();
    expect(
      backend.requests.filter((request) => request.path === '/v1/models'),
    ).toHaveLength(0);
  });

  it('does not read the model source when nothing shows it', async () => {
    const backend = new FakeBackend();
    const { shell } = start(backend);
    await live(shell);
    backend.addOutbox({ session_id: backend.createSession().id });
    await shell.settled();
    expect(
      backend.requests.filter((request) => request.path === '/v1/models'),
    ).toHaveLength(0);
  });
});

describe('Shell health refresh', () => {
  it('reads the health again on the interval, also when no change arrives', async () => {
    const backend = new FakeBackend();
    const { shell, sleep } = start(backend, HEALTH_REFRESH);
    await live(shell);
    expect(state().connection.health?.status).toBe('ok');

    backend.modelSource = brokenModels();
    expect(sleep.pending).toContain(HEALTH_REFRESH);
    sleep.fire((ms) => ms === HEALTH_REFRESH);
    await vi.waitFor(() => {
      expect(state().connection.health?.status).toBe('degraded');
    });
    // 之后继续排下一次。
    await vi.waitFor(() => {
      expect(sleep.pending).toContain(HEALTH_REFRESH);
    });
  });

  it('is off when the interval is 0', async () => {
    const { shell, sleep } = start(new FakeBackend(), 0);
    await live(shell);
    expect(sleep.pending).not.toContain(HEALTH_REFRESH);
  });

  it('stops with the shell', async () => {
    const { shell, sleep } = start(new FakeBackend(), HEALTH_REFRESH);
    await live(shell);
    shell.stop();
    await vi.waitFor(() => {
      expect(sleep.pending).not.toContain(HEALTH_REFRESH);
    });
  });
});

describe('Shell change listeners', () => {
  it('hands each batch of changes to the listeners, and "reset" after a full reload', async () => {
    const backend = new FakeBackend();
    backend.createSession();
    const { shell } = start(backend);
    const seen: (readonly Change[] | 'reset')[] = [];
    const off = shell.onChanges((changes) => seen.push(changes));
    await live(shell, backend);
    expect(seen[0]).toBe('reset');

    const session = backend.createSession();
    await vi.waitFor(() => {
      expect(
        seen.some(
          (item) =>
            item !== 'reset' &&
            item.some(
              (change) =>
                change.entity === 'session' && change.entity_id === session.id,
            ),
        ),
      ).toBe(true);
    });

    off();
    const before = seen.length;
    backend.addOutbox({ session_id: session.id });
    await shell.settled();
    await vi.waitFor(() => {
      expect(
        backend.requests.some((request) => request.path === '/v1/health'),
      ).toBe(true);
    });
    expect(seen).toHaveLength(before);
  });
});

describe('Shell outbox for notifications', () => {
  it('reports the latest row number, 0 when the outbox is empty', async () => {
    const backend = new FakeBackend();
    const { shell } = start(backend);
    await live(shell);
    expect(await shell.latestOutboxId()).toBe(0);
    const sid = backend.createSession().id;
    backend.addOutbox({ session_id: sid });
    const last = backend.addOutbox({ session_id: sid });
    expect(await shell.latestOutboxId()).toBe(last.id);
  });

  it('returns only the rows after a number, oldest first, across pages', async () => {
    const backend = new FakeBackend();
    const { shell } = start(backend);
    await live(shell);
    const sid = backend.createSession().id;
    const ids = Array.from(
      { length: 120 },
      () => backend.addOutbox({ session_id: sid }).id,
    );
    const tenthId = ids[9];
    const lastId = ids.at(-1);
    if (tenthId === undefined || lastId === undefined)
      throw new Error('missing outbox ids');
    const rows = await shell.outboxAfter(tenthId);
    expect(rows.map((row) => row.id)).toEqual(ids.slice(10));
    expect(await shell.outboxAfter(lastId)).toEqual([]);
  });

  it('gives up after three pages rather than reading the whole history', async () => {
    const backend = new FakeBackend();
    const { shell } = start(backend);
    await live(shell);
    const sid = backend.createSession().id;
    for (let i = 0; i < 200; i += 1) backend.addOutbox({ session_id: sid });
    const rows = await shell.outboxAfter(0);
    expect(rows).toHaveLength(150);
    expect(rows.at(-1)?.id).toBe(200);
  });

  it('gives the title of a session, from what is already read or by reading it', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession({ title: '整理发票' });
    const { shell } = start(backend);
    await live(shell);
    expect(await shell.titleOf(session.id)).toBe('整理发票');
    expect(await shell.titleOf('no-such-session')).toBeNull();
  });
});
