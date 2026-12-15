import { FitAddon as XtermFitAddon } from '@xterm/addon-fit';
import { SearchAddon as XtermSearchAddon } from '@xterm/addon-search';
import { WebLinksAddon as XtermWebLinksAddon } from '@xterm/addon-web-links';
import { Terminal as XTerm, type IDisposable, type ITheme } from '@xterm/xterm';

import {
  createTerminalFileLinkProvider,
  findFileLinksInLine,
} from '../components/terminal-links';

import { resolveXtermSearchDecorations } from './pty-theme';
import {
  attachXtermWebgl,
  type XtermWebglAddonLike,
  type XtermWebglController,
} from './pty-webgl';

import {
  resolveTerminalFontFamily,
  type TerminalPrefs,
  type TerminalRendererBackend,
} from '@/store/prefs';

/** 终端搜索选项（xterm SearchAddon 与 ghostty-web 缓冲区搜索共用）。 */
export interface TerminalSearchOptions {
  caseSensitive: boolean;
  regex: boolean;
  incremental?: boolean;
}

/** `ghostty-web` 懒加载模块最小契约（便于单测注入成功/失败/WASM 异常路径）。 */
export interface GhosttyWebModuleLike {
  init: () => Promise<void>;
  /** 可选独立 WASM 实例工厂（隔离每个终端/主题重建的线性内存，规避 0.4.0 共享堆 grapheme 越界）。 */
  Ghostty?: {
    load: () => Promise<unknown>;
  };
  Terminal: new (options?: {
    ghostty?: unknown;
    cols?: number;
    rows?: number;
    cursorBlink?: boolean;
    cursorStyle?: 'block' | 'underline' | 'bar';
    theme?: ITheme;
    scrollback?: number;
    fontSize?: number;
    fontFamily?: string;
    convertEol?: boolean;
  }) => GhosttyTerminalInstanceLike;
  FitAddon: new () => GhosttyFitAddonLike;
}

/** `ghostty-web` `FitAddon` 最小契约。 */
export interface GhosttyFitAddonLike {
  activate: (terminal: unknown) => void;
  fit: () => void;
  dispose: () => void;
}

/** `ghostty-web` 内部 `SelectionManager` 受控子集（用于规避 0.4.0 `select()` 行坐标偏移）。 */
export interface GhosttySelectionManagerLike {
  selectionStart: { col: number; absoluteRow: number } | null;
  selectionEnd: { col: number; absoluteRow: number } | null;
  markCurrentSelectionDirty?: () => void;
  selectionChangedEmitter?: { fire: () => void };
}

/** `ghostty-web` `Terminal` 实例最小契约。 */
export interface GhosttyTerminalInstanceLike {
  cols: number;
  rows: number;
  viewportY?: number;
  options: {
    fontFamily?: string;
    fontSize?: number;
    cursorStyle?: 'block' | 'underline' | 'bar';
    cursorBlink?: boolean;
    theme?: ITheme;
    scrollback?: number;
  };
  buffer?: {
    active?: {
      readonly length: number;
      getLine: (y: number) =>
        | {
            translateToString: (trimRight?: boolean) => string;
          }
        | undefined;
    };
  };
  wasmTerm?: unknown;
  renderer?: {
    setTheme?: (theme: ITheme) => void;
    render?: (
      buffer: unknown,
      forceAll?: boolean,
      viewportY?: number,
      scrollbackProvider?: unknown,
    ) => void;
  };
  selectionManager?: GhosttySelectionManagerLike;
  linkDetector?: {
    providers?: Array<{
      dispose?: () => void;
    }>;
    invalidateCache?: () => void;
  };
  getScrollbackLength?: () => number;
  open: (parent: HTMLElement) => void;
  write: (data: string | Uint8Array, callback?: () => void) => void;
  clear: () => void;
  focus: () => void;
  loadAddon: (addon: GhosttyFitAddonLike) => void;
  getSelection: () => string;
  clearSelection?: () => void;
  select?: (column: number, row: number, length: number) => void;
  scrollToLine?: (line: number) => void;
  onData: (listener: (data: string) => void) => IDisposable;
  onSelectionChange: (listener: () => void) => IDisposable;
  attachCustomKeyEventHandler: (
    handler: (event: KeyboardEvent) => boolean,
  ) => void;
  registerLinkProvider?: (provider: {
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
  }) => void;
  dispose: () => void;
}

