import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  createPtyTransport,
  type PtyConnectionMode,
  type PtyExitInfo,
} from './pty-transport';

class FakeWebSocket {
  static readonly OPEN = 1;
  static instances: FakeWebSocket[] = [];

  readonly url: string;
  binaryType = 'blob';
  readyState = 0;
  readonly listeners = new Map<string, Array<(event: unknown) => void>>();

  constructor(url: string) {
    this.url = url;
    FakeWebSocket.instances.push(this);
  }

  addEventListener(type: string, listener: (event: unknown) => void): void {
    const bucket = this.listeners.get(type) ?? [];
    bucket.push(listener);
    this.listeners.set(type, bucket);
  }

  send(): void {
    // noop
  }

  close(): void {
    this.readyState = 3;
  }

  emit(type: string, event: unknown = {}): void {
    for (const listener of this.listeners.get(type) ?? []) {
      listener(event);
    }
  }
}

describe('createPtyTransport WebSocket 4404 handling', () => {
  afterEach(() => {
    FakeWebSocket.instances = [];
    vi.unstubAllGlobals();
  });

  it('reports not_found exit and error mode on WS close code 4404 without falling back to mock zsh', () => {
    vi.stubGlobal('WebSocket', FakeWebSocket);
    const modes: PtyConnectionMode[] = [];
    const exits: PtyExitInfo[] = [];

    const transport = createPtyTransport({
      cwd: '~/code/ello',
      branch: 'dev',
      wsUrl: 'ws://127.0.0.1:8765/v1/terminals/term_01JMISSING404/ws?ticket=t1',
      onOutput: vi.fn(),
      onLog: vi.fn(),
      onClear: vi.fn(),
      onModeChange: (mode) => {
        modes.push(mode);
      },
      onActiveProcessChange: vi.fn(),
      onExit: (info) => {
        exits.push(info);
      },
    });

    const socket = FakeWebSocket.instances[0];
    expect(socket).toBeDefined();
    socket?.emit('open');
    socket?.emit('close', { code: 4404, reason: 'Terminal not found' });

    expect(modes).toEqual(['connecting', 'ws', 'error']);
    expect(exits).toEqual([{ code: 4404, reason: 'not_found' }]);
    transport.dispose();
  });
});
