import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  createPtyTransport,
  createTerminalLogMirror,
  createTerminalWriteBackpressure,
  registerOfflineMockShellFactory,
  stripAnsiForLogMirror,
  utf8ByteLength,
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

  it('skips DOM log entry allocation when shouldEmitLog returns false', () => {
    vi.stubGlobal('WebSocket', FakeWebSocket);
    const outputs: string[] = [];
    const logs: string[] = [];

    const transport = createPtyTransport({
      cwd: '~/code/ello',
      branch: 'dev',
      wsUrl: 'ws://127.0.0.1:8765/v1/terminals/term_nolog/ws?ticket=t',
      shouldEmitLog: () => false,
      onOutput: (chunk) => {
        outputs.push(chunk);
      },
      onLog: (entry) => {
        logs.push(entry.text);
      },
      onClear: vi.fn(),
      onModeChange: vi.fn(),
      onActiveProcessChange: vi.fn(),
    });

    const socket = FakeWebSocket.instances[0];
    socket?.emit('open');
    const bytes = new TextEncoder().encode('streamed frame\n');
    socket?.emit('message', {
      data: bytes.buffer.slice(
        bytes.byteOffset,
        bytes.byteOffset + bytes.byteLength,
      ),
    });

    expect(outputs).toEqual(['streamed frame\n']);
    expect(logs).toEqual([]);
    transport.dispose();
  });
});

describe('createTerminalWriteBackpressure', () => {
  it('pauses writes at high-water mark, resumes at low-water mark on xterm ack, and bounds overflow memory', () => {
    const written: Array<{ chunk: string; ack: () => void }> = [];
    const pauseEvents: boolean[] = [];

    const pump = createTerminalWriteBackpressure({
      highWaterBytes: 16,
      lowWaterBytes: 4,
      maxBufferedBytes: 20,
      drainSliceBytes: 16,
      onPausedChange: (paused) => {
        pauseEvents.push(paused);
      },
      write: (chunk, cb) => {
        written.push({ chunk, ack: cb ?? (() => undefined) });
      },
    });

    expect(utf8ByteLength('hello')).toBe(5);
    expect(utf8ByteLength('中文')).toBe(6);

    // 10B + 10B >= 16B high watermark -> enters paused state
    pump.write('0123456789');
    expect(pump.paused).toBe(false);
    expect(pump.inFlightBytes).toBe(10);

    pump.write('abcdefghij');
    expect(pump.paused).toBe(true);
    expect(pump.inFlightBytes).toBe(20);
    expect(written).toHaveLength(2);

    // Overflow chunks while paused are queued and bounded to 20B (oldest dropped)
    pump.write('1111111111'); // 10B
    pump.write('2222222222'); // 20B
    pump.write('3333333333'); // 30B -> evicts '1111111111' -> 20B queued, 10B dropped
    expect(written).toHaveLength(2);
    expect(pump.queuedBytes).toBe(20);
    expect(pump.droppedBytes).toBe(10);

    // Acking first 10B leaves 10B inFlight (> 4B lowWater) -> still paused
    written[0]?.ack();
    expect(pump.inFlightBytes).toBe(10);
    expect(pump.paused).toBe(true);
    expect(written).toHaveLength(2);

    // Acking second 10B drops inFlight to 0B (<= 4B lowWater) -> resumes and drains queued chunks
    written[1]?.ack();
    expect(written.length).toBeGreaterThanOrEqual(3);
    expect(written[2]?.chunk).toBe('2222222222');
    expect(written[3]?.chunk).toBe('3333333333');
    expect(pauseEvents[0]).toBe(true);
    expect(pauseEvents[1]).toBe(false);

    // Reset invalidates stale ack callbacks from earlier generation
    const staleAck = written[2]?.ack;
    pump.reset();
    expect(pump.inFlightBytes).toBe(0);
    expect(pump.queuedBytes).toBe(0);
    expect(pump.paused).toBe(false);
    staleAck?.();
    expect(pump.inFlightBytes).toBe(0);
  });
});

describe('createTerminalLogMirror & stripAnsiForLogMirror', () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it('strips ANSI CSI/OSC escape sequences and control bytes while preserving readable text', () => {
    const raw =
      '\x1b]7;file://host/Users/dev\x07\x1b[1;32muser@mac\x1b[0m % echo hi\r\nELLO_PTY_42_PASSED\x07\r\n';
    expect(stripAnsiForLogMirror(raw)).toBe(
      'user@mac % echo hi\nELLO_PTY_42_PASSED\n',
    );
  });

  it('coalesces high-frequency output bursts into throttled flushes, bounds maxChars, and clears cleanly', () => {
    vi.useFakeTimers();
    const flushed: string[] = [];

    const mirror = createTerminalLogMirror({
      maxChars: 256,
      throttleMs: 64,
      onFlush: (text) => {
        flushed.push(text);
      },
    });

    // Leading burst schedules one coalesced flush
    mirror.append('\x1b[32mprompt %\x1b[0m ');
    mirror.append('echo 1\r\n');
    expect(flushed).toHaveLength(0);

    vi.advanceTimersByTime(16);
    expect(flushed).toEqual(['prompt % echo 1\n']);

    // High-frequency burst within throttle window coalesces into a single trailing flush
    for (let i = 0; i < 40; i += 1) {
      mirror.append(`line-${i}\n`);
    }
    expect(flushed).toHaveLength(1);

    vi.advanceTimersByTime(64);
    expect(flushed).toHaveLength(2);
    expect(flushed[1]?.length).toBeLessThanOrEqual(256);
    expect(flushed[1]).toContain('line-39\n');

    // Clear resets buffer and notifies empty text immediately
    mirror.clear();
    expect(mirror.getText()).toBe('');
    expect(flushed.at(-1)).toBe('');
  });
});
