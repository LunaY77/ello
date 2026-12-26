import type { SearchAddon } from '@xterm/addon-search';
import type { Terminal as XTerm } from '@xterm/xterm';

import { usePtyStore } from './pty-store';
import { resolveXtermTheme } from './pty-theme';
import {
  createPtyTransport,
  createTerminalLogMirror,
  createTerminalWriteBackpressure,
  type OfflineMockShellFactory,
  type PtyConnectionMode,
  type PtyExitInfo,
  type PtyLogEntry,
  type PtyTransport,
  type TerminalLogMirror,
  type TerminalWriteBackpressure,
} from './pty-transport';
import type { XtermWebglAddonLike } from './pty-webgl';
import {
  createXtermRendererAdapter,
  resolveTerminalRendererAdapter,
  type GhosttyWebModuleLike,
  type TerminalAdapterOptions,
  type TerminalRendererAdapter,
} from './terminal-renderer-adapter';

import { isMac } from '@/lib/platform';
import type { TerminalPrefs, TerminalRendererBackend } from '@/store/prefs';

export const PTY_RESIZE_THROTTLE_MS = 50;

export interface PtyConnectResult {
  wsUrl: string;
  terminalId: string;
}

export interface PtyPoolListener {
  onLogsChange?: (logs: PtyLogEntry[]) => void;
  /** xterm/WebGL 挂载态下的命令式纯文本日志镜像回调（直接写 DOM ref，严禁触发 React setState）。 */
  onLogMirrorText?: (text: string) => void;
  onModeChange?: (mode: PtyConnectionMode) => void;
  onActiveProcessChange?: (active: boolean, processLabel?: string) => void;
  onExit?: (info: PtyExitInfo | null) => void;
  onSearchResults?: (resultIndex: number, resultCount: number) => void;
  onOpenFile?: (filePath: string, line?: number) => void;
  onOpenUrl?: (url: string) => void;
  onOpenSearch?: () => void;
  onCloseSearch?: () => void;
  onRendererChange?: (
    backend: TerminalRendererBackend | null,
    mounted: boolean,
  ) => void;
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
  /** 仅当显式传入 `true` 时启用离线假终端（仅供 Storybook 与组件单测，生产默认 `false`）。 */
  offlineMock?: boolean;
  /** 可选直接注入离线假终端工厂（仅供单测在 `offlineMock: true` 时使用）。 */
  createOfflineMockSession?: OfflineMockShellFactory;
  /** 可选 WebGL 插件工厂（仅供单测注入，生产默认走真实 `WebglAddon`）。 */
  createWebglAddon?: () => XtermWebglAddonLike;
  /** 可选 `ghostty-web` 懒加载模块工厂（仅供单测注入，生产走动态 `import('ghostty-web')`）。 */
  loadGhosttyModule?: () => Promise<GhosttyWebModuleLike>;
}

export interface PtyPoolSnapshot {
  poolKey: string;
  backendTerminalId: string | null;
  logs: PtyLogEntry[];
  /** 当前有界无障碍纯文本日志镜像（供 xterm/WebGL 挂载态首次渲染或切回附着时命令式回填）。 */
  logMirrorText: string;
  hasOutput: boolean;
  mode: PtyConnectionMode;
  runningProcess: string | null;
  exitState: PtyExitInfo | null;
  xtermMounted: boolean;
  webglActive: boolean;
  activeBackend: TerminalRendererBackend | null;
}

interface InternalPtyPoolEntry {
  poolKey: string;
  cwd: string;
  branch: string;
  backendTerminalId: string | null;
  onDisconnectPty?: (terminalId: string) => void;
  logs: PtyLogEntry[];
  hasOutput: boolean;
  mode: PtyConnectionMode;
  runningProcess: string | null;
  exitState: PtyExitInfo | null;
  xtermMounted: boolean;
  containerEl: HTMLDivElement | null;
  adapter: TerminalRendererAdapter | null;
  writeBackpressure: TerminalWriteBackpressure;
  logMirror: TerminalLogMirror;
  requestedBackend: TerminalRendererBackend;
  supportsXterm: boolean;
  terminalPrefs: TerminalPrefs;
  prefersReducedMotion: boolean;
  rendererBootSeq: number;
  initialLogsSeeded: boolean;
  pendingInitialLogs: PtyLogEntry[] | undefined;
  pendingOutputs: string[];
  offlineMock: boolean;
  createOfflineMockSession?: OfflineMockShellFactory;
  createWebglAddon?: () => XtermWebglAddonLike;
  loadGhosttyModule?: () => Promise<GhosttyWebModuleLike>;
  transport: PtyTransport | null;
  connectAttempted: boolean;
  themeObserver: MutationObserver | null;
  listener: PtyPoolListener | null;
  connectCancelled: boolean;
  /** 销毁时要求保留后端 PTY 进程（避免在途异步建连 resolve 后误触 onDisconnectPty 杀掉后端进程）。 */
  preserveBackendOnDestroy: boolean;
  resizeTimer: ReturnType<typeof setTimeout> | null;
  pendingInputs: string[];
  pendingResize: { cols: number; rows: number } | null;
  destroyed: boolean;
}

