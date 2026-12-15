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
  type GhosttySelectionManagerLike,
  type GhosttyTerminalInstanceLike,
  type GhosttyWebModuleLike,
} from './terminal-renderer-adapter';

import { DEFAULT_TERMINAL_PREFS } from '@/store/prefs';

interface RegisteredLinkProvider {
  provideLinks: (
    y: number,
    callback: (
      links:
        | {
            text: string;
            range: {
              start: { x: number; y: number };
              end: { x: number; y: number };
            };
            activate: (event: MouseEvent) => void;
          }[]
        | undefined,
    ) => void,
  ) => void;
}

function createFakeGhosttyModule(opts?: {
  lines?: string[];
  rows?: number;
  cols?: number;
  initError?: Error;
}) {
  const initialLines = opts?.lines ?? [
    'hello world foo',
    'second line FOO bar',
    'third line src/index.ts:42 https://example.com',
  ];
  const defaultRows = opts?.rows ?? 30;
  const defaultCols = opts?.cols ?? 100;

  const createdTerms: Array<
    GhosttyTerminalInstanceLike & {
      opened: boolean;
      writtenChunks: string[];
      registeredProviders: RegisteredLinkProvider[];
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

  class FakeBuiltInUrlProvider {
    static URL_REGEX = /https?:\/\/\S+/gi;
    dispose = vi.fn();
  }

  class FakeGhosttyTerminal implements GhosttyTerminalInstanceLike {
    cols: number;
    rows: number;
    viewportY = 0;
    opened = false;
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
    scrollToLineSpy = vi.fn((line: number) => {
      const sb = this.getScrollbackLength();
      this.viewportY = Math.max(0, Math.min(sb, line));
    });
    clearSelectionSpy = vi.fn(() => {
      this.selectionManager.selectionStart = null;
      this.selectionManager.selectionEnd = null;
    });
    writtenChunks: string[] = [];
    registeredProviders: RegisteredLinkProvider[] = [];
    linkDetector: GhosttyTerminalInstanceLike['linkDetector'] = undefined;
    selectionManager: GhosttySelectionManagerLike = {
      selectionStart: null,
      selectionEnd: null,
      markCurrentSelectionDirty: vi.fn(),
      selectionChangedEmitter: {
        fire: () => {
          for (const listener of this.selectionListeners) {
            listener();
          }
        },
      },
    };
    private lines = [...initialLines];
    private dataListeners: Array<(data: string) => void> = [];
    private selectionListeners: Array<() => void> = [];
    private keyHandler: ((event: KeyboardEvent) => boolean) | null = null;

    buffer = {
      active: {
        get length() {
          return initialLines.length;
        },
        getLine: (y: number) => {
          const text = this.lines[y];
          if (text === undefined) return undefined;
          return {
            translateToString: () => text,
          };
        },
      },
    };

    constructor(initOpts?: {
      cols?: number;
      rows?: number;
      cursorBlink?: boolean;
      cursorStyle?: 'block' | 'underline' | 'bar';
      theme?: GhosttyTerminalInstanceLike['options']['theme'];
      scrollback?: number;
      fontSize?: number;
      fontFamily?: string;
      convertEol?: boolean;
    }) {
      this.cols = initOpts?.cols ?? defaultCols;
      this.rows = initOpts?.rows ?? defaultRows;
      this.options = { ...(initOpts ?? {}) };
      createdTerms.push(this);
    }

    getScrollbackLength = (): number =>
      Math.max(0, this.lines.length - this.rows);

    open = vi.fn(() => {
      this.opened = true;
      // 模拟真实 ghostty-web@0.4.0 在 open() 后初始化 linkDetector 与内置 UrlRegexProvider
      this.linkDetector = {
        providers: [new FakeBuiltInUrlProvider()],
        invalidateCache: vi.fn(),
      };
    });

    write = vi.fn((data: string | Uint8Array, cb?: () => void) => {
      const text =
        typeof data === 'string' ? data : new TextDecoder().decode(data);
      this.writtenChunks.push(text);
      cb?.();
    });

    clear = vi.fn();
    focus = vi.fn();
    loadAddon = vi.fn((addon: { activate: (term: unknown) => void }) => {
      addon.activate(this);
    });

    getSelection = vi.fn(() => {
      const start = this.selectionManager.selectionStart;
      const end = this.selectionManager.selectionEnd;
      if (!start || !end) return '';
      if (start.absoluteRow === end.absoluteRow) {
        const rowText = this.lines[start.absoluteRow] ?? '';
        return rowText.slice(start.col, end.col + 1);
      }
      return '';
    });

    clearSelection = this.clearSelectionSpy;
    select = this.selectSpy;
    scrollToLine = this.scrollToLineSpy;
    onData = vi.fn((listener: (data: string) => void) => {
      this.dataListeners.push(listener);
      return { dispose: vi.fn() };
    });
    onSelectionChange = vi.fn((listener: () => void) => {
      this.selectionListeners.push(listener);
      return { dispose: vi.fn() };
    });
    attachCustomKeyEventHandler = vi.fn(
      (handler: (event: KeyboardEvent) => boolean) => {
        this.keyHandler = handler;
      },
    );
    // 严格复刻真实 ghostty-web@0.4.0 约束：未 open() 前调用 registerLinkProvider 必抛同名错误
    registerLinkProvider = vi.fn((provider: RegisteredLinkProvider) => {
      if (!this.opened || !this.linkDetector) {
        throw new Error(
          'Terminal must be opened before registering link providers',
        );
      }
      this.registeredProviders.push(provider);
    });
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

  it('registers link provider strictly after open(), guards plain clicks, rebuilds on real theme changes, and disposes cleanly', () => {
    const consoleWarnSpy = vi
      .spyOn(console, 'warn')
      .mockImplementation(() => undefined);
    const onData = vi.fn();
    const onOpenUrl = vi.fn();
    const onOpenFile = vi.fn();
    const onSearchResults = vi.fn();
    const { mod, createdTerms } = createFakeGhosttyModule();

    const lightTheme = { background: '#fafafa', foreground: '#0f1012' };
    const darkTheme = { background: '#17171a', foreground: '#ededef' };

    // 构造阶段绝不能在 open() 前调用 registerLinkProvider（真实 ghostty-web 必抛错）
    const adapter = createGhosttyRendererAdapter(mod, {
      prefs: { ...DEFAULT_TERMINAL_PREFS, terminalRenderer: 'ghostty' },
      prefersReducedMotion: false,
      theme: lightTheme,
      onData,
      onSelectionChange: vi.fn(),
      onOpenUrl,
      onOpenFile,
      onSearchResults,
      customKeyEventHandler: (ev) => ev.key !== 'f',
    });

    expect(adapter.backend).toBe('ghostty');
    const firstTerm = createdTerms[0];
    expect(firstTerm).toBeDefined();
    if (!firstTerm) return;
    expect(firstTerm.registeredProviders).toHaveLength(0);

    const host = {
      innerHTML: '',
      clientWidth: 0,
      clientHeight: 0,
    } as unknown as HTMLElement;
    adapter.open(host);
    expect(firstTerm.opened).toBe(true);
    expect(firstTerm.registeredProviders).toHaveLength(1);
    // 已移除内置 UrlRegexProvider 避免与 onOpenUrl 重复触发
    expect(firstTerm.linkDetector?.providers).toHaveLength(0);

    // 验证链接点击修饰键语义：普通单击不激活，Ctrl/Cmd+Click 精准激活
    let providedLinks:
      | {
          text: string;
          range: {
            start: { x: number; y: number };
            end: { x: number; y: number };
          };
          activate: (event: MouseEvent) => void;
        }[]
      | undefined;
    firstTerm.registeredProviders[0]?.provideLinks(2, (links) => {
      providedLinks = links;
    });
    expect(providedLinks?.map((l) => l.text)).toEqual([
      'https://example.com',
      'src/index.ts:42',
    ]);
    // 普通单击绝不误打开链接
    providedLinks?.[0]?.activate({
      ctrlKey: false,
      metaKey: false,
    } as MouseEvent);
    providedLinks?.[1]?.activate({
      ctrlKey: false,
      metaKey: false,
    } as MouseEvent);
    expect(onOpenUrl).not.toHaveBeenCalled();
    expect(onOpenFile).not.toHaveBeenCalled();
    // Cmd/Ctrl+Click 正常打开
    providedLinks?.[0]?.activate({
      ctrlKey: true,
      metaKey: false,
    } as MouseEvent);
    providedLinks?.[1]?.activate({
      ctrlKey: false,
      metaKey: true,
    } as MouseEvent);
    expect(onOpenUrl).toHaveBeenCalledWith('https://example.com');
    expect(onOpenFile).toHaveBeenCalledWith('src/index.ts', 42);

    // 写入输出并验证相同主题 setTheme 为幂等 no-op（不触发多余重建）
    adapter.write('HELLO_ASCII \x1b[32mGREEN_OK\x1b[0m\r\n');
    adapter.setTheme({ ...lightTheme });
    expect(createdTerms).toHaveLength(1);

    // 1. Light -> Dark 真实主题切换：销毁旧 WASM 实例并以新 theme 重建且回放输出缓冲
    adapter.setTheme(darkTheme);
    expect(createdTerms).toHaveLength(2);
    expect(firstTerm.disposeSpy).toHaveBeenCalledTimes(1);
    const secondTerm = createdTerms[1];
    expect(secondTerm).toBeDefined();
    if (!secondTerm) return;
    expect(secondTerm.opened).toBe(true);
    expect(secondTerm.options.theme).toEqual(darkTheme);
    expect(secondTerm.writtenChunks).toEqual([
      'HELLO_ASCII \x1b[32mGREEN_OK\x1b[0m\r\n',
    ]);
    expect(secondTerm.registeredProviders).toHaveLength(1);
    expect(consoleWarnSpy).not.toHaveBeenCalled();

    // 2. Dark -> Light 反向切换同样重建并保留回放内容
    adapter.setTheme(lightTheme);
    expect(createdTerms).toHaveLength(3);
    expect(secondTerm.disposeSpy).toHaveBeenCalledTimes(1);
    const thirdTerm = createdTerms[2];
    expect(thirdTerm?.options.theme).toEqual(lightTheme);
    expect(thirdTerm?.writtenChunks).toEqual([
      'HELLO_ASCII \x1b[32mGREEN_OK\x1b[0m\r\n',
    ]);

    // 3. 输入透传 + 自定义按键极性反转（重建后的当前实例仍完整绑定）
    thirdTerm?.triggerData('ls -la\r');
    expect(onData).toHaveBeenCalledWith('ls -la\r');
    expect(thirdTerm?.triggerKeyEvent({ key: 'f' } as KeyboardEvent)).toBe(
      true,
    );
    expect(thirdTerm?.triggerKeyEvent({ key: 'a' } as KeyboardEvent)).toBe(
      false,
    );

    // 4. 缓冲区搜索（大小写不敏感 / 敏感 / 循环翻页）
    expect(
      adapter.findNext('foo', { caseSensitive: false, regex: false }),
    ).toBe(true);
    expect(onSearchResults).toHaveBeenLastCalledWith(0, 2);
    expect(adapter.getSelection()).toBe('foo');

    expect(
      adapter.findNext('foo', { caseSensitive: false, regex: false }),
    ).toBe(true);
    expect(onSearchResults).toHaveBeenLastCalledWith(1, 2);
    expect(adapter.getSelection()).toBe('FOO');

    expect(
      adapter.findPrevious('foo', { caseSensitive: false, regex: false }),
    ).toBe(true);
    expect(onSearchResults).toHaveBeenLastCalledWith(0, 2);

    expect(adapter.findNext('FOO', { caseSensitive: true, regex: false })).toBe(
      true,
    );
    expect(onSearchResults).toHaveBeenLastCalledWith(0, 1);

    adapter.clearSearchDecorations();
    expect(thirdTerm?.clearSelectionSpy).toHaveBeenCalled();

    // 5. Fit & Prefs 实时同步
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

    // 6. 幂等释放当前 WASM 实例与 FitAddon
    adapter.dispose();
    adapter.dispose();
    expect(thirdTerm?.disposeSpy).toHaveBeenCalledTimes(1);
  });

  it('maps scrollback absolute row coordinates accurately for top and bottom search matches', () => {
    const lines = Array.from({ length: 42 }, (_, idx) => {
      if (idx === 4) return 'prefix  NEEDLE_TOP  suffix';
      if (idx === 36) return 'prefix  NEEDLE_BOTTOM  suffix';
      return `filler line ${String(idx)}`;
    });
    // 42 总行，28 可视行 => scrollbackLength = 14
    const { mod, createdTerms } = createFakeGhosttyModule({
      lines,
      rows: 28,
      cols: 80,
    });
    const onSearchResults = vi.fn();

    const adapter = createGhosttyRendererAdapter(mod, {
      prefs: { ...DEFAULT_TERMINAL_PREFS, terminalRenderer: 'ghostty' },
      prefersReducedMotion: false,
      theme: { background: '#17171a', foreground: '#ededef' },
      onData: vi.fn(),
      onSelectionChange: vi.fn(),
      onSearchResults,
    });
    adapter.open({} as HTMLElement);
    const term = createdTerms[0];
    expect(term).toBeDefined();
    if (!term) return;

    // 顶部历史行 y=4：viewportY 应滚至顶部（14）且精确选中 NEEDLE_TOP
    expect(
      adapter.findNext('NEEDLE_TOP', { caseSensitive: true, regex: false }),
    ).toBe(true);
    expect(term.viewportY).toBe(14);
    expect(adapter.getSelection()).toBe('NEEDLE_TOP');
    expect(onSearchResults).toHaveBeenLastCalledWith(0, 1);

    // 底部屏幕行 y=36：viewportY 应回到底部（0）且精确选中 NEEDLE_BOTTOM
    expect(
      adapter.findNext('NEEDLE_BOTTOM', { caseSensitive: true, regex: false }),
    ).toBe(true);
    expect(term.viewportY).toBe(0);
    expect(adapter.getSelection()).toBe('NEEDLE_BOTTOM');
    expect(onSearchResults).toHaveBeenLastCalledWith(0, 1);

    adapter.dispose();
  });
});
