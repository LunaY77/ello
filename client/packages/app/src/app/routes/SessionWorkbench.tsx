import { useQueryClient } from '@tanstack/react-query';
import { ArrowUpRight } from 'lucide-react';
import { useCallback, useEffect, useMemo, useState } from 'react';

import type { NewSpaceTabAction } from './SessionTopBarActions';
import {
  resolveCodeWorktreeId,
  resolveCompanionChatDraftKey,
  resolveTabContextSessionId,
  resolveWorkspaceContextSessionId,
} from './space-route-helpers';

import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { CodeBrowserPanel } from '@/features/code-review';
import {
  queryKeys,
  useBootstrapWorktrees,
  useBotDetail,
  useBots,
  useSession,
  useSessions,
  useShell,
  useWorkItems,
  useWorktreeGitStatus,
  useWorktreePorts,
} from '@/features/connection';
import {
  NewSessionView,
  SessionView,
  useSideChatStore,
} from '@/features/session';
import {
  BrowserTab,
  computeCanvasContentViewport,
  createBrowserSubTabId,
  destroyPtyEntriesByPrefix,
  disposeBrowserSessionViews,
  extractLauncherGitChanges,
  formatCompactHost,
  getPtyBackendTerminalIdByPrefix,
  getPtyRunningProcessLabelByPrefix,
  hasPtyActiveProcessByPrefix,
  LiveSideQuestionPane,
  MarkdownRichPreview,
  NewTabLauncher,
  PromptContextTab,
  resolveAttachedBackendTerminalId,
  SPLIT_GUTTER_SIZE,
  SplitWorkbenchCanvas,
  TerminalPortPill,
  TerminalTab,
  usePtyStore,
  type ActiveLocalPort,
  type LauncherRecentSession,
  type SplitWorkbenchTab,
  type SplitWorkbenchTabRenderContext,
  type SplitWorkbenchWorkItem,
  type WorkbenchTabKind,
} from '@/features/workspace-panel';
import { useI18n } from '@/hooks/use-i18n';
import { useNow } from '@/hooks/use-now';
import type { Bot, Session, Worktree } from '@/lib/api';
import { buildLocalFileUrl } from '@/lib/desktop';
import { navigate, navigateBot } from '@/lib/navigation';
import { useRunEndedTreeInvalidation } from '@/lib/workbench/run-ended-tree-sync';
import { getOverlaysActions } from '@/store/overlays';
import {
  getWorkbenchActions,
  getWorkbenchState,
  homeTabId,
  invokeSpaceTabCloseBridge,
  registerWorkbenchTabDisposer,
  selectSpaceAllTabs,
  useCloseSplitTabRequest,
  useLauncherFocusSeq,
  useSpace,
  useSpaceStagePreview,
  type SpaceKey,
  type SpacePaneKey,
  type SpaceTab,
} from '@/store/workbench';
import {
  closeTab,
  countPanes,
  createSinglePaneLayout,
  findGroupByTab,
  isSingleSessionOnly,
  listGroups,
  setActiveTabInGroup,
  type LayoutNode,
  type ViewportSize,
} from '@/store/workbench-layout';
import {
  normalizeEntityFilePath,
  protectedMainTabIdForSessionKey,
} from '@/store/workbench-space-sync';
import { relativeTime } from '@/utils/format';

const HTML_EXT_RE = /\.(html|htm)$/i;
const MARKDOWN_EXT_RE = /\.(md|mdx)$/i;

// 模块级注册工作台标签资源回收器：关闭浏览器或裁剪已删会话/Bot 时同步释放主标签与全部子标签原生视图及 PTY 池
registerWorkbenchTabDisposer((tabs, reason) => {
  for (const tab of tabs) {
    if (tab.kind === 'browser') {
      const btabId = tab.browserTabId ?? tab.id;
      disposeBrowserSessionViews(btabId, {
        closeDesktopViews: reason !== 'close' && reason !== 'lease',
      });
    } else if (tab.kind === 'terminal' && reason !== 'close') {
      const tid = tab.terminalId ?? tab.id;
      destroyPtyEntriesByPrefix(tid, undefined, { preserveBackend: true });
      usePtyStore.getState().closeSession(tid);
    }
  }
});

export interface SessionWorkbenchProps {
  spaceKey: SpaceKey;
  botId: string | null;
  sessionId?: string | null;
  /** 单屏无面板头时若外层 `TopBar` 已承接关联工作项面包屑芯片，可置为 `true` 避免内部重复展示任务条。 */
  hideInnerTasksBar?: boolean;
  onCreateTab: (action: NewSpaceTabAction, targetPane: SpacePaneKey) => void;
}

interface PaneContentProps {
  spaceKey: SpaceKey;
  sessionKey: string;
  tab: SpaceTab;
  isActive: boolean;
  isMainSession: boolean;
  /** 外层工作台是否显示了 `36px` 分屏面板头（为 true 时内部 Session/Terminal 隐藏重复顶栏）。 */
  hasOuterPaneHeader: boolean;
  /** 是否隐藏 `SessionView` 内部的任务条（分屏态由 `36px` 面板头承接，单屏态可由 `TopBar` 承接）。 */
  hideSessionTasksBar: boolean;
  viewport: ViewportSize;
  botId: string | null;
  activeBot: Pick<
    Bot,
    'id' | 'name' | 'default_model' | 'runtime_summary'
  > | null;
  botRecentSessions: readonly Session[];
  homeSessionId: string | null;
  contextSessionId: string | null;
  companionDraftKey: string;
  codeWorktreeId: string | null;
  codeWorktreePath: string | null;
  terminalWorktreeId: string | null;
  cachedSessions: readonly Pick<Session, 'id' | 'worktree_id' | 'project_id'>[];
  botsForWorktreeFallback: readonly Pick<Bot, 'id' | 'project_ids'>[];
  bootstrapWorktrees: readonly Pick<
    Worktree,
    'id' | 'path' | 'branch' | 'project_id' | 'is_primary'
  >[];
  onBindWorktree: () => void;
  onCreateTab: (action: NewSpaceTabAction, targetPane: SpacePaneKey) => void;
  onCloseTab: () => void;
}

function deriveLauncherRecentStatus(
  session: Session,
): LauncherRecentSession['status'] {
  const runStatus = session.active_run?.status;
  if (runStatus === 'waiting_for_user') return 'needs_you';
  if (
    runStatus === 'running' ||
    runStatus === 'queued' ||
    runStatus === 'waiting_for_peer'
  ) {
    return 'running';
  }
  if (runStatus === 'failed') return 'failed';
  return 'idle';
}

let launcherEntitySeq = 0;

/** 生成碰撞无关的启动器新建实体后缀（单调递增序号 + UUID/时间戳，杜绝同毫秒碰撞）。 */
function nextLauncherEntitySuffix(): string {
  launcherEntitySeq += 1;
  if (
    typeof crypto !== 'undefined' &&
    typeof crypto.randomUUID === 'function'
  ) {
    return `${crypto.randomUUID().replace(/-/g, '').slice(0, 10)}_${launcherEntitySeq.toString(36)}`;
  }
  return `${Date.now().toString(36)}_${launcherEntitySeq.toString(36)}`;
}

