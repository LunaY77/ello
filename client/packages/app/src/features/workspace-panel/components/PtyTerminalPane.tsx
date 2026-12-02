import '@xterm/xterm/css/xterm.css';

import { FitAddon } from '@xterm/addon-fit';
import { Terminal as XTerm } from '@xterm/xterm';
import { CircleStop, RefreshCw, Terminal, Trash2, X } from 'lucide-react';
import { useEffect, useId, useRef, useState, type KeyboardEvent } from 'react';

import { resolveXtermTheme } from '../model/pty-theme';
import {
  createPtyTransport,
  type PtyCommandResult,
  type PtyConnectionMode,
  type PtyLogEntry,
  type PtyTransport,
} from '../model/pty-transport';

import { Button } from '@/components/ui/button';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

const INITIAL_LOGS: readonly PtyLogEntry[] = [
  { id: 'init-1', kind: 'cmd', text: 'pytest tests/test_agents.py -q' },
  { id: 'init-2', kind: 'ok', text: '42 passed in 2.74s' },
];

function supportsXtermRuntime(): boolean {
  if (typeof window === 'undefined' || typeof document === 'undefined') {
    return false;
  }
  if (typeof navigator !== 'undefined' && /jsdom/i.test(navigator.userAgent)) {
    return false;
  }
  return typeof ResizeObserver !== 'undefined';
}

export interface PtyTerminalPaneProps {
  paneId: string;
  cwd: string;
  branch: string;
  wsUrl?: string | null;
  runCommand?: (command: string) => Promise<PtyCommandResult>;
  compactHeader?: boolean;
  active?: boolean;
  onFocus?: () => void;
  onActiveProcessChange?: (active: boolean, processLabel?: string) => void;
  onClosePane?: () => void;
  closePaneLabel?: string;
  errorOverride?: string | null;
}

/**
 * 真实 @xterm/xterm + @xterm/addon-fit PTY 窗格：
 * 支持 WS PTY 协议与离线 Mock PTY 流、动态 CSS Token 配色同步与无障碍命令行兜底。
 */
