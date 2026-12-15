import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  acquirePtyEntry,
  attachPtyEntry,
  destroyAllPtyEntries,
  destroyPtyEntriesByPrefix,
  detachPtyEntry,
  hasPtyPoolEntry,
  PTY_RESIZE_THROTTLE_MS,
  resizePtyEntryThrottled,
  sendPtyPoolInput,
} from './pty-pool';
import { createPtyTransport } from './pty-transport';

import { getPrefsState } from '@/store/prefs';

class FakeWebSocket {
  static CONNECTING = 0;
  static OPEN = 1;
  static CLOSING = 2;
  static CLOSED = 3;

  readyState = FakeWebSocket.CONNECTING;
  binaryType = 'blob';
  sent: string[] = [];
  private listeners = new Map<string, Array<(event?: unknown) => void>>();

  constructor(public readonly url: string) {
    FakeWebSocket.instances.push(this);
  }

  static instances: FakeWebSocket[] = [];

  addEventListener(type: string, cb: (event?: unknown) => void): void {
    const list = this.listeners.get(type) ?? [];
    list.push(cb);
    this.listeners.set(type, list);
  }

  send(data: string): void {
    this.sent.push(data);
  }

  close(): void {
    this.readyState = FakeWebSocket.CLOSED;
  }

  emitOpen(): void {
    this.readyState = FakeWebSocket.OPEN;
    for (const cb of this.listeners.get('open') ?? []) {
      cb();
    }
  }

  emitError(): void {
    for (const cb of this.listeners.get('error') ?? []) {
      cb();
    }
  }
}

beforeEach(() => {
  destroyAllPtyEntries();
  FakeWebSocket.instances = [];
  // 统一 stub 全局 WebSocket，避免 Node 24 原生 WebSocket 在纯 node 环境下向 127.0.0.1:8765 发起真实 TCP 连接。
  vi.stubGlobal('WebSocket', FakeWebSocket);
  vi.useFakeTimers();
});

afterEach(() => {
  destroyAllPtyEntries();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe('pty-pool (Bot Spaces v2 persistent terminal pool)', () => {
  it('keeps backend terminal alive on detach and only calls deleteTerminal on explicit destroy', async () => {
    const connectPty = vi.fn().mockResolvedValue({
      wsUrl: 'ws://127.0.0.1:8765/v1/terminals/term_backend_1/ws?ticket=abc',
      terminalId: 'term_backend_1',
    });
    const onDisconnectPty = vi.fn();

    acquirePtyEntry('terminal:1:pane-1', {
      cwd: '~/code/ello',
      branch: 'dev',
      connectPty,
      onDisconnectPty,
      terminalPrefs: getPrefsState().terminal,
      supportsXterm: false,
    });

    await vi.runOnlyPendingTimersAsync();
    expect(connectPty).toHaveBeenCalledTimes(1);
    expect(hasPtyPoolEntry('terminal:1:pane-1')).toBe(true);

    const listenerA = { onLogsChange: vi.fn() };
    attachPtyEntry('terminal:1:pane-1', null, listenerA);

    // Simulating tab switch or Bot Space switch (detach only, NEVER destroy!)
    detachPtyEntry('terminal:1:pane-1', null, listenerA);
    expect(hasPtyPoolEntry('terminal:1:pane-1')).toBe(true);
    expect(onDisconnectPty).not.toHaveBeenCalled();

    // Re-acquiring same poolKey reuses existing entry without reconnecting
    acquirePtyEntry('terminal:1:pane-1', {
      cwd: '~/code/ello',
      branch: 'dev',
      connectPty,
      onDisconnectPty,
      terminalPrefs: getPrefsState().terminal,
      supportsXterm: false,
    });
    expect(connectPty).toHaveBeenCalledTimes(1);

    // Explicit close destroys entry and notifies backend deleteTerminal
    const removedCount = destroyPtyEntriesByPrefix('terminal:1');
    expect(removedCount).toBe(1);
    expect(hasPtyPoolEntry('terminal:1:pane-1')).toBe(false);
    expect(onDisconnectPty).toHaveBeenCalledWith('term_backend_1');
  });

  it('coalesces rapid split-drag resize calls via 50ms throttle without throwing', () => {
    acquirePtyEntry('terminal:2:pane-1', {
      cwd: '~/code/ello',
      branch: 'dev',
      terminalPrefs: getPrefsState().terminal,
      supportsXterm: false,
    });
    resizePtyEntryThrottled('terminal:2:pane-1');
    resizePtyEntryThrottled('terminal:2:pane-1');
    resizePtyEntryThrottled('terminal:2:pane-1');
    vi.advanceTimersByTime(PTY_RESIZE_THROTTLE_MS);
    expect(hasPtyPoolEntry('terminal:2:pane-1')).toBe(true);
  });

  it('buffers keystrokes sent before async connectPty resolves and during WebSocket CONNECTING', async () => {
    vi.stubGlobal('navigator', { userAgent: 'Mozilla/5.0' });

    let resolveConnect!: (value: { wsUrl: string; terminalId: string }) => void;
    const connectPty = vi.fn(
      () =>
        new Promise<{ wsUrl: string; terminalId: string }>((resolve) => {
          resolveConnect = resolve;
        }),
    );

    acquirePtyEntry('terminal:3:pane-1', {
      cwd: '~/code/ello',
      branch: 'dev',
      connectPty,
      terminalPrefs: getPrefsState().terminal,
      supportsXterm: false,
    });

    // Typed before connectPty() resolves
    expect(sendPtyPoolInput('terminal:3:pane-1', 'py')).toBe(true);

    resolveConnect({
      wsUrl: 'ws://127.0.0.1:8765/v1/terminals/term_3/ws?ticket=xyz',
      terminalId: 'term_3',
    });
    await Promise.resolve();
    await Promise.resolve();

    const ws = FakeWebSocket.instances[0];
    expect(ws).toBeDefined();
    // Typed while WebSocket is still CONNECTING
    expect(sendPtyPoolInput('terminal:3:pane-1', 'test\r')).toBe(true);
    expect(ws?.sent).toEqual([]);

    ws?.emitOpen();
    expect(ws?.sent).toEqual([
      JSON.stringify({ type: 'input', data: 'py' }),
      JSON.stringify({ type: 'input', data: 'test\r' }),
    ]);
  });
});

describe('pty-transport connecting queue & fallback', () => {
  it('queues resize and input while WebSocket is CONNECTING and flushes to mock zsh on error', () => {
    vi.stubGlobal('navigator', { userAgent: 'Mozilla/5.0' });

    const modes: string[] = [];
    const logs: string[] = [];
    const transport = createPtyTransport({
      cwd: '~/code/ello',
      branch: 'dev',
      wsUrl: 'ws://127.0.0.1:8765/v1/terminals/term_4/ws?ticket=t',
      onOutput: () => {},
      onLog: (entry) => {
        logs.push(entry.text);
      },
      onClear: () => {},
      onModeChange: (mode) => {
        modes.push(mode);
      },
      onActiveProcessChange: () => {},
    });

    transport.resize(120, 36);
    transport.sendInput('pytest');
    transport.sendInput('\r');

    const ws = FakeWebSocket.instances[0];
    expect(ws?.sent).toEqual([]);
    expect(modes).toEqual(['connecting']);

    // Simulate handshake failure -> falls back to mock zsh and replays queued input
    ws?.emitError();
    expect(modes).toEqual(['connecting', 'mock']);
    expect(logs.join('\n')).toContain('42 passed');
    transport.dispose();
  });
});