function isHttpNotFoundError(error: unknown): boolean {
  return (
    typeof error === 'object' &&
    error !== null &&
    'status' in error &&
    (error as { status?: unknown }).status === 404
  );
}

function extractErrorMessage(error: unknown): string | undefined {
  if (error instanceof Error && error.message.trim()) {
    return error.message.trim();
  }
  if (typeof error === 'string' && error.trim()) {
    return error.trim();
  }
  return undefined;
}

function markEntryNotFound(entry: InternalPtyPoolEntry): void {
  entry.transport?.dispose();
  entry.transport = null;
  entry.pendingInputs = [];
  entry.pendingResize = null;
  entry.mode = 'error';
  entry.runningProcess = null;
  entry.exitState = { code: 404, reason: 'not_found' };
  entry.listener?.onModeChange?.('error');
  entry.listener?.onActiveProcessChange?.(false);
  entry.listener?.onExit?.(entry.exitState);
  notifyPoolSubscribers();
}

/**
 * 生产建连失败或缺少可用 PTY 端点时显式进入错误态：
 * 清空未发送缓冲，绝不隐式回退到 mock zsh。
 */
function markEntryConnectError(
  entry: InternalPtyPoolEntry,
  message?: string,
): void {
  entry.transport?.dispose();
  entry.transport = null;
  entry.pendingInputs = [];
  entry.pendingResize = null;
  entry.mode = 'error';
  entry.runningProcess = null;
  entry.exitState = {
    code: null,
    reason: 'disconnect',
    ...(message ? { message } : {}),
  };
  entry.listener?.onModeChange?.('error');
  entry.listener?.onActiveProcessChange?.(false);
  entry.listener?.onExit?.(entry.exitState);
  notifyPoolSubscribers();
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
    logMirrorText: entry.logMirror.getText(),
    hasOutput: entry.hasOutput,
    mode: entry.mode,
    runningProcess: entry.runningProcess,
    exitState: entry.exitState,
    xtermMounted: entry.xtermMounted,
    webglActive: Boolean(entry.adapter?.webglActive),
    activeBackend: entry.adapter?.backend ?? null,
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

function buildAdapterOptions(
  entry: InternalPtyPoolEntry,
): TerminalAdapterOptions {
  return {
    prefs: entry.terminalPrefs,
    prefersReducedMotion: entry.prefersReducedMotion,
    theme: resolveXtermTheme(),
    onData: (chunk) => {
      sendPtyPoolInput(entry.poolKey, chunk);
    },
    onSelectionChange: (selected) => {
      const curPrefs =
        entry.listener?.getTerminalPrefs?.() ?? entry.terminalPrefs;
      if (!curPrefs.copyOnSelect) return;
      if (selected && typeof navigator !== 'undefined') {
        void navigator.clipboard.writeText(selected).catch(() => undefined);
      }
    },
    onOpenFile: (filePath, line) => {
      entry.listener?.onOpenFile?.(filePath, line);
    },
    onOpenUrl: (url) => {
      entry.listener?.onOpenUrl?.(url);
    },
    onSearchResults: (resultIndex, resultCount) => {
      entry.listener?.onSearchResults?.(resultIndex, resultCount);
    },
    customKeyEventHandler: (event) => {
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
    },
    createWebglAddon: entry.createWebglAddon,
  };
}

function ensureThemeObserver(entry: InternalPtyPoolEntry): void {
  if (
    entry.themeObserver ||
    typeof document === 'undefined' ||
    typeof MutationObserver === 'undefined'
  ) {
    return;
  }
  const observer = new MutationObserver(() => {
    entry.adapter?.setTheme(resolveXtermTheme());
  });
  observer.observe(document.documentElement, {
    attributes: true,
    attributeFilter: ['class'],
  });
  entry.themeObserver = observer;
}

function flushBufferedOutputsToAdapter(entry: InternalPtyPoolEntry): void {
  const adapter = entry.adapter;
  if (!adapter || !entry.xtermMounted) return;
  if (
    !entry.initialLogsSeeded &&
    entry.pendingInitialLogs &&
    entry.pendingInitialLogs.length > 0
  ) {
    entry.initialLogsSeeded = true;
    entry.hasOutput = true;
    const formatted = `\r\n${formatInitialLogs(entry.pendingInitialLogs)}\r\n`;
    entry.writeBackpressure.write(formatted);
    entry.logMirror.append(formatted);
  }
  if (entry.pendingOutputs.length > 0) {
    const queued = entry.pendingOutputs.splice(0, entry.pendingOutputs.length);
    for (const chunk of queued) {
      entry.writeBackpressure.write(chunk);
    }
  }
}

function openAdapterIntoContainer(entry: InternalPtyPoolEntry): void {
  if (entry.destroyed || !entry.containerEl || !entry.adapter) return;
  if (!entry.containerEl.parentNode) return;
  if (!entry.xtermMounted) {
    try {
      entry.adapter.open(entry.containerEl);
      entry.xtermMounted = true;
    } catch {
      // ghostty-web open 失败时静默回退至 xterm，绝不抛控制台异常
      if (entry.adapter.backend === 'ghostty') {
        entry.adapter.dispose();
        entry.containerEl.innerHTML = '';
        try {
          const fallback = createXtermRendererAdapter(
            buildAdapterOptions(entry),
          );
          fallback.open(entry.containerEl);
          entry.adapter = fallback;
          entry.xtermMounted = true;
        } catch {
          entry.adapter = null;
          entry.xtermMounted = false;
          return;
        }
      } else {
        entry.xtermMounted = false;
        return;
      }
    }
    flushBufferedOutputsToAdapter(entry);
  } else {
    entry.adapter.resumeGpu();
  }
  entry.adapter.setTheme(resolveXtermTheme());
  syncPtyEntrySizeNow(entry.poolKey);
  entry.listener?.onRendererChange?.(entry.adapter.backend, entry.xtermMounted);
}

function initRendererForEntry(
  entry: InternalPtyPoolEntry,
  replayLogs: boolean,
): void {
  if (
    entry.destroyed ||
    !entry.supportsXterm ||
    typeof document === 'undefined'
  ) {
    return;
  }

  entry.rendererBootSeq += 1;
  const bootSeq = entry.rendererBootSeq;

  entry.writeBackpressure.reset();
  if (entry.adapter) {
    entry.adapter.dispose();
    entry.adapter = null;
  }
  entry.xtermMounted = false;

  if (!entry.containerEl) {
    const container = document.createElement('div');
    container.className = 'h-full w-full';
    entry.containerEl = container;
  } else {
    entry.containerEl.innerHTML = '';
  }

  ensureThemeObserver(entry);

  if (replayLogs && entry.logs.length > 0) {
    entry.pendingOutputs.push(`\r\n${formatInitialLogs(entry.logs)}\r\n`);
  }

  const adapterOpts = buildAdapterOptions(entry);

  // 默认 `'xterm'` 保持 100% 同步快路径，零微任务延迟，零 ghostty-web chunk 加载
  if (entry.requestedBackend !== 'ghostty') {
    try {
      entry.adapter = createXtermRendererAdapter(adapterOpts);
    } catch {
      entry.adapter = null;
      entry.xtermMounted = false;
      return;
    }
    if (entry.containerEl.parentNode) {
      openAdapterIntoContainer(entry);
    }
    return;
  }

  // Feature Flag 灰度 `'ghostty'`：异步懒加载 `ghostty-web` WASM，失败静默回退至 `xterm`
  void resolveTerminalRendererAdapter({
    ...adapterOpts,
    requestedBackend: 'ghostty',
    loadGhosttyModule: entry.loadGhosttyModule,
  })
    .then((adapter) => {
      if (entry.destroyed || entry.rendererBootSeq !== bootSeq) {
        adapter.dispose();
        return;
      }
      entry.adapter = adapter;
      if (entry.containerEl?.parentNode) {
        openAdapterIntoContainer(entry);
      } else {
        entry.listener?.onRendererChange?.(adapter.backend, false);
      }
      notifyPoolSubscribers();
    })
    .catch(() => {
      if (entry.destroyed || entry.rendererBootSeq !== bootSeq) return;
      try {
        entry.adapter = createXtermRendererAdapter(buildAdapterOptions(entry));
        if (entry.containerEl?.parentNode) {
          openAdapterIntoContainer(entry);
        }
      } catch {
        entry.adapter = null;
        entry.xtermMounted = false;
      }
      notifyPoolSubscribers();
    });
}

function bootTransport(
  entry: InternalPtyPoolEntry,
  wsUrl: string | null,
): void {
  if (entry.destroyed) return;
  entry.transport?.dispose();
  entry.transport = null;
  const transport = createPtyTransport({
    cwd: entry.cwd,
    branch: entry.branch,
    wsUrl,
    offlineMock: entry.offlineMock,
    createOfflineMockSession: entry.createOfflineMockSession,
    shouldEmitLog: () => !entry.xtermMounted,
    onOutput: (chunk) => {
      if (chunk) {
        entry.hasOutput = true;
        entry.logMirror.append(chunk);
      }
      if (entry.adapter && entry.xtermMounted) {
        entry.writeBackpressure.write(chunk);
      } else if (entry.supportsXterm) {
        entry.pendingOutputs.push(chunk);
        if (entry.pendingOutputs.length > 512) {
          entry.pendingOutputs.splice(0, entry.pendingOutputs.length - 512);
        }
      }
    },
    onLog: (logEntry) => {
      // xterm/WebGL 画布已挂载时，严禁克隆 200 条日志并触发 React setLogs 重渲染
      if (entry.xtermMounted) return;
      if (entry.logs.length >= 200) {
        entry.logs.shift();
      }
      entry.logs.push(logEntry);
      entry.listener?.onLogsChange?.([...entry.logs]);
    },
    onClear: () => {
      entry.logs = [];
      entry.hasOutput = false;
      entry.pendingOutputs = [];
      entry.writeBackpressure.reset();
      entry.logMirror.clear();
      entry.adapter?.clear();
      if (!entry.xtermMounted) {
        entry.listener?.onLogsChange?.([]);
      }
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
    if (options.loadGhosttyModule) {
      existing.loadGhosttyModule = options.loadGhosttyModule;
    }
    if (
      !existing.offlineMock &&
      !existing.connectAttempted &&
      (options.wsUrl || options.connectPty)
    ) {
      existing.connectAttempted = true;
      existing.transport?.dispose();
      existing.transport = null;
      existing.exitState = null;
      existing.listener?.onExit?.(null);
      if (options.wsUrl) {
        bootTransport(existing, options.wsUrl);
      } else if (options.connectPty) {
        existing.mode = 'connecting';
        existing.listener?.onModeChange?.('connecting');
        void options
          .connectPty()
          .then((res) => {
            if (existing.destroyed || existing.connectCancelled) {
              if (res?.terminalId && !existing.preserveBackendOnDestroy) {
                existing.onDisconnectPty?.(res.terminalId);
              }
              return;
            }
            if (res) {
              existing.backendTerminalId = res.terminalId;
              bootTransport(existing, res.wsUrl);
            } else {
              markEntryConnectError(existing);
            }
          })
          .catch((error: unknown) => {
            if (!existing.destroyed && !existing.connectCancelled) {
              if (isHttpNotFoundError(error)) {
                markEntryNotFound(existing);
              } else {
                markEntryConnectError(existing, extractErrorMessage(error));
              }
            }
          });
      }
      notifyPoolSubscribers();
    }
    return toSnapshot(existing);
  }

  const offlineMock = options.offlineMock === true;
  const canMount = options.supportsXterm ?? defaultSupportsXterm();
  const initialMode: PtyConnectionMode = offlineMock
    ? 'mock'
    : options.wsUrl || options.connectPty
      ? 'connecting'
      : 'error';
  const entry: InternalPtyPoolEntry = {
    poolKey,
    cwd: options.cwd,
    branch: options.branch,
    backendTerminalId: null,
    onDisconnectPty: options.onDisconnectPty,
    logs: options.initialLogs ? [...options.initialLogs] : [],
    hasOutput: Boolean(options.initialLogs && options.initialLogs.length > 0),
    mode: initialMode,
    runningProcess: null,
    exitState: null,
    xtermMounted: false,
    containerEl: null,
    adapter: null,
    writeBackpressure: null as unknown as TerminalWriteBackpressure,
    logMirror: null as unknown as TerminalLogMirror,
    requestedBackend: options.terminalPrefs.terminalRenderer,
    supportsXterm: canMount,
    terminalPrefs: options.terminalPrefs,
    prefersReducedMotion: Boolean(options.prefersReducedMotion),
    rendererBootSeq: 0,
    initialLogsSeeded: false,
    pendingInitialLogs: options.initialLogs,
    pendingOutputs: [],
    offlineMock,
    createOfflineMockSession: options.createOfflineMockSession,
    createWebglAddon: options.createWebglAddon,
    loadGhosttyModule: options.loadGhosttyModule,
    transport: null,
    connectAttempted: Boolean(options.wsUrl || options.connectPty),
    themeObserver: null,
    listener: null,
    connectCancelled: false,
    preserveBackendOnDestroy: false,
    resizeTimer: null,
    pendingInputs: [],
    pendingResize: null,
    destroyed: false,
  };
  entry.writeBackpressure = createTerminalWriteBackpressure({
    write: (chunk, onAck) => {
      entry.adapter?.write(chunk, onAck);
    },
  });
  entry.logMirror = createTerminalLogMirror({
    onFlush: (text) => {
      if (entry.xtermMounted) {
        entry.listener?.onLogMirrorText?.(text);
      }
    },
  });
  pool.set(poolKey, entry);
  initRendererForEntry(entry, false);

  if (offlineMock) {
    bootTransport(entry, null);
  } else if (options.wsUrl) {
    bootTransport(entry, options.wsUrl);
  } else if (options.connectPty) {
    void options
      .connectPty()
      .then((res) => {
        if (entry.destroyed || entry.connectCancelled) {
          if (res?.terminalId && !entry.preserveBackendOnDestroy) {
            entry.onDisconnectPty?.(res.terminalId);
          }
          return;
        }
        if (res) {
          entry.backendTerminalId = res.terminalId;
          bootTransport(entry, res.wsUrl);
        } else {
          markEntryConnectError(entry);
        }
      })
      .catch((error: unknown) => {
        if (!entry.destroyed && !entry.connectCancelled) {
          if (isHttpNotFoundError(error)) {
            markEntryNotFound(entry);
          } else {
            markEntryConnectError(entry, extractErrorMessage(error));
          }
        }
      });
  } else {
    markEntryConnectError(entry);
  }

  notifyPoolSubscribers();
  return toSnapshot(entry);
}

/** 将常驻 PTY 实例的终端 DOM 容器零重连挂载到当前可见分屏宿主节点。 */
export function attachPtyEntry(
  poolKey: string,
  hostEl: HTMLElement | null,
  listener: PtyPoolListener,
  initialLogs?: PtyLogEntry[],
): PtyPoolSnapshot | null {
  const entry = pool.get(poolKey);
  if (!entry || entry.destroyed) return null;
  entry.listener = listener;
  if (initialLogs && !entry.initialLogsSeeded) {
    entry.pendingInitialLogs = initialLogs;
  }

  if (hostEl && entry.containerEl) {
    if (entry.containerEl.parentNode !== hostEl) {
      hostEl.innerHTML = '';
      hostEl.appendChild(entry.containerEl);
    }
    if (entry.adapter) {
      openAdapterIntoContainer(entry);
    }
  }

  return toSnapshot(entry);
}

/**
 * 切走标签页或切换 Bot Space 时仅解绑 DOM 与 UI 监听：
 * 绝不销毁终端缓冲、不关 WebSocket、不杀后端 `zsh` 进程；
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
    entry.logMirror.cancelPending();
  }
  // 仅当调用方仍拥有当前 DOM 宿主（或拥有当前监听且已无宿主挂载）时才释放 WebGL，
  // 避免分屏移动/重组时旧面板延迟 cleanup 误杀新面板正在使用的活 WebGL 渲染器。
  if (
    entry.adapter &&
    (ownsHost || (ownsListener && (!hostEl || !entry.containerEl?.parentNode)))
  ) {
    entry.adapter.suspendGpu();
  }
  if (ownsHost && hostEl && entry.containerEl) {
    hostEl.removeChild(entry.containerEl);
  }
}

/** 立即重新 fit 终端并向后端 PTY 同步 `cols/rows`。 */
export function syncPtyEntrySizeNow(poolKey: string): void {
  const entry = pool.get(poolKey);
  if (!entry || entry.destroyed || !entry.xtermMounted || !entry.adapter) {
    return;
  }
  const host = entry.containerEl?.parentElement;
  if (!host || host.clientWidth === 0 || host.clientHeight === 0) return;
  if (entry.listener?.isPaneActive && !entry.listener.isPaneActive()) return;
  try {
    const dims = entry.adapter.fit();
    if (dims && dims.cols > 0 && dims.rows > 0) {
      if (entry.transport) {
        entry.transport.resize(dims.cols, dims.rows);
      } else {
        entry.pendingResize = { cols: dims.cols, rows: dims.rows };
      }
      entry.adapter.refresh();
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

/** 将最新 `prefs.terminal` 实时同步到已存在的常驻终端实例；切换渲染引擎时无缝热切换且不杀后端 PTY。 */
export function syncPtyEntryPrefs(
  poolKey: string,
  prefs: TerminalPrefs,
  prefersReducedMotion: boolean,
): void {
  const entry = pool.get(poolKey);
  if (!entry || entry.destroyed) return;
  entry.terminalPrefs = prefs;
  entry.prefersReducedMotion = prefersReducedMotion;

  if (entry.requestedBackend !== prefs.terminalRenderer) {
    entry.requestedBackend = prefs.terminalRenderer;
    initRendererForEntry(entry, true);
    return;
  }

  const adapter = entry.adapter;
  if (!adapter) return;
  const { geometryChanged } = adapter.applyPrefs(prefs, prefersReducedMotion);
  if (geometryChanged) {
    syncPtyEntrySizeNow(poolKey);
  }
}

export function getPtyEntryRuntime(poolKey: string): {
  adapter: TerminalRendererAdapter | null;
  term: XTerm | null;
  searchAddon: SearchAddon | null;
  transport: PtyTransport | null;
  hasOutput: boolean;
  logMirrorText: string;
} | null {
  const entry = pool.get(poolKey);
  if (!entry || entry.destroyed) return null;
  return {
    adapter: entry.adapter,
    term: entry.adapter?.rawXterm ?? null,
    searchAddon: entry.adapter?.rawSearchAddon ?? null,
    transport: entry.transport,
    hasOutput: entry.hasOutput,
    logMirrorText: entry.logMirror.getText(),
  };
}

/** 重启指定终端（退出横幅点击重启时销毁旧连接并在同 poolKey 下重建；若原 PTY 已 4404/需保留后端则跳过 DELETE）。 */
export function restartPtyEntry(
  poolKey: string,
  options: PtyPoolAcquireOptions,
  destroyOptions?: DestroyPtyOptions,
): PtyPoolSnapshot {
  destroyPtyEntry(poolKey, undefined, destroyOptions);
  return acquirePtyEntry(poolKey, options);
}

export interface DestroyPtyOptions {
  /** 仅释放前端渲染器与 WebSocket 视图，保留后端运行中的 PTY 进程（用于仅关闭标签视图或服务端已回收租约）。 */
  preserveBackend?: boolean;
}

function escapeRegExp(raw: string): string {
  return raw.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

/**
 * 识别标签携带的 ID 是否为后端已创建的真实 PTY `terminal_id`（如 `term_01J...`）：
 * - 剔除前端 `workbench.ts` / `NewTabLauncher` 为新开空白终端合成的本地占位符（`term_${botId}_${seq}`、`term_default_*`、`term:local_*`）；
 * - 命中真实后端 `term_*` 时，`TerminalTab` 直接建立 WebSocket 附着并重放历史缓冲，绝不调用 `createWorktreeTerminal` 另起空壳。
 */
export function resolveAttachedBackendTerminalId(
  rawId: string | null | undefined,
  botId?: string | null,
): string | null {
  if (!rawId) return null;
  const trimmed = rawId.trim();
  if (!trimmed) return null;
  const cleaned = trimmed.startsWith('term:')
    ? trimmed.slice('term:'.length).trim()
    : trimmed;
  if (!cleaned.startsWith('term_') || cleaned.length <= 5) {
    return null;
  }
  if (
    /^term_default_[a-z0-9]+$/i.test(cleaned) ||
    cleaned.startsWith('term_local_')
  ) {
    return null;
  }
  const cleanBotId = botId?.trim();
  if (cleanBotId) {
    const localPlaceholderRe = new RegExp(
      `^term_${escapeRegExp(cleanBotId)}_[a-z0-9]+$`,
      'i',
    );
    if (localPlaceholderRe.test(cleaned)) {
      return null;
    }
  }
  return cleaned;
}

/**
 * 唯一销毁时机（用户主动关标签 / 删除 Bot / 退出 App）：
 * 释放渲染适配器（含 WebGL / WASM 内存）、关闭 WebSocket；当 `preserveBackend !== true` 时调用后端 `deleteTerminal` 终止进程。
 */
export function destroyPtyEntry(
  poolKey: string,
  onDeleteBackend?: (terminalId: string) => void,
  options?: DestroyPtyOptions,
): boolean {
  const entry = pool.get(poolKey);
  if (!entry) return false;
  entry.destroyed = true;
  entry.rendererBootSeq += 1;
  entry.connectCancelled = true;
  if (options?.preserveBackend) {
    entry.preserveBackendOnDestroy = true;
    entry.onDisconnectPty = undefined;
  }
  entry.pendingInputs = [];
  entry.pendingOutputs = [];
  entry.pendingResize = null;
  entry.writeBackpressure.reset();
  entry.logMirror.cancelPending();
  if (entry.resizeTimer !== null) {
    clearTimeout(entry.resizeTimer);
    entry.resizeTimer = null;
  }
  entry.themeObserver?.disconnect();
  entry.themeObserver = null;
  entry.transport?.dispose();
  entry.transport = null;
  entry.adapter?.dispose();
  entry.adapter = null;
  entry.containerEl?.remove();
  entry.containerEl = null;
  entry.listener = null;

  const tid = entry.backendTerminalId;
  entry.backendTerminalId = null;
  if (tid && !options?.preserveBackend) {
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
  options?: DestroyPtyOptions,
): number {
  let count = 0;
  for (const key of [...pool.keys()]) {
    if (key === prefix || key.startsWith(`${prefix}:`)) {
      if (destroyPtyEntry(key, onDeleteBackend, options)) {
        count += 1;
      }
    }
  }
  return count;
}

const LEASE_TERMINAL_CLEANUP_SYMBOL = Symbol.for(
  'ello.workbench.leaseTerminalCleanup',
);

// 向全局注册租约终端视图清理钩子（模块一旦加载且存在保活实例即保证已注册），
// 供 features/connection 的 cleanup_lease 同步释放 pty-pool 与 usePtyStore，避免跨 Feature 反向环依赖。
Reflect.set(globalThis, LEASE_TERMINAL_CLEANUP_SYMBOL, (tid: string) => {
  destroyPtyEntriesByPrefix(tid, undefined, { preserveBackend: true });
  usePtyStore.getState().closeSession(tid);
});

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

/** 查询与指定外层终端标签前缀关联的首个真实后端 PTY `terminal_id`。 */
export function getPtyBackendTerminalIdByPrefix(prefix: string): string | null {
  for (const [key, entry] of pool) {
    if (
      (key === prefix || key.startsWith(`${prefix}:`)) &&
      entry.backendTerminalId
    ) {
      return entry.backendTerminalId;
    }
  }
  return null;
}

/** 返回当前所有存在运行中前台进程的常驻 PTY 池条目摘要。 */
export function listActivePtyPoolEntries(): Array<{
  poolKey: string;
  backendTerminalId: string | null;
  runningProcess: string;
}> {
  const out: Array<{
    poolKey: string;
    backendTerminalId: string | null;
    runningProcess: string;
  }> = [];
  for (const entry of pool.values()) {
    if (!entry.destroyed && entry.runningProcess) {
      out.push({
        poolKey: entry.poolKey,
        backendTerminalId: entry.backendTerminalId,
        runningProcess: entry.runningProcess,
      });
    }
  }
  return out;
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
  if (!entry || entry.destroyed || entry.mode === 'error') return false;
  if (entry.transport) {
    entry.transport.sendInput(data);
    return true;
  }
  if (entry.mode === 'connecting') {
    entry.pendingInputs.push(data);
    return true;
  }
  return false;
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
