import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  createPtyTransport,
  registerOfflineMockShellFactory,
  type PtyConnectionMode,
  type PtyExitInfo,
} from './pty-transport';

import { createMockZshSession } from '@/testing/mock-zsh';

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
    if (type === 'open') {
      this.readyState = FakeWebSocket.OPEN;
    } else if (type === 'close') {
      this.readyState = 3;
    }
    for (const listener of this.listeners.get(type) ?? []) {
      listener(event);
    }
  }
}

describe('createPtyTransport production disconnect & explicit offlineMock handling', () => {
  afterEach(() => {
    FakeWebSocket.instances = [];
    registerOfflineMockShellFactory(null);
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

  it('enters error mode without mock fallback when wsUrl is absent or WebSocket construction/handshake fails', async () => {
    registerOfflineMockShellFactory(createMockZshSession);

    // 1. Missing wsUrl in production mode (offlineMock omitted)
    const missingModes: PtyConnectionMode[] = [];
    const missingExits: PtyExitInfo[] = [];
    const missingOutputs: string[] = [];
    const tMissing = createPtyTransport({
      cwd: '~/code/ello',
      branch: 'dev',
      wsUrl: null,
      onOutput: (chunk) => {
        missingOutputs.push(chunk);
      },
      onLog: vi.fn(),
      onClear: vi.fn(),
      onModeChange: (mode) => {
        missingModes.push(mode);
      },
      onActiveProcessChange: vi.fn(),
      onExit: (info) => {
        missingExits.push(info);
      },
    });
    tMissing.sendInput('pwd\r');
    await tMissing.sendCommand('ls');
    tMissing.interrupt();
    tMissing.clear();
    expect(missingModes).toEqual(['error']);
    expect(missingExits).toEqual([{ code: null, reason: 'disconnect' }]);
    expect(missingOutputs).toEqual([]);
    tMissing.dispose();

    // 2. Synchronous WebSocket constructor error
    const ThrowingWebSocket = vi.fn(function throwingWebSocket(): never {
      throw new Error('Blocked WebSocket origin');
    });
    vi.stubGlobal('WebSocket', ThrowingWebSocket);
    const throwModes: PtyConnectionMode[] = [];
    const throwExits: PtyExitInfo[] = [];
    const tThrow = createPtyTransport({
      cwd: '~/code/ello',
      branch: 'dev',
      wsUrl: 'ws://127.0.0.1:8765/v1/terminals/term_bad/ws',
      onOutput: vi.fn(),
      onLog: vi.fn(),
      onClear: vi.fn(),
      onModeChange: (mode) => {
        throwModes.push(mode);
      },
      onActiveProcessChange: vi.fn(),
      onExit: (info) => {
        throwExits.push(info);
      },
    });
    expect(throwModes).toEqual(['connecting', 'error']);
    expect(throwExits).toEqual([
      {
        code: null,
        reason: 'disconnect',
        message: 'Blocked WebSocket origin',
      },
    ]);
    tThrow.dispose();

    // 3. Premature close while connecting
    vi.stubGlobal('WebSocket', FakeWebSocket);
    const closeModes: PtyConnectionMode[] = [];
    const closeExits: PtyExitInfo[] = [];
    const closeOutputs: string[] = [];
    const tClose = createPtyTransport({
      cwd: '~/code/ello',
      branch: 'dev',
      wsUrl: 'ws://127.0.0.1:8765/v1/terminals/term_drop/ws',
      onOutput: (chunk) => {
        closeOutputs.push(chunk);
      },
      onLog: vi.fn(),
      onClear: vi.fn(),
      onModeChange: (mode) => {
        closeModes.push(mode);
      },
      onActiveProcessChange: vi.fn(),
      onExit: (info) => {
        closeExits.push(info);
      },
    });
    FakeWebSocket.instances[0]?.emit('close', { code: 1006 });
    tClose.sendInput('echo hi\r');
    expect(closeModes).toEqual(['connecting', 'error']);
    expect(closeExits).toEqual([{ code: null, reason: 'disconnect' }]);
    expect(closeOutputs).toEqual([]);
    tClose.dispose();
  });

  it('activates injected mock zsh strictly when offlineMock is true', async () => {
    registerOfflineMockShellFactory(createMockZshSession);
    const modes: PtyConnectionMode[] = [];
    const logs: string[] = [];
    const outputs: string[] = [];

    const transport = createPtyTransport({
      cwd: '~/code/ello',
      branch: 'dev',
      offlineMock: true,
      onOutput: (chunk) => {
        outputs.push(chunk);
      },
      onLog: (entry) => {
        logs.push(entry.text);
      },
      onClear: vi.fn(),
      onModeChange: (mode) => {
        modes.push(mode);
      },
      onActiveProcessChange: vi.fn(),
    });

    expect(modes).toEqual(['mock']);
    expect(outputs.join('')).toContain('~/code/ello');
    await transport.sendCommand('pwd');
    expect(logs).toContain('~/code/ello');
    transport.dispose();
  });
});
