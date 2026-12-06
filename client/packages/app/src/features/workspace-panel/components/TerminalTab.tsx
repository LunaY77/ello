import {
  AlertTriangle,
  Columns2,
  Plus,
  Rows2,
  Terminal,
  X,
} from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';

import { usePtyStore, type PtyPaneState } from '../model/pty-store';
import type { PtyExitInfo, PtyLogEntry } from '../model/pty-transport';

import { PtyTerminalPane } from './PtyTerminalPane';

import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Skeleton } from '@/components/ui/skeleton';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import {
  useBootstrapWorktrees,
  useSession,
  useShell,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { isMac } from '@/lib/platform';
import { getPrefsState } from '@/store/prefs';
import { getUiState } from '@/store/ui';
import { cn } from '@/utils/cn';

interface PendingClose {
  kind: 'pane' | 'session';
  sessionId: string;
  paneId?: string;
  label: string;
}

export interface TerminalTabProps {
  sessionId: string | null;
  worktreeId?: string | null;
  loadingOverride?: boolean;
  errorOverride?: string | null;
  onOpenFile?: (filePath: string, line?: number) => void;
  onOpenUrl?: (url: string) => void;
  initialSearchOpen?: boolean;
  initialSearchQuery?: string;
  exitStateOverride?: PtyExitInfo | null;
  initialLogs?: PtyLogEntry[];
}

/**
 * 右侧工作区一等公民终端标签页（⌘J 打开/收起，聚焦时 ⌘D 水平分屏 / ⇧⌘D 垂直分屏）：
 * 接入真实 `POST /v1/worktrees/{wid}/terminals` + `WS /v1/terminals/{tid}/ws`，含活跃进程防误关保护。
 */
export function TerminalTab({
  sessionId,
  worktreeId: worktreeIdProp,
  loadingOverride = false,
  errorOverride = null,
  onOpenFile,
  onOpenUrl,
  initialSearchOpen = false,
  initialSearchQuery = '',
  exitStateOverride = null,
  initialLogs,
}: TerminalTabProps) {
  const { t } = useI18n();
  const shell = useShell();
  const { data: session } = useSession(sessionId);
  const bootstrapWorktrees = useBootstrapWorktrees();

  const sessions = usePtyStore((s) => s.sessions);
  const activeSessionId = usePtyStore((s) => s.activeSessionId);
  const addSession = usePtyStore((s) => s.addSession);
  const selectSession = usePtyStore((s) => s.selectSession);
  const setActivePane = usePtyStore((s) => s.setActivePane);
  const splitActiveSession = usePtyStore((s) => s.splitActiveSession);
  const closePane = usePtyStore((s) => s.closePane);
  const closeSession = usePtyStore((s) => s.closeSession);
  const setPaneActiveProcess = usePtyStore((s) => s.setPaneActiveProcess);

  const [pendingClose, setPendingClose] = useState<PendingClose | null>(null);
  const cancelCloseBtnRef = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    if (pendingClose) {
      requestAnimationFrame(() => {
        cancelCloseBtnRef.current?.focus();
      });
    }
  }, [pendingClose]);

  const effectiveWorktree = useMemo(() => {
    const wid = worktreeIdProp ?? session?.worktree_id ?? null;
    if (wid) {
      return bootstrapWorktrees.find((wt) => wt.id === wid) ?? null;
    }
    return bootstrapWorktrees[0] ?? null;
  }, [bootstrapWorktrees, session?.worktree_id, worktreeIdProp]);

  const effectiveWorktreeId =
    worktreeIdProp ?? session?.worktree_id ?? effectiveWorktree?.id ?? null;
  const cwd = effectiveWorktree?.path ?? '~/code/ello';
  const branch = session?.branch ?? effectiveWorktree?.branch ?? 'master';

  const connectPty = useCallback(async () => {
    if (!shell || !effectiveWorktreeId) return null;
    const term = await shell.api.createWorktreeTerminal(effectiveWorktreeId, {
      cols: 80,
      rows: 24,
    });
    const wsUrl = await shell.api.buildTerminalWsUrl(term.id);
    return { wsUrl, terminalId: term.id };
  }, [effectiveWorktreeId, shell]);

  const handleDisconnectPty = useCallback(
    (terminalId: string) => {
      if (!shell) return;
      void shell.api.deleteTerminal(terminalId).catch(() => {
        // Ignore cleanup failures if terminal already exited.
      });
    },
    [shell],
  );

  const handleOpenFile = useCallback(
    (filePath: string, line?: number) => {
      if (onOpenFile) {
        onOpenFile(filePath, line);
        return;
      }
      if (!effectiveWorktreeId || !filePath) return;
      getPrefsState().setRightPanelOpen(true);
      getUiState().openPanelTab({
        id: `file:${filePath}`,
        kind: 'code',
        file: filePath,
      });
      if (typeof line === 'number' && line > 0) {
        getUiState().setCodeFlash({
          file: filePath,
          start: line,
          end: line,
        });
      }
    },
    [effectiveWorktreeId, onOpenFile],
  );

  const handleOpenUrl = useCallback(
    (url: string) => {
      if (onOpenUrl) {
        onOpenUrl(url);
        return;
      }
      if (!/^https?:\/\//i.test(url)) return;
      getPrefsState().setRightPanelOpen(true);
      getUiState().requestBrowserNavigate(url);
      getUiState().openPanelTab({ id: 'browser', kind: 'browser' });
    },
    [onOpenUrl],
  );

  const activeSession =
    sessions.find((s) => s.id === activeSessionId) ?? sessions[0] ?? null;

  const requestClosePane = (
    targetSessionId: string,
    pane: PtyPaneState,
    sessionName: string,
  ) => {
    if (pane.hasActiveProcess) {
      setPendingClose({
        kind: 'pane',
        sessionId: targetSessionId,
        paneId: pane.id,
        label: pane.processLabel
          ? `${sessionName} (${pane.processLabel})`
          : sessionName,
      });
      return;
    }
    closePane(targetSessionId, pane.id);
  };

  const requestCloseSession = (targetSessionId: string) => {
    const target = sessions.find((s) => s.id === targetSessionId);
    if (!target) return;
    const activePane = target.panes.find((p) => p.hasActiveProcess);
    if (activePane) {
      setPendingClose({
        kind: 'session',
        sessionId: target.id,
        label: activePane.processLabel
          ? `${target.name} (${activePane.processLabel})`
          : target.name,
      });
      return;
    }
    closeSession(target.id);
  };

  const confirmPendingClose = () => {
    if (!pendingClose) return;
    if (pendingClose.kind === 'pane' && pendingClose.paneId) {
      closePane(pendingClose.sessionId, pendingClose.paneId);
    } else {
      closeSession(pendingClose.sessionId);
    }
    setPendingClose(null);
  };

  const modPrefix = isMac() ? '⌘' : 'Ctrl+';

  return (
    <section
      aria-label={t('term.drawerTitle')}
      onKeyDown={(event) => {
        const mod = isMac()
          ? event.metaKey && !event.ctrlKey
          : event.ctrlKey && !event.metaKey;
        if (!mod || event.altKey) return;
        if (event.key.toLowerCase() === 'd') {
          event.preventDefault();
          splitActiveSession(event.shiftKey ? 'vertical' : 'horizontal');
        }
      }}
      className="flex h-full min-h-0 flex-col bg-card"
    >
      {/* Internal terminal sessions bar + split controls (⌘D / ⇧⌘D) */}
      <div className="flex h-9 shrink-0 items-center gap-1 border-b border-border bg-sidebar px-2">
        <div
          role="toolbar"
          aria-label={t('term.drawerTitle')}
          className="flex min-w-0 flex-1 [scrollbar-width:none] items-center gap-0.5 overflow-x-auto [&::-webkit-scrollbar]:hidden"
        >
          {sessions.map((termSession) => {
            const isSelected = activeSession?.id === termSession.id;
            const hasRunning = termSession.panes.some(
              (p) => p.hasActiveProcess,
            );
            return (
              <div
                key={termSession.id}
                className={cn(
                  'group inline-flex h-6.5 shrink-0 items-center rounded-sm transition-colors',
                  isSelected
                    ? 'bg-accent text-foreground'
                    : 'text-muted-foreground hover:bg-accent/60 hover:text-foreground',
                )}
              >
                <button
                  type="button"
                  aria-current={isSelected ? 'page' : undefined}
                  onClick={() => {
                    selectSession(termSession.id);
                  }}
                  className="inline-flex h-full items-center gap-1.5 pr-1 pl-2 text-xs font-medium whitespace-nowrap"
                >
                  <Terminal aria-hidden className="size-3 shrink-0" />
                  <span>{termSession.name}</span>
                  {hasRunning ? (
                    <span
                      aria-label={t('term.activeProcess')}
                      className="size-1.5 rounded-full bg-running"
                    />
                  ) : null}
                </button>
                <button
                  type="button"
                  aria-label={`${t('term.closePane')} ${termSession.name}`}
                  onClick={() => {
                    requestCloseSession(termSession.id);
                  }}
                  className="mr-0.5 inline-grid size-4.5 place-items-center rounded text-muted-foreground opacity-75 transition-opacity hover:bg-background/70 hover:text-foreground hover:opacity-100"
                >
                  <X aria-hidden className="size-3" />
                </button>
              </div>
            );
          })}
        </div>

        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              className="shrink-0"
              aria-label={t('term.newTerminal')}
              onClick={() => {
                addSession();
              }}
            >
              <Plus className="size-3.5" />
            </Button>
          </TooltipTrigger>
          <TooltipContent>{t('term.newTerminal')}</TooltipContent>
        </Tooltip>

        <div className="flex shrink-0 items-center gap-0.5 border-l border-border pl-1">
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant={
                  activeSession?.split === 'horizontal' ? 'secondary' : 'ghost'
                }
                size="icon-xs"
                aria-label={t('term.splitHorizontal')}
                onClick={() => {
                  splitActiveSession('horizontal');
                }}
              >
                <Columns2 className="size-3.5" />
              </Button>
            </TooltipTrigger>
            <TooltipContent>
              {t('term.splitHorizontal')} {modPrefix}D
            </TooltipContent>
          </Tooltip>

          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant={
                  activeSession?.split === 'vertical' ? 'secondary' : 'ghost'
                }
                size="icon-xs"
                aria-label={t('term.splitVertical')}
                onClick={() => {
                  splitActiveSession('vertical');
                }}
              >
                <Rows2 className="size-3.5" />
              </Button>
            </TooltipTrigger>
            <TooltipContent>
              {t('term.splitVertical')} ⇧{modPrefix}D
            </TooltipContent>
          </Tooltip>
        </div>
      </div>

      {/* Body: loading / empty / single or split PTY panes */}
      <div className="min-h-0 flex-1 overflow-hidden">
        {loadingOverride ? (
          <div className="grid h-full content-start gap-2 p-4" aria-busy="true">
            <Skeleton className="h-4 w-56 animate-shimmer bg-muted" />
            <Skeleton className="h-3.5 w-80 animate-shimmer bg-muted" />
            <Skeleton className="h-3.5 w-64 animate-shimmer bg-muted" />
          </div>
        ) : !activeSession ? (
          <div className="flex h-full flex-col items-center justify-center gap-2 px-4 text-center">
            <Terminal
              aria-hidden
              className="size-5 text-muted-foreground opacity-60"
            />
            <p className="text-sm font-medium text-foreground">
              {t('term.emptyTitle')}
            </p>
            <p className="max-w-sm text-xs text-muted-foreground">
              {t('term.emptyDesc')}
            </p>
            <Button
              type="button"
              size="xs"
              onClick={() => {
                addSession();
              }}
            >
              <Plus aria-hidden className="size-3.5" />
              <span>{t('term.newTerminal')}</span>
            </Button>
          </div>
        ) : (
          <div
            data-split-mode={activeSession.split}
            className={cn(
              'grid h-full min-h-0',
              activeSession.panes.length > 1 &&
                activeSession.split === 'horizontal' &&
                'grid-cols-2 divide-x divide-border',
              activeSession.panes.length > 1 &&
                activeSession.split === 'vertical' &&
                'grid-rows-2 divide-y divide-border',
            )}
          >
            {activeSession.panes.map((pane) => (
              <div key={pane.id} className="min-h-0 min-w-0 overflow-hidden">
                <PtyTerminalPane
                  paneId={pane.id}
                  cwd={cwd}
                  branch={branch}
                  compactHeader
                  active={activeSession.activePaneId === pane.id}
                  connectPty={
                    shell && effectiveWorktreeId ? connectPty : undefined
                  }
                  onDisconnectPty={handleDisconnectPty}
                  onOpenFile={handleOpenFile}
                  onOpenUrl={handleOpenUrl}
                  onFocus={() => {
                    setActivePane(activeSession.id, pane.id);
                  }}
                  onActiveProcessChange={(active, label) => {
                    setPaneActiveProcess(
                      activeSession.id,
                      pane.id,
                      active,
                      label,
                    );
                  }}
                  onClosePane={
                    activeSession.panes.length > 1
                      ? () => {
                          requestClosePane(
                            activeSession.id,
                            pane,
                            activeSession.name,
                          );
                        }
                      : undefined
                  }
                  closePaneLabel={`${t('term.closePane')} ${pane.id}`}
                  errorOverride={errorOverride}
                  initialSearchOpen={
                    activeSession.activePaneId === pane.id
                      ? initialSearchOpen
                      : false
                  }
                  initialSearchQuery={
                    activeSession.activePaneId === pane.id
                      ? initialSearchQuery
                      : ''
                  }
                  exitStateOverride={
                    activeSession.activePaneId === pane.id
                      ? exitStateOverride
                      : null
                  }
                  initialLogs={
                    activeSession.activePaneId === pane.id
                      ? initialLogs
                      : undefined
                  }
                />
              </div>
            ))}
          </div>
        )}
      </div>

      {/* Active-process close confirmation guard (Cancel focused by default) */}
      <Dialog
        open={pendingClose !== null}
        onOpenChange={(open) => {
          if (!open) setPendingClose(null);
        }}
      >
        <DialogContent
          showCloseButton={false}
          className="grid-cols-[minmax(0,1fr)] overflow-hidden sm:max-w-[420px]"
        >
          <DialogHeader className="min-w-0">
            <DialogTitle className="flex min-w-0 items-center gap-2 text-base">
              <AlertTriangle
                aria-hidden
                className="size-4 shrink-0 text-destructive"
              />
              <span className="min-w-0 flex-1 truncate">
                {t('term.closeActiveTitle')}
              </span>
            </DialogTitle>
            <DialogDescription className="min-w-0 break-words">
              {t('term.closeActiveDesc', {
                name: pendingClose?.label ?? '',
              })}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter className="min-w-0">
            <Button
              ref={cancelCloseBtnRef}
              type="button"
              variant="outline"
              onClick={() => {
                setPendingClose(null);
              }}
            >
              {t('common.cancel')}
            </Button>
            <Button
              type="button"
              variant="destructive"
              onClick={confirmPendingClose}
            >
              {t('term.closeActiveConfirm')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </section>
  );
}
