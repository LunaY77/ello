import { FitAddon } from '@xterm/addon-fit';
import { SearchAddon } from '@xterm/addon-search';
import { WebLinksAddon } from '@xterm/addon-web-links';
import { Terminal as XTerm } from '@xterm/xterm';

import { createTerminalFileLinkProvider } from '../components/terminal-links';

import { resolveXtermTheme } from './pty-theme';
import {
  createPtyTransport,
  type PtyConnectionMode,
  type PtyExitInfo,
  type PtyLogEntry,
  type PtyTransport,
} from './pty-transport';
import {
  attachXtermWebgl,
  type XtermWebglAddonLike,
  type XtermWebglController,
} from './pty-webgl';

import { isMac } from '@/lib/platform';
import { resolveTerminalFontFamily, type TerminalPrefs } from '@/store/prefs';

export const PTY_RESIZE_THROTTLE_MS = 50;

export interface PtyConnectResult {
  wsUrl: string;
  terminalId: string;
}

export interface PtyPoolListener {
  onLogsChange?: (logs: PtyLogEntry[]) => void;
  onModeChange?: (mode: PtyConnectionMode) => void;
  onActiveProcessChange?: (active: boolean, processLabel?: string) => void;
  onExit?: (info: PtyExitInfo | null) => void;
  onSearchResults?: (resultIndex: number, resultCount: number) => void;
  onOpenFile?: (filePath: string, line?: number) => void;
  onOpenUrl?: (url: string) => void;
  onOpenSearch?: () => void;
  onCloseSearch?: () => void;
  isSearchOpen?: () => boolean;
  isPaneActive?: () => boolean;
  getTerminalPrefs?: () => TerminalPrefs;
}

export interface PtyPoolAcquireOptions {
  cwd: string;
  branch: string;
  wsUrl?: string | null;
  connectPty?: () => Promise<PtyConnectResult | null>;
  onDisconnectPty?: (terminalId: string) => void;
  terminalPrefs: TerminalPrefs;
  prefersReducedMotion?: boolean;
  supportsXterm?: boolean;
  initialLogs?: PtyLogEntry[];
  /** 可选 WebGL 插件工厂（仅供单测注入，生产默认走真实 `WebglAddon`）。 */
  createWebglAddon?: () => XtermWebglAddonLike;
}

export interface PtyPoolSnapshot {
  poolKey: string;
  backendTerminalId: string | null;
  logs: PtyLogEntry[];
  mode: PtyConnectionMode;
  runningProcess: string | null;
  exitState: PtyExitInfo | null;
  xtermMounted: boolean;
  webglActive: boolean;
}

interface InternalPtyPoolEntry {
  poolKey: string;
  cwd: string;
  branch: string;
  backendTerminalId: string | null;
  onDisconnectPty?: (terminalId: string) => void;
  logs: PtyLogEntry[];
  mode: PtyConnectionMode;
  runningProcess: string | null;
  exitState: PtyExitInfo | null;
  xtermMounted: boolean;
  containerEl: HTMLDivElement | null;
  term: XTerm | null;
  fitAddon: FitAddon | null;
  searchAddon: SearchAddon | null;
  webgl: XtermWebglController | null;
  webglDisabled: boolean;
  createWebglAddon?: () => XtermWebglAddonLike;
  transport: PtyTransport | null;
  disposers: (() => void)[];
  listener: PtyPoolListener | null;
  connectCancelled: boolean;
  resizeTimer: ReturnType<typeof setTimeout> | null;
  pendingInputs: string[];
  pendingResize: { cols: number; rows: number } | null;
  destroyed: boolean;
}

const pool = new Map<string, InternalPtyPoolEntry>();
const globalSubscribers = new Set<() => void>();

function notifyPoolSubscribers(): void {
  for (const listener of globalSubscribers) {
    listener();
  }
}

function toSnapshot(entry: InternalPtyPoolEntry): PtyPoolSnapshot {
  return {
    poolKey: entry.poolKey,
    backendTerminalId: entry.backendTerminalId,
    logs: [...entry.logs],
    mode: entry.mode,
    runningProcess: entry.runningProcess,
    exitState: entry.exitState,
    xtermMounted: entry.xtermMounted,
    webglActive: Boolean(entry.webgl?.active),
  };
}

function defaultSupportsXterm(): boolean {
  if (typeof window === 'undefined' || typeof document === 'undefined') {
    return false;
  }
  if (typeof navigator !== 'undefined' && /jsdom/i.test(navigator.userAgent)) {
    return false;
  }
  return typeof HTMLCanvasElement !== 'undefined';
}