function LiveNewTabLauncherPane({
  botId,
  sessionKey,
  tab,
  isActive,
  viewport,
  activeBot,
  botRecentSessions,
  contextSessionId,
  codeWorktreeId,
  codeWorktreePath,
  codeWorktreeBranch,
  terminalWorktreeId,
  onCloseTab,
}: {
  botId: string | null;
  sessionKey: string;
  tab: SpaceTab;
  isActive: boolean;
  viewport: ViewportSize;
  activeBot: Pick<
    Bot,
    'id' | 'name' | 'default_model' | 'runtime_summary'
  > | null;
  botRecentSessions: readonly Session[];
  contextSessionId: string | null;
  codeWorktreeId: string | null;
  codeWorktreePath: string | null;
  codeWorktreeBranch: string | null;
  terminalWorktreeId: string | null;
  onCloseTab: () => void;
}) {
  const { locale, t } = useI18n();
  const nowMs = useNow(isActive, 30_000);
  const focusSignal = useLauncherFocusSeq();
  const gitStatusQuery = useWorktreeGitStatus(
    codeWorktreeId,
    undefined,
    isActive && Boolean(codeWorktreeId),
  );
  const portsQuery = useWorktreePorts(
    codeWorktreeId,
    isActive && Boolean(codeWorktreeId),
  );

  const effectiveBotId = tab.botId ?? botId ?? activeBot?.id ?? null;
  const botDisplayName =
    activeBot?.name.trim().replace(/^@+/, '') || effectiveBotId || 'Bot';
  const branch = gitStatusQuery.data?.branch || codeWorktreeBranch || null;

  const detectedPortLabel = useMemo(() => {
    const first = portsQuery.ports[0];
    if (!first) return null;
    return `localhost:${String(first.port)}`;
  }, [portsQuery.ports]);

  const changedFiles = useMemo(
    () => extractLauncherGitChanges(gitStatusQuery.data),
    [gitStatusQuery.data],
  );

  const recentSessions = useMemo<LauncherRecentSession[]>(() => {
    const fallbackTitle = locale === 'en' ? 'Untitled chat' : '未命名会话';
    return botRecentSessions
      .filter(
        (s) =>
          !s.archived_at &&
          !s.ephemeral &&
          s.session_kind !== 'btw' &&
          s.id !== sessionKey,
      )
      .sort((a, b) =>
        a.updated_at !== b.updated_at
          ? a.updated_at < b.updated_at
            ? 1
            : -1
          : a.id.localeCompare(b.id),
      )
      .map((s) => ({
        id: s.id,
        title: s.title.trim() || fallbackTitle,
        status: deriveLauncherRecentStatus(s),
        ageLabel: relativeTime(s.updated_at, nowMs, locale),
      }));
  }, [botRecentSessions, locale, nowMs, sessionKey]);

  const totalRecentCount = Math.max(
    recentSessions.length,
    Math.max(0, activeBot?.runtime_summary.session_count ?? 0),
  );

  const promote = useCallback(
    (nextTab: SpaceTab, openInRightSplit: boolean) => {
      if (!effectiveBotId) return;
      getWorkbenchActions().promoteSessionLauncherTab(
        effectiveBotId,
        sessionKey,
        tab.id,
        nextTab,
        {
          openInRightSplit,
          viewport: computeCanvasContentViewport(viewport),
          gutterSize: SPLIT_GUTTER_SIZE,
        },
      );
    },
    [effectiveBotId, sessionKey, tab.id, viewport],
  );

  const handleNewChat = useCallback(
    ({ openInRightSplit }: { openInRightSplit: boolean }) => {
      if (!effectiveBotId) return;
      const draftId = `draft:${effectiveBotId}:${nextLauncherEntitySuffix()}`;
      promote(
        {
          id: draftId,
          kind: 'draft',
          title: t('launcher.actionNewChat'),
          botId: effectiveBotId,
          worktreeId: codeWorktreeId ?? undefined,
        },
        openInRightSplit,
      );
    },
    [codeWorktreeId, effectiveBotId, promote, t],
  );

  const handleOpenTerminal = useCallback(
    ({ openInRightSplit }: { openInRightSplit: boolean }) => {
      if (!effectiveBotId) return;
      // 新建本地工作区终端严禁预设 `terminalId`（`resolveAttachedBackendTerminalId` 会把 `term_*` 视作待附着的既有后端终端导致 404）。
      const tabId = `terminal:${effectiveBotId}:${nextLauncherEntitySuffix()}`;
      promote(
        {
          id: tabId,
          kind: 'terminal',
          title: t('launcher.actionTerminal'),
          botId: effectiveBotId,
          sessionId: contextSessionId ?? undefined,
          worktreeId: terminalWorktreeId ?? undefined,
        },
        openInRightSplit,
      );
    },
    [contextSessionId, effectiveBotId, promote, t, terminalWorktreeId],
  );

  const handleOpenBrowser = useCallback(
    ({
      url,
      openInRightSplit,
    }: {
      url?: string;
      openInRightSplit: boolean;
    }) => {
      if (!effectiveBotId) return;
      const browserTabId = createBrowserSubTabId();
      const cleanUrl = url?.trim() ?? '';
      promote(
        {
          id: `browser:${browserTabId}`,
          kind: 'browser',
          browserTabId,
          title: cleanUrl
            ? formatCompactHost(cleanUrl)
            : t('launcher.actionBrowser'),
          url: cleanUrl,
          botId: effectiveBotId,
          sessionId: contextSessionId ?? undefined,
          worktreeId: codeWorktreeId ?? undefined,
        },
        openInRightSplit,
      );
    },
    [codeWorktreeId, contextSessionId, effectiveBotId, promote, t],
  );

  const handleOpenCode = useCallback(
    ({
      filePath,
      openInRightSplit,
    }: {
      filePath?: string;
      openInRightSplit: boolean;
    }) => {
      if (!effectiveBotId) return;
      getWorkbenchActions().setCodeTreeOpen(true);
      const cleanPath = filePath?.trim() || changedFiles[0]?.path || '';
      promote(
        {
          id: cleanPath
            ? `file:${cleanPath}`
            : `file:explorer:${effectiveBotId}:${sessionKey}`,
          kind: 'file',
          title: cleanPath
            ? baseNameOfPath(cleanPath)
            : t('launcher.actionCode'),
          filePath: cleanPath,
          viewMode: 'diff',
          botId: effectiveBotId,
          sessionId: contextSessionId ?? undefined,
          worktreeId: codeWorktreeId ?? undefined,
        },
        openInRightSplit,
      );
    },
    [
      changedFiles,
      codeWorktreeId,
      contextSessionId,
      effectiveBotId,
      promote,
      sessionKey,
      t,
    ],
  );

  const handleOpenRecentSession = useCallback(
    (
      recent: LauncherRecentSession,
      { openInRightSplit }: { openInRightSplit: boolean },
    ) => {
      if (!effectiveBotId) return;
      promote(
        {
          id: `session:${recent.id}`,
          kind: 'session',
          sessionId: recent.id,
          title: recent.title,
          botId: effectiveBotId,
        },
        openInRightSplit,
      );
    },
    [effectiveBotId, promote],
  );

  const handleViewAllChats = useCallback(() => {
    if (!effectiveBotId) return;
    navigateBot(effectiveBotId, { viewTransition: true });
  }, [effectiveBotId]);

  return (
    <NewTabLauncher
      botName={botDisplayName}
      defaultModel={activeBot?.default_model ?? null}
      worktreePath={codeWorktreePath}
      branch={branch}
      detectedPortLabel={detectedPortLabel}
      recentSessions={recentSessions}
      totalRecentCount={totalRecentCount}
      changedFiles={changedFiles}
      totalChangedCount={changedFiles.length}
      isActive={isActive}
      focusSignal={focusSignal}
      onNewChat={handleNewChat}
      onOpenTerminal={handleOpenTerminal}
      onOpenBrowser={handleOpenBrowser}
      onOpenCode={handleOpenCode}
      onOpenRecentSession={handleOpenRecentSession}
      onViewAllChats={effectiveBotId ? handleViewAllChats : undefined}
      onDismiss={onCloseTab}
    />
  );
}

function baseNameOfPath(filePath: string): string {
  const parts = filePath.split('/').filter(Boolean);
  return parts.at(-1) ?? filePath;
}

function toWorkbenchTabKind(
  tab: SpaceTab,
  isProtectedMain: boolean,
): WorkbenchTabKind {
  switch (tab.kind) {
    case 'home':
    case 'draft':
      return 'session';
    case 'launcher':
      return 'launcher';
    case 'session':
      return isProtectedMain ? 'session' : 'compare_session';
    case 'browser':
      return 'browser';
    case 'terminal':
      return 'terminal';
    case 'file':
      return 'file';
    case 'fork':
      return 'btw';
    case 'context':
      return 'context';
    default:
      return 'session';
  }
}