/** 构造任意终端渲染器适配器所需的统一回调与配置。 */
export interface TerminalAdapterOptions {
  prefs: TerminalPrefs;
  prefersReducedMotion: boolean;
  theme: ITheme;
  onData: (chunk: string) => void;
  onSelectionChange: (selectedText: string) => void;
  onOpenFile?: (filePath: string, line?: number) => void;
  onOpenUrl?: (url: string) => void;
  onSearchResults?: (resultIndex: number, resultCount: number) => void;
  /** 采用 xterm 惯例：返回 `false` 拦截快捷键，返回 `true` 交由终端处理。 */
  customKeyEventHandler?: (event: KeyboardEvent) => boolean;
  /** 仅单测注入用：覆盖默认 WebGL 插件构造。 */
  createWebglAddon?: () => XtermWebglAddonLike;
}

/**
 * 终端渲染器统一适配器接口：
 * 隔离默认 `@xterm/xterm`（含 `@xterm/addon-webgl` 与 `WEBGL_lose_context` 回收）
 * 与实验性 `ghostty-web`（`libghostty-vt` WASM），对上层 `pty-pool` / `PtyTerminalPane` 暴露完全一致的生命周期契约。
 */
export interface TerminalRendererAdapter {
  readonly backend: TerminalRendererBackend;
  readonly cols: number;
  readonly rows: number;
  readonly webglActive: boolean;
  /** 仅供兼容路径访问底层 xterm 实例（Ghostty 渲染器返回 `null`）。 */
  readonly rawXterm: XTerm | null;
  /** 仅供兼容路径访问底层 xterm SearchAddon（Ghostty 渲染器返回 `null`）。 */
  readonly rawSearchAddon: XtermSearchAddon | null;
  open: (container: HTMLElement) => void;
  write: (data: string, callback?: () => void) => void;
  clear: () => void;
  focus: () => void;
  fit: () => { cols: number; rows: number } | null;
  refresh: () => void;
  setTheme: (theme: ITheme) => void;
  applyPrefs: (
    prefs: TerminalPrefs,
    prefersReducedMotion: boolean,
  ) => { geometryChanged: boolean };
  getSelection: () => string;
  findNext: (query: string, opts: TerminalSearchOptions) => boolean;
  findPrevious: (query: string, opts: TerminalSearchOptions) => boolean;
  clearSearchDecorations: () => void;
  /** 切走标签页时释放 GPU WebGL 槽位（仅 xterm 生效，Ghostty 为幂等 no-op）。 */
  suspendGpu: () => void;
  /** 切回可见标签页时恢复 GPU WebGL 槽位（若未因 context-loss 永久降级）。 */
  resumeGpu: () => void;
  /** 彻底销毁终端实例、事件监听、WebGL 槽位或 WASM 内存（幂等）。 */
  dispose: () => void;
}

/** `resolveTerminalRendererAdapter` 的扩展选项（含单测可注入的模块加载器与回退通知）。 */
export interface ResolveTerminalAdapterOptions extends TerminalAdapterOptions {
  requestedBackend: TerminalRendererBackend;
  /** 可选自定义 `ghostty-web` 模块加载器（单测注入用；生产走动态 `import('ghostty-web')` 独立分包）。 */
  loadGhosttyModule?: () => Promise<GhosttyWebModuleLike>;
  /** 当 `ghostty-web` 因无 WebAssembly / jsdom / CSP / WASM 加载失败静默回退至 `xterm` 时回调。 */
  onFallbackToXterm?: (reason: GhosttyFallbackReason) => void;
}

export type GhosttyFallbackReason =
  'unsupported-env' | 'wasm-init-failed' | 'open-failed';

const URL_LINK_RE = /https?:\/\/[^\s"'<>`)\]]+/g;
const URL_TRAILING_PUNCT_RE = /[.,;!?)\]]+$/;
/** 主题切换重建 `ghostty-web` WASM 实例时保留的最大原始 VT 回放字节预算（约 256 KB）。 */
const MAX_GHOSTTY_REPLAY_CHARS = 256 * 1024;

const THEME_COMPARE_KEYS: ReadonlyArray<keyof ITheme> = [
  'foreground',
  'background',
  'cursor',
  'cursorAccent',
  'selectionBackground',
  'selectionForeground',
  'black',
  'red',
  'green',
  'yellow',
  'blue',
  'magenta',
  'cyan',
  'white',
  'brightBlack',
  'brightRed',
  'brightGreen',
  'brightYellow',
  'brightBlue',
  'brightMagenta',
  'brightCyan',
  'brightWhite',
];

function isSameTerminalTheme(a: ITheme, b: ITheme): boolean {
  for (const key of THEME_COMPARE_KEYS) {
    if (a[key] !== b[key]) {
      return false;
    }
  }
  return true;
}

interface BufferSearchMatch {
  row: number;
  col: number;
  length: number;
}

let cachedGhosttyInitPromise: Promise<GhosttyWebModuleLike> | null = null;