function formatInitialLogs(entries: readonly PtyLogEntry[]): string {
  return entries
    .map((entry) =>
      entry.kind === 'cmd' ? `\x1b[1m$ ${entry.text}\x1b[0m` : entry.text,
    )
    .join('\r\n');
}

function bootTransport(
  entry: InternalPtyPoolEntry,
  wsUrl: string | null,
): void {
  if (entry.destroyed) return;
  entry.transport?.dispose();
  const transport = createPtyTransport({
    cwd: entry.cwd,
    branch: entry.branch,
    wsUrl,
    onOutput: (chunk) => {
      entry.term?.write(chunk);
    },
    onLog: (logEntry) => {
      entry.logs = [...entry.logs.slice(-199), logEntry];
      entry.listener?.onLogsChange?.([...entry.logs]);
    },
    onClear: () => {
      entry.logs = [];
      entry.term?.clear();
      entry.listener?.onLogsChange?.([]);
    },
    onModeChange: (nextMode) => {
      entry.mode = nextMode;
      entry.listener?.onModeChange?.(nextMode);
    },
    onActiveProcessChange: (active, label) => {
      const nextLabel = active ? (label ?? 'process') : null;
      const changed = entry.runningProcess !== nextLabel;
      entry.runningProcess = nextLabel;
      entry.listener?.onActiveProcessChange?.(active, label);
      if (changed) notifyPoolSubscribers();
    },
    onExit: (info) => {
      entry.exitState = info;
      entry.runningProcess = null;
      entry.listener?.onExit?.(info);
      notifyPoolSubscribers();
    },
  });
  entry.transport = transport;
  if (entry.pendingResize) {
    transport.resize(entry.pendingResize.cols, entry.pendingResize.rows);
    entry.pendingResize = null;
  }
  if (entry.pendingInputs.length > 0) {
    const queued = entry.pendingInputs.splice(0, entry.pendingInputs.length);
    for (const chunk of queued) {
      transport.sendInput(chunk);
    }
  }
}

function createXtermForEntry(
  entry: InternalPtyPoolEntry,
  options: PtyPoolAcquireOptions,
): void {
  const canMount = options.supportsXterm ?? defaultSupportsXterm();
  if (!canMount || typeof document === 'undefined') return;
  try {
    const container = document.createElement('div');
    container.className = 'h-full w-full';
    const prefs = options.terminalPrefs;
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
      theme: resolveXtermTheme(),
      scrollback: prefs.scrollback,
    });
    const fitAddon = new FitAddon();
    const searchAddon = new SearchAddon();
    const webLinksAddon = new WebLinksAddon((_event, uri) => {
      entry.listener?.onOpenUrl?.(uri);
    });

    term.loadAddon(fitAddon);
    term.loadAddon(searchAddon);
    term.loadAddon(webLinksAddon);

    const fileLinkSub = term.registerLinkProvider(
      createTerminalFileLinkProvider(term, (filePath, line) => {
        entry.listener?.onOpenFile?.(filePath, line);
      }),
    );
    const searchSub = searchAddon.onDidChangeResults((ev) => {
      entry.listener?.onSearchResults?.(ev.resultIndex, ev.resultCount);
    });
    const selectionSub = term.onSelectionChange(() => {
      const curPrefs = entry.listener?.getTerminalPrefs?.() ?? prefs;
      if (!curPrefs.copyOnSelect) return;
      const selected = term.getSelection();
      if (selected && typeof navigator !== 'undefined') {
        void navigator.clipboard.writeText(selected).catch(() => undefined);
      }
    });
    const dataSub = term.onData((chunk) => {
      sendPtyPoolInput(entry.poolKey, chunk);
    });

    term.attachCustomKeyEventHandler((event) => {
      if (event.type !== 'keydown') return true;
      if (entry.listener?.isPaneActive && !entry.listener.isPaneActive()) {
        return true;
      }
      const mod = isMac()
        ? event.metaKey && !event.ctrlKey
        : event.ctrlKey && !event.metaKey;
      if (mod && !event.altKey && event.key.toLowerCase() === 'f') {
        event.preventDefault();
        entry.listener?.onOpenSearch?.();
        return false;
      }
      if (event.key === 'Escape' && entry.listener?.isSearchOpen?.()) {
        event.preventDefault();
        entry.listener.onCloseSearch?.();
        return false;
      }
      if (entry.listener?.isSearchOpen?.()) {
        return false;
      }
      return true;
    });

    const themeObserver = new MutationObserver(() => {
      term.options.theme = resolveXtermTheme();
      if (term.rows > 0) {
        term.refresh(0, term.rows - 1);
      }
    });
    themeObserver.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['class'],
    });

    entry.containerEl = container;
    entry.term = term;
    entry.fitAddon = fitAddon;
    entry.searchAddon = searchAddon;
    entry.disposers.push(
      () => {
        fileLinkSub.dispose();
      },
      () => {
        searchSub.dispose();
      },
      () => {
        selectionSub.dispose();
      },
      () => {
        dataSub.dispose();
      },
      () => {
        themeObserver.disconnect();
      },
    );
  } catch {
    entry.containerEl = null;
    entry.term = null;
    entry.fitAddon = null;
    entry.searchAddon = null;
    entry.xtermMounted = false;
  }
}