function SessionWorkbenchPaneContent({
  spaceKey,
  sessionKey,
  tab,
  isActive,
  isMainSession,
  hasOuterPaneHeader,
  hideSessionTasksBar,
  viewport,
  botId,
  activeBot,
  botRecentSessions,
  homeSessionId,
  contextSessionId,
  companionDraftKey,
  codeWorktreeId,
  codeWorktreePath,
  terminalWorktreeId,
  cachedSessions,
  botsForWorktreeFallback,
  bootstrapWorktrees,
  onBindWorktree,
  onCreateTab,
  onCloseTab,
}: PaneContentProps) {
  const shell = useShell();
  const wbActions = getWorkbenchActions();

  const tabWorktreeValid =
    Boolean(tab.worktreeId) &&
    (bootstrapWorktrees.length === 0 ||
      bootstrapWorktrees.some((wt) => wt.id === tab.worktreeId));
  const tabSessionWorktreeId =
    !tabWorktreeValid && tab.sessionId
      ? resolveCodeWorktreeId({
          contextSession: cachedSessions.find((s) => s.id === tab.sessionId),
          botId: tab.botId ?? botId,
          bots: botsForWorktreeFallback,
          bootstrapWorktrees,
        })
      : null;
  const tabCodeWorktreeId =
    tabWorktreeValid && tab.worktreeId
      ? tab.worktreeId
      : (tabSessionWorktreeId ?? codeWorktreeId);
  const tabCodeWorktreePath =
    (tabCodeWorktreeId
      ? (bootstrapWorktrees.find((wt) => wt.id === tabCodeWorktreeId)?.path ??
        null)
      : null) ?? codeWorktreePath;
  const tabCodeWorktreeBranch = tabCodeWorktreeId
    ? (bootstrapWorktrees.find((wt) => wt.id === tabCodeWorktreeId)?.branch ??
      null)
    : null;
  const tabTerminalWorktreeId =
    tabWorktreeValid && tab.worktreeId ? tab.worktreeId : terminalWorktreeId;
  const tabContextSessionId = resolveTabContextSessionId({
    tab,
    contextSessionId,
    companionDraftKey,
  });

  switch (tab.kind) {
    case 'launcher': {
      return (
        <LiveNewTabLauncherPane
          key={tab.id}
          botId={botId}
          sessionKey={sessionKey}
          tab={tab}
          isActive={isActive}
          viewport={viewport}
          activeBot={activeBot}
          botRecentSessions={botRecentSessions}
          contextSessionId={tabContextSessionId}
          codeWorktreeId={tabCodeWorktreeId}
          codeWorktreePath={tabCodeWorktreePath}
          codeWorktreeBranch={tabCodeWorktreeBranch}
          terminalWorktreeId={tabTerminalWorktreeId}
          onCloseTab={onCloseTab}
        />
      );
    }
    case 'home': {
      const targetBotId = tab.botId ?? botId;
      if (homeSessionId) {
        return (
          <SessionView
            key={homeSessionId}
            sessionId={homeSessionId}
            hideDelegationOriginBar={hasOuterPaneHeader}
            hideTasksBar={hideSessionTasksBar}
          />
        );
      }
      return (
        <NewSessionView
          key={`home:${targetBotId ?? 'default'}`}
          lockedBotId={targetBotId ?? undefined}
          sessionKind="home"
        />
      );
    }
    case 'session': {
      const sid = tab.sessionId;
      if (!sid) {
        return (
          <NewSessionView
            key={`fallback:${tab.id}`}
            lockedBotId={botId ?? undefined}
            sessionKind="project"
          />
        );
      }
      return (
        <SessionView
          key={sid}
          sessionId={sid}
          isSplitPane={!isMainSession}
          hideDelegationOriginBar={hasOuterPaneHeader}
          hideTasksBar={hideSessionTasksBar}
        />
      );
    }
    case 'draft': {
      const targetBotId = tab.botId ?? botId ?? undefined;
      return (
        <NewSessionView
          key={tab.id}
          lockedBotId={targetBotId}
          sessionKind="project"
          defaultWorktreeId={tabCodeWorktreeId}
          draftKeyOverride={`draft:${tab.id}`}
          titleOverride={tab.title}
          onSessionCreated={(session) => {
            if (targetBotId) {
              wbActions.promoteDraftTab(targetBotId, tab.id, {
                sessionId: session.id,
                title: session.title.trim() || tab.title,
              });
            }
            if (isMainSession) {
              navigate(session.id, true);
            }
          }}
        />
      );
    }
    case 'terminal': {
      const tid = tab.terminalId ?? tab.id;
      const effectiveBotId = tab.botId ?? botId;
      const attachedTid = resolveAttachedBackendTerminalId(
        tab.terminalId,
        effectiveBotId,
      );
      return (
        <TerminalTab
          key={tid}
          tabId={tid}
          tabTitle={tab.title}
          botId={effectiveBotId}
          backendTerminalId={attachedTid}
          leaseId={tab.leaseId ?? null}
          sessionId={tabContextSessionId}
          worktreeId={tabTerminalWorktreeId}
          keepAlive
          hideOuterChrome={hasOuterPaneHeader}
          onCloseViewOnly={() => {
            destroyPtyEntriesByPrefix(tid, undefined, {
              preserveBackend: true,
            });
            usePtyStore.getState().closeSession(tid);
            onCloseTab();
          }}
          onStopAndClose={() => {
            const deletedIds = new Set<string>();
            destroyPtyEntriesByPrefix(
              tid,
              (backendId) => {
                deletedIds.add(backendId);
                if (!shell) return;
                void shell.api.deleteTerminal(backendId).catch(() => undefined);
              },
              { preserveBackend: false },
            );
            if (attachedTid && !deletedIds.has(attachedTid) && shell) {
              void shell.api.deleteTerminal(attachedTid).catch(() => undefined);
            }
            usePtyStore.getState().closeSession(tid);
            onCloseTab();
          }}
          onActiveProcessChange={(active) => {
            wbActions.updateSpaceTab(spaceKey, tab.id, {
              hasActiveProcess: active,
            });
          }}
          onOpenUrl={(nextUrl) => {
            if (!botId) return;
            wbActions.openToolTab(
              botId,
              {
                kind: 'browser',
                title: nextUrl,
                url: nextUrl,
                sessionId: tabContextSessionId ?? undefined,
                worktreeId: tabCodeWorktreeId ?? undefined,
                reuseOrigin: true,
              },
              'secondary',
            );
          }}
          onOpenFile={(filePath, line) => {
            if (!botId) return;
            if (!line && HTML_EXT_RE.test(filePath)) {
              const localUrl = buildLocalFileUrl(tabCodeWorktreePath, filePath);
              wbActions.openToolTab(
                botId,
                {
                  kind: 'browser',
                  title: baseNameOfPath(filePath),
                  filePath,
                  url: localUrl ?? '',
                  sessionId: tabContextSessionId ?? undefined,
                  worktreeId: tabCodeWorktreeId ?? undefined,
                  allowedLocalRoot: tabCodeWorktreePath ?? undefined,
                },
                'secondary',
              );
              return;
            }
            const hasLine = typeof line === 'number' && line > 0;
            wbActions.openToolTab(
              botId,
              {
                kind: 'file',
                title: baseNameOfPath(filePath),
                filePath,
                sessionId: tabContextSessionId ?? undefined,
                worktreeId: tabCodeWorktreeId ?? undefined,
                viewMode: hasLine
                  ? 'source'
                  : MARKDOWN_EXT_RE.test(filePath)
                    ? 'preview'
                    : 'source',
                revealLine: hasLine ? line : undefined,
              },
              'secondary',
            );
            if (hasLine) {
              wbActions.setCodeFlash({
                file: filePath,
                start: line,
                end: line,
              });
            }
          }}
        />
      );
    }
    case 'browser': {
      const btabId = tab.browserTabId ?? tab.id;
      const effectiveRoot = tab.allowedLocalRoot?.trim() || tabCodeWorktreePath;
      const effectiveUrl =
        tab.url?.trim() ||
        (tab.filePath && effectiveRoot
          ? (buildLocalFileUrl(effectiveRoot, tab.filePath) ?? '')
          : '');
      return (
        <BrowserTab
          key={btabId}
          browserTabId={btabId}
          sessionId={tabContextSessionId}
          draftKeyOverride={companionDraftKey}
          url={effectiveUrl}
          allowedLocalRoot={effectiveRoot}
          onUrlChange={(nextUrl) => {
            wbActions.updateSpaceTab(spaceKey, tab.id, { url: nextUrl });
          }}
          onTitleChange={(nextTitle) => {
            const trimmed = nextTitle.trim();
            if (trimmed) {
              wbActions.updateSpaceTab(spaceKey, tab.id, { title: trimmed });
            }
          }}
          onOpenTerminal={() => {
            onCreateTab('terminal', 'secondary');
          }}
        />
      );
    }
    case 'file': {
      const filePath = tab.filePath ?? 'README.md';
      const isMarkdown = MARKDOWN_EXT_RE.test(filePath);
      const handleCodeTreeSelect = (
        nextPath: string,
        opts?: {
          line?: number;
          openInNewTab?: boolean;
          preserveDiff?: boolean;
        },
      ) => {
        const keepDiffMode =
          !opts?.line &&
          (opts?.preserveDiff !== undefined
            ? opts.preserveDiff
            : tab.viewMode === 'diff');
        if (
          !keepDiffMode &&
          !opts?.line &&
          HTML_EXT_RE.test(nextPath) &&
          botId
        ) {
          const localUrl = buildLocalFileUrl(tabCodeWorktreePath, nextPath);
          wbActions.openToolTab(
            botId,
            {
              kind: 'browser',
              title: baseNameOfPath(nextPath),
              filePath: nextPath,
              url: localUrl ?? '',
              sessionId: tabContextSessionId ?? undefined,
              worktreeId: tabCodeWorktreeId ?? undefined,
              allowedLocalRoot: tabCodeWorktreePath ?? undefined,
            },
            'secondary',
          );
          return;
        }
        const resolvedNextViewMode = keepDiffMode
          ? 'diff'
          : opts?.line
            ? 'source'
            : MARKDOWN_EXT_RE.test(nextPath)
              ? 'preview'
              : 'source';
        if (opts?.openInNewTab && botId) {
          wbActions.openToolTab(
            botId,
            {
              kind: 'file',
              title: baseNameOfPath(nextPath),
              filePath: nextPath,
              sessionId: tabContextSessionId ?? undefined,
              worktreeId: tabCodeWorktreeId ?? undefined,
              viewMode: resolvedNextViewMode,
              revealLine: opts.line,
            },
            'secondary',
          );
        } else {
          const normalizedTarget = normalizeEntityFilePath(nextPath);
          const currentSpace = getWorkbenchState().spacesByKey[spaceKey];
          const currentLayout = currentSpace?.layoutsBySessionId[sessionKey];
          const existingOtherFileTab =
            botId && currentSpace && currentLayout && normalizedTarget
              ? listGroups(currentLayout)
                  .flatMap((group) => group.tabs)
                  .map((tid) => currentSpace.tabsById[tid])
                  .find(
                    (candidate): candidate is SpaceTab =>
                      candidate !== undefined &&
                      candidate.id !== tab.id &&
                      candidate.kind === 'file' &&
                      typeof candidate.filePath === 'string' &&
                      candidate.filePath.length > 0 &&
                      normalizeEntityFilePath(candidate.filePath) ===
                        normalizedTarget,
                  )
              : undefined;
          if (existingOtherFileTab && currentLayout) {
            wbActions.updateSpaceTab(spaceKey, existingOtherFileTab.id, {
              filePath: nextPath,
              title: baseNameOfPath(nextPath),
              viewMode: resolvedNextViewMode,
              revealLine: opts?.line,
            });
            const targetGroup = findGroupByTab(
              currentLayout,
              existingOtherFileTab.id,
            );
            if (targetGroup) {
              const focusedLayout = setActiveTabInGroup(
                currentLayout,
                targetGroup.id,
                existingOtherFileTab.id,
              );
              if (focusedLayout !== currentLayout) {
                wbActions.setSessionLayout(spaceKey, sessionKey, focusedLayout);
              }
              wbActions.setSessionFocusedGroup(
                spaceKey,
                sessionKey,
                targetGroup.id,
              );
            }
          } else {
            wbActions.updateSpaceTab(spaceKey, tab.id, {
              filePath: nextPath,
              title: baseNameOfPath(nextPath),
              viewMode: resolvedNextViewMode,
              revealLine: opts?.line,
            });
          }
        }
        if (opts?.line && opts.line > 0) {
          wbActions.setCodeFlash({
            file: nextPath,
            start: opts.line,
            end: opts.line,
          });
        }
      };

      const codePanel = (
        <CodeBrowserPanel
          key={tab.id}
          file={filePath}
          sessionId={tabContextSessionId}
          draftKeyOverride={companionDraftKey}
          worktreeId={tabCodeWorktreeId}
          defaultViewMode={tab.viewMode === 'diff' ? 'diff' : 'code'}
          onBindWorktree={onBindWorktree}
          onNavigateFile={handleCodeTreeSelect}
        />
      );
      if (isMarkdown && tab.viewMode !== 'diff') {
        const mode =
          tab.viewMode ??
          (typeof tab.revealLine === 'number' && tab.revealLine > 0
            ? 'source'
            : 'preview');
        return (
          <MarkdownRichPreview
            key={tab.id}
            filePath={filePath}
            worktreeId={tabCodeWorktreeId}
            viewMode={mode}
            onBindWorktree={onBindWorktree}
            onViewModeChange={(nextMode) => {
              wbActions.updateSpaceTab(spaceKey, tab.id, {
                viewMode: nextMode,
              });
            }}
            sourceSlot={codePanel}
          />
        );
      }
      return codePanel;
    }
    case 'fork': {
      const forkMeta = tab.forkTab ?? {
        id: tab.id,
        kind: 'fork' as const,
        sourceSessionId: tab.sessionId ?? tabContextSessionId ?? undefined,
        botId: tab.botId ?? botId ?? undefined,
        title: tab.title,
      };
      return (
        <LiveSideQuestionPane
          key={tab.id}
          tab={forkMeta}
          fallbackBotId={botId}
          hideCloseButton
          onClose={onCloseTab}
        />
      );
    }
    case 'context': {
      return (
        <PromptContextTab
          key={tab.id}
          botId={tab.botId ?? botId}
          sessionId={tab.sessionId ?? tabContextSessionId ?? null}
        />
      );
    }
    default:
      return null;
  }
}

