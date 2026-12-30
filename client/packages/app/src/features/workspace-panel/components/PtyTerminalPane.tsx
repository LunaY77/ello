import '@xterm/xterm/css/xterm.css';

import {
  CircleStop,
  Clipboard,
  Columns2,
  Copy,
  RefreshCw,
  Rows2,
  Search,
  Trash2,
  X,
} from 'lucide-react';
import {
  useCallback,
  useEffect,
  useEffectEvent,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
  type MouseEvent,
  type ReactNode,
} from 'react';

import {
  acquirePtyEntry,
  attachPtyEntry,
  detachPtyEntry,
  getPtyEntryRuntime,
  resizePtyEntryThrottled,
  restartPtyEntry,
  syncPtyEntryPrefs,
  syncPtyEntrySizeNow,
  type PtyPoolListener,
} from '../model/pty-pool';
import { resolveXtermTheme } from '../model/pty-theme';
import {
  createPtyTransport,
  createTerminalLogMirror,
  createTerminalWriteBackpressure,
  type PtyConnectionMode,
  type PtyExitInfo,
  type PtyLogEntry,
  type PtyTransport,
  type TerminalLogMirror,
} from '../model/pty-transport';
import {
  createXtermRendererAdapter,
  resolveTerminalRendererAdapter,
  type TerminalAdapterOptions,
  type TerminalRendererAdapter,
} from '../model/terminal-renderer-adapter';

import { TERMINAL_ATTACH_COPY } from './terminal-attach-copy';
import { findFileLinksInLine } from './terminal-links';
import { TerminalExitBanner } from './TerminalExitBanner';
import { TerminalSearchBar } from './TerminalSearchBar';

import { usePaneActive } from '@/components/layouts';
import { Button } from '@/components/ui/button';
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuShortcut,
  ContextMenuTrigger,
} from '@/components/ui/context-menu';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import { isMac } from '@/lib/platform';
import {
  resolveTerminalFontFamily,
  type TerminalRendererBackend,
  useTerminalPrefs,
} from '@/store/prefs';
import { cn } from '@/utils/cn';

/** 将工作树绝对路径格式化为终端顶栏短目录名（如 `/private/tmp/.../repos/nebula-core` → `nebula-core`、`~/code/ello` → `ello`、`/` → `/`、`C:\` → `C:/`）。 */
function formatTerminalShortDir(rawCwd: string): string {
  const trimmed = rawCwd.trim();
  if (!trimmed) return '';
  const slashNormalized = trimmed.replace(/\\/g, '/');
  if (slashNormalized === '~') return '~';
  if (/^\/+$/.test(slashNormalized)) return '/';
  const windowsDriveRoot = /^([A-Za-z]:)\/+$/.exec(slashNormalized);
  if (windowsDriveRoot?.[1]) return `${windowsDriveRoot[1]}/`;
  const normalized = slashNormalized.replace(/\/+$/, '');
  if (!normalized) return '/';
  const parts = normalized.split('/').filter(Boolean);
  return parts.at(-1) ?? normalized;
}

function fitAndResizeAdapter(
  adapter: TerminalRendererAdapter,
  transport: PtyTransport | null,
): void {
  try {
    const dims = adapter.fit();
    if (dims && dims.cols > 0 && dims.rows > 0) {
      transport?.resize(dims.cols, dims.rows);
    }
  } catch {
    // Ignore zero-size container while drawer animates/collapses
  }
}

function openAdapterWithXtermFallback(
  host: HTMLDivElement,
  candidate: TerminalRendererAdapter,
  createFallback: () => TerminalRendererAdapter,
): TerminalRendererAdapter | null {
  try {
    host.innerHTML = '';
    candidate.open(host);
    return candidate;
  } catch {
    candidate.dispose();
    host.innerHTML = '';
    if (candidate.backend !== 'ghostty') {
      return null;
    }
    try {
      const fallback = createFallback();
      fallback.open(host);
      return fallback;
    } catch {
      return null;
    }
  }
}

function safeCreateXtermAdapter(
  options: TerminalAdapterOptions,
): TerminalRendererAdapter | null {
  try {
    return createXtermRendererAdapter(options);
  } catch {
    return null;
  }
}

function supportsXtermRuntime(): boolean {
  if (typeof window === 'undefined' || typeof document === 'undefined') {
    return false;
  }
  if (typeof navigator !== 'undefined' && /jsdom/i.test(navigator.userAgent)) {
    return false;
  }
  return typeof ResizeObserver !== 'undefined';
}

function usePrefersReducedMotion(): boolean {
  const [reduced, setReduced] = useState(() =>
    typeof window !== 'undefined' && typeof window.matchMedia === 'function'
      ? window.matchMedia('(prefers-reduced-motion: reduce)').matches
      : false,
  );
  useEffect(() => {
    if (
      typeof window === 'undefined' ||
      typeof window.matchMedia !== 'function'
    ) {
      return undefined;
    }
    const mq = window.matchMedia('(prefers-reduced-motion: reduce)');
    const onChange = () => {
      setReduced(mq.matches);
    };
    mq.addEventListener('change', onChange);
    return () => {
      mq.removeEventListener('change', onChange);
    };
  }, []);
  return reduced;
}

function countLogMatches(
  logs: PtyLogEntry[],
  query: string,
  caseSensitive: boolean,
  regex: boolean,
): number {
  if (!query) return 0;
  if (regex) {
    try {
      const flags = caseSensitive ? 'g' : 'gi';
      const re = new RegExp(query, flags);
      let total = 0;
      for (const entry of logs) {
        const matches = entry.text.match(re);
        if (matches) total += matches.length;
      }
      return total;
    } catch {
      return 0;
    }
  }
  const needle = caseSensitive ? query : query.toLowerCase();
  let total = 0;
  for (const entry of logs) {
    const haystack = caseSensitive ? entry.text : entry.text.toLowerCase();
    let from = 0;
    while (from < haystack.length) {
      const idx = haystack.indexOf(needle, from);
      if (idx === -1) break;
      total += 1;
      from = idx + needle.length;
    }
  }
  return total;
}

function formatInitialLogsForXterm(entries: PtyLogEntry[]): string {
  return entries
    .map((entry) => {
      const normalized = entry.text.replace(/\r?\n/g, '\r\n');
      if (entry.kind === 'cmd') {
        return `\x1b[36m$\x1b[0m ${normalized}`;
      }
      if (entry.kind === 'ok') {
        return `\x1b[32m${normalized}\x1b[0m`;
      }
      if (entry.kind === 'err') {
        return `\x1b[31m${normalized}\x1b[0m`;
      }
      return normalized;
    })
    .join('\r\n');
}

