import { AlertTriangle, Plus, Terminal } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';

import {
  destroyPtyEntry,
  resolveAttachedBackendTerminalId,
} from '../model/pty-pool';
import { usePtyStore, type PtyPaneState } from '../model/pty-store';
import type { PtyExitInfo, PtyLogEntry } from '../model/pty-transport';

import { PtyTerminalPane } from './PtyTerminalPane';
import { TERMINAL_ATTACH_COPY } from './terminal-attach-copy';
import { TerminalPortPill, type ActiveLocalPort } from './TerminalPortPill';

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
  useBootstrapWorktrees,
  useSession,
  useShell,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { isMac } from '@/lib/platform';
import { getOverlaysActions } from '@/store/overlays';
import { getWorkbenchActions } from '@/store/workbench';
import { cn } from '@/utils/cn';

interface PendingClosePane {
  kind: 'pane' | 'attached-tab';
  sessionId: string;
  paneId: string;
  label: string;
  isAttachedPty: boolean;
}

export interface TerminalTabProps {
  /** 外层标签页的终端实例 ID（如 `terminal:1` 或后端已分配 `term_*`），每个外层 Tab 独立管理 1–4 分屏窗格。 */
  tabId?: string;
  tabTitle?: string;
  /** 当前所在 Bot Space 的 Bot ID（用于排除前端本地占位 ID `term_${botId}_${seq}`）。 */
  botId?: string | null;
  /** 显式传入后端已存在的真实 PTY `terminal_id`（如 `ello space terminal run` / `stage` 下发的 `term_*`）。 */
  backendTerminalId?: string | null;
  /** 可选关联进程租约 ID（`run` / `session` / `acceptance` / `manual`）。 */
  leaseId?: string | null;
  sessionId: string | null;
  worktreeId?: string | null;
  /** Bot Spaces 常驻保活模式：切标签或切 Space 仅 detach DOM，不杀后端进程。 */
  keepAlive?: boolean;
  /** 由外层多格工作台 `36px` 面板头统一承载终端路径/端口胶囊时隐藏内部多余顶条。 */
  hideOuterChrome?: boolean;
  onActiveProcessChange?: (active: boolean, processLabel?: string) => void;
  /** 仅关闭当前终端标签视图、保留后台 PTY 进程继续运行。 */
  onCloseViewOnly?: () => void;
  /** 确认终止后台 PTY 进程并关闭终端标签。 */
  onStopAndClose?: () => void;
  loadingOverride?: boolean;
  errorOverride?: string | null;
  onOpenFile?: (filePath: string, line?: number) => void;
  onOpenUrl?: (url: string) => void;
  initialSearchOpen?: boolean;
  initialSearchQuery?: string;
  exitStateOverride?: PtyExitInfo | null;
  initialLogs?: PtyLogEntry[];
  /** Storybook / 离线快照模式：跳过真实后端 PTY WebSocket 建连，避免离线预览产生无效 WS 报错。 */
  offlineMock?: boolean;
  /** 测试 / Storybook 注入活跃端口列表。 */
  activePortsOverride?: readonly ActiveLocalPort[];
}

/**
 * 极简右侧工作区终端标签页：
 * - 零内层嵌套 Tab 栏（开新终端统一走外层 `WorkspaceTabBar` `+` / `NewTabLauncher`）
 * - 单窗格时将活跃端口一键预览并入单行 `36px` 顶栏（嵌入多格 `36px` 面板头时由外层统一承载），杜绝三层顶条叠罗汉
 * - 接入真实 `POST /v1/worktrees/{wid}/terminals` + `WS /v1/terminals/{tid}/ws`，含活跃进程防误关保护
 */