export function PtyTerminalPane({
  paneId,
  cwd,
  branch,
  wsUrl = null,
  runCommand,
  compactHeader = false,
  active = true,
  onFocus,
  onActiveProcessChange,
  onClosePane,
  closePaneLabel,
  errorOverride = null,
}: PtyTerminalPaneProps) {
  const { t } = useI18n();
  const inputId = useId();
  const [logs, setLogs] = useState<PtyLogEntry[]>([...INITIAL_LOGS]);
  const [command, setCommand] = useState('');
  const [mode, setMode] = useState<PtyConnectionMode>('mock');
  const [runningProcess, setRunningProcess] = useState<string | null>(null);
  const [xtermMounted, setXtermMounted] = useState(false);

  const xtermHostRef = useRef<HTMLDivElement>(null);
  const logRef = useRef<HTMLDivElement>(null);
  const transportRef = useRef<PtyTransport | null>(null);
  const runCommandRef = useRef(runCommand);
  const activeProcessCbRef = useRef(onActiveProcessChange);

  useEffect(() => {
    runCommandRef.current = runCommand;
  }, [runCommand]);

  useEffect(() => {
    activeProcessCbRef.current = onActiveProcessChange;
  }, [onActiveProcessChange]);

  useEffect(() => {
    const el = logRef.current;
    if (el) {
      el.scrollTop = el.scrollHeight;
    }
  }, [logs]);

  useEffect(() => {
    let term: XTerm | null = null;
    let fitAddon: FitAddon | null = null;
    let resizeObserver: ResizeObserver | null = null;
    let themeObserver: MutationObserver | null = null;

    const mountXterm = supportsXtermRuntime() && xtermHostRef.current !== null;
    if (mountXterm && xtermHostRef.current) {
      try {
        term = new XTerm({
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
        term.loadAddon(fitAddon);
        term.open(xtermHostRef.current);
        fitAddon.fit();
        setXtermMounted(true);

        resizeObserver = new ResizeObserver(() => {
          try {
            fitAddon?.fit();
            if (term) {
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
          }
        });
        themeObserver.observe(document.documentElement, {
          attributes: true,
          attributeFilter: ['class', 'data-accent'],
        });
      } catch {
        term?.dispose();
        term = null;
        setXtermMounted(false);
      }
    }

    const transport = createPtyTransport({
      cwd,
      branch,
      wsUrl,
      runCommand: (cmd) =>
        runCommandRef.current
          ? runCommandRef.current(cmd)
          : Promise.resolve({
              output: cmd.startsWith('pytest')
                ? '42 passed in 2.74s'
                : cmd === 'git status'
                  ? `On branch ${branch}\nnothing to commit, working tree clean`
                  : `echo: ${cmd}`,
              ok: true,
            }),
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
    });
    transportRef.current = transport;

    const dataSub = term?.onData((chunk) => {
      transport.sendInput(chunk);
    });

    return () => {
      dataSub?.dispose();
      resizeObserver?.disconnect();
      themeObserver?.disconnect();
      transport.dispose();
      transportRef.current = null;
      term?.dispose();
      setXtermMounted(false);
    };
  }, [paneId, cwd, branch, wsUrl]);

  const handleSubmitCommand = async () => {
    const trimmed = command.trim();
    if (!trimmed) return;
    setCommand('');
    await transportRef.current?.sendCommand(trimmed);
  };

  const handleKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'Enter' && !event.nativeEvent.isComposing) {
      event.preventDefault();
      void handleSubmitCommand();
    } else if (event.ctrlKey && event.key.toLowerCase() === 'c') {
      event.preventDefault();
      transportRef.current?.interrupt();
    }
  };

  const effectiveMode: PtyConnectionMode = errorOverride ? 'error' : mode;

  return (
    <div
      data-pty-pane={paneId}
      onMouseDown={onFocus}
      className={cn(
        'grid h-full min-h-0 min-w-0 grid-rows-[auto_minmax(0,1fr)_auto] bg-background',
        active && 'ring-1 ring-primary/25 ring-inset',
      )}
    >
      {/* Pane status strip */}
      <div
        className={cn(
          'flex min-w-0 items-center gap-1.5 border-b border-border bg-sidebar pr-2 pl-3 text-xs text-muted-foreground',
          compactHeader ? 'h-7.5' : 'h-9',
        )}
      >
        <Terminal aria-hidden className="size-3.5 shrink-0" />
        <span className="min-w-0 truncate font-mono text-foreground">
          {cwd}
        </span>
        <span className="shrink-0 font-mono text-muted-foreground">
          ({branch})
        </span>
        <span className="shrink-0 rounded-full bg-secondary px-1.5 py-0.5 text-2xs text-muted-foreground">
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

      {/* Real @xterm/xterm viewport + accessible mirrored output */}
      <div className="relative min-h-0 overflow-hidden bg-background">
        {errorOverride ? (
          <div
            role="alert"
            className="flex h-full flex-col items-center justify-center gap-2 px-4 text-center text-xs"
          >
            <p className="font-medium text-destructive">{t('term.wsError')}</p>
            <p className="max-w-sm text-muted-foreground">{errorOverride}</p>
            <Button
              type="button"
              variant="outline"
              size="xs"
              onClick={() => {
                setMode('mock');
              }}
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
                  {line.text}
                </div>
              ))}
            </div>
          </>
        )}
      </div>

      {/* Accessible command entry bar (also drives interactive PTY) */}
      <div className="flex items-center gap-2 border-t border-border bg-sidebar px-3 py-1.5 font-mono text-xs transition-shadow focus-within:ring-2 focus-within:ring-ring focus-within:ring-inset">
        <span aria-hidden className="shrink-0 text-link">
          $
        </span>
        <label className="sr-only" htmlFor={inputId}>
          {t('term.placeholder')}
        </label>
        <input
          id={inputId}
          type="text"
          value={command}
          disabled={Boolean(errorOverride)}
          onChange={(event) => {
            setCommand(event.target.value);
          }}
          onKeyDown={handleKeyDown}
          placeholder={t('term.placeholder')}
          autoComplete="off"
          spellCheck={false}
          className="min-w-0 flex-1 border-0 bg-transparent font-mono text-xs text-foreground placeholder:text-muted-foreground focus:outline-none disabled:opacity-60"
        />
      </div>
    </div>
  );
}
