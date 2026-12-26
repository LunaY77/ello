import { act, screen, waitFor } from '@testing-library/react';
import { Profiler } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('@xterm/xterm', () => {
  class MockXTerm {
    options: Record<string, unknown> = {};
    rows = 24;
    cols = 80;
    element: HTMLElement | undefined;

    loadAddon = vi.fn((addon: { activate: (term: unknown) => void }) => {
      addon.activate(this);
    });
    registerLinkProvider = vi.fn(() => ({ dispose: vi.fn() }));
    onSelectionChange = vi.fn(() => ({ dispose: vi.fn() }));
    onData = vi.fn(() => ({ dispose: vi.fn() }));
    attachCustomKeyEventHandler = vi.fn();
    open = vi.fn((parent: HTMLElement) => {
      const root = document.createElement('div');
      root.className = 'xterm';
      parent.appendChild(root);
      this.element = root;
    });
    write = vi.fn((_data: string, cb?: () => void) => {
      cb?.();
    });
    clear = vi.fn();
    focus = vi.fn();
    refresh = vi.fn();
    getSelection = vi.fn(() => '');
    dispose = vi.fn();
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
    clearDecorations = vi.fn();
    findNext = vi.fn(() => false);
    findPrevious = vi.fn(() => false);
  },
}));

vi.mock('@xterm/addon-web-links', () => ({
  WebLinksAddon: class MockWebLinksAddon {
    activate = vi.fn();
    dispose = vi.fn();
  },
}));

vi.mock('@xterm/addon-webgl', () => ({
  WebglAddon: class MockWebglAddon {
    activate = vi.fn();
    dispose = vi.fn();
    onContextLoss = vi.fn(() => ({ dispose: vi.fn() }));
  },
}));

import { destroyAllPtyEntries } from '../model/pty-pool';

import { PtyTerminalPane } from './PtyTerminalPane';

import { renderWithProviders } from '@/testing/RenderWithProviders';

class FakeTerminalWebSocket {
  static readonly CONNECTING = 0;
  static readonly OPEN = 1;
  static readonly CLOSING = 2;
  static readonly CLOSED = 3;
  static instances: FakeTerminalWebSocket[] = [];

  readyState = FakeTerminalWebSocket.CONNECTING;
  binaryType = 'blob';
  readonly sent: string[] = [];
  private readonly listeners = new Map<
    string,
    Array<(event?: unknown) => void>
  >();

  constructor(public readonly url: string) {
    FakeTerminalWebSocket.instances.push(this);
  }

  addEventListener(type: string, cb: (event?: unknown) => void): void {
    const bucket = this.listeners.get(type) ?? [];
    bucket.push(cb);
    this.listeners.set(type, bucket);
  }

  send(data: string): void {
    this.sent.push(data);
  }

  close(): void {
    this.readyState = FakeTerminalWebSocket.CLOSED;
  }

  emitOpen(): void {
    this.readyState = FakeTerminalWebSocket.OPEN;
    for (const cb of this.listeners.get('open') ?? []) {
      cb();
    }
  }

  emitBinary(text: string): void {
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

describe('PtyTerminalPane mounted xterm/WebGL accessible log mirror', () => {
  const originalUserAgent = navigator.userAgent;

  beforeEach(() => {
    destroyAllPtyEntries();
    FakeTerminalWebSocket.instances = [];
    vi.stubGlobal('WebSocket', FakeTerminalWebSocket);
    vi.stubGlobal(
      'ResizeObserver',
      class FakeResizeObserver {
        observe = vi.fn();
        disconnect = vi.fn();
        unobserve = vi.fn();
      },
    );
    Object.defineProperty(navigator, 'userAgent', {
      configurable: true,
      value: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/136.0.0.0',
    });
  });

  afterEach(() => {
    destroyAllPtyEntries();
    Object.defineProperty(navigator, 'userAgent', {
      configurable: true,
      value: originalUserAgent,
    });
    vi.unstubAllGlobals();
  });

  it('mirrors PTY output into [role="log"] with zero React re-renders while xterm/WebGL is mounted (pooled mode)', async () => {
    const onRender = vi.fn();

    renderWithProviders(
      <Profiler id="pty-pooled" onRender={onRender}>
        <PtyTerminalPane
          paneId="pane-webgl-pool"
          poolKey="terminal:webgl-mirror:pane-1"
          cwd="/Users/dev/ello"
          branch="dev"
          wsUrl="ws://127.0.0.1:18421/v1/terminals/term_pool_mirror/ws?ticket=t1"
        />
      </Profiler>,
    );

    const ws = FakeTerminalWebSocket.instances[0];
    expect(ws).toBeDefined();
    act(() => {
      ws?.emitOpen();
    });

    await waitFor(() => {
      expect(
        document.querySelector('[data-pty-pane="pane-webgl-pool"]'),
      ).toHaveAttribute('data-terminal-backend', 'xterm');
    });

    // 记录进入稳定挂载态后的渲染基线，之后高频吐出 20 帧 PTY 数据须严格 0 次 React 重渲染
    const rendersBeforeBurst = onRender.mock.calls.length;

    for (let i = 0; i < 19; i += 1) {
      ws?.emitBinary(`\x1b[36m[frame-${i}]\x1b[0m output line\r\n`);
    }
    ws?.emitBinary('\x1b]7;file://local/ello\x07ELLO_PTY_42_PASSED\r\n');

    const logRegion = screen.getByRole('log');
    await waitFor(() => {
      expect(logRegion.textContent).toMatch(/\S/);
      expect(logRegion.textContent).toContain('ELLO_PTY_42_PASSED');
    });
    expect(logRegion.textContent).toContain('[frame-0] output line');
    expect(logRegion.textContent).not.toContain('\x1b[');
    expect(onRender.mock.calls.length).toBe(rendersBeforeBurst);
  });

  it('mirrors PTY output into [role="log"] with zero React re-renders in non-pooled mode as well', async () => {
    const onRender = vi.fn();

    renderWithProviders(
      <Profiler id="pty-direct" onRender={onRender}>
        <PtyTerminalPane
          paneId="pane-webgl-direct"
          cwd="/Users/dev/ello"
          branch="dev"
          wsUrl="ws://127.0.0.1:18421/v1/terminals/term_direct_mirror/ws?ticket=t2"
        />
      </Profiler>,
    );

    await waitFor(() => {
      expect(
        document.querySelector('[data-pty-pane="pane-webgl-direct"]'),
      ).toHaveAttribute('data-terminal-backend', 'xterm');
    });

    const ws = FakeTerminalWebSocket.instances.at(-1);
    expect(ws).toBeDefined();
    act(() => {
      ws?.emitOpen();
    });

    const rendersBeforeBurst = onRender.mock.calls.length;

    for (let i = 0; i < 12; i += 1) {
      ws?.emitBinary(`\x1b[32mdirect-${i}\x1b[0m\r\n`);
    }
    ws?.emitBinary('DIRECT_MIRROR_OK\r\n');

    const logRegion = screen.getByRole('log');
    await waitFor(() => {
      expect(logRegion.textContent).toContain('DIRECT_MIRROR_OK');
    });
    expect(logRegion.textContent).toContain('direct-0');
    expect(logRegion.textContent).not.toContain('\x1b[');
    expect(onRender.mock.calls.length).toBe(rendersBeforeBurst);
  });
});