/**
 * 获取或创建独立于 React 组件树的常驻 PTY 实例（按 `poolKey` 索引）。
 * 切换标签或切换 Bot Space 时绝不销毁后端 `zsh` 进程，完整保留输出缓冲与 WebSocket。
 */
export function acquirePtyEntry(
  poolKey: string,
  options: PtyPoolAcquireOptions,
): PtyPoolSnapshot {
  const existing = pool.get(poolKey);
  if (existing && !existing.destroyed) {
    if (options.onDisconnectPty) {
      existing.onDisconnectPty = options.onDisconnectPty;
    }
    return toSnapshot(existing);
  }

  const entry: InternalPtyPoolEntry = {
    poolKey,
    cwd: options.cwd,
    branch: options.branch,
    backendTerminalId: null,
    onDisconnectPty: options.onDisconnectPty,
    logs: options.initialLogs ? [...options.initialLogs] : [],
    mode: options.connectPty && !options.wsUrl ? 'connecting' : 'mock',
    runningProcess: null,
    exitState: null,
    xtermMounted: false,
    containerEl: null,
    term: null,
    fitAddon: null,
    searchAddon: null,
    webgl: null,
    webglDisabled: false,
    createWebglAddon: options.createWebglAddon,
    transport: null,
    disposers: [],
    listener: null,
    connectCancelled: false,
    resizeTimer: null,
    pendingInputs: [],
    pendingResize: null,
    destroyed: false,
  };
  pool.set(poolKey, entry);
  createXtermForEntry(entry, options);

  if (options.wsUrl) {
    bootTransport(entry, options.wsUrl);
  } else if (options.connectPty) {
    void options
      .connectPty()
      .then((res) => {
        if (entry.destroyed || entry.connectCancelled) {
          if (res?.terminalId) {
            entry.onDisconnectPty?.(res.terminalId);
          }
          return;
        }
        if (res) {
          entry.backendTerminalId = res.terminalId;
          bootTransport(entry, res.wsUrl);
        } else {
          bootTransport(entry, null);
        }
      })
      .catch(() => {
        if (!entry.destroyed && !entry.connectCancelled) {
          bootTransport(entry, null);
        }
      });
  } else {
    bootTransport(entry, null);
  }

  notifyPoolSubscribers();
  return toSnapshot(entry);
}

/** 将常驻 PTY 实例的 xterm DOM 容器零重连挂载到当前可见分屏宿主节点。 */
export function attachPtyEntry(
  poolKey: string,
  hostEl: HTMLElement | null,
  listener: PtyPoolListener,
  initialLogs?: PtyLogEntry[],
): PtyPoolSnapshot | null {
  const entry = pool.get(poolKey);
  if (!entry || entry.destroyed) return null;
  entry.listener = listener;

  if (hostEl && entry.containerEl && entry.term) {
    if (entry.containerEl.parentNode !== hostEl) {
      hostEl.innerHTML = '';
      hostEl.appendChild(entry.containerEl);
    }
    if (!entry.xtermMounted) {
      try {
        entry.term.open(entry.containerEl);
        entry.xtermMounted = true;
        if (initialLogs && initialLogs.length > 0) {
          entry.term.write(`\r\n${formatInitialLogs(initialLogs)}\r\n`);
        }
      } catch {
        entry.xtermMounted = false;
      }
    }
    if (entry.xtermMounted && !entry.webgl && !entry.webglDisabled) {
      const webgl = attachXtermWebgl(entry.term, {
        createAddon: entry.createWebglAddon,
        onFallback: () => {
          entry.webglDisabled = true;
          entry.webgl = null;
        },
      });
      entry.webgl = webgl.active ? webgl : null;
    }
    entry.term.options.theme = resolveXtermTheme();
    syncPtyEntrySizeNow(poolKey);
  }

  return toSnapshot(entry);
}

