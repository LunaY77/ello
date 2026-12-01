import {
  AlertTriangle,
  ChevronDown,
  Columns2,
  Plus,
  Rows2,
  Terminal,
  X,
} from 'lucide-react';
import { useEffect, useRef, useState } from 'react';

import { usePtyStore, type PtyPaneState } from '../model/pty-store';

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
import { useShell, useWorkbench } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { isMac } from '@/lib/platform';
import { PTY_DRAWER_HEIGHT, useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';

const RESIZE_STEP = 16;

interface PendingClose {
  kind: 'pane' | 'session';
  sessionId: string;
  paneId?: string;
  label: string;
}

export interface PtyDrawerProps {
  sessionId: string | null;
  /** 受控打开状态（供 Storybook 五态矩阵使用）。 */
  openOverride?: boolean;
  loadingOverride?: boolean;
  errorOverride?: string | null;
}

/**
 * 底部可调高真实 PTY 终端抽屉（⌘J 显隐，抽屉聚焦时 ⌘D 水平分屏 / ⇧⌘D 垂直分屏）：
 * 集成 @xterm/xterm + @xterm/addon-fit、多标签管理与活跃进程防误关二次确认。
 */
export function PtyDrawer({
  sessionId,
  openOverride,
  loadingOverride = false,
  errorOverride = null,
}: PtyDrawerProps) {
  const { t } = useI18n();
  const shell = useShell();
  const { data: workbench } = useWorkbench();

  const storeOpen = useUiStore((s) => s.ptyDrawerOpen);
  const setPtyDrawerOpen = useUiStore((s) => s.setPtyDrawerOpen);
  const height = useUiStore((s) => s.ptyDrawerHeight);
  const setHeight = useUiStore((s) => s.setPtyDrawerHeight);

  const sessions = usePtyStore((s) => s.sessions);
  const activeSessionId = usePtyStore((s) => s.activeSessionId);
  const addSession = usePtyStore((s) => s.addSession);
  const selectSession = usePtyStore((s) => s.selectSession);
  const setActivePane = usePtyStore((s) => s.setActivePane);
  const splitActiveSession = usePtyStore((s) => s.splitActiveSession);
  const closePane = usePtyStore((s) => s.closePane);
  const closeSession = usePtyStore((s) => s.closeSession);
  const setPaneActiveProcess = usePtyStore((s) => s.setPaneActiveProcess);

  const [dragging, setDragging] = useState(false);
  const [pendingClose, setPendingClose] = useState<PendingClose | null>(null);
  const dragRef = useRef<{ y: number; height: number } | null>(null);
  const cancelCloseBtnRef = useRef<HTMLButtonElement>(null);

  const isOpen = openOverride ?? storeOpen;

  useEffect(() => {
    if (pendingClose) {
      requestAnimationFrame(() => {
        cancelCloseBtnRef.current?.focus();
      });
    }
  }, [pendingClose]);

  if (!isOpen) return null;

  const meta = sessionId ? workbench?.sessionMeta[sessionId] : undefined;
  const project = meta?.projectId
    ? workbench?.projects.find((p) => p.id === meta.projectId)
    : workbench?.projects[0];
  const cwd = project?.path ?? '~/code/ello';
  const branch = meta?.branch ?? 'dev';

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

  const stopDrag = () => {
    if (!dragRef.current) return;
    dragRef.current = null;
    setDragging(false);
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
      style={{ height: `${height}px` }}
      className={cn(
        'relative flex shrink-0 flex-col border-t border-border bg-background',
        !dragging && 'transition-[height] duration-150 ease-out',
      )}
    >
      {/* Top horizontal resize handle */}
      <div
        role="separator"
        aria-orientation="horizontal"
        aria-label={t('term.resizeDrawer')}
        aria-valuemin={PTY_DRAWER_HEIGHT.min}
        aria-valuemax={PTY_DRAWER_HEIGHT.max}
        aria-valuenow={height}
        tabIndex={0}
        onKeyDown={(event) => {
          if (event.key === 'ArrowUp') {
            setHeight(height + RESIZE_STEP);
          } else if (event.key === 'ArrowDown') {
            setHeight(height - RESIZE_STEP);
          } else if (event.key === 'Home') {
            setHeight(PTY_DRAWER_HEIGHT.min);
          } else if (event.key === 'End') {
            setHeight(PTY_DRAWER_HEIGHT.max);
          } else {
            return;
          }
          event.preventDefault();
        }}
        onDoubleClick={() => {
          setHeight(PTY_DRAWER_HEIGHT.default);
        }}
        onPointerDown={(event) => {
          dragRef.current = { y: event.clientY, height };
          setDragging(true);
          event.currentTarget.setPointerCapture(event.pointerId);
        }}
        onPointerMove={(event) => {
          const start = dragRef.current;
          if (!start) return;
          const delta = start.y - event.clientY;
          setHeight(start.height + delta);
        }}
        onPointerUp={stopDrag}
        onPointerCancel={stopDrag}
        onLostPointerCapture={stopDrag}
        className="absolute inset-x-0 -top-1 z-20 h-2 cursor-row-resize transition-colors outline-none hover:bg-ring/30 focus-visible:bg-ring/50"
      />

      {/* Drawer header: tabs + split controls (⌘D / ⇧⌘D) + hide */}
      <div className="flex h-9 shrink-0 items-center gap-1 border-b border-border bg-sidebar px-2">
        <div
          role="toolbar"
          aria-label={t('term.drawerTitle')}
          className="flex min-w-0 flex-1 items-center gap-0.5 overflow-x-auto"
        >
          {sessions.map((session) => {
            const isSelected = activeSession?.id === session.id;
            const hasRunning = session.panes.some((p) => p.hasActiveProcess);
            return (
              <div
                key={session.id}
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
                    selectSession(session.id);
                  }}
                  className="inline-flex h-full items-center gap-1.5 pr-1 pl-2 text-xs font-medium whitespace-nowrap"
                >
                  <Terminal aria-hidden className="size-3 shrink-0" />
                  <span>{session.name}</span>
                  {hasRunning ? (
                    <span
                      aria-label={t('term.activeProcess')}
                      className="size-1.5 rounded-full bg-running"
                    />
                  ) : null}
                </button>
                <button
                  type="button"
                  aria-label={`${t('term.closePane')} ${session.name}`}
                  onClick={() => {
                    requestCloseSession(session.id);
                  }}
                  className="mr-0.5 inline-grid size-4.5 place-items-center rounded text-muted-foreground opacity-75 transition-opacity hover:bg-background/70 hover:text-foreground hover:opacity-100"
                >
                  <X aria-hidden className="size-3" />
                </button>
              </div>
            );
          })}

          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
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
        </div>

        <div className="flex shrink-0 items-center gap-0.5">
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

          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                aria-label={t('term.closeDrawer')}
                onClick={() => {
                  setPtyDrawerOpen(false);
                }}
              >
                <ChevronDown className="size-3.5" />
              </Button>
            </TooltipTrigger>
            <TooltipContent>
              {t('term.closeDrawer')} {modPrefix}J
            </TooltipContent>
          </Tooltip>
        </div>
      </div>

      {/* Drawer body: loading / empty / single or split PTY panes */}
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
              <div
                key={pane.id}
                className="relative min-h-0 min-w-0 overflow-hidden"
              >
                <PtyTerminalPane
                  paneId={pane.id}
                  cwd={cwd}
                  branch={branch}
                  compactHeader
                  active={activeSession.activePaneId === pane.id}
                  runCommand={
                    shell
                      ? (cmd) => shell.api.runTerminalCommand(cmd)
                      : undefined
                  }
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
                  errorOverride={errorOverride}
                />
                {activeSession.panes.length > 1 ? (
                  <button
                    type="button"
                    aria-label={`${t('term.closePane')} ${pane.id}`}
                    onClick={() => {
                      requestClosePane(
                        activeSession.id,
                        pane,
                        activeSession.name,
                      );
                    }}
                    className="absolute top-1.5 right-8 inline-grid size-5 place-items-center rounded text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
                  >
                    <X aria-hidden className="size-3" />
                  </button>
                ) : null}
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
        <DialogContent showCloseButton={false} className="sm:max-w-[420px]">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2 text-base">
              <AlertTriangle
                aria-hidden
                className="size-4 shrink-0 text-destructive"
              />
              <span>{t('term.closeActiveTitle')}</span>
            </DialogTitle>
            <DialogDescription>
              {t('term.closeActiveDesc', {
                name: pendingClose?.label ?? '',
              })}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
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
