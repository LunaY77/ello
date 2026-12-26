import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('@xterm/xterm', () => {
  class MockXTerm {
    options: Record<string, unknown> = {};
    rows = 24;
    cols = 80;
    opened = false;
    disposed = false;
    addons: Array<{ activate: (term: unknown) => void; dispose: () => void }> =
      [];

    loadAddon = vi.fn(
      (addon: { activate: (term: unknown) => void; dispose: () => void }) => {
        this.addons.push(addon);
        addon.activate(this);
      },
    );
    registerLinkProvider = vi.fn(() => ({ dispose: vi.fn() }));
    onSelectionChange = vi.fn(() => ({ dispose: vi.fn() }));
    onData = vi.fn(() => ({ dispose: vi.fn() }));
    attachCustomKeyEventHandler = vi.fn();
    open = vi.fn(() => {
      this.opened = true;
    });
    write = vi.fn();
    clear = vi.fn();
    refresh = vi.fn();
    getSelection = vi.fn(() => '');
    dispose = vi.fn(() => {
      this.disposed = true;
    });
  }
  return { Terminal: MockXTerm };
});

vi.mock('@xterm/addon-fit', () => ({
  FitAddon: class MockFitAddon {
    activate = vi.fn();
    dispose = vi.fn();
    fit = vi.fn();
  },
}));

vi.mock('@xterm/addon-search', () => ({
  SearchAddon: class MockSearchAddon {
    activate = vi.fn();
    dispose = vi.fn();
    onDidChangeResults = vi.fn(() => ({ dispose: vi.fn() }));
  },
}));

vi.mock('@xterm/addon-web-links', () => ({
  WebLinksAddon: class MockWebLinksAddon {
    activate = vi.fn();
    dispose = vi.fn();
  },
}));

import {
  acquirePtyEntry,
  attachPtyEntry,
  destroyAllPtyEntries,
  destroyPtyEntriesByPrefix,
  destroyPtyEntry,
  detachPtyEntry,
  hasPtyPoolEntry,
  PTY_RESIZE_THROTTLE_MS,
  resizePtyEntryThrottled,
  resolveAttachedBackendTerminalId,
  sendPtyPoolInput,
  syncPtyEntryPrefs,
} from './pty-pool';
import {
  createPtyTransport,
  registerOfflineMockShellFactory,
  type PtyExitInfo,
} from './pty-transport';
import { attachXtermWebgl, type XtermWebglAddonLike } from './pty-webgl';
import type { GhosttyWebModuleLike } from './terminal-renderer-adapter';

import { getPrefsState } from '@/store/prefs';
import { createMockZshSession } from '@/testing/mock-zsh';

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

  emitClose(code = 1006): void {
    this.readyState = FakeWebSocket.CLOSED;
    for (const cb of this.listeners.get('close') ?? []) {
      cb({ code });
    }
  }

  emitBinaryMessage(text: string): void {
    const encoded = new TextEncoder().encode(text);
    const data = encoded.buffer.slice(
      encoded.byteOffset,
      encoded.byteOffset + encoded.byteLength,
    );
    for (const cb of this.listeners.get('message') ?? []) {
      cb({ data });
    }
  }
}

beforeEach(() => {
  destroyAllPtyEntries();
  registerOfflineMockShellFactory(null);
  FakeWebSocket.instances = [];
  // 统一 stub 全局 WebSocket，避免 Node 24 原生 WebSocket 在纯 node 环境下向 127.0.0.1:8765 发起真实 TCP 连接。
  vi.stubGlobal('WebSocket', FakeWebSocket);
  vi.useFakeTimers();
});