/**
 * 切走标签页或切换 Bot Space 时仅解绑 DOM 与 UI 监听：
 * 绝不销毁 xterm、不关 WebSocket、不杀后端 `zsh` 进程；
 * 同步释放 WebGL 上下文槽位（回退默认渲染器保活），避免多终端耗尽浏览器 WebGL 上限。
 */
export function detachPtyEntry(
  poolKey: string,
  hostEl: HTMLElement | null,
  listener: PtyPoolListener,
): void {
  const entry = pool.get(poolKey);
  if (!entry || entry.destroyed) return;
  const ownsListener = entry.listener === listener;
  const ownsHost = Boolean(
    hostEl && entry.containerEl && entry.containerEl.parentNode === hostEl,
  );
  if (ownsListener) {
    entry.listener = null;
  }
  // 仅当调用方仍拥有当前 DOM 宿主（或拥有当前监听且已无宿主挂载）时才释放 WebGL，
  // 避免分屏移动/重组时旧面板延迟 cleanup 误杀新面板正在使用的活 WebGL 渲染器。
  if (
    entry.webgl &&
    (ownsHost || (ownsListener && (!hostEl || !entry.containerEl?.parentNode)))
  ) {
    entry.webgl.dispose();
    entry.webgl = null;
  }
  if (ownsHost && hostEl && entry.containerEl) {
    hostEl.removeChild(entry.containerEl);
  }
}

/** 立即重新 fit xterm 并向后端 PTY 同步 `cols/rows`。 */
export function syncPtyEntrySizeNow(poolKey: string): void {
  const entry = pool.get(poolKey);
  if (!entry || entry.destroyed || !entry.xtermMounted) return;
  const host = entry.containerEl?.parentElement;
  if (!host || host.clientWidth === 0 || host.clientHeight === 0) return;
  if (entry.listener?.isPaneActive && !entry.listener.isPaneActive()) return;
  try {
    entry.fitAddon?.fit();
    if (entry.term && entry.term.cols > 0 && entry.term.rows > 0) {
      if (entry.transport) {
        entry.transport.resize(entry.term.cols, entry.term.rows);
      } else {
        entry.pendingResize = { cols: entry.term.cols, rows: entry.term.rows };
      }
      entry.term.refresh(0, entry.term.rows - 1);
    }
  } catch {
    // 忽略容器动画期 0 尺寸异常
  }
}

/** 分屏拖宽 / 窗口缩放时 50ms 节流同步 `cols/rows`，避免频繁 resize 引起换行错乱。 */
export function resizePtyEntryThrottled(
  poolKey: string,
  delayMs: number = PTY_RESIZE_THROTTLE_MS,
): void {
  const entry = pool.get(poolKey);
  if (!entry || entry.destroyed) return;
  if (entry.resizeTimer !== null) return;
  entry.resizeTimer = setTimeout(() => {
    entry.resizeTimer = null;
    syncPtyEntrySizeNow(poolKey);
  }, delayMs);
}

/** 将最新 `prefs.terminal` 实时同步到已存在的常驻 xterm 实例。 */
export function syncPtyEntryPrefs(
  poolKey: string,
  prefs: TerminalPrefs,
  prefersReducedMotion: boolean,
): void {
  const entry = pool.get(poolKey);
  const term = entry?.term;
  if (!entry || !term || entry.destroyed) return;
  const nextFontFamily = resolveTerminalFontFamily(prefs);
  const nextBlink = prefersReducedMotion ? false : prefs.cursorBlink;
  const geometryChanged =
    term.options.fontFamily !== nextFontFamily ||
    term.options.fontSize !== prefs.fontSize ||
    term.options.lineHeight !== prefs.lineHeight;

  term.options.fontFamily = nextFontFamily;
  term.options.fontSize = prefs.fontSize;
  term.options.lineHeight = prefs.lineHeight;
  term.options.cursorStyle = prefs.cursorStyle;
  term.options.cursorInactiveStyle = 'outline';
  term.options.cursorBlink = nextBlink;
  term.options.scrollOnUserInput = prefs.scrollOnUserInput;
  term.options.macOptionIsMeta = prefs.macOptionAsMeta !== 'off';
  term.options.drawBoldTextInBrightColors = prefs.drawBoldTextInBrightColors;
  term.options.scrollback = prefs.scrollback;

  if (geometryChanged) {
    syncPtyEntrySizeNow(poolKey);
  }
  if (term.rows > 0) {
    term.refresh(0, term.rows - 1);
  }
}

