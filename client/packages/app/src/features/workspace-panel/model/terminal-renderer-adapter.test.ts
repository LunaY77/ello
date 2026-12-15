import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('@xterm/xterm', () => {
  class MockXTerm {
    options: Record<string, unknown> = {};
    rows = 24;
    cols = 80;
    opened = false;
    disposed = false;
    loadAddon = vi.fn(
      (addon: { activate: (term: unknown) => void; dispose: () => void }) => {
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
    write = vi.fn((_data: string, cb?: () => void) => {
      cb?.();
    });
    clear = vi.fn();
    focus = vi.fn();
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
    findNext = vi.fn(() => false);
    findPrevious = vi.fn(() => false);
    clearDecorations = vi.fn();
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
  createGhosttyRendererAdapter,
  resetGhosttyLoaderForTest,
  resolveTerminalRendererAdapter,
  supportsGhosttyWasmRuntime,
  type GhosttyTerminalInstanceLike,
  type GhosttyWebModuleLike,
} from './terminal-renderer-adapter';

import { DEFAULT_TERMINAL_PREFS } from '@/store/prefs';

function createFakeGhosttyModule(opts?: {
  lines?: string[];
  initError?: Error;
}) {
  const lines = opts?.lines ?? [
    'hello world foo',
    'second line FOO bar',
    'third line src/index.ts:42 https://example.com',
  ];
  const createdTerms: Array<
    GhosttyTerminalInstanceLike & {
      triggerData: (chunk: string) => void;
      triggerKeyEvent: (ev: KeyboardEvent) => boolean;
      setThemeSpy: ReturnType<typeof vi.fn>;
      renderSpy: ReturnType<typeof vi.fn>;
      disposeSpy: ReturnType<typeof vi.fn>;
      fitSpy: ReturnType<typeof vi.fn>;
      fitDisposeSpy: ReturnType<typeof vi.fn>;
      selectSpy: ReturnType<typeof vi.fn>;
      scrollToLineSpy: ReturnType<typeof vi.fn>;
      clearSelectionSpy: ReturnType<typeof vi.fn>;
    }
  > = [];

  const init = vi.fn(async () => {
    if (opts?.initError) {
      throw opts.initError;
    }
    await Promise.resolve();
  });

  const fitSpy = vi.fn();
  const fitDisposeSpy = vi.fn();

  class FakeFitAddon {
    activate = vi.fn();
    fit = fitSpy;
    dispose = fitDisposeSpy;
  }

  class FakeGhosttyTerminal implements GhosttyTerminalInstanceLike {
    cols = 100;
    rows = 30;
    viewportY = 0;
    options: GhosttyTerminalInstanceLike['options'];
    wasmTerm = { handle: 1 };
    setThemeSpy = vi.fn();
    renderSpy = vi.fn();
    renderer = {
      setTheme: this.setThemeSpy,
      render: this.renderSpy,
    };
    disposeSpy = vi.fn();
    fitSpy = fitSpy;
    fitDisposeSpy = fitDisposeSpy;
    selectSpy = vi.fn();
    scrollToLineSpy = vi.fn();
    clearSelectionSpy = vi.fn();
    private dataListeners: Array<(data: string) => void> = [];
    private keyHandler: ((event: KeyboardEvent) => boolean) | null = null;
    private selection = 'selected ghostty text';

    buffer = {
      active: {
        get length() {
          return lines.length;
        },
        getLine: (y: number) => {
          const text = lines[y];
          if (text === undefined) return undefined;
          return {
            translateToString: () => text,
          };
        },
      },
    };

    constructor(initOpts?: GhosttyTerminalInstanceLike['options']) {
      this.options = { ...(initOpts ?? {}) };
      createdTerms.push(this);
    }

    open = vi.fn();
    write = vi.fn((_data: string | Uint8Array, cb?: () => void) => {
      cb?.();
    });
    clear = vi.fn();
    focus = vi.fn();
    loadAddon = vi.fn((addon: { activate: (term: unknown) => void }) => {
      addon.activate(this);
    });
    getSelection = vi.fn(() => this.selection);
    clearSelection = this.clearSelectionSpy;
    select = this.selectSpy;
    scrollToLine = this.scrollToLineSpy;
    onData = vi.fn((listener: (data: string) => void) => {
      this.dataListeners.push(listener);
      return { dispose: vi.fn() };
    });
    onSelectionChange = vi.fn(() => ({ dispose: vi.fn() }));
    attachCustomKeyEventHandler = vi.fn(
      (handler: (event: KeyboardEvent) => boolean) => {
        this.keyHandler = handler;
      },
    );
    registerLinkProvider = vi.fn();
    dispose = this.disposeSpy;

    triggerData(chunk: string): void {
      for (const listener of this.dataListeners) {
        listener(chunk);
      }
    }

    triggerKeyEvent(ev: KeyboardEvent): boolean {
      return this.keyHandler ? this.keyHandler(ev) : false;
    }
  }

  const mod: GhosttyWebModuleLike = {
    init,
    Terminal: FakeGhosttyTerminal,
    FitAddon: FakeFitAddon,
  };

  return { mod, init, createdTerms };
}

beforeEach(() => {
  resetGhosttyLoaderForTest();
});

afterEach(() => {
  resetGhosttyLoaderForTest();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe('TerminalRendererAdapter (xterm default + ghostty-web feature flag)', () => {
  it('stays on xterm synchronously by default without invoking ghostty loader', async () => {
    const loadGhosttyModule = vi.fn();
    const adapter = await resolveTerminalRendererAdapter({
      requestedBackend: 'xterm',
      prefs: DEFAULT_TERMINAL_PREFS,
      prefersReducedMotion: false,
      theme: { background: '#17171a', foreground: '#ededef' },
      onData: vi.fn(),
      onSelectionChange: vi.fn(),
      loadGhosttyModule,
    });

    expect(adapter.backend).toBe('xterm');
    expect(loadGhosttyModule).not.toHaveBeenCalled();
    adapter.dispose();
  });

  it('silently falls back to xterm with 0 console.error when runtime lacks WebAssembly or is jsdom', async () => {
    const consoleErrorSpy = vi
      .spyOn(console, 'error')
      .mockImplementation(() => undefined);

    vi.stubGlobal('navigator', { userAgent: 'Mozilla/5.0 jsdom/30.0.0' });
    expect(supportsGhosttyWasmRuntime()).toBe(false);

    const onFallbackToXterm = vi.fn();
    const adapter = await resolveTerminalRendererAdapter({
      requestedBackend: 'ghostty',
      prefs: { ...DEFAULT_TERMINAL_PREFS, terminalRenderer: 'ghostty' },
      prefersReducedMotion: false,
      theme: {},
      onData: vi.fn(),
      onSelectionChange: vi.fn(),
      onFallbackToXterm,
    });

    expect(adapter.backend).toBe('xterm');
    expect(onFallbackToXterm).toHaveBeenCalledWith('unsupported-env');
    expect(consoleErrorSpy).not.toHaveBeenCalled();
    adapter.dispose();
  });

  it('silently falls back to xterm with 0 console.error when ghostty WASM init fails (e.g. CSP block)', async () => {
    const consoleErrorSpy = vi
      .spyOn(console, 'error')
      .mockImplementation(() => undefined);

    const { mod } = createFakeGhosttyModule({
      initError: new Error('Refused to compile WebAssembly under CSP'),
    });
    const onFallbackToXterm = vi.fn();

    const adapter = await resolveTerminalRendererAdapter({
      requestedBackend: 'ghostty',
      prefs: { ...DEFAULT_TERMINAL_PREFS, terminalRenderer: 'ghostty' },
      prefersReducedMotion: false,
      theme: {},
      onData: vi.fn(),
      onSelectionChange: vi.fn(),
      loadGhosttyModule: () => Promise.resolve(mod),
      onFallbackToXterm,
    });

    expect(adapter.backend).toBe('xterm');
    expect(onFallbackToXterm).toHaveBeenCalledWith('wasm-init-failed');
    expect(consoleErrorSpy).not.toHaveBeenCalled();
    adapter.dispose();
  });

  it('wires ghostty-web theme sync without console.warn, inverted key handler, buffer search, and idempotent WASM disposal', () => {
    const consoleWarnSpy = vi
      .spyOn(console, 'warn')
      .mockImplementation(() => undefined);
    const onData = vi.fn();
    const onSearchResults = vi.fn();
    const { mod, createdTerms } = createFakeGhosttyModule();

    const adapter = createGhosttyRendererAdapter(mod, {
      prefs: { ...DEFAULT_TERMINAL_PREFS, terminalRenderer: 'ghostty' },
      prefersReducedMotion: false,
      theme: { background: '#fafafa', foreground: '#0f1012' },
      onData,
      onSelectionChange: vi.fn(),
      onSearchResults,
      // xterm 约定：返回 false 拦截 Cmd+F，返回 true 放行普通按键
      customKeyEventHandler: (ev) => ev.key !== 'f',
    });

    expect(adapter.backend).toBe('ghostty');
    const host = {} as HTMLElement;
    adapter.open(host);

    const term = createdTerms[0];
    expect(term).toBeDefined();
    if (!term) return;

    // 1. Light -> Dark 主题切换走 CanvasRenderer.setTheme + 全量重绘，零 console.warn
    const darkTheme = { background: '#17171a', foreground: '#ededef' };
    adapter.setTheme(darkTheme);
    expect(term.setThemeSpy).toHaveBeenCalledWith(darkTheme);
    expect(term.renderSpy).toHaveBeenCalled();
    expect(consoleWarnSpy).not.toHaveBeenCalled();

    // 2. 输入透传 + 自定义按键极性反转（ghostty 返回 true 表示拦截）
    term.triggerData('ls -la\r');
    expect(onData).toHaveBeenCalledWith('ls -la\r');
    expect(term.triggerKeyEvent({ key: 'f' } as KeyboardEvent)).toBe(true);
    expect(term.triggerKeyEvent({ key: 'a' } as KeyboardEvent)).toBe(false);

    // 3. 缓冲区搜索（大小写不敏感 / 敏感 / 正则 / 循环翻页）
    expect(
      adapter.findNext('foo', { caseSensitive: false, regex: false }),
    ).toBe(true);
    expect(onSearchResults).toHaveBeenLastCalledWith(0, 2);
    expect(term.selectSpy).toHaveBeenLastCalledWith(12, 0, 3);

    expect(
      adapter.findNext('foo', { caseSensitive: false, regex: false }),
    ).toBe(true);
    expect(onSearchResults).toHaveBeenLastCalledWith(1, 2);
    expect(term.selectSpy).toHaveBeenLastCalledWith(12, 1, 3);

    expect(
      adapter.findPrevious('foo', { caseSensitive: false, regex: false }),
    ).toBe(true);
    expect(onSearchResults).toHaveBeenLastCalledWith(0, 2);

    expect(adapter.findNext('FOO', { caseSensitive: true, regex: false })).toBe(
      true,
    );
    expect(onSearchResults).toHaveBeenLastCalledWith(0, 1);

    adapter.clearSearchDecorations();
    expect(term.clearSelectionSpy).toHaveBeenCalled();

    // 4. Fit & Prefs 实时同步
    expect(adapter.fit()).toEqual({ cols: 100, rows: 30 });
    expect(
      adapter.applyPrefs(
        {
          ...DEFAULT_TERMINAL_PREFS,
          fontSize: 16,
          terminalRenderer: 'ghostty',
        },
        false,
      ),
    ).toEqual({ geometryChanged: true });
    expect(adapter.getSelection()).toBe('selected ghostty text');

    // 5. 幂等释放 WASM 实例与 FitAddon（防重复 dispose 或泄漏）
    adapter.dispose();
    adapter.dispose();
    expect(term.fitDisposeSpy).toHaveBeenCalledTimes(1);
    expect(term.disposeSpy).toHaveBeenCalledTimes(1);
  });
});