/**
 * 单会话工作台主容器（`/s/:sessionId`）：
 * - 以 `SplitWorkbenchCanvas` 承载当前会话的独立 1–4 格二叉树分屏布局；
 * - 集成主对话（含会话内决策卡）、`/btw` 旁问、委派观测、代码阅读、Markdown 预览、真 PTY 终端与内置浏览器；
 * - 所有工具标签按恒定 `tabId` 经顶层 Portal 保活挂载，拖拽换位与切分屏零重建；
 * - 受保护主会话叶节点永不可关闭；关闭终端时严格遵循附着态 Agent PTY 保护语义，关闭浏览器时清理保活态。
 */
export function SessionWorkbench({
  spaceKey,
  botId,
  sessionId: explicitSessionId,
  hideInnerTasksBar = false,
  onCreateTab,
}: SessionWorkbenchProps) {
  const { pick, t } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();
  const space = useSpace(spaceKey);
  const spaceStagePreview = useSpaceStagePreview(spaceKey);
  const closeSplitTabRequest = useCloseSplitTabRequest();
  const sideChatThreads = useSideChatStore((state) => state.threads);
  const [lastActiveSessionBySpace, setLastActiveSessionBySpace] = useState<
    Record<string, string>
  >({});
  const [fallbackPendingCloseTerminal, setFallbackPendingCloseTerminal] =
    useState<{
      tab: SpaceTab;
      commandLabel: string;
      backendTerminalId: string | null;
    } | null>(null);

  const { bots } = useBots({ include_paused: true });
  const { data: botDetail } = useBotDetail(botId);
  const bootstrapWorktrees = useBootstrapWorktrees();
  const workItemsQuery = useWorkItems({ limit: 100 });
  const homeSessionsQuery = useSessions(
    botId
      ? { bot_id: botId, session_kind: 'home', include_home: true, limit: 5 }
      : { limit: 1 },
  );
  const botSessionsQuery = useSessions(
    botId ? { bot_id: botId, include_home: false, limit: 20 } : { limit: 1 },
  );

  const homeSessionId = useMemo(() => {
    if (!botId) return null;
    if (botDetail?.home_session_id) return botDetail.home_session_id;
    const listBot = bots.find((b) => b.id === botId);
    if (listBot?.home_session_id) return listBot.home_session_id;
    const matched = homeSessionsQuery.sessions.find(
      (s) => s.bot_id === botId && s.session_kind === 'home' && !s.archived_at,
    );
    return matched?.id ?? null;
  }, [botDetail?.home_session_id, botId, bots, homeSessionsQuery.sessions]);

  useEffect(() => {
    if (!botId || !homeSessionId) return;
    getWorkbenchActions().bindBotHomeSession(botId, homeSessionId);
  }, [botId, homeSessionId]);

  const activeSessionKey = useMemo(() => {
    if (space?.activeSessionId?.startsWith('draft:')) {
      return space.activeSessionId;
    }
    if (explicitSessionId) {
      return explicitSessionId;
    }
    if (space?.activeSessionId) {
      return space.activeSessionId;
    }
    if (homeSessionId) return homeSessionId;
    if (botId) return homeTabId(botId);
    return 'home:default';
  }, [botId, explicitSessionId, homeSessionId, space?.activeSessionId]);

  const protectedSessionTabId = useMemo(
    () => protectedMainTabIdForSessionKey(activeSessionKey),
    [activeSessionKey],
  );

  const activeSessionLayout = useMemo<LayoutNode>(() => {
    return (
      space?.layoutsBySessionId[activeSessionKey] ??
      createSinglePaneLayout(protectedSessionTabId)
    );
  }, [activeSessionKey, protectedSessionTabId, space?.layoutsBySessionId]);

  const allSpaceTabs = useMemo(() => selectSpaceAllTabs(space), [space]);

  const resolvedSpaceTabsById = useMemo(() => {
    const map: Record<string, SpaceTab> = { ...(space?.tabsById ?? {}) };
    if (!map[protectedSessionTabId]) {
      if (activeSessionKey.startsWith('draft:')) {
        map[protectedSessionTabId] = {
          id: protectedSessionTabId,
          kind: 'draft',
          title: pick({ zh: '新子会话', en: 'New sub-session' }),
          botId: botId ?? undefined,
        };
      } else if (explicitSessionId) {
        map[protectedSessionTabId] = {
          id: protectedSessionTabId,
          kind: 'session',
          title:
            botDetail?.name.trim().replace(/^@+/, '') ||
            pick({ zh: '会话', en: 'Conversation' }),
          botId: botId ?? undefined,
          sessionId: explicitSessionId,
        };
      } else if (homeSessionId) {
        map[protectedSessionTabId] = {
          id: protectedSessionTabId,
          kind: 'session',
          title:
            botDetail?.name.trim().replace(/^@+/, '') ||
            pick({ zh: '主对话', en: 'Home' }),
          botId: botId ?? undefined,
          sessionId: homeSessionId,
        };
      } else {
        map[protectedSessionTabId] = {
          id: protectedSessionTabId,
          kind: 'home',
          pinned: true,
          title:
            botDetail?.name.trim().replace(/^@+/, '') ||
            pick({ zh: '主对话', en: 'Home' }),
          botId: botId ?? undefined,
        };
      }
    }
    return map;
  }, [
    activeSessionKey,
    botDetail?.name,
    botId,
    explicitSessionId,
    homeSessionId,
    pick,
    protectedSessionTabId,
    space?.tabsById,
  ]);

  const { primaryActiveTab, secondaryActiveTab, focusedActiveTab } =
    useMemo(() => {
      const groups = listGroups(activeSessionLayout);
      const mainGroup =
        findGroupByTab(activeSessionLayout, protectedSessionTabId) ?? groups[0];
      const partnerGroup =
        groups.find((group) => group.id !== mainGroup?.id) ?? null;
      const focusedGroupId =
        space?.focusedGroupIdBySessionId[activeSessionKey] ?? mainGroup?.id;
      const focusedGroup =
        groups.find((group) => group.id === focusedGroupId) ?? mainGroup;
      const primary = mainGroup
        ? (resolvedSpaceTabsById[mainGroup.active] ?? null)
        : null;
      const secondary = partnerGroup
        ? (resolvedSpaceTabsById[partnerGroup.active] ?? null)
        : null;
      const focused = focusedGroup
        ? (resolvedSpaceTabsById[focusedGroup.active] ?? null)
        : primary;
      return {
        primaryActiveTab: primary,
        secondaryActiveTab: secondary,
        focusedActiveTab: focused,
      };
    }, [
      activeSessionKey,
      activeSessionLayout,
      protectedSessionTabId,
      resolvedSpaceTabsById,
      space?.focusedGroupIdBySessionId,
    ]);

  const activeFocusedSessionId =
    explicitSessionId ??
    (primaryActiveTab?.kind === 'session'
      ? (primaryActiveTab.sessionId ?? null)
      : primaryActiveTab?.kind === 'home'
        ? homeSessionId
        : null);

  useEffect(() => {
    if (!activeFocusedSessionId) return;
    setLastActiveSessionBySpace((prev) =>
      prev[spaceKey] === activeFocusedSessionId
        ? prev
        : { ...prev, [spaceKey]: activeFocusedSessionId },
    );
  }, [activeFocusedSessionId, spaceKey]);

  const cachedSessions = useMemo(() => {
    const byId = new Map<
      string,
      Pick<Session, 'id' | 'worktree_id' | 'project_id'>
    >();
    for (const s of homeSessionsQuery.sessions) {
      byId.set(s.id, s);
    }
    for (const s of botSessionsQuery.sessions) {
      byId.set(s.id, s);
    }
    const candidateIds = new Set<string>();
    if (explicitSessionId) candidateIds.add(explicitSessionId);
    if (homeSessionId) candidateIds.add(homeSessionId);
    for (const tab of allSpaceTabs) {
      if (tab.sessionId) candidateIds.add(tab.sessionId);
    }
    for (const sid of candidateIds) {
      const fresh = queryClient.getQueryData<Session>(queryKeys.session(sid));
      if (fresh) {
        byId.set(fresh.id, fresh);
      }
    }
    return [...byId.values()];
  }, [
    allSpaceTabs,
    botSessionsQuery.sessions,
    explicitSessionId,
    homeSessionId,
    homeSessionsQuery.sessions,
    queryClient,
  ]);

  const contextSessionId = useMemo(
    () =>
      resolveWorkspaceContextSessionId({
        focusedTab: focusedActiveTab,
        primaryActiveTab,
        partnerActiveTab: secondaryActiveTab,
        allTabs: allSpaceTabs,
        lastActiveSessionId: lastActiveSessionBySpace[spaceKey] ?? null,
        homeSessionId,
        cachedSessions,
      }),
    [
      allSpaceTabs,
      cachedSessions,
      focusedActiveTab,
      homeSessionId,
      lastActiveSessionBySpace,
      primaryActiveTab,
      secondaryActiveTab,
      spaceKey,
    ],
  );

  const companionDraftKey = useMemo(
    () =>
      resolveCompanionChatDraftKey({
        pane: 'secondary',
        primaryActiveTab,
        secondaryActiveTab,
        allTabs: allSpaceTabs,
        botId,
        homeSessionId,
        contextSessionId,
      }),
    [
      allSpaceTabs,
      botId,
      contextSessionId,
      homeSessionId,
      primaryActiveTab,
      secondaryActiveTab,
    ],
  );

  const { data: contextSession } = useSession(contextSessionId);
  const resolvedContextSession = useMemo(
    () =>
      contextSession ??
      (contextSessionId
        ? cachedSessions.find((s) => s.id === contextSessionId)
        : undefined),
    [cachedSessions, contextSession, contextSessionId],
  );
  const activeBotEntity = useMemo(() => {
    if (!botId) return null;
    return botDetail ?? bots.find((b) => b.id === botId) ?? null;
  }, [botDetail, botId, bots]);

  const botRecentSessions = useMemo(() => {
    const byId = new Map<string, Session>();
    for (const s of homeSessionsQuery.sessions) {
      if (!botId || s.bot_id === botId) byId.set(s.id, s);
    }
    for (const s of botSessionsQuery.sessions) {
      if (!botId || s.bot_id === botId) byId.set(s.id, s);
    }
    return [...byId.values()];
  }, [botId, botSessionsQuery.sessions, homeSessionsQuery.sessions]);

  const botsForWorktreeFallback = useMemo(() => {
    if (!botDetail) return bots;
    const exists = bots.some((b) => b.id === botDetail.id);
    return exists
      ? bots.map((b) => (b.id === botDetail.id ? botDetail : b))
      : [...bots, botDetail];
  }, [botDetail, bots]);

  const codeWorktreeId = useMemo(
    () =>
      resolveCodeWorktreeId({
        contextSession: resolvedContextSession,
        botId,
        bots: botsForWorktreeFallback,
        bootstrapWorktrees,
      }),
    [
      bootstrapWorktrees,
      botId,
      botsForWorktreeFallback,
      resolvedContextSession,
    ],
  );
  const codeWorktreePath = useMemo(() => {
    if (!codeWorktreeId) return null;
    return (
      bootstrapWorktrees.find((w) => w.id === codeWorktreeId)?.path ?? null
    );
  }, [bootstrapWorktrees, codeWorktreeId]);
  const terminalWorktreeId =
    codeWorktreeId ?? bootstrapWorktrees[0]?.id ?? null;

  const worktreePortsQuery = useWorktreePorts(
    codeWorktreeId,
    Boolean(codeWorktreeId),
  );
  const activeWorktreePorts = useMemo<readonly ActiveLocalPort[]>(
    () =>
      worktreePortsQuery.ports.map((entry) => ({
        port: entry.port,
        host: entry.host || 'localhost',
        url: entry.url,
        label: entry.process_name,
      })),
    [worktreePortsQuery.ports],
  );

  useRunEndedTreeInvalidation(contextSessionId, codeWorktreeId);

  const openBrowserUrlInSplit = useCallback(
    (url: string, targetTitle?: string, allowedLocalRoot?: string) => {
      if (!botId) return;
      getWorkbenchActions().openToolTab(
        botId,
        {
          kind: 'browser',
          title: targetTitle || formatCompactHost(url) || url,
          url,
          sessionId: contextSessionId ?? undefined,
          worktreeId: codeWorktreeId ?? undefined,
          ...(allowedLocalRoot ? { allowedLocalRoot } : {}),
          reuseOrigin: true,
        },
        'secondary',
      );
    },
    [botId, codeWorktreeId, contextSessionId],
  );

  const persistentPreviewReady = useMemo(() => {
    const firstPort = activeWorktreePorts[0];
    if (firstPort) {
      const portUrl =
        firstPort.url ??
        `http://${firstPort.host || 'localhost'}:${String(firstPort.port)}`;
      return {
        label: pick({
          zh: `预览就绪 :${String(firstPort.port)}`,
          en: `Preview ready :${String(firstPort.port)}`,
        }),
        url: portUrl,
        onOpen: () => {
          openBrowserUrlInSplit(portUrl);
        },
      };
    }

    if (spaceStagePreview) {
      const stagedTab = resolvedSpaceTabsById[spaceStagePreview.tabId];
      // 对应铺场标签已关闭时不再渲染失效按钮
      if (!stagedTab) return null;
      const portMatch = stagedTab.url?.match(/:(\d{2,5})(?:\/|$)/);
      const suffix = portMatch?.[1]
        ? ` :${portMatch[1]}`
        : spaceStagePreview.targetLabel
          ? ` · ${spaceStagePreview.targetLabel}`
          : '';
      return {
        label: pick({
          zh: `预览就绪${suffix}`,
          en: `Preview ready${suffix}`,
        }),
        url: stagedTab.url,
        onOpen: () => {
          if (stagedTab.url) {
            openBrowserUrlInSplit(
              stagedTab.url,
              stagedTab.title,
              stagedTab.allowedLocalRoot,
            );
            return;
          }
          if (botId) {
            getWorkbenchActions().selectSpaceTab(spaceKey, stagedTab.id);
          }
        },
      };
    }

    return null;
  }, [
    activeWorktreePorts,
    botId,
    openBrowserUrlInSplit,
    pick,
    resolvedSpaceTabsById,
    spaceKey,
    spaceStagePreview,
  ]);

  const handleBindWorktree = useCallback(() => {
    const triggers = document.querySelectorAll<HTMLElement>(
      '[data-testid="composer-worktree-trigger"], [data-testid="composer-add-project"], [data-testid="composer-worktree-picker"], [data-composer-worktree-trigger]',
    );
    const trigger = Array.from(triggers).find((el) => !el.closest('[inert]'));
    if (trigger) {
      trigger.click();
      return;
    }
    getOverlaysActions().requestOpenWorktreePicker();
  }, []);

  const splitTabs = useMemo(() => {
    const result: Record<string, SplitWorkbenchTab> = {};
    for (const group of listGroups(activeSessionLayout)) {
      for (const tabId of group.tabs) {
        const spaceTab = resolvedSpaceTabsById[tabId];
        if (!spaceTab) continue;
        const isMain = tabId === protectedSessionTabId;
        const kind = toWorkbenchTabKind(spaceTab, isMain);
        const sideThread =
          spaceTab.kind === 'fork' ? sideChatThreads[spaceTab.id] : undefined;
        const matchedBot =
          kind === 'compare_session' && spaceTab.botId
            ? bots.find((b) => b.id === spaceTab.botId)
            : undefined;
        const resolvedBotName = (spaceTab.botName ?? matchedBot?.name ?? '')
          .trim()
          .replace(/^[@＠]+/, '')
          .trim();
        const resolvedBotAvatar =
          spaceTab.botAvatar ?? matchedBot?.avatar_ref ?? null;

        const tabSessionId =
          spaceTab.kind === 'session'
            ? (spaceTab.sessionId ?? null)
            : spaceTab.kind === 'home'
              ? homeSessionId
              : null;
        const tabSessionData = tabSessionId
          ? (queryClient.getQueryData<Session>(
              queryKeys.session(tabSessionId),
            ) ??
            (contextSession?.id === tabSessionId ? contextSession : undefined))
          : undefined;
        const parentSid = tabSessionData?.parent_session_id ?? null;
        const parentSessionData = parentSid
          ? (queryClient.getQueryData<Session>(queryKeys.session(parentSid)) ??
            botRecentSessions.find((s) => s.id === parentSid))
          : undefined;
        const delegationParent = parentSid
          ? {
              label: pick({
                zh: `来自 ${parentSessionData?.title.trim() || '父会话'}`,
                en: `From ${parentSessionData?.title.trim() || 'parent'}`,
              }),
              onNavigate: () => {
                navigate(parentSid);
              },
            }
          : undefined;

        const linkedWorkItems: SplitWorkbenchWorkItem[] | undefined = (() => {
          if (!tabSessionId) return undefined;
          const matched = workItemsQuery.items.filter(
            (wi) =>
              wi.session_id === tabSessionId ||
              wi.source?.session_id === tabSessionId,
          );
          if (matched.length === 0) return undefined;
          const statusRank = (s: SplitWorkbenchWorkItem['status']) => {
            switch (s) {
              case 'needs_you':
                return 0;
              case 'in_progress':
                return 1;
              case 'waiting':
                return 2;
              case 'done':
                return 3;
              case 'cancelled':
                return 4;
            }
          };
          const mapped: SplitWorkbenchWorkItem[] = matched.map((wi) => {
            const normStatus: SplitWorkbenchWorkItem['status'] =
              wi.status === 'done' || wi.status === 'cancelled'
                ? wi.status
                : wi.status === 'needs_you' || wi.pending_inbox_count > 0
                  ? 'needs_you'
                  : wi.status === 'in_progress'
                    ? 'in_progress'
                    : 'waiting';
            return {
              id: wi.id,
              title: wi.title,
              status: normStatus,
              onSelect: () => {
                getOverlaysActions().openDeckItem(wi.id);
              },
            };
          });
          mapped.sort((a, b) => statusRank(a.status) - statusRank(b.status));
          return mapped;
        })();

        const tabWorktree =
          (spaceTab.worktreeId
            ? bootstrapWorktrees.find((wt) => wt.id === spaceTab.worktreeId)
            : undefined) ??
          (terminalWorktreeId
            ? bootstrapWorktrees.find((wt) => wt.id === terminalWorktreeId)
            : undefined) ??
          bootstrapWorktrees[0];
        const terminalBranch = tabWorktree?.branch.trim() || '';
        const terminalCwd = tabWorktree?.path || undefined;
        const rawTitle = spaceTab.title.trim();
        const isDefaultTerminalTitle =
          !rawTitle ||
          rawTitle === 'Terminal' ||
          rawTitle === '终端' ||
          rawTitle === t('launcher.actionTerminal') ||
          rawTitle === t('panel.tabTerminal');
        const resolvedTitle =
          kind === 'terminal'
            ? isDefaultTerminalTitle
              ? terminalBranch
                ? `zsh · ${terminalBranch}`
                : 'zsh'
              : rawTitle
            : rawTitle ||
              (kind === 'launcher'
                ? t('launcher.newTab')
                : kind === 'btw'
                  ? pick({ zh: '旁问', en: 'Side question' })
                  : kind === 'browser'
                    ? pick({ zh: '浏览器', en: 'Browser' })
                    : pick({ zh: '会话', en: 'Conversation' }));

        const terminalHeaderActions =
          kind === 'terminal' ? (
            <TerminalPortPill
              inline
              worktreeId={tabWorktree?.id ?? terminalWorktreeId}
              portsOverride={
                (tabWorktree?.id ?? terminalWorktreeId) === codeWorktreeId
                  ? activeWorktreePorts
                  : undefined
              }
              onOpenPreview={(url) => {
                openBrowserUrlInSplit(url);
              }}
            />
          ) : undefined;

        result[tabId] = {
          id: tabId,
          kind,
          title: resolvedTitle,
          ...(kind === 'compare_session'
            ? resolvedBotName
              ? { badge: resolvedBotName }
              : { badge: { zh: '对照', en: 'Compare' } }
            : kind === 'btw'
              ? { badge: { zh: '旁问', en: 'Side question' } }
              : {}),
          sessionId: spaceTab.sessionId,
          botId: spaceTab.botId,
          botName: resolvedBotName || undefined,
          botAvatar: resolvedBotAvatar,
          running:
            spaceTab.kind === 'terminal'
              ? Boolean(spaceTab.hasActiveProcess)
              : spaceTab.kind === 'fork'
                ? sideThread?.status === 'streaming'
                : false,
          needsAttention:
            spaceTab.kind === 'fork'
              ? sideThread?.status === 'awaiting_approval'
              : false,
          linkedWorkItems,
          delegationParent,
          previewReady:
            isMain && persistentPreviewReady
              ? persistentPreviewReady
              : undefined,
          headerTooltip: kind === 'terminal' ? terminalCwd : undefined,
          headerActions: terminalHeaderActions,
        };
      }
    }
    return result;
  }, [
    activeSessionLayout,
    activeWorktreePorts,
    bootstrapWorktrees,
    botRecentSessions,
    bots,
    codeWorktreeId,
    contextSession,
    homeSessionId,
    openBrowserUrlInSplit,
    persistentPreviewReady,
    pick,
    protectedSessionTabId,
    queryClient,
    resolvedSpaceTabsById,
    sideChatThreads,
    t,
    terminalWorktreeId,
    workItemsQuery.items,
  ]);

  const handleLayoutChange = useCallback(
    (nextLayout: LayoutNode) => {
      getWorkbenchActions().setSessionLayout(
        spaceKey,
        activeSessionKey,
        nextLayout,
      );
    },
    [activeSessionKey, spaceKey],
  );

  const handleReorderTab = useCallback(
    (groupId: string, fromTabId: string, targetIndex: number) => {
      getWorkbenchActions().reorderTabInGroup(
        spaceKey,
        activeSessionKey,
        groupId,
        fromTabId,
        targetIndex,
      );
    },
    [activeSessionKey, spaceKey],
  );

  const handleTabClosed = useCallback(
    (
      closedTabId: string,
      options?: { preserveBackend?: boolean; forceStopBackend?: boolean },
    ) => {
      const closedTab = resolvedSpaceTabsById[closedTabId];
      if (closedTab) {
        if (closedTab.kind === 'terminal') {
          const tid = closedTab.terminalId ?? closedTab.id;
          const attachedTid = resolveAttachedBackendTerminalId(
            closedTab.terminalId,
            closedTab.botId ?? botId,
          );
          const shouldPreserveBackend =
            options?.preserveBackend === true ||
            (Boolean(attachedTid) && !options?.forceStopBackend);
          if (shouldPreserveBackend) {
            destroyPtyEntriesByPrefix(tid, undefined, {
              preserveBackend: true,
            });
          } else {
            const deletedIds = new Set<string>();
            destroyPtyEntriesByPrefix(
              tid,
              (backendId) => {
                deletedIds.add(backendId);
                if (!shell) return;
                void shell.api.deleteTerminal(backendId).catch(() => undefined);
              },
              { preserveBackend: false },
            );
            if (
              options?.forceStopBackend &&
              attachedTid &&
              !deletedIds.has(attachedTid) &&
              shell
            ) {
              void shell.api.deleteTerminal(attachedTid).catch(() => undefined);
            }
          }
          usePtyStore.getState().closeSession(tid);
        } else if (closedTab.kind === 'browser') {
          const btabId = closedTab.browserTabId ?? closedTab.id;
          disposeBrowserSessionViews(btabId);
        }
      }
      const wbActions = getWorkbenchActions();
      wbActions.closeSpaceTab(spaceKey, closedTabId);
    },
    [botId, resolvedSpaceTabsById, shell, spaceKey],
  );

  const handleBeforeCloseTab = useCallback(
    (tabId: string): boolean => {
      if (tabId === protectedSessionTabId) return false;
      const target = resolvedSpaceTabsById[tabId];
      if (!target || target.kind !== 'terminal') {
        return true;
      }

      if (invokeSpaceTabCloseBridge(spaceKey, tabId)) {
        return false;
      }

      const tid = target.terminalId ?? target.id;
      const attachedTid = resolveAttachedBackendTerminalId(
        target.terminalId,
        target.botId ?? botId,
      );
      const ptySession = usePtyStore
        .getState()
        .sessions.find((s) => s.id === tid);
      const runningInStore = ptySession?.panes.find((p) => p.hasActiveProcess);
      const hasPoolActive = hasPtyActiveProcessByPrefix(tid);
      if (
        runningInStore ||
        hasPoolActive ||
        target.hasActiveProcess ||
        Boolean(target.leaseId)
      ) {
        const procLabel =
          runningInStore?.processLabel ??
          getPtyRunningProcessLabelByPrefix(tid) ??
          target.title;
        setFallbackPendingCloseTerminal({
          tab: target,
          commandLabel: procLabel,
          backendTerminalId:
            attachedTid ?? getPtyBackendTerminalIdByPrefix(tid) ?? null,
        });
        return false;
      }
      return true;
    },
    [botId, protectedSessionTabId, resolvedSpaceTabsById, spaceKey],
  );

  const finalizeFallbackPendingTerminal = useCallback(
    (mode: 'view-only' | 'terminate') => {
      if (!fallbackPendingCloseTerminal) return;
      const { tab, backendTerminalId } = fallbackPendingCloseTerminal;
      setFallbackPendingCloseTerminal(null);
      const next = closeTab(activeSessionLayout, tab.id, protectedSessionTabId);
      if (next !== activeSessionLayout) {
        handleLayoutChange(next);
      }
      handleTabClosed(tab.id, {
        preserveBackend: mode === 'view-only',
        forceStopBackend: mode === 'terminate',
      });
      if (mode === 'terminate' && shell && backendTerminalId) {
        void shell.api.deleteTerminal(backendTerminalId).catch(() => undefined);
      }
    },
    [
      activeSessionLayout,
      fallbackPendingCloseTerminal,
      handleLayoutChange,
      handleTabClosed,
      protectedSessionTabId,
      shell,
    ],
  );

  useEffect(() => {
    if (
      !closeSplitTabRequest ||
      closeSplitTabRequest.spaceKey !== spaceKey ||
      closeSplitTabRequest.sessionKey !== activeSessionKey
    ) {
      return;
    }
    const { seq, tabId } = closeSplitTabRequest;
    getWorkbenchActions().clearCloseSplitTabRequest(seq);
    if (tabId === protectedSessionTabId) return;
    if (!handleBeforeCloseTab(tabId)) return;
    const next = closeTab(activeSessionLayout, tabId, protectedSessionTabId);
    if (next !== activeSessionLayout) {
      handleLayoutChange(next);
      handleTabClosed(tabId);
    }
  }, [
    activeSessionKey,
    activeSessionLayout,
    closeSplitTabRequest,
    handleBeforeCloseTab,
    handleLayoutChange,
    handleTabClosed,
    protectedSessionTabId,
    spaceKey,
  ]);

  const handleFocusedGroupChange = useCallback(
    (groupId: string) => {
      getWorkbenchActions().setSessionFocusedGroup(
        spaceKey,
        activeSessionKey,
        groupId,
      );
    },
    [activeSessionKey, spaceKey],
  );

  const handleOpenNewTabInGroup = useCallback(
    (groupId: string) => {
      if (!botId) return;
      getWorkbenchActions().openSessionLauncherTab(botId, activeSessionKey, {
        groupId,
        title: t('launcher.newTab'),
      });
    },
    [activeSessionKey, botId, t],
  );

  const isSplit = countPanes(activeSessionLayout) > 1;
  const hasOuterPaneHeader = !isSingleSessionOnly(activeSessionLayout);
  const hideSessionTasksBar = hasOuterPaneHeader || hideInnerTasksBar;
  const initialFocusedGroupId =
    space?.focusedGroupIdBySessionId[activeSessionKey] ?? null;
  const launcherFocusSeq = useLauncherFocusSeq();

  const renderTabContent = useCallback(
    (tab: SplitWorkbenchTab, ctx: SplitWorkbenchTabRenderContext) => {
      const spaceTab = resolvedSpaceTabsById[tab.id];
      if (!spaceTab) return null;
      return (
        <SessionWorkbenchPaneContent
          spaceKey={spaceKey}
          sessionKey={activeSessionKey}
          tab={spaceTab}
          isActive={ctx.isActive}
          isMainSession={tab.id === protectedSessionTabId}
          hasOuterPaneHeader={hasOuterPaneHeader}
          hideSessionTasksBar={hideSessionTasksBar}
          viewport={ctx.viewport}
          botId={botId}
          activeBot={activeBotEntity}
          botRecentSessions={botRecentSessions}
          homeSessionId={homeSessionId}
          contextSessionId={contextSessionId}
          companionDraftKey={companionDraftKey}
          codeWorktreeId={codeWorktreeId}
          codeWorktreePath={codeWorktreePath}
          terminalWorktreeId={terminalWorktreeId}
          cachedSessions={cachedSessions}
          botsForWorktreeFallback={botsForWorktreeFallback}
          bootstrapWorktrees={bootstrapWorktrees}
          onBindWorktree={handleBindWorktree}
          onCreateTab={onCreateTab}
          onCloseTab={ctx.closeSelf}
        />
      );
    },
    [
      activeBotEntity,
      activeSessionKey,
      bootstrapWorktrees,
      botId,
      botRecentSessions,
      botsForWorktreeFallback,
      cachedSessions,
      codeWorktreeId,
      codeWorktreePath,
      companionDraftKey,
      contextSessionId,
      handleBindWorktree,
      hasOuterPaneHeader,
      hideSessionTasksBar,
      homeSessionId,
      onCreateTab,
      protectedSessionTabId,
      resolvedSpaceTabsById,
      spaceKey,
      terminalWorktreeId,
    ],
  );

  return (
    <div
      data-testid="session-workbench"
      data-space-key={spaceKey}
      data-session-key={activeSessionKey}
      data-split={isSplit ? 'true' : 'false'}
      className="relative flex h-full min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-background"
    >
      {!hasOuterPaneHeader && persistentPreviewReady ? (
        <div className="flex h-9 shrink-0 items-center justify-end border-b border-border-subtle bg-paper px-4">
          <button
            type="button"
            data-testid="session-persistent-preview-ready"
            onClick={persistentPreviewReady.onOpen}
            className="ello-press inline-flex h-6 cursor-pointer items-center gap-1.5 rounded-sm border border-success/30 bg-success/10 px-2 text-xs font-medium text-success transition-colors hover:bg-success/15 focus-visible:outline-2 focus-visible:outline-ring"
          >
            <span
              aria-hidden="true"
              className="size-1.5 shrink-0 rounded-full bg-success"
            />
            <span className="font-mono tabular-nums">
              {persistentPreviewReady.label}
            </span>
            <ArrowUpRight aria-hidden="true" className="size-3 shrink-0" />
          </button>
        </div>
      ) : null}
      <div className="relative flex min-h-0 min-w-0 flex-1 overflow-hidden">
        <SplitWorkbenchCanvas
          key={`${spaceKey}:${activeSessionKey}`}
          layout={activeSessionLayout}
          onLayoutChange={handleLayoutChange}
          onReorderTab={handleReorderTab}
          tabs={splitTabs}
          protectedSessionTabId={protectedSessionTabId}
          renderTabContent={renderTabContent}
          onBeforeCloseTab={handleBeforeCloseTab}
          onTabClosed={handleTabClosed}
          initialFocusedGroupId={initialFocusedGroupId}
          onFocusedGroupChange={handleFocusedGroupChange}
          externalRevealSignal={launcherFocusSeq}
          onOpenNewTab={botId ? handleOpenNewTabInGroup : undefined}
        />
      </div>

      <Dialog
        open={fallbackPendingCloseTerminal !== null}
        onOpenChange={(open) => {
          if (!open) setFallbackPendingCloseTerminal(null);
        }}
      >
        <DialogContent className="max-w-sm">
          <DialogHeader>
            <DialogTitle>
              {pick({
                zh: '关闭正在运行的终端？',
                en: 'Close running terminal?',
              })}
            </DialogTitle>
            <DialogDescription>
              {fallbackPendingCloseTerminal
                ? pick({
                    zh: `当前仍在运行 ${fallbackPendingCloseTerminal.commandLabel}。你可以仅关闭视图保留后台进程，或直接终止该进程。`,
                    en: `${fallbackPendingCloseTerminal.commandLabel} is still running. Keep it running in the background or terminate it now.`,
                  })
                : ''}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter className="gap-2">
            <Button
              type="button"
              variant="ghost"
              size="sm"
              onClick={() => {
                setFallbackPendingCloseTerminal(null);
              }}
            >
              {pick({ zh: '取消', en: 'Cancel' })}
            </Button>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => {
                finalizeFallbackPendingTerminal('view-only');
              }}
            >
              {pick({ zh: '后台运行', en: 'Keep running' })}
            </Button>
            <Button
              type="button"
              variant="destructive"
              size="sm"
              onClick={() => {
                finalizeFallbackPendingTerminal('terminate');
              }}
            >
              {pick({ zh: '终止并关闭', en: 'Terminate' })}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