export function getPtyEntryRuntime(poolKey: string): {
  term: XTerm | null;
  searchAddon: SearchAddon | null;
  transport: PtyTransport | null;
} | null {
  const entry = pool.get(poolKey);
  if (!entry || entry.destroyed) return null;
  return {
    term: entry.term,
    searchAddon: entry.searchAddon,
    transport: entry.transport,
  };
}

/** 重启指定终端（退出横幅点击重启时销毁旧连接并在同 poolKey 下重建）。 */
export function restartPtyEntry(
  poolKey: string,
  options: PtyPoolAcquireOptions,
): PtyPoolSnapshot {
  destroyPtyEntry(poolKey);
  return acquirePtyEntry(poolKey, options);
}

/**
 * 唯一销毁时机（用户主动关标签 / 删除 Bot / 退出 App）：
 * 释放 xterm、关闭 WebSocket 并调用后端 `deleteTerminal` 终止 `zsh` 进程。
 */
export function destroyPtyEntry(
  poolKey: string,
  onDeleteBackend?: (terminalId: string) => void,
): boolean {
  const entry = pool.get(poolKey);
  if (!entry) return false;
  entry.destroyed = true;
  entry.connectCancelled = true;
  entry.pendingInputs = [];
  entry.pendingResize = null;
  if (entry.resizeTimer !== null) {
    clearTimeout(entry.resizeTimer);
    entry.resizeTimer = null;
  }
  for (const dispose of entry.disposers) {
    dispose();
  }
  entry.disposers = [];
  entry.transport?.dispose();
  entry.transport = null;
  entry.webgl?.dispose();
  entry.webgl = null;
  entry.term?.dispose();
  entry.term = null;
  entry.fitAddon = null;
  entry.searchAddon = null;
  entry.containerEl?.remove();
  entry.containerEl = null;
  entry.listener = null;

  const tid = entry.backendTerminalId;
  entry.backendTerminalId = null;
  if (tid) {
    (onDeleteBackend ?? entry.onDisconnectPty)?.(tid);
  }
  pool.delete(poolKey);
  notifyPoolSubscribers();
  return true;
}

/** 按前缀批量销毁某一个外层 Terminal 标签页内的全部（含内部分屏）常驻终端实例。 */
export function destroyPtyEntriesByPrefix(
  prefix: string,
  onDeleteBackend?: (terminalId: string) => void,
): number {
  let count = 0;
  for (const key of [...pool.keys()]) {
    if (key === prefix || key.startsWith(`${prefix}:`)) {
      if (destroyPtyEntry(key, onDeleteBackend)) {
        count += 1;
      }
    }
  }
  return count;
}

export function hasPtyActiveProcessByPrefix(prefix: string): boolean {
  for (const [key, entry] of pool) {
    if (
      (key === prefix || key.startsWith(`${prefix}:`)) &&
      entry.runningProcess
    ) {
      return true;
    }
  }
  return false;
}

export function getPtyRunningProcessLabelByPrefix(
  prefix: string,
): string | null {
  for (const [key, entry] of pool) {
    if (
      (key === prefix || key.startsWith(`${prefix}:`)) &&
      entry.runningProcess
    ) {
      return entry.runningProcess;
    }
  }
  return null;
}

/** 退出应用或测试清理时销毁全部常驻终端连接。 */
export function destroyAllPtyEntries(
  onDeleteBackend?: (terminalId: string) => void,
): void {
  const keys = [...pool.keys()];
  for (const key of keys) {
    destroyPtyEntry(key, onDeleteBackend);
  }
}

export function hasPtyActiveProcess(poolKey: string): boolean {
  return Boolean(pool.get(poolKey)?.runningProcess);
}

export function getPtyRunningProcessLabel(poolKey: string): string | null {
  return pool.get(poolKey)?.runningProcess ?? null;
}

export function sendPtyPoolInput(poolKey: string, data: string): boolean {
  const entry = pool.get(poolKey);
  if (!entry || entry.destroyed) return false;
  if (entry.transport) {
    entry.transport.sendInput(data);
  } else {
    entry.pendingInputs.push(data);
  }
  return true;
}

export function hasPtyPoolEntry(poolKey: string): boolean {
  return pool.has(poolKey);
}

export function subscribePtyPool(listener: () => void): () => void {
  globalSubscribers.add(listener);
  return () => {
    globalSubscribers.delete(listener);
  };
}