/** 仅单测清理用：重置 `ghostty-web` 懒加载模块缓存。 */
export function resetGhosttyLoaderForTest(): void {
  cachedGhosttyInitPromise = null;
}

/**
 * 判断当前运行环境是否具备加载 `ghostty-web`（`libghostty-vt` WASM + Canvas 2D）的基本能力：
 * - Vitest `jsdom`、无 `WebAssembly` 或无 DOM/Canvas 环境下直接返回 `false`，零网络/WASM 尝试。
 */
export function supportsGhosttyWasmRuntime(): boolean {
  if (typeof window === 'undefined' || typeof document === 'undefined') {
    return false;
  }
  if (typeof navigator !== 'undefined' && /jsdom/i.test(navigator.userAgent)) {
    return false;
  }
  if (typeof HTMLCanvasElement === 'undefined') {
    return false;
  }
  if (
    typeof WebAssembly !== 'object' ||
    typeof WebAssembly.compile !== 'function' ||
    typeof WebAssembly.instantiate !== 'function'
  ) {
    return false;
  }
  return true;
}

async function defaultLoadGhosttyModule(): Promise<GhosttyWebModuleLike> {
  const mod = await import('ghostty-web');
  return mod as unknown as GhosttyWebModuleLike;
}

async function ensureGhosttyInitialized(
  loader?: () => Promise<GhosttyWebModuleLike>,
): Promise<GhosttyWebModuleLike> {
  if (loader) {
    const mod = await loader();
    await mod.init();
    return mod;
  }
  if (!cachedGhosttyInitPromise) {
    cachedGhosttyInitPromise = defaultLoadGhosttyModule()
      .then(async (mod) => {
        await mod.init();
        return mod;
      })
      .catch((error: unknown) => {
        cachedGhosttyInitPromise = null;
        throw error;
      });
  }
  return cachedGhosttyInitPromise;
}

