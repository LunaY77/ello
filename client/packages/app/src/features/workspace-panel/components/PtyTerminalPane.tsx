import '@xterm/xterm/css/xterm.css';

import { FitAddon } from '@xterm/addon-fit';
import { SearchAddon } from '@xterm/addon-search';
import { WebLinksAddon } from '@xterm/addon-web-links';
import { Terminal as XTerm } from '@xterm/xterm';
import {
  CircleStop,
  Clipboard,
  Copy,
  RefreshCw,
  Search,
  Terminal,
  Trash2,
  X,
} from 'lucide-react';
import {
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
  type ReactNode,
} from 'react';

import {
  resolveXtermSearchDecorations,
  resolveXtermTheme,
} from '../model/pty-theme';
import {
  createPtyTransport,
  type PtyConnectionMode,
  type PtyExitInfo,
  type PtyLogEntry,
  type PtyTransport,
} from '../model/pty-transport';

import {
  createTerminalFileLinkProvider,
  findFileLinksInLine,
} from './terminal-links';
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
import { useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';

function supportsXtermRuntime(): boolean {
  if (typeof window === 'undefined' || typeof document === 'undefined') {
    return false;
  }
  if (typeof navigator !== 'undefined' && /jsdom/i.test(navigator.userAgent)) {
    return false;
  }
  return typeof ResizeObserver !== 'undefined';
}

function countLogMatches(
  logs: PtyLogEntry[],
  query: string,
  caseSensitive: boolean,
): number {
  if (!query) return 0;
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
  cwd: string;
  branch: string;
  wsUrl?: string | null;
  /** 按需向后端创建 PTY 并返回签名后的 WebSocket 地址。 */
  connectPty?: () => Promise<{ wsUrl: string; terminalId: string } | null>;
  onDisconnectPty?: (terminalId: string) => void;
  onOpenFile?: (filePath: string, line?: number) => void;
  onOpenUrl?: (url: string) => void;
  compactHeader?: boolean;
  active?: boolean;
  onFocus?: () => void;
  onActiveProcessChange?: (active: boolean, processLabel?: string) => void;
  onClosePane?: () => void;
  closePaneLabel?: string;
  errorOverride?: string | null;
  /** 仅供 Storybook / 测试注入初始查找态与退出态，生产默认不传。 */
  initialSearchOpen?: boolean;
  initialSearchQuery?: string;
  exitStateOverride?: PtyExitInfo | null;
  initialLogs?: PtyLogEntry[];
}

/**
 * 真实 @xterm/xterm + @xterm/addon-fit + @xterm/addon-search + @xterm/addon-web-links PTY 窗格：
 * 直连 `POST /v1/worktrees/{wid}/terminals` + `WS /v1/terminals/{tid}/ws`，
 * 在 Storybook / 离线模式下安全降级为本地 Mock PTY 流。
 */
export function PtyTerminalPane({
  paneId,
  cwd,
  branch,
  wsUrl = null,
  connectPty,
  onDisconnectPty,
  onOpenFile,
  onOpenUrl,
  compactHeader = false,
  active = true,
  onFocus,
  onActiveProcessChange,
  onClosePane,
  closePaneLabel,
  errorOverride = null,
  initialSearchOpen = false,
  initialSearchQuery = '',
  exitStateOverride = null,
  initialLogs,
}: PtyTerminalPaneProps) {
  const { t } = useI18n();
  const paneActive = usePaneActive();
  const pushNativeBrowserOcclusion = useUiStore(
    (s) => s.pushNativeBrowserOcclusion,
  );
  const popNativeBrowserOcclusion = useUiStore(
    (s) => s.popNativeBrowserOcclusion,
  );

  const inputId = useId();
  const [logs, setLogs] = useState<PtyLogEntry[]>(() => initialLogs ?? []);
  const [command, setCommand] = useState('');
  const [mode, setMode] = useState<PtyConnectionMode>('mock');
  const [runningProcess, setRunningProcess] = useState<string | null>(null);
  const [xtermMounted, setXtermMounted] = useState(false);
  const [resolvedWsUrl, setResolvedWsUrl] = useState<string | null>(wsUrl);
  const [reconnectSeq, setReconnectSeq] = useState(0);
  const [exitState, setExitState] = useState<PtyExitInfo | null>(null);

  // ⌘F terminal-local search bar state
  const [searchOpen, setSearchOpen] = useState(initialSearchOpen);
  const [searchQuery, setSearchQuery] = useState(initialSearchQuery);
  const [caseSensitive, setCaseSensitive] = useState(false);
  const [searchResultIndex, setSearchResultIndex] = useState(-1);
  const [searchResultCount, setSearchResultCount] = useState(0);
  const [searchFocusSeq, setSearchFocusSeq] = useState(0);
  const [xtermContentSeq, setXtermContentSeq] = useState(0);

  const xtermHostRef = useRef<HTMLDivElement>(null);
  const logRef = useRef<HTMLDivElement>(null);
  const commandInputRef = useRef<HTMLInputElement>(null);
  const termRef = useRef<XTerm | null>(null);
  const fitAddonRef = useRef<FitAddon | null>(null);
  const searchAddonRef = useRef<SearchAddon | null>(null);
  const transportRef = useRef<PtyTransport | null>(null);
  const terminalIdRef = useRef<string | null>(null);
  const paneActiveRef = useRef(paneActive);
  const searchOpenRef = useRef(searchOpen);
  const contextMenuOccludedRef = useRef(false);

  const connectPtyRef = useRef(connectPty);
  const disconnectPtyRef = useRef(onDisconnectPty);
  const activeProcessCbRef = useRef(onActiveProcessChange);
  const onOpenFileRef = useRef(onOpenFile);
  const onOpenUrlRef = useRef(onOpenUrl);
  const initialLogsRef = useRef(initialLogs);

  useEffect(() => {
    paneActiveRef.current = paneActive;
  }, [paneActive]);

  useEffect(() => {
    searchOpenRef.current = searchOpen;
  }, [searchOpen]);

  useEffect(() => {
    connectPtyRef.current = connectPty;
  }, [connectPty]);

  useEffect(() => {
    disconnectPtyRef.current = onDisconnectPty;
  }, [onDisconnectPty]);

  useEffect(() => {
    activeProcessCbRef.current = onActiveProcessChange;
  }, [onActiveProcessChange]);

  useEffect(() => {
    onOpenFileRef.current = onOpenFile;
  }, [onOpenFile]);

  useEffect(() => {
    onOpenUrlRef.current = onOpenUrl;
  }, [onOpenUrl]);

  useEffect(() => {
    initialLogsRef.current = initialLogs;
  }, [initialLogs]);

  // Cleanup native browser occlusion if unmounted while context menu is open
  useEffect(() => {
    return () => {
      if (contextMenuOccludedRef.current) {
        contextMenuOccludedRef.current = false;
        popNativeBrowserOcclusion();
      }
    };
  }, [popNativeBrowserOcclusion]);

  const handleContextMenuOpenChange = useCallback(
    (open: boolean) => {
      if (open && !contextMenuOccludedRef.current) {
        contextMenuOccludedRef.current = true;
        pushNativeBrowserOcclusion();
      } else if (!open && contextMenuOccludedRef.current) {
        contextMenuOccludedRef.current = false;
        popNativeBrowserOcclusion();
      }
    },
    [popNativeBrowserOcclusion, pushNativeBrowserOcclusion],
  );

  const focusTerminalSurface = useCallback(() => {
    if (termRef.current) {
      termRef.current.focus();
      return;
    }
    commandInputRef.current?.focus();
  }, []);

  const openSearch = useCallback(() => {
    setSearchOpen(true);
    setSearchFocusSeq((seq) => seq + 1);
  }, []);

  const closeSearch = useCallback(() => {
    setSearchOpen(false);
    searchAddonRef.current?.clearDecorations();
    focusTerminalSurface();
  }, [focusTerminalSurface]);

  const syncTerminalSize = useCallback(() => {
    if (!paneActiveRef.current) return;
    const host = xtermHostRef.current;
    const fitAddon = fitAddonRef.current;
    const term = termRef.current;
    if (!host || !fitAddon || !term) return;
    if (host.clientWidth === 0 || host.clientHeight === 0) return;
    try {
      fitAddon.fit();
      if (term.cols > 0 && term.rows > 0) {
        transportRef.current?.resize(term.cols, term.rows);
      }
    } catch {
      // Ignore zero-size container while drawer animates/collapses
    }
  }, []);

  // Re-sync terminal dimensions via rAF when pane returns to active from w-0 inert keep-alive
  useEffect(() => {
    if (!paneActive) return;
    const rafId = requestAnimationFrame(() => {
      syncTerminalSize();
    });
    return () => {
      cancelAnimationFrame(rafId);
    };
  }, [paneActive, syncTerminalSize]);

  useEffect(() => {
    let cancelled = false;
    if (wsUrl) {
      setResolvedWsUrl(wsUrl);
      return;
    }
    const connector = connectPtyRef.current;
    if (!connector) {
      setResolvedWsUrl(null);
      return;
    }
    void connector()
      .then((res) => {
        if (cancelled) {
          if (res?.terminalId) {
            disconnectPtyRef.current?.(res.terminalId);
          }
          return;
        }
        if (res) {
          terminalIdRef.current = res.terminalId;
          setResolvedWsUrl(res.wsUrl);
        } else {
          setResolvedWsUrl(null);
        }
      })
      .catch(() => {
        if (!cancelled) {
          setResolvedWsUrl(null);
        }
      });

    return () => {
      cancelled = true;
      const tid = terminalIdRef.current;
      terminalIdRef.current = null;
      if (tid) {
        disconnectPtyRef.current?.(tid);
      }
    };
  }, [paneId, wsUrl, reconnectSeq]);

  useEffect(() => {
    const el = logRef.current;
    if (el) {
      el.scrollTop = el.scrollHeight;
    }
  }, [logs]);

  useEffect(() => {
    let term: XTerm | null = null;
    let fitAddon: FitAddon | null = null;
    let searchAddon: SearchAddon | null = null;
    let resizeObserver: ResizeObserver | null = null;
    let themeObserver: MutationObserver | null = null;
    let searchResultSub: { dispose: () => void } | null = null;
    let fileLinkProviderSub: { dispose: () => void } | null = null;
    let initialFitRaf: number | null = null;

    setExitState(null);

    const mountXterm = supportsXtermRuntime() && xtermHostRef.current !== null;
    if (mountXterm && xtermHostRef.current) {
      try {
        term = new XTerm({
          allowProposedApi: true,
          cursorBlink: true,
          convertEol: true,
          fontSize: 12,
          lineHeight: 1.35,
          fontFamily:
            getComputedStyle(document.documentElement)
              .getPropertyValue('--font-mono')
              .trim() || 'ui-monospace, monospace',
          theme: resolveXtermTheme(),
          scrollback: 1000,
        });
        fitAddon = new FitAddon();
        searchAddon = new SearchAddon();
        const webLinksAddon = new WebLinksAddon((_event, uri) => {
          onOpenUrlRef.current?.(uri);
        });

        term.loadAddon(fitAddon);
        term.loadAddon(searchAddon);
        term.loadAddon(webLinksAddon);
        fileLinkProviderSub = term.registerLinkProvider(
          createTerminalFileLinkProvider(term, (filePath, line) => {
            onOpenFileRef.current?.(filePath, line);
          }),
        );
        searchResultSub = searchAddon.onDidChangeResults((ev) => {
          setSearchResultIndex(ev.resultIndex);
          setSearchResultCount(ev.resultCount);
        });

        term.attachCustomKeyEventHandler((event) => {
          if (event.type !== 'keydown') return true;
          if (!paneActiveRef.current) return true;
          const mod = isMac()
            ? event.metaKey && !event.ctrlKey
            : event.ctrlKey && !event.metaKey;
          if (mod && !event.altKey && event.key.toLowerCase() === 'f') {
            event.preventDefault();
            setSearchOpen(true);
            setSearchFocusSeq((seq) => seq + 1);
            return false;
          }
          if (event.key === 'Escape' && searchOpenRef.current) {
            event.preventDefault();
            setSearchOpen(false);
            searchAddon?.clearDecorations();
            return false;
          }
          return true;
        });

        term.open(xtermHostRef.current);
        termRef.current = term;
        fitAddonRef.current = fitAddon;
        searchAddonRef.current = searchAddon;

        const mountedTerm = term;
        initialFitRaf = requestAnimationFrame(() => {
          initialFitRaf = null;
          mountedTerm.options.theme = resolveXtermTheme();
          syncTerminalSize();
          if (mountedTerm.rows > 0) {
            mountedTerm.refresh(0, mountedTerm.rows - 1);
          }
        });
        setXtermMounted(true);

        resizeObserver = new ResizeObserver((entries) => {
          const entry = entries[0];
          if (!entry) return;
          const rect = entry.contentRect;
          if (rect.width === 0 || rect.height === 0) return;
          if (!paneActiveRef.current) return;
          try {
            fitAddon?.fit();
            if (term && term.cols > 0 && term.rows > 0) {
              transportRef.current?.resize(term.cols, term.rows);
            }
          } catch {
            // Ignore zero-size container while drawer animates/collapses
          }
        });
        resizeObserver.observe(xtermHostRef.current);

        themeObserver = new MutationObserver(() => {
          if (term) {
            term.options.theme = resolveXtermTheme();
            if (term.rows > 0) {
              term.refresh(0, term.rows - 1);
            }
          }
        });
        themeObserver.observe(document.documentElement, {
          attributes: true,
          attributeFilter: ['class'],
        });
      } catch {
        term?.dispose();
        term = null;
        termRef.current = null;
        fitAddonRef.current = null;
        searchAddonRef.current = null;
        setXtermMounted(false);
      }
    }

    const transport = createPtyTransport({
      cwd,
      branch,
      wsUrl: resolvedWsUrl,
      onOutput: (chunk) => {
        term?.write(chunk);
      },
      onLog: (entry) => {
        setLogs((prev) => [...prev.slice(-199), entry]);
      },
      onClear: () => {
        setLogs([]);
        term?.clear();
      },
      onModeChange: (nextMode) => {
        setMode(nextMode);
      },
      onActiveProcessChange: (isActive, label) => {
        setRunningProcess(isActive ? (label ?? 'process') : null);
        activeProcessCbRef.current?.(isActive, label);
      },
      onExit: (info) => {
        setExitState(info);
      },
    });
    transportRef.current = transport;

    const dataSub = term?.onData((chunk) => {
      transport.sendInput(chunk);
    });

    const seeded = initialLogsRef.current;
    if (term && seeded && seeded.length > 0) {
      const payload = `\r\n${formatInitialLogsForXterm(seeded)}\r\n`;
      term.write(payload, () => {
        setXtermContentSeq((seq) => seq + 1);
      });
    }

    return () => {
      if (initialFitRaf !== null) {
        cancelAnimationFrame(initialFitRaf);
      }
      dataSub?.dispose();
      searchResultSub?.dispose();
      fileLinkProviderSub?.dispose();
      resizeObserver?.disconnect();
      themeObserver?.disconnect();
      transport.dispose();
      transportRef.current = null;
      termRef.current = null;
      fitAddonRef.current = null;
      searchAddonRef.current = null;
      term?.dispose();
      setXtermMounted(false);
    };
  }, [paneId, cwd, branch, resolvedWsUrl, reconnectSeq, syncTerminalSize]);

  // Execute search when query / case sensitivity / searchOpen changes
  const fallbackMatchCount = useMemo(
    () =>
      xtermMounted ? 0 : countLogMatches(logs, searchQuery, caseSensitive),
    [caseSensitive, logs, searchQuery, xtermMounted],
  );

  useEffect(() => {
    if (!searchOpen) return;
    const addon = searchAddonRef.current;
    if (addon) {
      if (!searchQuery) {
        addon.clearDecorations();
        setSearchResultIndex(-1);
        setSearchResultCount(0);
        return;
      }
      const decorations = resolveXtermSearchDecorations();
      const found = addon.findNext(searchQuery, {
        caseSensitive,
        incremental: true,
        decorations,
      });
      if (!found && !decorations) {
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
    searchOpen,
    searchQuery,
    xtermContentSeq,
  ]);

  const handleFindNext = useCallback(() => {
    if (!searchQuery) return;
    const addon = searchAddonRef.current;
    if (addon) {
      addon.findNext(searchQuery, {
        caseSensitive,
        decorations: resolveXtermSearchDecorations(),
      });
      return;
    }
    if (fallbackMatchCount > 0) {
      setSearchResultIndex((prev) => (prev + 1) % fallbackMatchCount);
    }
  }, [caseSensitive, fallbackMatchCount, searchQuery]);

  const handleFindPrevious = useCallback(() => {
    if (!searchQuery) return;
    const addon = searchAddonRef.current;
    if (addon) {
      addon.findPrevious(searchQuery, {
        caseSensitive,
        decorations: resolveXtermSearchDecorations(),
      });
      return;
    }
    if (fallbackMatchCount > 0) {
      setSearchResultIndex(
        (prev) => (prev - 1 + fallbackMatchCount) % fallbackMatchCount,
      );
    }
  }, [caseSensitive, fallbackMatchCount, searchQuery]);

  const handleRestart = useCallback(() => {
    setExitState(null);
    setMode('mock');
    setReconnectSeq((seq) => seq + 1);
    focusTerminalSurface();
  }, [focusTerminalSurface]);

  const handleCopySelection = useCallback(() => {
    const selected =
      termRef.current?.getSelection() ||
      (typeof window !== 'undefined'
        ? (window.getSelection()?.toString() ?? '')
        : '');
    if (!selected || typeof navigator === 'undefined') return;
    void navigator.clipboard.writeText(selected).catch(() => {
      // Ignore clipboard permission denials in non-secure contexts
    });
  }, []);

  const handlePasteClipboard = useCallback(() => {
    if (typeof navigator === 'undefined') return;
    void navigator.clipboard
      .readText()
      .then((text) => {
        if (text) {
          transportRef.current?.sendInput(text);
        }
      })
      .catch(() => {
        // Ignore clipboard permission denials in non-secure contexts
      });
  }, []);

  const handleSubmitCommand = async () => {
    const trimmed = command.trim();
    if (!trimmed) return;
    setCommand('');
    await transportRef.current?.sendCommand(trimmed);
  };

  const handleInputKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'Enter' && !event.nativeEvent.isComposing) {
      event.preventDefault();
      void handleSubmitCommand();
    } else if (event.ctrlKey && event.key.toLowerCase() === 'c') {
      event.preventDefault();
      transportRef.current?.interrupt();
    }
  };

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
  const modPrefix = isMac() ? '⌘' : 'Ctrl+';

  return (
    <div
      data-pty-pane={paneId}
      onMouseDown={onFocus}
      onKeyDown={handlePaneKeyDown}
      className={cn(
        '@container grid h-full min-h-0 min-w-0 grid-cols-[minmax(0,1fr)] grid-rows-[auto_minmax(0,1fr)_auto] bg-term-bg text-term-fg',
        active && 'ring-1 ring-primary/25 ring-inset',
      )}
    >
      {/* Pane status strip */}
      <div
        className={cn(
          'flex min-w-0 items-center gap-1.5 overflow-hidden border-b border-border bg-sidebar pr-2 pl-2.5 text-xs text-muted-foreground',
          compactHeader ? 'h-7.5' : 'h-9',
        )}
      >
        <Terminal aria-hidden className="size-3.5 shrink-0" />
        <span className="min-w-0 truncate font-mono text-foreground">
          {cwd}
        </span>
        <span className="shrink-0 font-mono text-muted-foreground @max-[240px]:hidden">
          ({branch})
        </span>
        <span className="shrink-0 rounded-full bg-secondary px-1.5 py-0.5 text-2xs text-muted-foreground @max-[280px]:hidden">
          {effectiveMode === 'ws'
            ? t('term.wsConnected')
            : effectiveMode === 'error'
              ? t('term.wsError')
              : t('term.wsMockMode')}
        </span>
        {runningProcess ? (
          <span className="inline-flex shrink-0 items-center gap-1 text-2xs font-medium text-link">
            <span aria-hidden className="size-1.5 rounded-full bg-running" />
            <span className="max-w-24 truncate font-mono">
              {runningProcess}
            </span>
          </span>
        ) : null}
        <span className="min-w-1 flex-1" />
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
                    transportRef.current?.interrupt();
                  }}
                >
                  <CircleStop
                    aria-hidden
                    className="size-3.5 text-destructive"
                  />
                </Button>
              </TooltipTrigger>
              <TooltipContent>SIGINT (Ctrl+C)</TooltipContent>
            </Tooltip>
          ) : null}
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                aria-label={t('term.find')}
                onClick={openSearch}
              >
                <Search aria-hidden className="size-3.5" />
              </Button>
            </TooltipTrigger>
            <TooltipContent side="bottom" align="end">
              {t('term.find')} ({modPrefix}F)
            </TooltipContent>
          </Tooltip>
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                aria-label={t('term.clear')}
                onClick={() => {
                  transportRef.current?.clear();
                }}
              >
                <Trash2 aria-hidden className="size-3.5" />
              </Button>
            </TooltipTrigger>
            <TooltipContent side="bottom" align="end">
              {t('term.clear')}
            </TooltipContent>
          </Tooltip>
          {onClosePane ? (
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
                >
                  <X aria-hidden className="size-3.5" />
                </Button>
              </TooltipTrigger>
              <TooltipContent side="bottom" align="end">
                {t('term.closePane')}
              </TooltipContent>
            </Tooltip>
          ) : null}
        </div>
      </div>

      {/* Real @xterm/xterm viewport + ContextMenu + floating ⌘F search bar */}
      <ContextMenu onOpenChange={handleContextMenuOpenChange}>
        <ContextMenuTrigger asChild>
          <div className="relative min-h-0 min-w-0 overflow-hidden bg-term-bg text-term-fg">
            {searchOpen && !errorOverride ? (
              <TerminalSearchBar
                query={searchQuery}
                caseSensitive={caseSensitive}
                resultIndex={searchResultIndex}
                resultCount={searchResultCount}
                onQueryChange={setSearchQuery}
                onToggleCaseSensitive={() => {
                  setCaseSensitive((prev) => !prev);
                }}
                onFindPrevious={handleFindPrevious}
                onFindNext={handleFindNext}
                onClose={closeSearch}
                focusSeq={searchFocusSeq}
                className="absolute top-2 right-1.5 z-20"
              />
            ) : null}

            {errorOverride ? (
              <div
                role="alert"
                className="flex h-full flex-col items-center justify-center gap-2 px-4 text-center text-xs"
              >
                <p className="font-medium text-destructive">
                  {t('term.wsError')}
                </p>
                <p className="max-w-sm text-muted-foreground">
                  {errorOverride}
                </p>
                <Button
                  type="button"
                  variant="outline"
                  size="xs"
                  onClick={handleRestart}
                >
                  <RefreshCw aria-hidden className="size-3" />
                  <span>{t('term.reconnect')}</span>
                </Button>
              </div>
            ) : (
              <>
                <div
                  ref={xtermHostRef}
                  aria-label={`${t('term.drawerTitle')} ${paneId}`}
                  className={cn(
                    'h-full w-full px-2.5 py-2',
                    !xtermMounted && 'hidden',
                  )}
                />
                <div
                  ref={logRef}
                  role="log"
                  aria-live="polite"
                  className={cn(
                    xtermMounted
                      ? 'sr-only'
                      : 'grid h-full content-start gap-1.5 overflow-y-auto overscroll-contain px-3.5 py-2.5 font-mono text-xs leading-relaxed text-muted-foreground',
                  )}
                >
                  {logs.map((line) => (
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
                          $
                        </span>
                      ) : null}
                      {renderLogLineWithLinks(line.text, onOpenFile)}
                    </div>
                  ))}
                </div>
              </>
            )}
          </div>
        </ContextMenuTrigger>
        <ContextMenuContent className="w-44">
          <ContextMenuItem onSelect={handleCopySelection}>
            <Copy aria-hidden className="size-3.5" />
            <span>{t('term.ctxCopy')}</span>
          </ContextMenuItem>
          <ContextMenuItem onSelect={handlePasteClipboard}>
            <Clipboard aria-hidden className="size-3.5" />
            <span>{t('term.ctxPaste')}</span>
          </ContextMenuItem>
          <ContextMenuSeparator />
          <ContextMenuItem onSelect={openSearch}>
            <Search aria-hidden className="size-3.5" />
            <span>{t('term.ctxFind')}</span>
            <ContextMenuShortcut>{modPrefix}F</ContextMenuShortcut>
          </ContextMenuItem>
          <ContextMenuItem
            onSelect={() => {
              transportRef.current?.clear();
            }}
          >
            <Trash2 aria-hidden className="size-3.5" />
            <span>{t('term.ctxClear')}</span>
          </ContextMenuItem>
          <ContextMenuSeparator />
          <ContextMenuItem onSelect={handleRestart}>
            <RefreshCw aria-hidden className="size-3.5" />
            <span>{t('term.ctxRestart')}</span>
          </ContextMenuItem>
        </ContextMenuContent>
      </ContextMenu>

      {/* Bottom footer: quiet exit/disconnect recovery bar OR accessible command entry */}
      {effectiveExitState ? (
        <TerminalExitBanner
          exitInfo={effectiveExitState}
          onRestart={handleRestart}
        />
      ) : (
        <div className="flex items-center gap-2 border-t border-border bg-sidebar px-3 py-1.5 font-mono text-xs transition-shadow focus-within:ring-2 focus-within:ring-ring focus-within:ring-inset">
          <span aria-hidden className="shrink-0 text-link">
            $
          </span>
          <label className="sr-only" htmlFor={inputId}>
            {t('term.placeholder')}
          </label>
          <input
            ref={commandInputRef}
            id={inputId}
            type="text"
            value={command}
            disabled={Boolean(errorOverride)}
            onChange={(event) => {
              setCommand(event.target.value);
            }}
            onKeyDown={handleInputKeyDown}
            placeholder={t('term.placeholder')}
            autoComplete="off"
            spellCheck={false}
            className="min-w-0 flex-1 border-0 bg-transparent font-mono text-xs text-foreground placeholder:text-muted-foreground focus:outline-none disabled:opacity-60"
          />
        </div>
      )}
    </div>
  );
}
