import { ElloClient } from '@ello/client';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { bindClient, connectionView } from './store';

import { FakeServer } from '@/testing/fake-server';

const SESSION = 'a'.repeat(32);
const flush = async () => {
  for (let index = 0; index < 5; index++) await Promise.resolve();
};

afterEach(() => vi.useRealTimers());

describe('bindClient', () => {
  it('mirrors the same snapshot reference, once per frame, and unbinds cleanly', async () => {
    vi.useFakeTimers({
      toFake: ['requestAnimationFrame', 'cancelAnimationFrame'],
    });
    const server = new FakeServer();
    const client = new ElloClient({ connector: server.connector });
    const unbind = bindClient('local', client);
    expect(connectionView('local')).toBe(client.getSnapshot());
    await client.connect();
    await flush();
    vi.advanceTimersToNextFrame();
    // 同一个引用：store 不复制 reducer 的状态。
    expect(connectionView('local')).toBe(client.getSnapshot());
    unbind();
    expect(connectionView('local')).toBeUndefined();
    await client.close();
  });

  it('coalesces many notifications into one store write per frame', async () => {
    vi.useFakeTimers({
      toFake: ['requestAnimationFrame', 'cancelAnimationFrame'],
    });
    const server = new FakeServer().on('session.subscribe', () => ({
      result: {
        agent: 'ello',
        cwd: '/w',
        interactive: true,
        params: {
          model: 'primary',
          model_settings: { reasoning_effort: null },
          title: null,
        },
        partial: null,
        queue: [],
        requests: [],
        revision: 0,
        seq: 0,
        session_id: SESSION,
        status: { run_id: 'r', state: 'running' },
        usage: {
          context: { tokens: 0, window: null },
          total: {
            cache_read_tokens: 0,
            cache_write_tokens: 0,
            completion_tokens: 0,
            prompt_tokens: 0,
            requests: 0,
            tool_calls: 0,
          },
        },
      },
    }));
    const client = new ElloClient({ connector: server.connector });
    const unbind = bindClient('local', client);
    await client.connect();
    await client.openSession(SESSION);
    await flush();
    vi.advanceTimersToNextFrame();
    const before = connectionView('local');
    const writes = vi.fn();
    const stop = client.subscribe(writes);
    for (let index = 1; index <= 50; index++) {
      server.push({
        jsonrpc: '2.0',
        method: 'session.event',
        params: {
          session_id: SESSION,
          revision: index,
          body: { type: 'model.stream', run_id: 'r', delta: { content: 'x' } },
        },
      });
      await flush();
    }
    // 两帧之间投影不变。
    expect(connectionView('local')).toBe(before);
    vi.advanceTimersToNextFrame();
    expect(connectionView('local')).toBe(client.getSnapshot());
    expect(connectionView('local')?.sessions[SESSION]?.live?.parts).toEqual([
      { kind: 'text', text: 'x'.repeat(50) },
    ]);
    stop();
    unbind();
    await client.close();
  });
});