/** 创建默认 `@xterm/xterm` 渲染适配器（100% 保持既有 WebGL + `WEBGL_lose_context` 行为）。 */
export function createXtermRendererAdapter(
  options: TerminalAdapterOptions,
): TerminalRendererAdapter {
  const prefs = options.prefs;
  const term = new XTerm({
    allowProposedApi: true,
    cursorBlink: options.prefersReducedMotion ? false : prefs.cursorBlink,
    cursorStyle: prefs.cursorStyle,
    cursorInactiveStyle: 'outline',
    convertEol: true,
    fontSize: prefs.fontSize,
    lineHeight: prefs.lineHeight,
    fontFamily: resolveTerminalFontFamily(prefs),
    scrollOnUserInput: prefs.scrollOnUserInput,
    macOptionIsMeta: prefs.macOptionAsMeta !== 'off',
    drawBoldTextInBrightColors: prefs.drawBoldTextInBrightColors,
    theme: options.theme,
    scrollback: prefs.scrollback,
  });

  const fitAddon = new XtermFitAddon();
  const searchAddon = new XtermSearchAddon();
  const webLinksAddon = new XtermWebLinksAddon((_event, uri) => {
    options.onOpenUrl?.(uri);
  });

  term.loadAddon(fitAddon);
  term.loadAddon(searchAddon);
  term.loadAddon(webLinksAddon);

  const fileLinkSub = term.registerLinkProvider(
    createTerminalFileLinkProvider(term, (filePath, line) => {
      options.onOpenFile?.(filePath, line);
    }),
  );
  const searchSub = searchAddon.onDidChangeResults((ev) => {
    options.onSearchResults?.(ev.resultIndex, ev.resultCount);
  });
  const selectionSub = term.onSelectionChange(() => {
    options.onSelectionChange(term.getSelection());
  });
  const dataSub = term.onData((chunk) => {
    options.onData(chunk);
  });

  if (options.customKeyEventHandler) {
    term.attachCustomKeyEventHandler(options.customKeyEventHandler);
  }

  let opened = false;
  let disposed = false;
  let webgl: XtermWebglController | null = null;
  let webglDisabled = false;

  const ensureWebglAttached = (): void => {
    if (disposed || !opened || webgl || webglDisabled) return;
    const ctrl = attachXtermWebgl(term, {
      createAddon: options.createWebglAddon,
      onFallback: () => {
        webglDisabled = true;
        webgl = null;
      },
    });
    webgl = ctrl.active ? ctrl : null;
  };

  return {
    backend: 'xterm',
    get cols() {
      return term.cols;
    },
    get rows() {
      return term.rows;
    },
    get webglActive() {
      return Boolean(webgl?.active);
    },
    rawXterm: term,
    rawSearchAddon: searchAddon,
    open(container: HTMLElement) {
      if (disposed || opened) return;
      term.open(container);
      opened = true;
      ensureWebglAttached();
    },
    write(data: string, callback?: () => void) {
      if (disposed) return;
      if (callback) {
        term.write(data, callback);
      } else {
        term.write(data);
      }
    },
    clear() {
      if (disposed) return;
      term.clear();
    },
    focus() {
      if (disposed) return;
      term.focus();
    },
    fit() {
      if (disposed || !opened) return null;
      fitAddon.fit();
      if (term.cols > 0 && term.rows > 0) {
        return { cols: term.cols, rows: term.rows };
      }
      return null;
    },
    refresh() {
      if (disposed || term.rows <= 0) return;
      term.refresh(0, term.rows - 1);
    },
    setTheme(theme: ITheme) {
      if (disposed) return;
      term.options.theme = theme;
      if (term.rows > 0) {
        term.refresh(0, term.rows - 1);
      }
    },
    applyPrefs(nextPrefs: TerminalPrefs, prefersReducedMotion: boolean) {
      if (disposed) return { geometryChanged: false };
      const nextFontFamily = resolveTerminalFontFamily(nextPrefs);
      const nextBlink = prefersReducedMotion ? false : nextPrefs.cursorBlink;
      const geometryChanged =
        term.options.fontFamily !== nextFontFamily ||
        term.options.fontSize !== nextPrefs.fontSize ||
        term.options.lineHeight !== nextPrefs.lineHeight;

      term.options.fontFamily = nextFontFamily;
      term.options.fontSize = nextPrefs.fontSize;
      term.options.lineHeight = nextPrefs.lineHeight;
      term.options.cursorStyle = nextPrefs.cursorStyle;
      term.options.cursorInactiveStyle = 'outline';
      term.options.cursorBlink = nextBlink;
      term.options.scrollOnUserInput = nextPrefs.scrollOnUserInput;
      term.options.macOptionIsMeta = nextPrefs.macOptionAsMeta !== 'off';
      term.options.drawBoldTextInBrightColors =
        nextPrefs.drawBoldTextInBrightColors;
      term.options.scrollback = nextPrefs.scrollback;

      if (term.rows > 0) {
        term.refresh(0, term.rows - 1);
      }
      return { geometryChanged };
    },
    getSelection() {
      if (disposed) return '';
      return term.getSelection();
    },
    findNext(query: string, opts: TerminalSearchOptions) {
      if (disposed) return false;
      if (!query) {
        searchAddon.clearDecorations();
        options.onSearchResults?.(-1, 0);
        return false;
      }
      const decorations = resolveXtermSearchDecorations();
      const found = searchAddon.findNext(query, {
        caseSensitive: opts.caseSensitive,
        regex: opts.regex,
        incremental: opts.incremental,
        decorations,
      });
      if (!found && !decorations) {
        options.onSearchResults?.(-1, 0);
      }
      return found;
    },
    findPrevious(query: string, opts: TerminalSearchOptions) {
      if (disposed) return false;
      if (!query) {
        searchAddon.clearDecorations();
        options.onSearchResults?.(-1, 0);
        return false;
      }
      return searchAddon.findPrevious(query, {
        caseSensitive: opts.caseSensitive,
        regex: opts.regex,
        decorations: resolveXtermSearchDecorations(),
      });
    },
    clearSearchDecorations() {
      if (disposed) return;
      searchAddon.clearDecorations();
    },
    suspendGpu() {
      if (webgl) {
        webgl.dispose();
        webgl = null;
      }
    },
    resumeGpu() {
      ensureWebglAttached();
    },
    dispose() {
      if (disposed) return;
      disposed = true;
      fileLinkSub.dispose();
      searchSub.dispose();
      selectionSub.dispose();
      dataSub.dispose();
      webgl?.dispose();
      webgl = null;
      term.dispose();
    },
  };
}

function collectBufferMatches(
  term: GhosttyTerminalInstanceLike,
  query: string,
  opts: TerminalSearchOptions,
): BufferSearchMatch[] {
  const active = term.buffer?.active;
  if (!active || !query) return [];
  const matches: BufferSearchMatch[] = [];

  if (opts.regex) {
    let re: RegExp;
    try {
      re = new RegExp(query, opts.caseSensitive ? 'g' : 'gi');
    } catch {
      return [];
    }
    for (let y = 0; y < active.length; y += 1) {
      const lineText = active.getLine(y)?.translateToString(true) ?? '';
      if (!lineText) continue;
      re.lastIndex = 0;
      let match = re.exec(lineText);
      while (match !== null) {
        const len = match[0].length;
        if (len > 0) {
          matches.push({ row: y, col: match.index, length: len });
        } else {
          re.lastIndex += 1;
        }
        match = re.exec(lineText);
      }
    }
    return matches;
  }

  const needle = opts.caseSensitive ? query : query.toLowerCase();
  for (let y = 0; y < active.length; y += 1) {
    const rawLine = active.getLine(y)?.translateToString(true) ?? '';
    if (!rawLine) continue;
    const haystack = opts.caseSensitive ? rawLine : rawLine.toLowerCase();
    let from = 0;
    while (from < haystack.length) {
      const idx = haystack.indexOf(needle, from);
      if (idx === -1) break;
      matches.push({ row: y, col: idx, length: needle.length });
      from = idx + needle.length;
    }
  }
  return matches;
}