afterEach(() => {
  destroyAllPtyEntries();
  registerOfflineMockShellFactory(null);
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe('pty-pool persistent terminal pool', () => {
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
      offlineMock: true,
      terminalPrefs: getPrefsState().terminal,
      supportsXterm: false,
    });
    resizePtyEntryThrottled('terminal:2:pane-1');
    resizePtyEntryThrottled('terminal:2:pane-1');
    resizePtyEntryThrottled('terminal:2:pane-1');
    vi.advanceTimersByTime(PTY_RESIZE_THROTTLE_MS);
    expect(hasPtyPoolEntry('terminal:2:pane-1')).toBe(true);
  });

  it('transitions to error state without mock fallback when connectPty returns null, rejects, or is absent in production mode', async () => {
    registerOfflineMockShellFactory(createMockZshSession);

    // Case 1: connectPty resolves to null
    const logsNull: string[] = [];
    const modesNull: string[] = [];
    const exitsNull: Array<PtyExitInfo | null> = [];
    acquirePtyEntry('terminal:err-null:pane-1', {
      cwd: '~/code/ello',
      branch: 'dev',
      connectPty: () => Promise.resolve(null),
      terminalPrefs: getPrefsState().terminal,
      supportsXterm: false,
    });
    attachPtyEntry('terminal:err-null:pane-1', null, {
      onLogsChange: (entries) => {
        logsNull.push(...entries.map((e) => e.text));
      },
      onModeChange: (mode) => {
        modesNull.push(mode);
      },
      onExit: (info) => {
        exitsNull.push(info);
      },
    });
    await vi.runOnlyPendingTimersAsync();
    expect(modesNull).toEqual(['error']);
    expect(exitsNull).toEqual([{ code: null, reason: 'disconnect' }]);
    expect(sendPtyPoolInput('terminal:err-null:pane-1', 'pwd\r')).toBe(false);
    expect(logsNull).toEqual([]);

    // Case 2: connectPty rejects with non-404 error
    const modesReject: string[] = [];
    const exitsReject: Array<PtyExitInfo | null> = [];
    acquirePtyEntry('terminal:err-reject:pane-1', {
      cwd: '~/code/ello',
      branch: 'dev',
      connectPty: () => Promise.reject(new Error('ECONNREFUSED')),
      terminalPrefs: getPrefsState().terminal,
      supportsXterm: false,
    });
    attachPtyEntry('terminal:err-reject:pane-1', null, {
      onModeChange: (mode) => {
        modesReject.push(mode);
      },
      onExit: (info) => {
        exitsReject.push(info);
      },
    });
    await vi.runOnlyPendingTimersAsync();
    expect(modesReject).toEqual(['error']);
    expect(exitsReject).toEqual([
      { code: null, reason: 'disconnect', message: 'ECONNREFUSED' },
    ]);

    // Case 3: neither wsUrl nor connectPty and offlineMock omitted (false)
    const snapNoEndpoint = acquirePtyEntry('terminal:err-empty:pane-1', {
      cwd: '~/code/ello',
      branch: 'dev',
      terminalPrefs: getPrefsState().terminal,
      supportsXterm: false,
    });
    expect(snapNoEndpoint.mode).toBe('error');
    expect(snapNoEndpoint.exitState).toEqual({
      code: null,
      reason: 'disconnect',
    });
    expect(snapNoEndpoint.logs).toEqual([]);

    // Case 4: explicit offlineMock: true enables injected mock shell
    const snapMock = acquirePtyEntry('terminal:explicit-mock:pane-1', {
      cwd: '~/code/ello',
      branch: 'dev',
      offlineMock: true,
      createOfflineMockSession: createMockZshSession,
      terminalPrefs: getPrefsState().terminal,
      supportsXterm: false,
    });
    expect(snapMock.mode).toBe('mock');
    expect(sendPtyPoolInput('terminal:explicit-mock:pane-1', 'pwd\r')).toBe(
      true,
    );
    const snapAfterCmd = attachPtyEntry(
      'terminal:explicit-mock:pane-1',
      null,
      {},
    );
    expect(snapAfterCmd?.logs.map((l) => l.text)).toContain('~/code/ello');

    // Case 5: WS error after transport exists MUST make sendPtyPoolInput return false
    vi.stubGlobal('navigator', { userAgent: 'Mozilla/5.0' });
    acquirePtyEntry('terminal:err-after-ws:pane-1', {
      cwd: '~/code/ello',
      branch: 'dev',
      wsUrl: 'ws://127.0.0.1:8765/v1/terminals/term_err_ws/ws?ticket=ok',
      terminalPrefs: getPrefsState().terminal,
      supportsXterm: false,
    });
    const ws = FakeWebSocket.instances[FakeWebSocket.instances.length - 1];
    ws?.emitOpen();
    expect(sendPtyPoolInput('terminal:err-after-ws:pane-1', 'echo 1\r')).toBe(
      true,
    );
    ws?.emitError();
    expect(sendPtyPoolInput('terminal:err-after-ws:pane-1', 'echo 2\r')).toBe(
      false,
    );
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

describe('pty-transport connecting queue & strict error mode', () => {
  it('queues resize and input while WebSocket is CONNECTING, enters error state on handshake failure, and never falls back to mock zsh', async () => {
    vi.stubGlobal('navigator', { userAgent: 'Mozilla/5.0' });
    registerOfflineMockShellFactory(createMockZshSession);

    const modes: string[] = [];
    const logs: string[] = [];
    const outputs: string[] = [];
    const exits: PtyExitInfo[] = [];
    const transport = createPtyTransport({
      cwd: '~/code/ello',
      branch: 'dev',
      wsUrl: 'ws://127.0.0.1:8765/v1/terminals/term_4/ws?ticket=t',
      onOutput: (chunk) => {
        outputs.push(chunk);
      },
      onLog: (entry) => {
        logs.push(entry.text);
      },
      onClear: () => {},
      onModeChange: (mode) => {
        modes.push(mode);
      },
      onActiveProcessChange: () => {},
      onExit: (info) => {
        exits.push(info);
      },
    });

    transport.resize(120, 36);
    transport.sendInput('pytest');
    transport.sendInput('\r');

    const ws = FakeWebSocket.instances[0];
    expect(ws?.sent).toEqual([]);
    expect(modes).toEqual(['connecting']);

    // Handshake failure -> enters error state and drops queued input without fabricating mock output
    ws?.emitError();
    ws?.emitClose(1006);
    expect(modes).toEqual(['connecting', 'error']);
    expect(exits).toEqual([{ code: null, reason: 'disconnect' }]);

    // Subsequent calls after error MUST NOT implicitly boot mock zsh
    transport.sendInput('pwd\r');
    await transport.sendCommand('pytest');
    transport.interrupt();
    transport.clear();
    expect(logs).toEqual([]);
    expect(outputs).toEqual([]);
    transport.dispose();
  });
});

function createFakeWebglAddon(opts?: { throwOnActivate?: boolean }) {
  let contextLossListener: (() => void) | null = null;
  const subDispose = vi.fn<() => void>(() => {
    contextLossListener = null;
  });
  const activate = vi.fn<XtermWebglAddonLike['activate']>(() => {
    if (opts?.throwOnActivate) {
      throw new Error('WebGL2 not supported null');
    }
  });
  const dispose = vi.fn<() => void>();
  const onContextLoss = vi.fn<XtermWebglAddonLike['onContextLoss']>(
    (listener) => {
      contextLossListener = listener;
      return { dispose: subDispose };
    },
  );
  const addon: XtermWebglAddonLike & {
    activate: typeof activate;
    dispose: typeof dispose;
    onContextLoss: typeof onContextLoss;
    triggerContextLoss: () => void;
    subDispose: typeof subDispose;
  } = {
    activate,
    dispose,
    onContextLoss,
    triggerContextLoss: () => {
      contextLossListener?.();
    },
    subDispose,
  };
  return addon;
}

function createFakeDomNode() {
  const node: {
    className: string;
    innerHTML: string;
    parentNode: unknown;
    parentElement: { clientWidth: number; clientHeight: number } | null;
    clientWidth: number;
    clientHeight: number;
    children: unknown[];
    appendChild: (child: {
      parentNode: unknown;
      parentElement: unknown;
    }) => void;
    removeChild: (child: {
      parentNode: unknown;
      parentElement: unknown;
    }) => void;
    remove: () => void;
  } = {
    className: '',
    innerHTML: '',
    parentNode: null,
    parentElement: null,
    clientWidth: 800,
    clientHeight: 400,
    children: [],
    appendChild(child) {
      child.parentNode = node;
      child.parentElement = node;
      node.children.push(child);
    },
    removeChild(child) {
      if (child.parentNode === node) {
        child.parentNode = null;
        child.parentElement = null;
      }
      node.children = node.children.filter((item) => item !== child);
    },
    remove() {
      node.parentNode = null;
      node.parentElement = null;
    },
  };
  return node;
}

describe('attachXtermWebgl & pty-pool WebGL lifecycle', () => {
  it('loads WebglAddon cleanly and disposes addon + listener idempotently on cleanup', () => {
    const addon = createFakeWebglAddon();
    const loadAddon = vi.fn((a: { activate: (t: unknown) => void }) => {
      a.activate({});
    });
    const onFallback = vi.fn();

    const controller = attachXtermWebgl(
      { loadAddon } as unknown as Parameters<typeof attachXtermWebgl>[0],
      { createAddon: () => addon, onFallback },
    );

    expect(loadAddon).toHaveBeenCalledWith(addon);
    expect(addon.onContextLoss).toHaveBeenCalledTimes(1);
    expect(controller.active).toBe(true);
    expect(onFallback).not.toHaveBeenCalled();

    controller.dispose();
    controller.dispose();

    expect(controller.active).toBe(false);
    expect(addon.subDispose).toHaveBeenCalledTimes(1);
    expect(addon.dispose).toHaveBeenCalledTimes(1);
    expect(onFallback).not.toHaveBeenCalled();
  });

  it('silently falls back without console.error when WebglAddon construction or loadAddon throws', () => {
    const consoleErrorSpy = vi
      .spyOn(console, 'error')
      .mockImplementation(() => undefined);

    // Case 1: constructor throws
    const onFallbackCtor = vi.fn();
    const ctrl1 = attachXtermWebgl(
      { loadAddon: vi.fn() },
      {
        createAddon: () => {
          throw new Error('WebGL disabled in headless Chromium');
        },
        onFallback: onFallbackCtor,
      },
    );
    expect(ctrl1.active).toBe(false);
    expect(onFallbackCtor).toHaveBeenCalledWith('init-error');

    // Case 2: loadAddon / activate throws (e.g. WebGL2 unavailable)
    const failingAddon = createFakeWebglAddon({ throwOnActivate: true });
    const onFallbackLoad = vi.fn();
    const ctrl2 = attachXtermWebgl(
      {
        loadAddon: (a: { activate: (t: unknown) => void }) => {
          a.activate({});
        },
      } as unknown as Parameters<typeof attachXtermWebgl>[0],
      {
        createAddon: () => failingAddon,
        onFallback: onFallbackLoad,
      },
    );
    expect(ctrl2.active).toBe(false);
    expect(failingAddon.dispose).toHaveBeenCalledTimes(1);
    expect(onFallbackLoad).toHaveBeenCalledWith('init-error');
    expect(consoleErrorSpy).not.toHaveBeenCalled();

    consoleErrorSpy.mockRestore();
  });

  it('auto-disposes and falls back when WebGL fires onContextLoss', () => {
    const addon = createFakeWebglAddon();
    const onFallback = vi.fn();

    const controller = attachXtermWebgl(
      {
        loadAddon: (a: { activate: (t: unknown) => void }) => {
          a.activate({});
        },
      } as unknown as Parameters<typeof attachXtermWebgl>[0],
      { createAddon: () => addon, onFallback },
    );

    expect(controller.active).toBe(true);
    addon.triggerContextLoss();

    expect(controller.active).toBe(false);
    expect(addon.subDispose).toHaveBeenCalledTimes(1);
    expect(addon.dispose).toHaveBeenCalledTimes(1);
    expect(onFallback).toHaveBeenCalledTimes(1);
    expect(onFallback).toHaveBeenCalledWith('context-loss');

    // Subsequent unmount cleanup is an idempotent no-op
    controller.dispose();
    expect(addon.dispose).toHaveBeenCalledTimes(1);
  });

  it('releases WebGL context on detach, re-attaches on attach, respects context-loss fallback, and disposes on destroy', () => {
    const fakeDocument = {
      documentElement: {},
      createElement: () => createFakeDomNode(),
    };
    class FakeMutationObserver {
      observe = vi.fn();
      disconnect = vi.fn();
    }
    vi.stubGlobal('document', fakeDocument);
    vi.stubGlobal('MutationObserver', FakeMutationObserver);

    const createdAddons: ReturnType<typeof createFakeWebglAddon>[] = [];
    const createWebglAddon = vi.fn(() => {
      const addon = createFakeWebglAddon();
      createdAddons.push(addon);
      return addon;
    });

    acquirePtyEntry('terminal:webgl:1', {
      cwd: '~/code/ello',
      branch: 'dev',
      offlineMock: true,
      terminalPrefs: getPrefsState().terminal,
      supportsXterm: true,
      createWebglAddon,
    });

    const host = createFakeDomNode() as unknown as HTMLElement;
    const listener = {};

    // First attach mounts xterm and activates WebGL
    const snap1 = attachPtyEntry('terminal:webgl:1', host, listener);
    expect(snap1?.xtermMounted).toBe(true);
    expect(snap1?.webglActive).toBe(true);
    expect(createWebglAddon).toHaveBeenCalledTimes(1);

    // Detach releases WebGL context slot without destroying PTY entry
    detachPtyEntry('terminal:webgl:1', host, listener);
    expect(createdAddons[0]?.dispose).toHaveBeenCalledTimes(1);
    expect(hasPtyPoolEntry('terminal:webgl:1')).toBe(true);

    // Re-attach allocates a fresh WebGL context for the now-visible terminal
    const snap2 = attachPtyEntry('terminal:webgl:1', host, listener);
    expect(snap2?.webglActive).toBe(true);
    expect(createWebglAddon).toHaveBeenCalledTimes(2);

    // GPU context loss disposes WebGL and permanently falls back to default renderer for this entry
    createdAddons[1]?.triggerContextLoss();
    expect(createdAddons[1]?.dispose).toHaveBeenCalledTimes(1);

    detachPtyEntry('terminal:webgl:1', host, listener);
    const snapAfterLoss = attachPtyEntry('terminal:webgl:1', host, listener);
    expect(snapAfterLoss?.webglActive).toBe(false);
    expect(createWebglAddon).toHaveBeenCalledTimes(2);

    // Second terminal verifies destroyPtyEntry disposes active WebGL context
    const createdDestroyAddons: ReturnType<typeof createFakeWebglAddon>[] = [];
    acquirePtyEntry('terminal:webgl:2', {
      cwd: '~/code/ello',
      branch: 'dev',
      offlineMock: true,
      terminalPrefs: getPrefsState().terminal,
      supportsXterm: true,
      createWebglAddon: () => {
        const addon = createFakeWebglAddon();
        createdDestroyAddons.push(addon);
        return addon;
      },
    });
    const host2 = createFakeDomNode() as unknown as HTMLElement;
    const snapDestroy = attachPtyEntry('terminal:webgl:2', host2, {});
    expect(snapDestroy?.webglActive).toBe(true);

    destroyPtyEntry('terminal:webgl:2');
    expect(createdDestroyAddons[0]?.dispose).toHaveBeenCalledTimes(1);
  });

  it('releases captured WebGL2 canvas slot via WEBGL_lose_context in strict order after sub.dispose() + addon.dispose() and zeroes dimensions idempotently', () => {
    const callOrder: string[] = [];
    let lost = false;

    const createFakeCanvas = (opts?: {
      linkLayer?: boolean;
      hidden?: boolean;
      onLoseContext?: () => void;
    }) => {
      const loseContext = vi.fn(() => {
        opts?.onLoseContext?.();
      });
      const getExtension = vi.fn((name: string) =>
        name === 'WEBGL_lose_context' ? { loseContext } : null,
      );
      const getContext = vi.fn((type: string) =>
        type === 'webgl2'
          ? {
              isContextLost: () => lost,
              getExtension,
            }
          : null,
      );
      return {
        width: 800,
        height: 400,
        classList: {
          contains: (cls: string) =>
            Boolean(opts?.linkLayer && cls === 'xterm-link-layer'),
        },
        style: {
          display: opts?.hidden ? 'none' : '',
        },
        getContext,
        loseContext,
      };
    };

    const preExistingCanvas = createFakeCanvas();
    const linkLayerCanvas = createFakeCanvas({ linkLayer: true });
    const hiddenCanvas = createFakeCanvas({ hidden: true });
    const canvases: ReturnType<typeof createFakeCanvas>[] = [preExistingCanvas];

    let contextLossListener: (() => void) | null = null;
    const subDispose = vi.fn(() => {
      callOrder.push('sub.dispose');
      contextLossListener = null;
    });
    const addonDispose = vi.fn(() => {
      callOrder.push('addon.dispose');
    });

    const webglCanvas = createFakeCanvas({
      onLoseContext: () => {
        callOrder.push('loseContext');
        lost = true;
        // Simulate synchronous webglcontextlost dispatch; sub.dispose() must have already detached it.
        contextLossListener?.();
      },
    });

    const addon: XtermWebglAddonLike = {
      activate: vi.fn(() => {
        canvases.push(linkLayerCanvas, hiddenCanvas, webglCanvas);
      }),
      dispose: addonDispose,
      onContextLoss: vi.fn<XtermWebglAddonLike['onContextLoss']>((listener) => {
        contextLossListener = listener;
        return { dispose: subDispose };
      }),
    };

    const onFallback = vi.fn();
    const fakeTermElement = {
      querySelectorAll: (selector: string) =>
        selector === 'canvas' ? [...canvases] : [],
    } as unknown as HTMLElement;

    const controller = attachXtermWebgl(
      {
        element: fakeTermElement,
        loadAddon: (a) => {
          a.activate({} as never);
        },
      },
      { createAddon: () => addon, onFallback },
    );

    expect(controller.active).toBe(true);

    // First dispose releases in strict order and zeroes canvas dimensions
    controller.dispose();
    // Second dispose is an idempotent no-op
    controller.dispose();

    expect(controller.active).toBe(false);
    expect(callOrder).toEqual(['sub.dispose', 'addon.dispose', 'loseContext']);
    expect(webglCanvas.loseContext).toHaveBeenCalledTimes(1);
    expect(webglCanvas.width).toBe(0);
    expect(webglCanvas.height).toBe(0);
    expect(onFallback).not.toHaveBeenCalled();

    // Pre-existing, 2D link-layer, and hidden canvases must remain untouched
    for (const untouched of [
      preExistingCanvas,
      linkLayerCanvas,
      hiddenCanvas,
    ]) {
      expect(untouched.loseContext).not.toHaveBeenCalled();
      expect(untouched.width).toBe(800);
      expect(untouched.height).toBe(400);
    }
  });

  it('preserves active WebGL renderer when stale hostA calls detachPtyEntry after hostB has taken over', () => {
    const fakeDocument = {
      documentElement: {},
      createElement: () => createFakeDomNode(),
    };
    class FakeMutationObserver {
      observe = vi.fn();
      disconnect = vi.fn();
    }
    vi.stubGlobal('document', fakeDocument);
    vi.stubGlobal('MutationObserver', FakeMutationObserver);

    const createdAddons: ReturnType<typeof createFakeWebglAddon>[] = [];
    const createWebglAddon = vi.fn(() => {
      const addon = createFakeWebglAddon();
      createdAddons.push(addon);
      return addon;
    });

    const poolKey = 'terminal:webgl:ownership';
    const acquireOpts = {
      cwd: '~/code/ello',
      branch: 'dev',
      offlineMock: true,
      terminalPrefs: getPrefsState().terminal,
      supportsXterm: true,
      createWebglAddon,
    };

    acquirePtyEntry(poolKey, acquireOpts);

    const hostA = createFakeDomNode() as unknown as HTMLElement;
    const hostB = createFakeDomNode() as unknown as HTMLElement;
    const listenerOld = { onLogsChange: vi.fn() };
    const listenerNew = { onLogsChange: vi.fn() };

    // 1. hostA mounts and activates WebGL
    const snapA = attachPtyEntry(poolKey, hostA, listenerOld);
    expect(snapA?.webglActive).toBe(true);
    expect(createWebglAddon).toHaveBeenCalledTimes(1);

    // 2. hostB takes over the same poolKey before hostA's effect cleanup runs
    const snapB = attachPtyEntry(poolKey, hostB, listenerNew);
    expect(snapB?.webglActive).toBe(true);
    expect(createWebglAddon).toHaveBeenCalledTimes(1);

    // 3. Stale hostA cleanup detaches -> MUST NOT kill hostB's active WebGL or DOM mount
    detachPtyEntry(poolKey, hostA, listenerOld);
    detachPtyEntry(poolKey, null, listenerOld);
    expect(createdAddons[0]?.dispose).not.toHaveBeenCalled();
    expect(acquirePtyEntry(poolKey, acquireOpts).webglActive).toBe(true);
    expect(
      (hostB as unknown as ReturnType<typeof createFakeDomNode>).children,
    ).toHaveLength(1);

    // 4. Legitimate hostB detach releases WebGL and removes container cleanly
    detachPtyEntry(poolKey, hostB, listenerNew);
    expect(createdAddons[0]?.dispose).toHaveBeenCalledTimes(1);
    expect(acquirePtyEntry(poolKey, acquireOpts).webglActive).toBe(false);
    expect(
      (hostB as unknown as ReturnType<typeof createFakeDomNode>).children,
    ).toHaveLength(0);
  });

  it('supports ghostty-web feature flag hot-switching, silent WASM failure fallback, and async unmount WASM disposal', async () => {
    const fakeDocument = {
      documentElement: {},
      createElement: () => createFakeDomNode(),
    };
    class FakeMutationObserver {
      observe = vi.fn();
      disconnect = vi.fn();
    }
    vi.stubGlobal('document', fakeDocument);
    vi.stubGlobal('MutationObserver', FakeMutationObserver);

    const ghosttyDisposes: ReturnType<typeof vi.fn>[] = [];
    const createMockGhosttyMod = (
      shouldFail = false,
    ): GhosttyWebModuleLike => ({
      init: vi.fn(async () => {
        if (shouldFail) throw new Error('WASM blocked by CSP');
        await Promise.resolve();
      }),
      FitAddon: class {
        activate = vi.fn();
        fit = vi.fn();
        dispose = vi.fn();
      },
      Terminal: class {
        cols = 90;
        rows = 28;
        options = {};
        open = vi.fn();
        write = vi.fn();
        clear = vi.fn();
        focus = vi.fn();
        loadAddon = vi.fn();
        getSelection = vi.fn(() => '');
        onData = vi.fn(() => ({ dispose: vi.fn() }));
        onSelectionChange = vi.fn(() => ({ dispose: vi.fn() }));
        attachCustomKeyEventHandler = vi.fn();
        dispose = (() => {
          const spy = vi.fn();
          ghosttyDisposes.push(spy);
          return spy;
        })();
      },
    });

    const onDisconnectPty = vi.fn();
    const onRendererChange = vi.fn();
    const basePrefs = getPrefsState().terminal;

    // 1. Default xterm mount -> hot-switch to ghostty without killing backend PTY
    acquirePtyEntry('terminal:ghostty:switch', {
      cwd: '~/code/ello',
      branch: 'dev',
      offlineMock: true,
      onDisconnectPty,
      terminalPrefs: { ...basePrefs, terminalRenderer: 'xterm' },
      supportsXterm: true,
      loadGhosttyModule: () => Promise.resolve(createMockGhosttyMod(false)),
    });
    const host = createFakeDomNode() as unknown as HTMLElement;
    const snapXterm = attachPtyEntry('terminal:ghostty:switch', host, {
      onRendererChange,
    });
    expect(snapXterm?.activeBackend).toBe('xterm');

    syncPtyEntryPrefs(
      'terminal:ghostty:switch',
      { ...basePrefs, terminalRenderer: 'ghostty' },
      false,
    );
    for (let i = 0; i < 6; i += 1) {
      await Promise.resolve();
    }

    expect(onRendererChange).toHaveBeenLastCalledWith('ghostty', true);
    expect(onDisconnectPty).not.toHaveBeenCalled();

    // Destroying entry releases ghostty WASM instance
    destroyPtyEntry('terminal:ghostty:switch');
    expect(ghosttyDisposes[0]).toHaveBeenCalledTimes(1);

    // 2. WASM init failure silently falls back to xterm with 0 console.error
    const consoleErrorSpy = vi
      .spyOn(console, 'error')
      .mockImplementation(() => undefined);
    const onFallbackRenderer = vi.fn();
    acquirePtyEntry('terminal:ghostty:fallback', {
      cwd: '~/code/ello',
      branch: 'dev',
      offlineMock: true,
      terminalPrefs: { ...basePrefs, terminalRenderer: 'ghostty' },
      supportsXterm: true,
      loadGhosttyModule: () => Promise.resolve(createMockGhosttyMod(true)),
    });
    attachPtyEntry(
      'terminal:ghostty:fallback',
      createFakeDomNode() as unknown as HTMLElement,
      {
        onRendererChange: onFallbackRenderer,
      },
    );
    for (let i = 0; i < 6; i += 1) {
      await Promise.resolve();
    }

    expect(onFallbackRenderer).toHaveBeenLastCalledWith('xterm', true);
    expect(consoleErrorSpy).not.toHaveBeenCalled();
    consoleErrorSpy.mockRestore();
  });

  it('resolves attached backend terminal IDs accurately and supports preserveBackend view-only close', async () => {
    expect(
      resolveAttachedBackendTerminalId('term_01J9STAGE99', 'bot_dev'),
    ).toBe('term_01J9STAGE99');
    expect(
      resolveAttachedBackendTerminalId('term:term_stage_1', 'bot_dev'),
    ).toBe('term_stage_1');
    expect(
      resolveAttachedBackendTerminalId('term_bot_dev_m9abc12', 'bot_dev'),
    ).toBeNull();
    expect(
      resolveAttachedBackendTerminalId('term_default_m9abc12', 'bot_dev'),
    ).toBeNull();
    expect(
      resolveAttachedBackendTerminalId('term:local_bot_dev_1', 'bot_dev'),
    ).toBeNull();

    const onDisconnectPty = vi.fn();
    acquirePtyEntry('terminal:attached:pane-1', {
      cwd: '~/code/ello',
      branch: 'dev',
      connectPty: () =>
        Promise.resolve({
          wsUrl: 'ws://127.0.0.1:8765/v1/terminals/term_01J9STAGE99/ws',
          terminalId: 'term_01J9STAGE99',
        }),
      onDisconnectPty,
      terminalPrefs: getPrefsState().terminal,
      supportsXterm: false,
    });
    await vi.runOnlyPendingTimersAsync();

    // Closing view only preserves the backend Agent PTY process
    expect(
      destroyPtyEntriesByPrefix('terminal:attached', undefined, {
        preserveBackend: true,
      }),
    ).toBe(1);
    expect(hasPtyPoolEntry('terminal:attached:pane-1')).toBe(false);
    expect(onDisconnectPty).not.toHaveBeenCalled();
  });

  it('does not kill backend PTY when preserveBackend destroy races with an in-flight connectPty promise', async () => {
    const onDisconnectPty = vi.fn();
    const deferred: {
      resolve?: (value: { wsUrl: string; terminalId: string }) => void;
    } = {};
    const pendingConnect = new Promise<{ wsUrl: string; terminalId: string }>(
      (resolve) => {
        deferred.resolve = resolve;
      },
    );

    acquirePtyEntry('terminal:inflight:pane-1', {
      cwd: '~/code/ello',
      branch: 'dev',
      connectPty: () => pendingConnect,
      onDisconnectPty,
      terminalPrefs: getPrefsState().terminal,
      supportsXterm: false,
    });

    // User clicks "Close view only" before stream-ticket / connectPty resolves
    expect(
      destroyPtyEntry('terminal:inflight:pane-1', onDisconnectPty, {
        preserveBackend: true,
      }),
    ).toBe(true);
    expect(hasPtyPoolEntry('terminal:inflight:pane-1')).toBe(false);

    // In-flight connect resolves afterwards -> MUST NOT call onDisconnectPty
    deferred.resolve?.({
      wsUrl: 'ws://127.0.0.1:8765/v1/terminals/term_01JINFLIGHT/ws',
      terminalId: 'term_01JINFLIGHT',
    });
    for (let i = 0; i < 4; i += 1) {
      await Promise.resolve();
    }
    expect(onDisconnectPty).not.toHaveBeenCalled();
  });

  it('skips cloning logs and onLogsChange when xterm canvas is mounted while mirroring stripped text via throttled imperative callback', () => {
    const fakeDocument = {
      documentElement: {},
      createElement: () => createFakeDomNode(),
    };
    class FakeMutationObserver {
      observe = vi.fn();
      disconnect = vi.fn();
    }
    vi.stubGlobal('document', fakeDocument);
    vi.stubGlobal('MutationObserver', FakeMutationObserver);
    vi.stubGlobal('navigator', { userAgent: 'Mozilla/5.0' });

    const onLogsChange = vi.fn();
    const mirroredTexts: string[] = [];

    acquirePtyEntry('terminal:mounted-no-logs:pane-1', {
      cwd: '~/code/ello',
      branch: 'dev',
      wsUrl: 'ws://127.0.0.1:8765/v1/terminals/term_mounted/ws?ticket=ok',
      terminalPrefs: getPrefsState().terminal,
      supportsXterm: true,
      createWebglAddon: () => createFakeWebglAddon(),
    });

    const host = createFakeDomNode() as unknown as HTMLElement;
    const snap = attachPtyEntry('terminal:mounted-no-logs:pane-1', host, {
      onLogsChange,
      onLogMirrorText: (text) => {
        mirroredTexts.push(text);
      },
    });
    expect(snap?.xtermMounted).toBe(true);

    const ws = FakeWebSocket.instances[FakeWebSocket.instances.length - 1];
    ws?.emitOpen();
    ws?.emitBinaryMessage('\x1b[32mchunk-1\x1b[0m\r\n');
    ws?.emitBinaryMessage('chunk-2\r\n');
    ws?.emitBinaryMessage('ELLO_PTY_42_PASSED\r\n');

    // WebGL/xterm 已挂载时，严禁每帧克隆日志数组触发 React setLogs 重渲染
    expect(onLogsChange).not.toHaveBeenCalled();

    // 节流刷盘后命令式回调收到去 ANSI 后的完整可读输出
    vi.advanceTimersByTime(100);
    expect(mirroredTexts.length).toBeGreaterThanOrEqual(1);
    expect(mirroredTexts.at(-1)).toContain('chunk-1');
    expect(mirroredTexts.at(-1)).toContain('ELLO_PTY_42_PASSED');
    expect(mirroredTexts.at(-1)).not.toContain('\x1b[');

    // 切走再切回时 snapshot 仍保留最新纯文本镜像，且 logs 数组未发生任何无效克隆
    detachPtyEntry('terminal:mounted-no-logs:pane-1', host, {});
    const reSnap = attachPtyEntry('terminal:mounted-no-logs:pane-1', host, {
      onLogsChange,
    });
    expect(reSnap?.logs).toEqual([]);
    expect(reSnap?.hasOutput).toBe(true);
    expect(reSnap?.logMirrorText).toContain('ELLO_PTY_42_PASSED');
  });
});