export function TerminalTab({
  tabId,
  tabTitle,
  botId = null,
  backendTerminalId,
  leaseId = null,
  sessionId,
  worktreeId: worktreeIdProp,
  keepAlive = false,
  hideOuterChrome = false,
  onActiveProcessChange,
  onCloseViewOnly,
  onStopAndClose,
  loadingOverride = false,
  errorOverride = null,
  onOpenFile,
  onOpenUrl,
  initialSearchOpen = false,
  initialSearchQuery = '',
  exitStateOverride = null,
  initialLogs,
  offlineMock = false,
  activePortsOverride,
}: TerminalTabProps) {
  const { t, pick } = useI18n();
  const shell = useShell();
  const { data: session } = useSession(sessionId);
  const bootstrapWorktrees = useBootstrapWorktrees();

  const sessions = usePtyStore((s) => s.sessions);
  const activeSessionId = usePtyStore((s) => s.activeSessionId);
  const ensureSession = usePtyStore((s) => s.ensureSession);
  const setActivePane = usePtyStore((s) => s.setActivePane);
  const splitSession = usePtyStore((s) => s.splitSession);
  const closePane = usePtyStore((s) => s.closePane);
  const setPaneActiveProcess = usePtyStore((s) => s.setPaneActiveProcess);

  const [pendingClose, setPendingClose] = useState<PendingClosePane | null>(
    null,
  );
  // 若后端附着的 PTY 返回 4404 已结束且用户选择新建工作树终端，则记录已脱离的旧 ID，平滑切换为新建工作树终端。
  const [detachedTid, setDetachedTid] = useState<string | null>(null);
  const cancelCloseBtnRef = useRef<HTMLButtonElement>(null);

  const resolvedTabId = tabId ?? activeSessionId ?? 'terminal:1';

  useEffect(() => {
    if (tabId) {
      ensureSession(tabId, tabTitle);
    }
  }, [ensureSession, tabId, tabTitle]);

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
  const branch = session?.branch ?? effectiveWorktree?.branch ?? 'dev';

  // 若接收到后端已存在的真实 PTY terminal_id（如 Agent stage/run 下发的 term_*），首窗格直接附着该 PTY 并重放缓冲输出
  const attachedTerminalId = useMemo(
    () =>
      backendTerminalId !== undefined
        ? backendTerminalId
        : resolveAttachedBackendTerminalId(tabId, botId ?? session?.bot_id),
    [backendTerminalId, botId, session?.bot_id, tabId],
  );
  const activeAttachedTerminalId =
    attachedTerminalId && detachedTid !== attachedTerminalId
      ? attachedTerminalId
      : null;

  const connectAttachedPty = useCallback(async () => {
    if (!shell || !activeAttachedTerminalId) return null;
    const wsUrl = await shell.api.buildTerminalWsUrl(activeAttachedTerminalId);
    return { wsUrl, terminalId: activeAttachedTerminalId };
  }, [activeAttachedTerminalId, shell]);

  const connectNewPty = useCallback(async () => {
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
      const cleanedRaw = filePath.trim();
      if (!cleanedRaw) return;
      const wtPath = effectiveWorktree?.path.replace(/\/+$/, '');
      const normalizedPath =
        wtPath && cleanedRaw.startsWith(`${wtPath}/`)
          ? cleanedRaw.slice(wtPath.length + 1)
          : cleanedRaw.replace(/^\.\//, '');
      if (onOpenFile) {
        onOpenFile(normalizedPath, line);
        return;
      }
      if (!effectiveWorktreeId || !normalizedPath) return;
      getWorkbenchActions().openPanelTab({
        id: `file:${normalizedPath}`,
        kind: 'code',
        file: normalizedPath,
      });
      if (typeof line === 'number' && line > 0) {
        getWorkbenchActions().setCodeFlash({
          file: normalizedPath,
          start: line,
          end: line,
        });
      }
    },
    [effectiveWorktree?.path, effectiveWorktreeId, onOpenFile],
  );

  const handleOpenUrl = useCallback(
    (url: string) => {
      if (onOpenUrl) {
        onOpenUrl(url);
        return;
      }
      if (!/^https?:\/\//i.test(url)) return;
      getOverlaysActions().requestBrowserNavigate(url);
      getWorkbenchActions().openPanelTab({ id: 'browser', kind: 'browser' });
    },
    [onOpenUrl],
  );

  const activeSession =
    sessions.find((s) => s.id === resolvedTabId) ??
    (tabId ? null : (sessions[0] ?? null));

  // 向上层 SpaceTab 汇总任意内部窗格的活跃进程态，供标签页显示状态点
  const activeProcessPane = activeSession?.panes.find(
    (p) => p.hasActiveProcess,
  );
  const aggregatedActive = Boolean(activeProcessPane);
  const aggregatedLabel = activeProcessPane?.processLabel;
  useEffect(() => {
    onActiveProcessChange?.(aggregatedActive, aggregatedLabel);
  }, [aggregatedActive, aggregatedLabel, onActiveProcessChange]);

  const destroyPaneIfPooled = (
    targetSessionId: string,
    paneId: string,
    preserveBackend = false,
  ) => {
    if (keepAlive) {
      destroyPtyEntry(
        `${targetSessionId}:${paneId}`,
        preserveBackend ? undefined : handleDisconnectPty,
        { preserveBackend },
      );
    }
  };

  const requestClosePane = (
    targetSessionId: string,
    pane: PtyPaneState,
    paneIndex: number,
    sessionName: string,
  ) => {
    const isAttachedPane = paneIndex === 0 && Boolean(activeAttachedTerminalId);
    if (pane.hasActiveProcess || isAttachedPane) {
      setPendingClose({
        kind: 'pane',
        sessionId: targetSessionId,
        paneId: pane.id,
        label: pane.processLabel
          ? `${sessionName} (${pane.processLabel})`
          : sessionName,
        isAttachedPty: isAttachedPane,
      });
      return;
    }
    destroyPaneIfPooled(targetSessionId, pane.id, false);
    closePane(targetSessionId, pane.id);
  };

  const requestCloseAttachedTab = (
    targetSessionId: string,
    pane: PtyPaneState,
    sessionName: string,
  ) => {
    setPendingClose({
      kind: 'attached-tab',
      sessionId: targetSessionId,
      paneId: pane.id,
      label: pane.processLabel
        ? `${sessionName} (${pane.processLabel})`
        : sessionName,
      isAttachedPty: true,
    });
  };

  const handleCloseViewOnly = () => {
    if (!pendingClose) return;
    if (pendingClose.kind === 'attached-tab' && onCloseViewOnly) {
      setPendingClose(null);
      onCloseViewOnly();
      return;
    }
    destroyPaneIfPooled(pendingClose.sessionId, pendingClose.paneId, true);
    closePane(pendingClose.sessionId, pendingClose.paneId);
    setPendingClose(null);
  };

  const confirmPendingClose = () => {
    if (!pendingClose) return;
    if (pendingClose.kind === 'attached-tab') {
      if (!keepAlive && activeAttachedTerminalId && shell) {
        handleDisconnectPty(activeAttachedTerminalId);
      }
      if (onStopAndClose) {
        setPendingClose(null);
        onStopAndClose();
        return;
      }
    }
    if (
      !keepAlive &&
      pendingClose.isAttachedPty &&
      activeAttachedTerminalId &&
      shell
    ) {
      handleDisconnectPty(activeAttachedTerminalId);
    }
    destroyPaneIfPooled(pendingClose.sessionId, pendingClose.paneId, false);
    closePane(pendingClose.sessionId, pendingClose.paneId);
    setPendingClose(null);
  };

  const paneCount = activeSession?.panes.length ?? 0;
  const isSplit = paneCount > 1;
  const gridClass =
    paneCount <= 1
      ? 'grid-cols-1'
      : paneCount === 2
        ? activeSession?.split === 'vertical'
          ? 'grid-rows-2 divide-y divide-border'
          : 'grid-cols-2 divide-x divide-border'
        : 'grid-cols-2 grid-rows-2 gap-px bg-border';

  const showTopPortBar = !hideOuterChrome && isSplit;
  const inlinePortPill =
    !hideOuterChrome && !isSplit ? (
      <TerminalPortPill
        inline
        worktreeId={effectiveWorktreeId}
        onOpenPreview={handleOpenUrl}
        portsOverride={activePortsOverride}
      />
    ) : undefined;

  return (
    <section
      aria-label={t('term.drawerTitle')}
      onKeyDown={(event) => {
        const mod = isMac()
          ? event.metaKey && !event.ctrlKey
          : event.ctrlKey && !event.metaKey;
        if (!mod || event.altKey) return;
        if (event.key.toLowerCase() === 'd' && activeSession) {
          event.preventDefault();
          splitSession(
            activeSession.id,
            event.shiftKey ? 'vertical' : 'horizontal',
          );
        }
      }}
      className="flex h-full min-h-0 flex-col bg-card"
    >
      {showTopPortBar ? (
        <TerminalPortPill
          worktreeId={effectiveWorktreeId}
          onOpenPreview={handleOpenUrl}
          portsOverride={activePortsOverride}
        />
      ) : null}
      {/* Body: loading / empty / single or split PTY panes (no inner nested tab bar) */}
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
                ensureSession(resolvedTabId, tabTitle ?? 'Terminal 1');
              }}
            >
              <Plus aria-hidden className="size-3.5" />
              <span>{t('term.newTerminal')}</span>
            </Button>
          </div>
        ) : (
          <div
            data-split-mode={activeSession.split}
            data-pane-count={paneCount}
            className={cn('grid h-full min-h-0', gridClass)}
          >
            {activeSession.panes.map((pane, paneIndex) => {
              const isAttachedPrimaryPane =
                paneIndex === 0 && Boolean(activeAttachedTerminalId);
              const paneConnectPty =
                !shell || offlineMock
                  ? undefined
                  : isAttachedPrimaryPane
                    ? connectAttachedPty
                    : effectiveWorktreeId
                      ? connectNewPty
                      : undefined;
              // 附着态首窗格绝不在普通组件 unmount 时自动调用 deleteTerminal；仅用户显式点击「停止进程并关闭」时终止后端 PTY。
              const paneDisconnectPty = isAttachedPrimaryPane
                ? undefined
                : handleDisconnectPty;
              const canCloseAttachedOuterTab =
                !isSplit &&
                isAttachedPrimaryPane &&
                Boolean(onCloseViewOnly || onStopAndClose || leaseId);
              return (
                <div
                  key={pane.id}
                  className="min-h-0 min-w-0 overflow-hidden bg-term-bg"
                >
                  <PtyTerminalPane
                    paneId={pane.id}
                    poolKey={
                      keepAlive ? `${activeSession.id}:${pane.id}` : undefined
                    }
                    cwd={cwd}
                    branch={branch}
                    offlineMock={offlineMock}
                    isSplit={isSplit}
                    hideMicrobar={hideOuterChrome && !isSplit}
                    inlineHeaderCenter={
                      paneIndex === 0 ? inlinePortPill : undefined
                    }
                    active={activeSession.activePaneId === pane.id}
                    connectPty={paneConnectPty}
                    onDisconnectPty={paneDisconnectPty}
                    onOpenFile={handleOpenFile}
                    onOpenUrl={handleOpenUrl}
                    onFocus={() => {
                      setActivePane(activeSession.id, pane.id);
                    }}
                    onSplitHorizontal={() => {
                      splitSession(activeSession.id, 'horizontal');
                    }}
                    onSplitVertical={() => {
                      splitSession(activeSession.id, 'vertical');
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
                      isSplit
                        ? () => {
                            requestClosePane(
                              activeSession.id,
                              pane,
                              paneIndex,
                              activeSession.name,
                            );
                          }
                        : undefined
                    }
                    closePaneLabel={`${t('term.closePane')} ${pane.id}`}
                    onCloseAttachedTab={
                      canCloseAttachedOuterTab
                        ? () => {
                            requestCloseAttachedTab(
                              activeSession.id,
                              pane,
                              activeSession.name,
                            );
                          }
                        : undefined
                    }
                    closeAttachedTabLabel={pick(
                      TERMINAL_ATTACH_COPY.closeAttachedBtn,
                    )}
                    onRestartFromNotFound={
                      isAttachedPrimaryPane
                        ? () => {
                            if (activeAttachedTerminalId) {
                              setDetachedTid(activeAttachedTerminalId);
                            }
                          }
                        : undefined
                    }
                    canFallbackToNewTerminal={Boolean(effectiveWorktreeId)}
                    onCloseMissingTab={onCloseViewOnly}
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
              );
            })}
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
                {pendingClose?.isAttachedPty
                  ? pick(TERMINAL_ATTACH_COPY.closeAttachedTitle)
                  : t('term.closeActiveTitle')}
              </span>
            </DialogTitle>
            <DialogDescription className="min-w-0 break-words">
              {pendingClose?.isAttachedPty
                ? pick(TERMINAL_ATTACH_COPY.closeAttachedDesc)
                : t('term.closeActiveDesc', {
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
            {pendingClose?.isAttachedPty ? (
              <Button
                type="button"
                variant="secondary"
                data-testid="terminal-close-view-only"
                onClick={handleCloseViewOnly}
              >
                {pick(TERMINAL_ATTACH_COPY.closeViewOnly)}
              </Button>
            ) : null}
            <Button
              type="button"
              variant="destructive"
              data-testid="terminal-stop-and-close"
              onClick={confirmPendingClose}
            >
              {pendingClose?.isAttachedPty
                ? pick(TERMINAL_ATTACH_COPY.stopAndClose)
                : t('term.closeActiveConfirm')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </section>
  );
}