/** 创建实验性 `ghostty-web`（`libghostty-vt` WASM）渲染适配器。 */
export function createGhosttyRendererAdapter(
  mod: GhosttyWebModuleLike,
  options: TerminalAdapterOptions,
  initialGhostty?: unknown,
): TerminalRendererAdapter {
  let currentPrefs = options.prefs;
  let currentReducedMotion = options.prefersReducedMotion;
  let currentTheme: ITheme = { ...options.theme };
  let activeGhostty: unknown = initialGhostty;
  let hostContainer: HTMLElement | null = null;
  let opened = false;
  let disposed = false;
  let isReplaying = false;
  let themeRebuildSeq = 0;
  let lastSearchKey = '';
  let lastMatchIndex = -1;
  let replayChunks: string[] = [];
  let replayChars = 0;

  let term: GhosttyTerminalInstanceLike;
  let fitAddon: GhosttyFitAddonLike;
  let selectionSub: IDisposable;
  let dataSub: IDisposable;

  const recordReplayChunk = (chunk: string): void => {
    if (!chunk) return;
    if (chunk.length >= MAX_GHOSTTY_REPLAY_CHARS) {
      replayChunks = [chunk.slice(-MAX_GHOSTTY_REPLAY_CHARS)];
      replayChars = MAX_GHOSTTY_REPLAY_CHARS;
      return;
    }
    replayChunks.push(chunk);
    replayChars += chunk.length;
    while (replayChars > MAX_GHOSTTY_REPLAY_CHARS && replayChunks.length > 1) {
      const removed = replayChunks.shift();
      if (removed) {
        replayChars -= removed.length;
      }
    }
  };

  /**
   * 仅在 `term.open(container)` 之后注册链接提供器：
   * - `ghostty-web@0.4.0` 在 `open()` 前 `linkDetector` 尚未创建，提前调用必抛异常；
   * - 仅允许 Ctrl/Cmd+Click 激活链接，防止 `ghostty-web` 内置 `handleClick` 对普通单击误触发；
   * - 若已传入 `options.onOpenUrl`，移除内置 `UrlRegexProvider` 避免 `window.open` 与回调重复触发。
   */
  const registerLinkProviderAfterOpen = (
    targetTerm: GhosttyTerminalInstanceLike,
  ): void => {
    if (
      options.onOpenUrl &&
      Array.isArray(targetTerm.linkDetector?.providers)
    ) {
      const providers = targetTerm.linkDetector.providers;
      for (let i = providers.length - 1; i >= 0; i -= 1) {
        const provider = providers[i];
        const ctor = (
          provider as { constructor?: { URL_REGEX?: unknown } } | undefined
        )?.constructor;
        if (ctor?.URL_REGEX instanceof RegExp) {
          provider?.dispose?.();
          providers.splice(i, 1);
        }
      }
      targetTerm.linkDetector.invalidateCache?.();
    }

    targetTerm.registerLinkProvider?.({
      provideLinks(y, callback) {
        const lineText =
          targetTerm.buffer?.active?.getLine(y)?.translateToString(true) ?? '';
        if (!lineText) {
          callback(undefined);
          return;
        }
        const links: {
          text: string;
          range: {
            start: { x: number; y: number };
            end: { x: number; y: number };
          };
          activate: (event: MouseEvent) => void;
        }[] = [];

        if (options.onOpenUrl) {
          URL_LINK_RE.lastIndex = 0;
          let urlMatch = URL_LINK_RE.exec(lineText);
          while (urlMatch !== null) {
            const cleanedUri = urlMatch[0].replace(URL_TRAILING_PUNCT_RE, '');
            if (cleanedUri.length > 8) {
              links.push({
                text: cleanedUri,
                range: {
                  start: { x: urlMatch.index, y },
                  // ghostty-web LinkDetector.isPositionInLink 采用闭区间 [start.x, end.x]
                  end: { x: urlMatch.index + cleanedUri.length - 1, y },
                },
                activate: (event) => {
                  if (!event.ctrlKey && !event.metaKey) return;
                  options.onOpenUrl?.(cleanedUri);
                },
              });
            }
            urlMatch = URL_LINK_RE.exec(lineText);
          }
        }

        if (options.onOpenFile) {
          for (const fileLink of findFileLinksInLine(lineText)) {
            links.push({
              text: fileLink.raw,
              range: {
                start: { x: fileLink.startIndex, y },
                end: {
                  x: Math.max(fileLink.startIndex, fileLink.endIndex - 1),
                  y,
                },
              },
              activate: (event) => {
                if (!event.ctrlKey && !event.metaKey) return;
                options.onOpenFile?.(fileLink.path, fileLink.line);
              },
            });
          }
        }

        callback(links.length > 0 ? links : undefined);
      },
    });
  };

  const disposeCurrentInstance = (): void => {
    selectionSub.dispose();
    dataSub.dispose();
    try {
      fitAddon.dispose();
    } catch {
      // 忽略已卸载 addon 清理异常
    }
    try {
      term.dispose();
    } catch {
      // 确保 WASM 实例释放异常不向外冒泡
    }
  };

  const buildTerminalInstance = (dims?: {
    cols: number;
    rows: number;
  }): void => {
    const nextTerm = new mod.Terminal({
      ...(activeGhostty !== undefined ? { ghostty: activeGhostty } : {}),
      ...(dims && dims.cols > 0 && dims.rows > 0
        ? { cols: dims.cols, rows: dims.rows }
        : {}),
      cursorBlink: currentReducedMotion ? false : currentPrefs.cursorBlink,
      cursorStyle: currentPrefs.cursorStyle,
      convertEol: true,
      fontSize: currentPrefs.fontSize,
      fontFamily: resolveTerminalFontFamily(currentPrefs),
      theme: currentTheme,
      scrollback: currentPrefs.scrollback,
    });
    const nextFitAddon = new mod.FitAddon();
    nextTerm.loadAddon(nextFitAddon);

    const nextSelectionSub = nextTerm.onSelectionChange(() => {
      if (isReplaying) return;
      options.onSelectionChange(nextTerm.getSelection());
    });
    const nextDataSub = nextTerm.onData((chunk) => {
      if (isReplaying) return;
      options.onData(chunk);
    });

    if (options.customKeyEventHandler) {
      const handler = options.customKeyEventHandler;
      // ghostty-web 语义与 xterm 相反：返回 `true` 阻止默认按键处理，返回 `false` 放行。
      nextTerm.attachCustomKeyEventHandler((event) => !handler(event));
    }

    term = nextTerm;
    fitAddon = nextFitAddon;
    selectionSub = nextSelectionSub;
    dataSub = nextDataSub;
  };

  buildTerminalInstance();

  const forceRedraw = (): void => {
    if (disposed || !opened) return;
    if (term.renderer?.render && term.wasmTerm) {
      term.renderer.render(term.wasmTerm, true, term.viewportY ?? 0, term);
    }
  };

  /**
   * 将绝对缓冲区行号（0 = 历史最顶，scrollbackLen + rows - 1 = 屏幕最底）
   * 精确映射到 ghostty-web 的底部锚定 `viewportY`（0 = 最底，scrollbackLen = 最顶）并选中目标文本。
   */
  const focusMatch = (matches: BufferSearchMatch[], idx: number): boolean => {
    if (matches.length === 0 || idx < 0 || idx >= matches.length) {
      options.onSearchResults?.(-1, 0);
      return false;
    }
    const target = matches[idx];
    if (!target) {
      options.onSearchResults?.(-1, 0);
      return false;
    }
    lastMatchIndex = idx;

    const rows = Math.max(1, term.rows);
    const cols = Math.max(1, term.cols);
    const totalLength = term.buffer?.active?.length ?? rows;
    const scrollbackLen =
      typeof term.getScrollbackLength === 'function'
        ? Math.max(0, term.getScrollbackLength())
        : Math.max(0, totalLength - rows);

    // 计算目标行居中时的可见顶行（绝对行号），再换算为底部锚定的 viewportY
    const desiredTopAbsRow = Math.max(
      0,
      Math.min(scrollbackLen, target.row - Math.floor(rows / 2)),
    );
    const targetViewportY = Math.max(
      0,
      Math.min(scrollbackLen, scrollbackLen - desiredTopAbsRow),
    );
    term.scrollToLine?.(targetViewportY);

    const actualViewportY = Math.max(
      0,
      Math.floor(term.viewportY ?? targetViewportY),
    );
    const visibleTopAbsRow = Math.max(0, scrollbackLen - actualViewportY);
    const viewportRow = Math.max(
      0,
      Math.min(rows - 1, target.row - visibleTopAbsRow),
    );

    const startCol = Math.max(0, Math.min(target.col, cols - 1));
    let endAbsRow = target.row;
    let endCol = startCol + Math.max(1, target.length) - 1;
    while (endCol >= cols) {
      endCol -= cols;
      endAbsRow += 1;
    }

    // ghostty-web@0.4.0 SelectionManager.select() 内部误用 `viewportY + row` 作为绝对行号；
    // 当存在 SelectionManager 时直接写入真实绝对行号以保证 getSelection() 与画布高亮均精确命中。
    const selectionManager = term.selectionManager;
    if (selectionManager && 'selectionStart' in selectionManager) {
      selectionManager.markCurrentSelectionDirty?.();
      selectionManager.selectionStart = {
        col: startCol,
        absoluteRow: target.row,
      };
      selectionManager.selectionEnd = {
        col: endCol,
        absoluteRow: endAbsRow,
      };
      selectionManager.markCurrentSelectionDirty?.();
      selectionManager.selectionChangedEmitter?.fire();
    } else {
      term.select?.(startCol, viewportRow, target.length);
    }

    forceRedraw();
    options.onSearchResults?.(idx, matches.length);
    return true;
  };

  const runSearch = (
    query: string,
    opts: TerminalSearchOptions,
    direction: 1 | -1,
  ): boolean => {
    if (disposed) return false;
    if (!query) {
      lastSearchKey = '';
      lastMatchIndex = -1;
      term.clearSelection?.();
      forceRedraw();
      options.onSearchResults?.(-1, 0);
      return false;
    }
    const matches = collectBufferMatches(term, query, opts);
    if (matches.length === 0) {
      lastSearchKey = '';
      lastMatchIndex = -1;
      term.clearSelection?.();
      forceRedraw();
      options.onSearchResults?.(-1, 0);
      return false;
    }
    const key = `${query}\0${String(opts.caseSensitive)}\0${String(opts.regex)}`;
    let nextIdx: number;
    if (opts.incremental || key !== lastSearchKey || lastMatchIndex < 0) {
      nextIdx = direction === 1 ? 0 : matches.length - 1;
    } else {
      nextIdx = (lastMatchIndex + direction + matches.length) % matches.length;
    }
    lastSearchKey = key;
    return focusMatch(matches, nextIdx);
  };

  /**
   * 主题真正变更时重建 WASM 终端实例并回放原始输出流：
   * `ghostty-web@0.4.0` 在 `ghostty_terminal_new_with_config` 阶段将默认前景色/背景色/16 色板
   * 固化到 WASM 单元格中，仅调用 `CanvasRenderer.setTheme()` 无法更新已绘制单元格像素。
   */
  const rebuildForThemeChange = (): void => {
    if (disposed || !opened || !hostContainer) return;
    const prevCols = term.cols;
    const prevRows = term.rows;
    const prevViewportY = term.viewportY ?? 0;
    const hadFocus =
      typeof document !== 'undefined' &&
      document.activeElement !== null &&
      typeof hostContainer.contains === 'function' &&
      hostContainer.contains(document.activeElement);

    disposeCurrentInstance();
    if ('innerHTML' in hostContainer) {
      hostContainer.innerHTML = '';
    }

    buildTerminalInstance({ cols: prevCols, rows: prevRows });
    term.open(hostContainer);
    registerLinkProviderAfterOpen(term);

    if (
      typeof hostContainer.clientWidth === 'number' &&
      typeof hostContainer.clientHeight === 'number' &&
      hostContainer.clientWidth > 0 &&
      hostContainer.clientHeight > 0
    ) {
      try {
        fitAddon.fit();
      } catch {
        // 忽略隐藏或动画中容器的 fit 异常
      }
    }

    if (replayChunks.length > 0) {
      isReplaying = true;
      try {
        for (const chunk of replayChunks) {
          term.write(chunk);
        }
      } finally {
        isReplaying = false;
      }
    }

    if (prevViewportY > 0) {
      term.scrollToLine?.(prevViewportY);
    }
    lastSearchKey = '';
    lastMatchIndex = -1;
    forceRedraw();
    if (hadFocus) {
      term.focus();
    }
  };

  return {
    backend: 'ghostty',
    get cols() {
      return term.cols;
    },
    get rows() {
      return term.rows;
    },
    webglActive: false,
    rawXterm: null,
    rawSearchAddon: null,
    open(container: HTMLElement) {
      if (disposed || opened) return;
      hostContainer = container;
      term.open(container);
      opened = true;
      registerLinkProviderAfterOpen(term);
      forceRedraw();
    },
    write(data: string, callback?: () => void) {
      if (disposed) return;
      recordReplayChunk(data);
      if (callback) {
        term.write(data, callback);
      } else {
        term.write(data);
      }
    },
    clear() {
      if (disposed) return;
      replayChunks = [];
      replayChars = 0;
      term.clear();
    },
    focus() {
      if (disposed) return;
      term.focus();
    },
    fit() {
      if (disposed || !opened) return null;
      fitAddon.fit();
      if (term.cols > 0 && term.rows > 0) {
        return { cols: term.cols, rows: term.rows };
      }
      return null;
    },
    refresh() {
      forceRedraw();
    },
    setTheme(theme: ITheme) {
      if (disposed) return;
      if (isSameTerminalTheme(currentTheme, theme)) {
        return;
      }
      currentTheme = { ...theme };
      if (!opened) {
        term.options.theme = currentTheme;
        return;
      }
      themeRebuildSeq += 1;
      const mySeq = themeRebuildSeq;
      if (mod.Ghostty?.load) {
        // 先更新渲染器选区/光标色减少视觉跳变，再以独立 WASM 实例重建并回放缓冲（规避共享堆 grapheme 越界）
        term.renderer?.setTheme?.(currentTheme);
        forceRedraw();
        void mod.Ghostty.load()
          .then((freshGhostty) => {
            if (disposed || !opened || mySeq !== themeRebuildSeq) return;
            activeGhostty = freshGhostty;
            rebuildForThemeChange();
          })
          .catch(() => {
            if (disposed || !opened || mySeq !== themeRebuildSeq) return;
            rebuildForThemeChange();
          });
      } else {
        rebuildForThemeChange();
      }
    },
    applyPrefs(nextPrefs: TerminalPrefs, prefersReducedMotion: boolean) {
      if (disposed) return { geometryChanged: false };
      currentPrefs = nextPrefs;
      currentReducedMotion = prefersReducedMotion;
      const nextFontFamily = resolveTerminalFontFamily(nextPrefs);
      const nextBlink = prefersReducedMotion ? false : nextPrefs.cursorBlink;
      const geometryChanged =
        term.options.fontFamily !== nextFontFamily ||
        term.options.fontSize !== nextPrefs.fontSize;

      term.options.fontFamily = nextFontFamily;
      term.options.fontSize = nextPrefs.fontSize;
      term.options.cursorStyle = nextPrefs.cursorStyle;
      term.options.cursorBlink = nextBlink;
      forceRedraw();
      return { geometryChanged };
    },
    getSelection() {
      if (disposed) return '';
      return term.getSelection();
    },
    findNext(query: string, opts: TerminalSearchOptions) {
      return runSearch(query, opts, 1);
    },
    findPrevious(query: string, opts: TerminalSearchOptions) {
      return runSearch(query, opts, -1);
    },
    clearSearchDecorations() {
      if (disposed) return;
      lastSearchKey = '';
      lastMatchIndex = -1;
      term.clearSelection?.();
      forceRedraw();
    },
    suspendGpu() {
      // ghostty-web 使用 Canvas2D + WASM 渲染状态，不占用 WebGL 上下文槽位。
    },
    resumeGpu() {
      forceRedraw();
    },
    dispose() {
      if (disposed) return;
      disposed = true;
      themeRebuildSeq += 1;
      activeGhostty = undefined;
      replayChunks = [];
      replayChars = 0;
      hostContainer = null;
      disposeCurrentInstance();
    },
  };
}