function renderLogLineWithLinks(
  text: string,
  onOpenFile?: (filePath: string, line?: number) => void,
): ReactNode {
  if (!onOpenFile) return text;
  const links = findFileLinksInLine(text);
  if (links.length === 0) return text;

  const nodes: ReactNode[] = [];
  let cursor = 0;
  for (const link of links) {
    if (link.startIndex > cursor) {
      nodes.push(text.slice(cursor, link.startIndex));
    }
    nodes.push(
      <button
        key={`${link.path}-${String(link.startIndex)}`}
        type="button"
        onClick={() => {
          onOpenFile(link.path, link.line);
        }}
        className="inline cursor-pointer rounded-xs font-mono text-link underline decoration-link/50 underline-offset-2 hover:decoration-link"
      >
        {link.raw}
      </button>,
    );
    cursor = link.endIndex;
  }
  if (cursor < text.length) {
    nodes.push(text.slice(cursor));
  }
  return nodes;
}

export interface PtyTerminalPaneProps {
  paneId: string;
  /** 传入非空 `poolKey` 时接入常驻 PTY 连接池：切标签/切 Bot Space 仅 detach/attach DOM，不杀后端进程。 */
  poolKey?: string;
  cwd: string;
  branch: string;
  wsUrl?: string | null;
  /** 按需向后端创建 PTY 并返回签名后的 WebSocket 地址。 */
  connectPty?: () => Promise<{ wsUrl: string; terminalId: string } | null>;
  onDisconnectPty?: (terminalId: string) => void;
  onOpenFile?: (filePath: string, line?: number) => void;
  onOpenUrl?: (url: string) => void;
  /** 是否处于多分屏态（true 显 24px 焦点指示条 + ×；false 显 28px 单 Pane 微条 + 左右/上下分屏 2 钮）。 */
  isSplit?: boolean;
  active?: boolean;
  onFocus?: () => void;
  onSplitHorizontal?: () => void;
  onSplitVertical?: () => void;
  onActiveProcessChange?: (active: boolean, processLabel?: string) => void;
  onClosePane?: () => void;
  closePaneLabel?: string;
  /** 单窗格附着 Agent PTY 标签页的关闭触发回调（区分仅关视图或停止进程）。 */
  onCloseAttachedTab?: () => void;
  closeAttachedTabLabel?: string;
  /** 当原附着 PTY 返回 WS 4404（已结束/不存在）且用户选择新建工作树终端时触发，切换到新建终端流而非死循环重连旧 ID。 */
  onRestartFromNotFound?: () => void;
  /** 当原附着 PTY 不存在（4404）时，当前是否具备可退回新建的工作树上下文。 */
  canFallbackToNewTerminal?: boolean;
  /** 当原附着 PTY 不存在（4404）且无工作树可新建时，提供一键关闭视图回调。 */
  onCloseMissingTab?: () => void;
  errorOverride?: string | null;
  /** 仅供 Storybook / 测试注入初始查找态与退出态，生产默认不传。 */
  initialSearchOpen?: boolean;
  initialSearchQuery?: string;
  exitStateOverride?: PtyExitInfo | null;
  initialLogs?: PtyLogEntry[];
  /** 仅供 Storybook / 组件单测显式启用离线假终端，生产默认 `false`。 */
  offlineMock?: boolean;
  /** 由外层 `36px` 分屏面板头统一承载终端标题/工作目录/端口胶囊时隐藏内部重复顶条。 */
  hideMicrobar?: boolean;
  /** 独立渲染时内联嵌入 `36px` 终端单行头的端口胶囊等槽位（杜绝三层顶条叠罗汉）。 */
  inlineHeaderCenter?: ReactNode;
}

type NonPooledWsState =
  | { status: 'mock'; seq: number }
  | { status: 'resolving'; seq: number }
  | { status: 'ready'; wsUrl: string; seq: number }
  | { status: 'not_found'; seq: number }
  | { status: 'error'; message?: string; seq: number };

/**
 * 极简实时 `@xterm/xterm` PTY 窗格：
 * - 单 Pane 28px 超静音微条（cwd · branch + 左右/上下分屏 2 钮）；分屏态 24px 焦点条（zsh · cwd · branch + ×）
 * - 无头部放大镜钮、无底部命令输入框、无常驻连接状态灰胶囊；点击画布即聚焦 xterm
 * - 实时联动 `prefs.terminal`（字体/字号/行高/光标/闪烁/剪贴板/scrollback）
 */