/**
 * 按 Feature Flag 解析并构建终端渲染器适配器：
 * - `'xterm'`（默认）：100% 走既有 `@xterm/xterm` + `@xterm/addon-webgl`；
 * - `'ghostty'`（灰度试点）：先检查运行环境（跳过 jsdom / 无 WebAssembly），再动态懒加载 `ghostty-web` 并初始化 WASM；
 *   任意阶段失败均静默回退至 `xterm`，保证 `0 console.error`、`0 unhandledrejection`。
 */
export async function resolveTerminalRendererAdapter(
  options: ResolveTerminalAdapterOptions,
): Promise<TerminalRendererAdapter> {
  if (options.requestedBackend !== 'ghostty') {
    return createXtermRendererAdapter(options);
  }

  if (!options.loadGhosttyModule && !supportsGhosttyWasmRuntime()) {
    options.onFallbackToXterm?.('unsupported-env');
    return createXtermRendererAdapter(options);
  }

  try {
    const mod = await ensureGhosttyInitialized(options.loadGhosttyModule);
    const isolatedGhostty = mod.Ghostty?.load
      ? await mod.Ghostty.load()
      : undefined;
    return createGhosttyRendererAdapter(mod, options, isolatedGhostty);
  } catch {
    options.onFallbackToXterm?.('wasm-init-failed');
    return createXtermRendererAdapter(options);
  }
}