export function PtyTerminalPane({
  paneId,
  poolKey,
  cwd,
  branch,
  wsUrl = null,
  connectPty,
  onDisconnectPty,
  onOpenFile,
  onOpenUrl,
  isSplit = false,
  active = true,
  onFocus,
  onSplitHorizontal,
  onSplitVertical,
  onActiveProcessChange,
  onClosePane,
  closePaneLabel,
  onCloseAttachedTab,
  closeAttachedTabLabel,
  onRestartFromNotFound,
  canFallbackToNewTerminal = true,
  onCloseMissingTab,
  errorOverride = null,
  initialSearchOpen = false,
  initialSearchQuery = '',
  exitStateOverride = null,
  initialLogs,
  offlineMock = false,
  hideMicrobar = false,
  inlineHeaderCenter,
}: PtyTerminalPaneProps) {
  const { t, pick } = useI18n();
  const paneActive = usePaneActive();
  const prefersReducedMotion = usePrefersReducedMotion();
  const terminalPrefs = useTerminalPrefs();

  const [logs, setLogs] = useState<PtyLogEntry[]>(() => initialLogs ?? []);
  const [hasOutput, setHasOutput] = useState<boolean>(() =>
    Boolean(initialLogs && initialLogs.length > 0),
  );
  const [mode, setMode] = useState<PtyConnectionMode>(() =>
    offlineMock ? 'mock' : 'connecting',
  );
  const [runningProcess, setRunningProcess] = useState<string | null>(null);
  const [xtermMounted, setXtermMounted] = useState(false);
  const [activeBackend, setActiveBackend] =
    useState<TerminalRendererBackend | null>(null);
  const [wsState, setWsState] = useState<NonPooledWsState>(() => {
    if (offlineMock) return { status: 'mock', seq: 0 };
    if (wsUrl) return { status: 'ready', wsUrl, seq: 0 };
    if (connectPty) return { status: 'resolving', seq: 0 };
    return { status: 'error', seq: 0 };
  });
  const [reconnectSeq, setReconnectSeq] = useState(0);
  const [exitState, setExitState] = useState<PtyExitInfo | null>(null);

  // ⌘F terminal-local floating search bar state
  const [searchOpen, setSearchOpen] = useState(initialSearchOpen);
  const [searchQuery, setSearchQuery] = useState(initialSearchQuery);
  const [caseSensitive, setCaseSensitive] = useState(false);
  const [regex, setRegex] = useState(false);
  const [searchResultIndex, setSearchResultIndex] = useState(-1);
  const [searchResultCount, setSearchResultCount] = useState(0);
  const [searchFocusSeq, setSearchFocusSeq] = useState(0);
  const [xtermContentSeq, setXtermContentSeq] = useState(0);

  const xtermHostRef = useRef<HTMLDivElement>(null);
  const surfaceRef = useRef<HTMLDivElement>(null);
  const logRef = useRef<HTMLDivElement>(null);
  const logMirrorRef = useRef<HTMLDivElement>(null);
  const logMirrorControllerRef = useRef<TerminalLogMirror | null>(null);
  const hasOutputRef = useRef<boolean>(
    Boolean(initialLogs && initialLogs.length > 0),
  );
  const adapterRef = useRef<TerminalRendererAdapter | null>(null);
  const transportRef = useRef<PtyTransport | null>(null);
  const terminalIdRef = useRef<string | null>(null);

  const hasConnectPty = Boolean(connectPty);
  const hasDisconnectPty = Boolean(onDisconnectPty);
  const preserveBackendOnRestartRef = useRef(false);
  const handledPoolRestartSeqRef = useRef(0);

  // 通过 React 19 `useEffectEvent` 直接读取最新 props/state，避免为保活 Effect 维护一排手工 Ref 同步 Effect。
  const readRuntimeState = useEffectEvent(() => ({
    paneActive,
    searchOpen,
    terminalPrefs,
    prefersReducedMotion,
    initialLogs,
    exitState,
    hasDisconnectPty,
  }));

  const invokeConnectPty = useEffectEvent(() =>
    connectPty ? connectPty() : Promise.resolve(null),
  );

  const invokeDisconnectPty = useEffectEvent((terminalId: string) => {
    onDisconnectPty?.(terminalId);
  });

  const notifyActiveProcess = useEffectEvent(
    (isActive: boolean, label?: string) => {
      onActiveProcessChange?.(isActive, label);
    },
  );

  const notifyOpenFile = useEffectEvent((filePath: string, line?: number) => {
    onOpenFile?.(filePath, line);
  });

  const notifyOpenUrl = useEffectEvent((url: string) => {
    onOpenUrl?.(url);
  });

  const focusTerminalSurface = useCallback(() => {
    if (adapterRef.current) {
      adapterRef.current.focus();
      return;
    }
    surfaceRef.current?.focus();
  }, []);

  const openSearch = useCallback(() => {
    setSearchOpen(true);
    setSearchFocusSeq((seq) => seq + 1);
  }, []);

  const closeSearch = useCallback(() => {
    setSearchOpen(false);
    adapterRef.current?.clearSearchDecorations();
    focusTerminalSurface();
  }, [focusTerminalSurface]);

  const syncTerminalSize = useEffectEvent(() => {
    if (!paneActive) return;
    if (poolKey) {
      syncPtyEntrySizeNow(poolKey);
      return;
    }
    const host = xtermHostRef.current;
    const adapter = adapterRef.current;
    if (!host || !adapter) return;
    if (host.clientWidth === 0 || host.clientHeight === 0) return;
    fitAndResizeAdapter(adapter, transportRef.current);
  });

  // Re-sync terminal dimensions via rAF when pane returns to active from w-0 inert keep-alive
  useEffect(() => {
    if (!paneActive) return;
    const rafId = requestAnimationFrame(() => {
      syncTerminalSize();
    });
    return () => {
      cancelAnimationFrame(rafId);
    };
  }, [paneActive]);

  // Live-sync `prefs.terminal` changes to active terminal renderer in milliseconds
  useEffect(() => {
    if (poolKey) {
      syncPtyEntryPrefs(poolKey, terminalPrefs, prefersReducedMotion);
      return;
    }
    const adapter = adapterRef.current;
    if (!adapter) return;
    const { geometryChanged } = adapter.applyPrefs(
      terminalPrefs,
      prefersReducedMotion,
    );
    if (geometryChanged) {
      syncTerminalSize();
    }
  }, [poolKey, prefersReducedMotion, terminalPrefs]);

  useEffect(() => {
    if (poolKey) return;
    let cancelled = false;
    if (offlineMock) {
      setMode('mock');
      setExitState(null);
      setWsState({ status: 'mock', seq: reconnectSeq });
      return;
    }
    if (wsUrl) {
      setMode('connecting');
      setExitState(null);
      setWsState({ status: 'ready', wsUrl, seq: reconnectSeq });
      return;
    }
    if (!hasConnectPty) {
      setMode('error');
      setExitState({ code: null, reason: 'disconnect' });
      setWsState({ status: 'error', seq: reconnectSeq });
      return;
    }
    setMode('connecting');
    setExitState(null);
    setWsState({ status: 'resolving', seq: reconnectSeq });
    void invokeConnectPty()
      .then((res) => {
        if (cancelled) {
          if (res?.terminalId) {
            invokeDisconnectPty(res.terminalId);
          }
          return;
        }
        if (res) {
          terminalIdRef.current = res.terminalId;
          setWsState({ status: 'ready', wsUrl: res.wsUrl, seq: reconnectSeq });
        } else {
          setMode('error');
          setExitState({ code: null, reason: 'disconnect' });
          setWsState({ status: 'error', seq: reconnectSeq });
        }
      })
      .catch((error: unknown) => {
        if (cancelled) return;
        const status =
          typeof error === 'object' && error !== null && 'status' in error
            ? (error as { status?: unknown }).status
            : undefined;
        if (status === 404) {
          setMode('error');
          setExitState({ code: 404, reason: 'not_found' });
          setWsState({ status: 'not_found', seq: reconnectSeq });
          return;
        }
        const message =
          error instanceof Error && error.message.trim()
            ? error.message.trim()
            : undefined;
        setMode('error');
        setExitState({
          code: null,
          reason: 'disconnect',
          ...(message ? { message } : {}),
        });
        setWsState({ status: 'error', message, seq: reconnectSeq });
      });

    return () => {
      cancelled = true;
      const tid = terminalIdRef.current;
      terminalIdRef.current = null;
      if (tid && readRuntimeState().exitState?.reason !== 'not_found') {
        invokeDisconnectPty(tid);
      }
    };
  }, [hasConnectPty, offlineMock, paneId, poolKey, wsUrl, reconnectSeq]);

  // 常驻连接池模式：仅 attach/detach DOM 与监听，不销毁 xterm 或后端 zsh 进程
  useEffect(() => {
    if (!poolKey) return;
    const host = xtermHostRef.current;
    const runtimeSnapshot = readRuntimeState();
    const acquireOptions = {
      cwd,
      branch,
      wsUrl,
      offlineMock,
      connectPty: hasConnectPty ? () => invokeConnectPty() : undefined,
      onDisconnectPty: runtimeSnapshot.hasDisconnectPty
        ? (tid: string) => {
            invokeDisconnectPty(tid);
          }
        : undefined,
      terminalPrefs: runtimeSnapshot.terminalPrefs,
      prefersReducedMotion: runtimeSnapshot.prefersReducedMotion,
      supportsXterm: supportsXtermRuntime(),
      initialLogs: runtimeSnapshot.initialLogs,
    };

    const listener: PtyPoolListener = {
      onLogsChange: (nextLogs) => {
        setLogs(nextLogs);
      },
      onLogMirrorText: (text) => {
        if (logMirrorRef.current && logMirrorRef.current.textContent !== text) {
          logMirrorRef.current.textContent = text;
        }
      },
      onModeChange: (nextMode) => {
        if (nextMode === 'error') {
          const runtimeNow = getPtyEntryRuntime(poolKey);
          if (runtimeNow?.hasOutput) {
            hasOutputRef.current = true;
            setHasOutput(true);
          }
        }
        setMode(nextMode);
      },
      onActiveProcessChange: (isActive, label) => {
        setRunningProcess(isActive ? (label ?? 'process') : null);
        notifyActiveProcess(isActive, label);
      },
      onExit: (info) => {
        const runtimeNow = getPtyEntryRuntime(poolKey);
        if (runtimeNow?.hasOutput) {
          hasOutputRef.current = true;
          setHasOutput(true);
        }
        setExitState(info);
      },
      onSearchResults: (idx, count) => {
        setSearchResultIndex(idx);
        setSearchResultCount(count);
      },
      onOpenFile: (filePath, line) => {
        notifyOpenFile(filePath, line);
      },
      onOpenUrl: (url) => {
        notifyOpenUrl(url);
      },
      onOpenSearch: () => {
        setSearchOpen(true);
        setSearchFocusSeq((seq) => seq + 1);
      },
      onCloseSearch: () => {
        setSearchOpen(false);
        adapterRef.current?.clearSearchDecorations();
      },
      onRendererChange: (backend, mounted) => {
        const nextRuntime = getPtyEntryRuntime(poolKey);
        adapterRef.current = nextRuntime?.adapter ?? null;
        setActiveBackend(backend);
        setXtermMounted(mounted);
      },
      isSearchOpen: () => readRuntimeState().searchOpen,
      isPaneActive: () => readRuntimeState().paneActive,
      getTerminalPrefs: () => readRuntimeState().terminalPrefs,
    };

    // 仅当 reconnectSeq 实际递增时触发重启，避免 branch/cwd 等依赖更新误重启存活连接。
    if (reconnectSeq > handledPoolRestartSeqRef.current) {
      handledPoolRestartSeqRef.current = reconnectSeq;
      const preserveBackend =
        preserveBackendOnRestartRef.current ||
        !runtimeSnapshot.hasDisconnectPty;
      preserveBackendOnRestartRef.current = false;
      restartPtyEntry(poolKey, acquireOptions, { preserveBackend });
    } else {
      acquirePtyEntry(poolKey, acquireOptions);
    }

    const snap = attachPtyEntry(
      poolKey,
      host,
      listener,
      runtimeSnapshot.initialLogs,
    );
    const runtime = getPtyEntryRuntime(poolKey);
    adapterRef.current = runtime?.adapter ?? null;
    transportRef.current = runtime?.transport ?? null;

    if (snap) {
      setLogs(snap.logs);
      hasOutputRef.current = snap.hasOutput;
      setHasOutput(snap.hasOutput);
      setMode(snap.mode);
      setRunningProcess(snap.runningProcess);
      setExitState(snap.exitState);
      setXtermMounted(snap.xtermMounted);
      setActiveBackend(snap.activeBackend);
      if (logMirrorRef.current) {
        logMirrorRef.current.textContent = snap.logMirrorText;
      }
      notifyActiveProcess(
        Boolean(snap.runningProcess),
        snap.runningProcess ?? undefined,
      );
    }

    const fitRaf = requestAnimationFrame(() => {
      syncPtyEntrySizeNow(poolKey);
    });

    let resizeObserver: ResizeObserver | null = null;
    if (host && typeof ResizeObserver !== 'undefined') {
      resizeObserver = new ResizeObserver((entries) => {
        const entry = entries[0];
        if (!entry) return;
        const rect = entry.contentRect;
        if (rect.width === 0 || rect.height === 0) return;
        if (!readRuntimeState().paneActive) return;
        resizePtyEntryThrottled(poolKey);
      });
      resizeObserver.observe(host);
    }

    return () => {
      cancelAnimationFrame(fitRaf);
      resizeObserver?.disconnect();
      detachPtyEntry(poolKey, host, listener);
      adapterRef.current = null;
      transportRef.current = null;
    };
  }, [branch, cwd, hasConnectPty, offlineMock, poolKey, reconnectSeq, wsUrl]);

  useEffect(() => {
    if (xtermMounted) return;
    const el = logRef.current;
    if (el) {
      el.scrollTop = el.scrollHeight;
    }
  }, [logs, xtermMounted]);

  // xterm/WebGL 首次挂载（或切回常驻池标签）后，将既有纯文本镜像一次性命令式回填至 [role="log"] 节点
  useEffect(() => {
    if (!xtermMounted || !logMirrorRef.current) return;
    const initialMirrorText = poolKey
      ? (getPtyEntryRuntime(poolKey)?.logMirrorText ?? '')
      : (logMirrorControllerRef.current?.getText() ?? '');
    if (logMirrorRef.current.textContent !== initialMirrorText) {
      logMirrorRef.current.textContent = initialMirrorText;
    }
  }, [poolKey, xtermMounted]);

  useEffect(() => {
    if (poolKey) return;
    // 严格校验 wsState.seq === reconnectSeq，彻底避免重连同 commit 用陈旧 wsUrl 建僵尸 WebSocket。
    if (
      wsState.seq !== reconnectSeq ||
      wsState.status === 'resolving' ||
      wsState.status === 'error' ||
      wsState.status === 'not_found'
    ) {
      transportRef.current = null;
      return;
    }

    let cancelled = false;
    let adapter: TerminalRendererAdapter | null = null;
    let resizeObserver: ResizeObserver | null = null;
    let themeObserver: MutationObserver | null = null;
    let initialFitRaf: number | null = null;
    const pendingOutputs: string[] = [];
    const writeBackpressure = createTerminalWriteBackpressure({
      write: (chunk, onAck) => {
        adapter?.write(chunk, onAck);
      },
    });
    const logMirror = createTerminalLogMirror({
      onFlush: (text) => {
        if (
          adapter &&
          logMirrorRef.current &&
          logMirrorRef.current.textContent !== text
        ) {
          logMirrorRef.current.textContent = text;
        }
      },
    });
    logMirrorControllerRef.current = logMirror;

    setExitState(null);

    const transport = createPtyTransport({
      cwd,
      branch,
      wsUrl: wsState.status === 'ready' ? wsState.wsUrl : null,
      offlineMock: wsState.status === 'mock',
      shouldEmitLog: () => adapter === null,
      onOutput: (chunk) => {
        if (chunk) {
          hasOutputRef.current = true;
          logMirror.append(chunk);
        }
        if (adapter) {
          writeBackpressure.write(chunk);
        } else {
          pendingOutputs.push(chunk);
          if (pendingOutputs.length > 512) {
            pendingOutputs.splice(0, pendingOutputs.length - 512);
          }
        }
      },
      onLog: (entry) => {
        if (adapter) return;
        setLogs((prev) => [...prev.slice(-199), entry]);
      },
      onClear: () => {
        hasOutputRef.current = false;
        setHasOutput(false);
        if (!adapter) {
          setLogs([]);
        }
        pendingOutputs.length = 0;
        writeBackpressure.reset();
        logMirror.clear();
        adapter?.clear();
      },
      onModeChange: (nextMode) => {
        if (nextMode === 'error' && hasOutputRef.current) {
          setHasOutput(true);
        }
        setMode(nextMode);
      },
      onActiveProcessChange: (isActive, label) => {
        setRunningProcess(isActive ? (label ?? 'process') : null);
        notifyActiveProcess(isActive, label);
      },
      onExit: (info) => {
        if (hasOutputRef.current) {
          setHasOutput(true);
        }
        setExitState(info);
      },
    });
    transportRef.current = transport;

    const host = xtermHostRef.current;
    const canMount = supportsXtermRuntime() && host !== null;

    const buildAdapterOptions = (): TerminalAdapterOptions => {
      const current = readRuntimeState();
      return {
        prefs: current.terminalPrefs,
        prefersReducedMotion: current.prefersReducedMotion,
        theme: resolveXtermTheme(),
        onData: (chunk) => {
          transport.sendInput(chunk);
        },
        onSelectionChange: (selected) => {
          if (!readRuntimeState().terminalPrefs.copyOnSelect) return;
          if (selected && typeof navigator !== 'undefined') {
            void navigator.clipboard.writeText(selected).catch(() => {
              // Ignore clipboard permission denials in non-secure contexts
            });
          }
        },
        onOpenFile: (filePath, line) => {
          notifyOpenFile(filePath, line);
        },
        onOpenUrl: (url) => {
          notifyOpenUrl(url);
        },
        onSearchResults: (resultIndex, resultCount) => {
          setSearchResultIndex(resultIndex);
          setSearchResultCount(resultCount);
        },
        customKeyEventHandler: (event) => {
          if (event.type !== 'keydown') return true;
          const runtimeNow = readRuntimeState();
          if (!runtimeNow.paneActive) return true;
          const mod = isMac()
            ? event.metaKey && !event.ctrlKey
            : event.ctrlKey && !event.metaKey;
          if (mod && !event.altKey && event.key.toLowerCase() === 'f') {
            event.preventDefault();
            setSearchOpen(true);
            setSearchFocusSeq((seq) => seq + 1);
            return false;
          }
          if (event.key === 'Escape' && runtimeNow.searchOpen) {
            event.preventDefault();
            setSearchOpen(false);
            adapterRef.current?.clearSearchDecorations();
            return false;
          }
          // Pause canvas key capture while floating search bar is open
          if (runtimeNow.searchOpen) {
            return false;
          }
          return true;
        },
      };
    };

    const mountAdapter = (candidate: TerminalRendererAdapter): void => {
      if (cancelled || !host) {
        candidate.dispose();
        return;
      }
      const activeAdapter = openAdapterWithXtermFallback(host, candidate, () =>
        createXtermRendererAdapter(buildAdapterOptions()),
      );
      if (!activeAdapter) {
        setXtermMounted(false);
        setActiveBackend(null);
        return;
      }

      adapter = activeAdapter;
      adapterRef.current = activeAdapter;
      setActiveBackend(activeAdapter.backend);

      initialFitRaf = requestAnimationFrame(() => {
        initialFitRaf = null;
        if (cancelled) return;
        activeAdapter.setTheme(resolveXtermTheme());
        syncTerminalSize();
        activeAdapter.refresh();
      });
      setXtermMounted(true);

      resizeObserver = new ResizeObserver((entries) => {
        const entry = entries[0];
        if (!entry) return;
        const rect = entry.contentRect;
        if (rect.width === 0 || rect.height === 0) return;
        if (!readRuntimeState().paneActive) return;
        fitAndResizeAdapter(activeAdapter, transportRef.current);
      });
      resizeObserver.observe(host);

      themeObserver = new MutationObserver(() => {
        activeAdapter.setTheme(resolveXtermTheme());
      });
      themeObserver.observe(document.documentElement, {
        attributes: true,
        attributeFilter: ['class'],
      });

      const seeded = readRuntimeState().initialLogs;
      if (seeded && seeded.length > 0) {
        const payload = `\r\n${formatInitialLogsForXterm(seeded)}\r\n`;
        hasOutputRef.current = true;
        logMirror.append(payload);
        writeBackpressure.write(payload, () => {
          setXtermContentSeq((seq) => seq + 1);
        });
      }
      if (pendingOutputs.length > 0) {
        const queued = pendingOutputs.splice(0, pendingOutputs.length);
        for (const chunk of queued) {
          writeBackpressure.write(chunk);
        }
      }
    };

    if (canMount) {
      if (terminalPrefs.terminalRenderer === 'ghostty') {
        void resolveTerminalRendererAdapter({
          ...buildAdapterOptions(),
          requestedBackend: 'ghostty',
        })
          .then((resolved) => {
            mountAdapter(resolved);
          })
          .catch(() => {
            if (cancelled) return;
            const fallback = safeCreateXtermAdapter(buildAdapterOptions());
            if (fallback) {
              mountAdapter(fallback);
            } else {
              setXtermMounted(false);
              setActiveBackend(null);
            }
          });
      } else {
        const xtermAdapter = safeCreateXtermAdapter(buildAdapterOptions());
        if (xtermAdapter) {
          mountAdapter(xtermAdapter);
        } else {
          setXtermMounted(false);
          setActiveBackend(null);
        }
      }
    }

    return () => {
      cancelled = true;
      if (initialFitRaf !== null) {
        cancelAnimationFrame(initialFitRaf);
      }
      resizeObserver?.disconnect();
      themeObserver?.disconnect();
      writeBackpressure.reset();
      logMirror.cancelPending();
      if (logMirrorControllerRef.current === logMirror) {
        logMirrorControllerRef.current = null;
      }
      transport.dispose();
      transportRef.current = null;
      adapterRef.current = null;
      adapter?.dispose();
      adapter = null;
      setXtermMounted(false);
      setActiveBackend(null);
    };
  }, [
    paneId,
    poolKey,
    cwd,
    branch,
    wsState,
    reconnectSeq,
    terminalPrefs.terminalRenderer,
  ]);

  // Execute search when query / caseSensitive / regex / searchOpen changes
  const fallbackMatchCount = useMemo(
    () =>
      xtermMounted
        ? 0
        : countLogMatches(logs, searchQuery, caseSensitive, regex),
    [caseSensitive, logs, regex, searchQuery, xtermMounted],
  );

  useEffect(() => {
    if (!searchOpen) return;
    const activeAdapter = adapterRef.current;
    if (activeAdapter && xtermMounted) {
      if (!searchQuery) {
        activeAdapter.clearSearchDecorations();
        setSearchResultIndex(-1);
        setSearchResultCount(0);
        return;
      }
      try {
        activeAdapter.findNext(searchQuery, {
          caseSensitive,
          regex,
          incremental: true,
        });
      } catch {
        setSearchResultIndex(-1);
        setSearchResultCount(0);
      }
      return;
    }

    // Fallback / jsdom mode search counter
    if (!searchQuery) {
      setSearchResultIndex(-1);
      setSearchResultCount(0);
    } else {
      setSearchResultCount(fallbackMatchCount);
      setSearchResultIndex(fallbackMatchCount > 0 ? 0 : -1);
    }
  }, [
    caseSensitive,
    fallbackMatchCount,
    regex,
    searchOpen,
    searchQuery,
    xtermContentSeq,
    xtermMounted,
  ]);

  const handleFindNext = useCallback(() => {
    if (!searchQuery) return;
    const activeAdapter = adapterRef.current;
    if (activeAdapter && xtermMounted) {
      try {
        activeAdapter.findNext(searchQuery, {
          caseSensitive,
          regex,
        });
      } catch {
        // Ignore malformed regex
      }
      return;
    }
    if (fallbackMatchCount > 0) {
      setSearchResultIndex((prev) => (prev + 1) % fallbackMatchCount);
    }
  }, [caseSensitive, fallbackMatchCount, regex, searchQuery, xtermMounted]);

  const handleFindPrevious = useCallback(() => {
    if (!searchQuery) return;
    const activeAdapter = adapterRef.current;
    if (activeAdapter && xtermMounted) {
      try {
        activeAdapter.findPrevious(searchQuery, {
          caseSensitive,
          regex,
        });
      } catch {
        // Ignore malformed regex
      }
      return;
    }
    if (fallbackMatchCount > 0) {
      setSearchResultIndex(
        (prev) => (prev - 1 + fallbackMatchCount) % fallbackMatchCount,
      );
    }
  }, [caseSensitive, fallbackMatchCount, regex, searchQuery, xtermMounted]);

  const handleRestart = useCallback(() => {
    const activeExit = exitStateOverride ?? exitState;
    if (activeExit?.reason === 'not_found') {
      if (!canFallbackToNewTerminal) {
        return;
      }
      preserveBackendOnRestartRef.current = true;
      onRestartFromNotFound?.();
    }
    const nextSeq = reconnectSeq + 1;
    setExitState(null);
    hasOutputRef.current = false;
    setHasOutput(false);
    if (logMirrorRef.current) {
      logMirrorRef.current.textContent = '';
    }
    setMode(offlineMock ? 'mock' : 'connecting');
    if (!poolKey) {
      if (offlineMock) {
        setWsState({ status: 'mock', seq: nextSeq });
      } else if (wsUrl) {
        setWsState({ status: 'ready', wsUrl, seq: nextSeq });
      } else if (hasConnectPty) {
        setWsState({ status: 'resolving', seq: nextSeq });
      } else {
        setWsState({ status: 'error', seq: nextSeq });
      }
    }
    setReconnectSeq(nextSeq);
    focusTerminalSurface();
  }, [
    canFallbackToNewTerminal,
    exitState,
    exitStateOverride,
    focusTerminalSurface,
    hasConnectPty,
    offlineMock,
    onRestartFromNotFound,
    poolKey,
    reconnectSeq,
    wsUrl,
  ]);

  const handleCopySelection = useCallback(() => {
    const selected =
      adapterRef.current?.getSelection() ||
      (typeof window !== 'undefined'
        ? (window.getSelection()?.toString() ?? '')
        : '');
    if (!selected || typeof navigator === 'undefined') return;
    void navigator.clipboard.writeText(selected).catch(() => {
      // Ignore clipboard permission denials in non-secure contexts
    });
  }, []);

  const getActiveTransport = useCallback(
    (): PtyTransport | null =>
      poolKey
        ? (getPtyEntryRuntime(poolKey)?.transport ?? null)
        : transportRef.current,
    [poolKey],
  );

  const handlePasteClipboard = useCallback(() => {
    if (typeof navigator === 'undefined') return;
    void navigator.clipboard
      .readText()
      .then((text) => {
        if (text) {
          getActiveTransport()?.sendInput(text);
        }
      })
      .catch(() => {
        // Ignore clipboard permission denials in non-secure contexts
      });
  }, [getActiveTransport]);

  const handleSurfaceContextMenu = useCallback(
    (event: MouseEvent<HTMLDivElement>) => {
      if (!terminalPrefs.rightClickPaste) return;
      // Platform escape key opens context menu: Control+Click on macOS, Shift+RightClick elsewhere
      const escapeHeld = isMac() ? event.ctrlKey : event.shiftKey;
      if (escapeHeld) return;
      event.preventDefault();
      event.stopPropagation();
      handlePasteClipboard();
    },
    [handlePasteClipboard, terminalPrefs.rightClickPaste],
  );

  const handlePaneKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (!paneActive) return;
    const mod = isMac()
      ? event.metaKey && !event.ctrlKey
      : event.ctrlKey && !event.metaKey;
    if (mod && !event.altKey && event.key.toLowerCase() === 'f') {
      event.preventDefault();
      event.stopPropagation();
      openSearch();
      return;
    }
    if (event.key === 'Escape' && searchOpen) {
      event.preventDefault();
      event.stopPropagation();
      closeSearch();
    }
  };

  const effectiveMode: PtyConnectionMode = errorOverride ? 'error' : mode;
  const effectiveExitState: PtyExitInfo | null = exitStateOverride ?? exitState;
  const showFullSurfaceError =
    Boolean(errorOverride) ||
    (effectiveMode === 'error' &&
      effectiveExitState?.reason !== 'not_found' &&
      !exitStateOverride &&
      !hasOutput &&
      logs.length === 0);
  const fullSurfaceErrorMessage =
    errorOverride ??
    effectiveExitState?.message ??
    t('term.disconnectedBanner');

  // 从错误遮罩恢复展示终端画布后，在下一帧同步 fit 尺寸，避免隐藏期 0x0 容器未刷新。
  useEffect(() => {
    if (showFullSurfaceError) return;
    const rafId = requestAnimationFrame(() => {
      syncTerminalSize();
    });
    return () => {
      cancelAnimationFrame(rafId);
    };
  }, [showFullSurfaceError]);

  const handleFallbackKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (
      xtermMounted ||
      searchOpen ||
      showFullSurfaceError ||
      effectiveMode === 'error'
    ) {
      return;
    }
    if (event.metaKey || event.altKey) return;
    if (event.ctrlKey) {
      if (event.key.toLowerCase() === 'c') {
        event.preventDefault();
        getActiveTransport()?.interrupt();
      } else if (event.key.toLowerCase() === 'l') {
        event.preventDefault();
        getActiveTransport()?.clear();
      }
      return;
    }
    if (event.key === 'Enter') {
      event.preventDefault();
      getActiveTransport()?.sendInput('\r');
    } else if (event.key === 'Backspace') {
      event.preventDefault();
      getActiveTransport()?.sendInput('\x7f');
    } else if (event.key.length === 1) {
      event.preventDefault();
      getActiveTransport()?.sendInput(event.key);
    }
  };

  const modPrefix = isMac() ? '⌘' : 'Ctrl+';
  const showAbnormalStatus =
    effectiveMode === 'connecting' || effectiveMode === 'error';
  const shortDir = formatTerminalShortDir(cwd);
  const cleanBranch = branch.trim();
  const headerPathLabel = cleanBranch
    ? isSplit
      ? `zsh · ${shortDir} · ${cleanBranch}`
      : `${shortDir} · ${cleanBranch}`
    : isSplit
      ? `zsh · ${shortDir}`
      : shortDir;

  const suppressTopChrome = hideMicrobar && !isSplit;

  return (
    <div
      data-pty-pane={paneId}
      data-pane-active={active ? 'true' : 'false'}
      data-terminal-backend={activeBackend ?? 'fallback'}
      onMouseDown={onFocus}
      onKeyDown={handlePaneKeyDown}
      className={cn(
        '@container grid h-full min-h-0 min-w-0 grid-cols-[minmax(0,1fr)] bg-term-bg text-term-fg',
        suppressTopChrome
          ? 'grid-rows-[minmax(0,1fr)_auto]'
          : 'grid-rows-[auto_minmax(0,1fr)_auto]',
      )}
    >
      {/* 独立渲染时压缩为单行 36px 终端头（内联端口胶囊，完整工作目录收入 Tooltip）；嵌在多格 36px 面板头内时彻底隐去 */}
      {!suppressTopChrome ? (
        <div
          data-testid={isSplit ? 'terminal-split-header' : 'terminal-microbar'}
          className={cn(
            'flex min-w-0 items-center justify-between gap-1.5 overflow-hidden border-b bg-card text-xs',
            isSplit ? 'h-6 px-2' : 'h-9 px-2.5',
            isSplit && active
              ? 'border-b-[color-mix(in_srgb,var(--foreground)_22%,transparent)] text-foreground'
              : 'border-border text-muted-foreground',
          )}
        >
          <div className="flex min-w-0 flex-1 items-center gap-1.5 overflow-hidden">
            <Tooltip>
              <TooltipTrigger asChild>
                <span
                  data-testid="terminal-header-path"
                  data-full-path={cwd}
                  className="min-w-0 truncate font-mono"
                >
                  {headerPathLabel}
                </span>
              </TooltipTrigger>
              <TooltipContent
                side="bottom"
                align="start"
                className="max-w-md font-mono text-2xs break-all"
              >
                {cwd}
              </TooltipContent>
            </Tooltip>
            {showAbnormalStatus ? (
              <span className="inline-flex shrink-0 items-center gap-1 text-2xs">
                <span
                  aria-hidden
                  className={cn(
                    'size-1.5 rounded-full',
                    effectiveMode === 'error'
                      ? 'bg-destructive'
                      : 'bg-warning-dot',
                  )}
                />
                <span
                  className={cn(
                    '@max-[220px]:hidden',
                    effectiveMode === 'error'
                      ? 'text-destructive'
                      : 'text-muted-foreground',
                  )}
                >
                  {effectiveMode === 'error'
                    ? t('term.wsError')
                    : t('term.wsConnecting')}
                </span>
              </span>
            ) : null}
            {runningProcess ? (
              <span className="inline-flex shrink-0 items-center gap-1 text-2xs font-medium text-link">
                <span
                  aria-hidden
                  className="size-1.5 rounded-full bg-running"
                />
                <span className="max-w-20 truncate font-mono">
                  {runningProcess}
                </span>
              </span>
            ) : null}
          </div>

          {inlineHeaderCenter ? (
            <div className="flex shrink-0 items-center gap-1">
              {inlineHeaderCenter}
            </div>
          ) : null}

          <div className="flex shrink-0 items-center gap-0.5">
            {runningProcess ? (
              <Tooltip>
                <TooltipTrigger asChild>
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-xs"
                    aria-label="Ctrl+C"
                    onClick={() => {
                      getActiveTransport()?.interrupt();
                    }}
                  >
                    <CircleStop
                      aria-hidden
                      className="size-3.5 text-destructive"
                    />
                  </Button>
                </TooltipTrigger>
                <TooltipContent side="bottom" align="end">
                  SIGINT (Ctrl+C)
                </TooltipContent>
              </Tooltip>
            ) : null}

            {!isSplit ? (
              <>
                <Tooltip>
                  <TooltipTrigger asChild>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-xs"
                      aria-label={t('term.splitHorizontal')}
                      onClick={onSplitHorizontal}
                    >
                      <Columns2 aria-hidden className="size-3.5" />
                    </Button>
                  </TooltipTrigger>
                  <TooltipContent side="bottom" align="end">
                    {t('term.splitHorizontal')} {modPrefix}D
                  </TooltipContent>
                </Tooltip>

                <Tooltip>
                  <TooltipTrigger asChild>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-xs"
                      aria-label={t('term.splitVertical')}
                      onClick={onSplitVertical}
                    >
                      <Rows2 aria-hidden className="size-3.5" />
                    </Button>
                  </TooltipTrigger>
                  <TooltipContent side="bottom" align="end">
                    {t('term.splitVertical')} ⇧{modPrefix}D
                  </TooltipContent>
                </Tooltip>

                {onCloseAttachedTab ? (
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-xs"
                        data-testid="terminal-attached-close-btn"
                        aria-label={
                          closeAttachedTabLabel ?? t('term.closePane')
                        }
                        onClick={onCloseAttachedTab}
                      >
                        <X aria-hidden className="size-3.5" />
                      </Button>
                    </TooltipTrigger>
                    <TooltipContent side="bottom" align="end">
                      {closeAttachedTabLabel ?? t('term.closePane')}
                    </TooltipContent>
                  </Tooltip>
                ) : null}
              </>
            ) : onClosePane ? (
              <Tooltip>
                <TooltipTrigger asChild>
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-xs"
                    aria-label={
                      closePaneLabel ?? `${t('term.closePane')} ${paneId}`
                    }
                    onClick={onClosePane}
                    className="size-5"
                  >
                    <X aria-hidden className="size-3" />
                  </Button>
                </TooltipTrigger>
                <TooltipContent side="bottom" align="end">
                  {t('term.closePane')}
                </TooltipContent>
              </Tooltip>
            ) : null}
          </div>
        </div>
      ) : null}

      {/* Real @xterm/xterm canvas + ContextMenu + floating ⌘F search bar (sole keyboard focus target) */}
      <ContextMenu>
        <ContextMenuTrigger asChild>
          <div
            ref={surfaceRef}
            tabIndex={xtermMounted ? -1 : 0}
            data-testid="terminal-surface"
            onClick={(event) => {
              if (
                event.target instanceof Element &&
                event.target.closest(
                  '[data-testid="terminal-search-bar"], [data-testid="terminal-error-state"]',
                )
              ) {
                return;
              }
              focusTerminalSurface();
            }}
            onContextMenu={handleSurfaceContextMenu}
            onKeyDown={handleFallbackKeyDown}
            className="relative min-h-0 min-w-0 cursor-text overflow-hidden bg-term-bg text-term-fg outline-none"
          >
            {searchOpen && !showFullSurfaceError ? (
              <TerminalSearchBar
                query={searchQuery}
                caseSensitive={caseSensitive}
                regex={regex}
                resultIndex={searchResultIndex}
                resultCount={searchResultCount}
                onQueryChange={setSearchQuery}
                onToggleCaseSensitive={() => {
                  setCaseSensitive((prev) => !prev);
                }}
                onToggleRegex={() => {
                  setRegex((prev) => !prev);
                }}
                onFindPrevious={handleFindPrevious}
                onFindNext={handleFindNext}
                onClose={closeSearch}
                focusSeq={searchFocusSeq}
                className="absolute top-2 right-2 z-50"
              />
            ) : null}

            {/* 始终保持 xtermHostRef 挂载（仅通过 hidden 隐藏），避免冷启动或重连恢复时 ref 为 null 导致画布空白 */}
            <div
              ref={xtermHostRef}
              aria-label={`${t('term.drawerTitle')} ${paneId}`}
              className={cn(
                'h-full w-full px-2.5 py-2',
                (!xtermMounted || showFullSurfaceError) && 'hidden',
              )}
            />
            <div
              ref={logRef}
              role="log"
              aria-live="polite"
              style={{
                fontFamily: resolveTerminalFontFamily(terminalPrefs),
                fontSize: `${String(terminalPrefs.fontSize)}px`,
                lineHeight: terminalPrefs.lineHeight,
              }}
              className={cn(
                showFullSurfaceError
                  ? 'hidden'
                  : xtermMounted
                    ? 'sr-only'
                    : 'grid h-full content-start gap-1.5 overflow-y-auto overscroll-contain px-3.5 py-2.5 text-term-fg',
              )}
            >
              {xtermMounted ? (
                <div ref={logMirrorRef} className="whitespace-pre-wrap" />
              ) : (
                logs.map((line) => (
                  <div
                    key={line.id}
                    className={cn(
                      'break-words whitespace-pre-wrap',
                      line.kind === 'cmd' && 'text-foreground',
                      line.kind === 'ok' && 'text-success',
                      line.kind === 'err' && 'text-destructive',
                    )}
                  >
                    {line.kind === 'cmd' ? (
                      <span aria-hidden className="mr-1.5 text-link">
                        %
                      </span>
                    ) : null}
                    {renderLogLineWithLinks(line.text, onOpenFile)}
                  </div>
                ))
              )}
            </div>
            {showFullSurfaceError ? (
              <div
                role="alert"
                data-testid="terminal-error-state"
                className="absolute inset-0 z-10 flex h-full flex-col items-center justify-center gap-2 bg-term-bg px-4 text-center text-xs"
              >
                <p className="font-medium text-destructive">
                  {t('term.wsError')}
                </p>
                <p className="max-w-sm text-muted-foreground">
                  {fullSurfaceErrorMessage}
                </p>
                <Button
                  type="button"
                  variant="outline"
                  size="xs"
                  data-testid="terminal-reconnect-btn"
                  onClick={handleRestart}
                >
                  <RefreshCw aria-hidden className="size-3" />
                  <span>{t('term.reconnect')}</span>
                </Button>
              </div>
            ) : null}
          </div>
        </ContextMenuTrigger>
        <ContextMenuContent className="w-48">
          <ContextMenuItem onSelect={handleCopySelection}>
            <Copy aria-hidden className="size-3.5" />
            <span>{t('term.ctxCopy')}</span>
            <ContextMenuShortcut>{modPrefix}C</ContextMenuShortcut>
          </ContextMenuItem>
          <ContextMenuItem onSelect={handlePasteClipboard}>
            <Clipboard aria-hidden className="size-3.5" />
            <span>{t('term.ctxPaste')}</span>
            <ContextMenuShortcut>{modPrefix}V</ContextMenuShortcut>
          </ContextMenuItem>
          <ContextMenuItem onSelect={openSearch}>
            <Search aria-hidden className="size-3.5" />
            <span>{t('term.ctxFind')}</span>
            <ContextMenuShortcut>{modPrefix}F</ContextMenuShortcut>
          </ContextMenuItem>
          <ContextMenuSeparator />
          <ContextMenuItem onSelect={onSplitHorizontal}>
            <Columns2 aria-hidden className="size-3.5" />
            <span>{t('term.ctxSplitRight')}</span>
            <ContextMenuShortcut>{modPrefix}D</ContextMenuShortcut>
          </ContextMenuItem>
          <ContextMenuItem onSelect={onSplitVertical}>
            <Rows2 aria-hidden className="size-3.5" />
            <span>{t('term.ctxSplitDown')}</span>
            <ContextMenuShortcut>⇧{modPrefix}D</ContextMenuShortcut>
          </ContextMenuItem>
          <ContextMenuSeparator />
          <ContextMenuItem
            onSelect={() => {
              getActiveTransport()?.clear();
            }}
          >
            <Trash2 aria-hidden className="size-3.5" />
            <span>{t('term.ctxClear')}</span>
            <ContextMenuShortcut>⌃L</ContextMenuShortcut>
          </ContextMenuItem>
          <ContextMenuItem onSelect={handleRestart}>
            <RefreshCw aria-hidden className="size-3.5" />
            <span>{t('term.ctxRestart')}</span>
          </ContextMenuItem>
        </ContextMenuContent>
      </ContextMenu>

      {/* Bottom footer: ONLY shown when PTY exited, disconnected, or attached target 4404 ended */}
      {effectiveExitState?.reason === 'not_found' ? (
        <div
          role="status"
          data-testid="terminal-exit-banner"
          data-exit-reason="not_found"
          className="flex min-w-0 items-center justify-between gap-2 overflow-hidden border-t border-border bg-sidebar px-2.5 py-1.5 text-xs"
        >
          <span className="min-w-0 flex-1 truncate text-muted-foreground">
            {pick(TERMINAL_ATTACH_COPY.attachedEndedBanner)}
          </span>
          {canFallbackToNewTerminal ? (
            <Button
              type="button"
              variant="outline"
              size="xs"
              data-testid="terminal-restart-new-btn"
              onClick={handleRestart}
              className="shrink-0"
            >
              <RefreshCw aria-hidden className="size-3" />
              <span>{pick(TERMINAL_ATTACH_COPY.openNewWorktreeTerminal)}</span>
            </Button>
          ) : onCloseMissingTab ? (
            <Button
              type="button"
              variant="outline"
              size="xs"
              data-testid="terminal-close-missing-btn"
              onClick={onCloseMissingTab}
              className="shrink-0"
            >
              <X aria-hidden className="size-3" />
              <span>{pick(TERMINAL_ATTACH_COPY.closeEndedTab)}</span>
            </Button>
          ) : null}
        </div>
      ) : effectiveExitState && !showFullSurfaceError ? (
        <TerminalExitBanner
          exitInfo={effectiveExitState}
          onRestart={handleRestart}
        />
      ) : (
        <div aria-hidden="true" className="hidden" />
      )}
    </div>
  );
}
