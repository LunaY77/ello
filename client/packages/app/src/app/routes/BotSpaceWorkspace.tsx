import { useQuery, useQueryClient } from '@tanstack/react-query';
import { Columns2 } from 'lucide-react';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
} from 'react';

import {
  resolveCodeWorktreeId,
  resolveCompanionChatDraftKey,
  resolveWorkspaceContextSessionId,
} from './space-route-helpers';

import type {
  NewSpaceTabAction,
  SpaceTabDragPayload,
} from '@/components/layouts';
import { CodeBrowserPanel } from '@/features/code-review';
import {
  queryKeys,
  useBootstrapWorktrees,
  useBotDetail,
  useBots,
  useSession,
  useSessions,
  useShell,
} from '@/features/connection';
import { NewSessionView, SessionView } from '@/features/session';
import {
  BrowserTab,
  destroyPtyEntriesByPrefix,
  ForkThreadTab,
  MarkdownRichPreview,
  NewTabLauncher,
  PromptContextTab,
  resolveAttachedBackendTerminalId,
  TerminalTab,
  usePtyStore,
} from '@/features/workspace-panel';
import { useI18n } from '@/hooks/use-i18n';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import type { Bot, Session, Worktree } from '@/lib/api';
import { buildLocalFileUrl, type BrowserHandoffEvent } from '@/lib/desktop';
import { navigate } from '@/lib/navigation';
import { useRunEndedTreeInvalidation } from '@/lib/workbench/run-ended-tree-sync';
import { useActiveTabDrag } from '@/lib/workbench/tab-drag-sensor';
import {
  getWorkbenchActions,
  SPLIT_RATIO_MAX,
  SPLIT_RATIO_MIN,
  type BotSpaceLayout,
  type SpaceKey,
  type SpacePaneKey,
  type SpaceTab,
} from '@/store/workbench';
import { cn } from '@/utils/cn';

const MIN_SPLIT_PANE_PX = 300;
const HTML_EXT_RE = /\.(html|htm)$/i;
const MARKDOWN_EXT_RE = /\.(md|mdx)$/i;

export interface BotSpaceWorkspaceProps {
  spaceKey: SpaceKey;
  spaceKind: 'bot';
  botId: string | null;
  layout: BotSpaceLayout;
  /** Retained for backward compatibility with Root.tsx; pointer drag uses `tab-drag-sensor`. */
  draggingTab?: SpaceTabDragPayload | null;
  onClearDraggingTab?: () => void;
  onFocusPane: (pane: SpacePaneKey) => void;
  onMoveTabAcrossPanes: (
    fromPane: SpacePaneKey,
    tabId: string,
    toPane: SpacePaneKey,
  ) => void;
  onCreateTab: (action: NewSpaceTabAction, targetPane: SpacePaneKey) => void;
  onSetSplitRatio: (ratio: number) => void;
  onResetSplitRatio: () => void;
}

interface SpacePaneContentProps {
  spaceKey: SpaceKey;
  pane: SpacePaneKey;
  tab: SpaceTab | null;
  botId: string | null;
  homeSessionId: string | null;
  contextSessionId: string | null;
  /** 分屏配对聊天标签对应的 Composer 草稿键（支持 `draft:${tab.id}`，防止浏览器批注泄漏到 Home）。 */
  browserDraftKey: string;
  codeWorktreeId: string | null;
  codeWorktreePath: string | null;
  terminalWorktreeId: string | null;
  cachedSessions: readonly Pick<Session, 'id' | 'worktree_id' | 'project_id'>[];
  botsForWorktreeFallback: readonly Pick<Bot, 'id' | 'project_ids'>[];
  bootstrapWorktrees: readonly Pick<
    Worktree,
    'id' | 'path' | 'project_id' | 'is_primary'
  >[];
  onBindWorktree: () => void;
  onCreateTab: (action: NewSpaceTabAction, targetPane: SpacePaneKey) => void;
}

function baseNameOfPath(filePath: string): string {
  const parts = filePath.split('/').filter(Boolean);
  return parts.at(-1) ?? filePath;
}

function SpacePaneContent({
  spaceKey,
  pane,
  tab,
  botId,
  homeSessionId,
  contextSessionId,
  browserDraftKey,
  codeWorktreeId,
  codeWorktreePath,
  terminalWorktreeId,
  cachedSessions,
  botsForWorktreeFallback,
  bootstrapWorktrees,
  onBindWorktree,
  onCreateTab,
}: SpacePaneContentProps) {
  const { pick } = useI18n();
  const shell = useShell();
  const wbActions = getWorkbenchActions();
  const btabQueryId =
    tab?.kind === 'browser' ? (tab.browserTabId ?? tab.id) : '';
  const { data: liveBrowserHandoff } = useQuery<BrowserHandoffEvent | null>({
    queryKey: ['browser-handoff-by-tab', btabQueryId],
    queryFn: () => null,
    enabled: false,
    initialData: null,
  });

  if (!tab) {
    return (
      <div className="flex h-full items-center justify-center p-6 text-xs text-muted-foreground">
        {pick({ zh: '请选择或新建标签页', en: 'Select or open a tab' })}
      </div>
    );
  }

  // 工具标签携带的显式 worktreeId（经有效工作树列表校验）优先于共享回退值，防止跨标签切换或关闭源子会话后丢失目录上下文；
  // 若标签未携带 worktreeId（例如历史持久化标签或旧入口打开的 file 标签），先按 tab.sessionId 反查其绑定工作区，再兜底当前工作区 codeWorktreeId。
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
  const tabTerminalWorktreeId =
    tabWorktreeValid && tab.worktreeId ? tab.worktreeId : terminalWorktreeId;
  // 草稿子会话标签（tab.kind === 'draft'）以及与草稿子会话配对的工具分屏标签（browserDraftKey 以 draft: 开头）
  // 严格保持 tabContextSessionId 为 null，绝不回退至 Home 会话导致分屏代码批注或工具动作污染 Home。
  const isCompanionDraftTool =
    (tab.kind === 'file' || tab.kind === 'browser') &&
    browserDraftKey.startsWith('draft:');
  const tabContextSessionId =
    tab.kind === 'draft' || isCompanionDraftTool
      ? null
      : (tab.sessionId ?? contextSessionId);

  switch (tab.kind) {
    case 'home': {
      const targetBotId = tab.botId ?? botId;
      if (homeSessionId) {
        return <SessionView key={homeSessionId} sessionId={homeSessionId} />;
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
      return <SessionView key={sid} sessionId={sid} />;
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
            if (pane === 'primary') {
              navigate(session.id, true);
            }
          }}
        />
      );
    }
    case 'launcher': {
      return (
        <NewTabLauncher
          key={tab.id}
          botId={tab.botId ?? botId}
          launcherTabId={tab.id}
          targetPane={pane}
          contextSessionId={contextSessionId}
          worktreeId={codeWorktreeId}
          worktreePath={codeWorktreePath}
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
          onCloseViewOnly={() => {
            destroyPtyEntriesByPrefix(tid, undefined, {
              preserveBackend: true,
            });
            usePtyStore.getState().closeSession(tid);
            wbActions.closeSpaceTab(spaceKey, pane, tab.id);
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
            wbActions.closeSpaceTab(spaceKey, pane, tab.id);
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
              pane,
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
      const effectiveRoot = tab.allowedLocalRoot ?? tabCodeWorktreePath;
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
          draftKeyOverride={browserDraftKey}
          url={effectiveUrl}
          allowedLocalRoot={effectiveRoot}
          handoff={liveBrowserHandoff ?? null}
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
            onCreateTab('terminal', pane);
          }}
        />
      );
    }
    case 'file': {
      const filePath = tab.filePath ?? 'README.md';
      const isMarkdown = MARKDOWN_EXT_RE.test(filePath);
      const handleCodeTreeSelect = (
        nextPath: string,
        opts?: { line?: number; openInNewTab?: boolean },
      ) => {
        if (!opts?.line && HTML_EXT_RE.test(nextPath) && botId) {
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
            pane,
          );
          return;
        }
        if (opts?.openInNewTab && botId) {
          wbActions.openToolTab(
            botId,
            {
              kind: 'file',
              title: baseNameOfPath(nextPath),
              filePath: nextPath,
              sessionId: tabContextSessionId ?? undefined,
              worktreeId: tabCodeWorktreeId ?? undefined,
              viewMode: opts.line
                ? 'source'
                : MARKDOWN_EXT_RE.test(nextPath)
                  ? 'preview'
                  : 'source',
              revealLine: opts.line,
            },
            pane,
          );
        } else {
          // 默认原地更新当前代码 SpaceTab，保持标签栏干净不堆叠
          wbActions.updateSpaceTab(spaceKey, tab.id, {
            filePath: nextPath,
            title: baseNameOfPath(nextPath),
            viewMode: opts?.line
              ? 'source'
              : MARKDOWN_EXT_RE.test(nextPath)
                ? 'preview'
                : 'source',
            revealLine: opts?.line,
          });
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
          draftKeyOverride={browserDraftKey}
          worktreeId={tabCodeWorktreeId}
          defaultViewMode={tab.viewMode === 'diff' ? 'diff' : 'code'}
          onBindWorktree={onBindWorktree}
          onNavigateFile={handleCodeTreeSelect}
        />
      );
      if (isMarkdown) {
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
        title: tab.title,
      };
      return (
        <ForkThreadTab key={tab.id} tab={forkMeta} fallbackBotId={botId} />
      );
    }
    case 'context': {
      return (
        <PromptContextTab
          key={tab.id}
          botId={tab.botId ?? botId}
          sessionId={tab.sessionId ?? null}
        />
      );
    }
  }
}

/**
 * Bot Spaces v2 主工作区容器（1–2 Pane Split）：
 * - 左栏主分屏 + 可选右栏副分屏，中间 1px 分隔线附带 `setPointerCapture` 直写 DOM `flexBasis`（0ms 零延迟、松手一次性写 Store）；
 * - 拖拽标签或分隔条期间全局隐藏 Electron 原生 `WebContentsView` 并用 `data-[pane-dragging=true]:[&_iframe]:pointer-events-none` 屏蔽 iframe 事件；
 * - 单栏拖至右侧 35% 开启右分屏，双栏支持跨栏内容区互拖，均以中性半透明落点热区呈现。
 */
export function BotSpaceWorkspace({
  spaceKey,
  spaceKind: _spaceKind,
  botId,
  layout,
  onFocusPane,
  onCreateTab,
  onSetSplitRatio,
  onResetSplitRatio,
}: BotSpaceWorkspaceProps) {
  const { pick } = useI18n();
  const queryClient = useQueryClient();
  const containerRef = useRef<HTMLDivElement>(null);
  const primaryPaneRef = useRef<HTMLDivElement>(null);
  const secondaryPaneRef = useRef<HTMLDivElement>(null);
  const [draggingDivider, setDraggingDivider] = useState(false);
  const [resettingSplit, setResettingSplit] = useState(false);
  const resetTimerRef = useRef<number | null>(null);
  const [lastActiveSessionBySpace, setLastActiveSessionBySpace] = useState<
    Record<string, string>
  >({});

  useEffect(() => {
    return () => {
      if (resetTimerRef.current !== null) {
        window.clearTimeout(resetTimerRef.current);
      }
    };
  }, []);

  /** 双击分隔条复位 50/50 触发 220ms --ease-drawer 平滑过渡，结束后立即卸除过渡类以保 0ms 拖拽与原生视图贴合。 */
  const handleDoubleClickResetSplit = useCallback(() => {
    if (resetTimerRef.current !== null) {
      window.clearTimeout(resetTimerRef.current);
    }
    setResettingSplit(true);
    onResetSplitRatio();
    resetTimerRef.current = window.setTimeout(() => {
      setResettingSplit(false);
      resetTimerRef.current = null;
    }, 240);
  }, [onResetSplitRatio]);

  const activeTabDrag = useActiveTabDrag();
  const isAnyPaneDragging = draggingDivider || activeTabDrag !== null;

  // 拖拽标签或中间分隔条期间隐藏 Electron 原生 WebContentsView，避免原生视图吞掉指针事件
  useNativeBrowserOcclusion(isAnyPaneDragging);

  const { bots } = useBots({ include_paused: true });
  const { data: botDetail } = useBotDetail(botId);
  const bootstrapWorktrees = useBootstrapWorktrees();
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

  const primaryActiveTab =
    layout.primary.tabs.find((t) => t.id === layout.primary.activeTabId) ??
    layout.primary.tabs[0] ??
    null;
  const secondaryActiveTab = layout.secondary
    ? (layout.secondary.tabs.find(
        (t) => t.id === layout.secondary?.activeTabId,
      ) ??
      layout.secondary.tabs[0] ??
      null)
    : null;

  const activeFocusedSessionId =
    layout.focusedPane === 'secondary' && secondaryActiveTab
      ? secondaryActiveTab.kind === 'session'
        ? (secondaryActiveTab.sessionId ?? null)
        : null
      : primaryActiveTab?.kind === 'session'
        ? (primaryActiveTab.sessionId ?? null)
        : null;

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
    // 合并单个 session 查询缓存（覆盖列表旧快照，确保刚刚在 Composer 绑定 Worktree 的子会话立即可见）
    const candidateIds = new Set<string>();
    if (homeSessionId) candidateIds.add(homeSessionId);
    for (const tab of layout.primary.tabs) {
      if (tab.sessionId) candidateIds.add(tab.sessionId);
    }
    for (const tab of layout.secondary?.tabs ?? []) {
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
    botSessionsQuery.sessions,
    homeSessionId,
    homeSessionsQuery.sessions,
    layout.primary.tabs,
    layout.secondary?.tabs,
    queryClient,
  ]);

  const contextSessionId = useMemo(
    () =>
      resolveWorkspaceContextSessionId({
        layout,
        primaryActiveTab,
        secondaryActiveTab,
        lastActiveSessionId: lastActiveSessionBySpace[spaceKey] ?? null,
        homeSessionId,
        cachedSessions,
      }),
    [
      cachedSessions,
      homeSessionId,
      lastActiveSessionBySpace,
      layout,
      primaryActiveTab,
      secondaryActiveTab,
      spaceKey,
    ],
  );

  const allSpaceTabs = useMemo(
    () => [...layout.primary.tabs, ...(layout.secondary?.tabs ?? [])],
    [layout.primary.tabs, layout.secondary?.tabs],
  );

  const primaryBrowserDraftKey = useMemo(
    () =>
      resolveCompanionChatDraftKey({
        pane: 'primary',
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
  const secondaryBrowserDraftKey = useMemo(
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

  // 监听当前会话 run.ended 自动刷新绑定 Worktree 的目录树缓存（修复 UAT #5 陈旧树劫持）
  useRunEndedTreeInvalidation(contextSessionId, codeWorktreeId);

  const handleBindWorktree = useCallback(() => {
    const trigger = document.querySelector<HTMLElement>(
      '[data-testid="composer-worktree-trigger"], [data-testid="composer-add-project"], [data-testid="composer-worktree-picker"], [data-composer-worktree-trigger]',
    );
    if (trigger) {
      trigger.click();
      return;
    }
    window.dispatchEvent(new CustomEvent('ello:open-worktree-picker'));
  }, []);

  const handleDividerPointerDown = (
    event: ReactPointerEvent<HTMLDivElement>,
  ) => {
    if (event.button !== 0) return;
    event.preventDefault();
    const container = containerRef.current;
    if (!container) return;

    const handleEl = event.currentTarget;
    const pointerId = event.pointerId;
    if (typeof handleEl.setPointerCapture === 'function') {
      try {
        handleEl.setPointerCapture(pointerId);
      } catch {
        // Ignore capture errors in synthetic test environments
      }
    }

    if (resetTimerRef.current !== null) {
      window.clearTimeout(resetTimerRef.current);
      resetTimerRef.current = null;
    }
    setResettingSplit(false);
    setDraggingDivider(true);
    let latestRatio = layout.splitRatio;
    const primaryStripEl = document.querySelector<HTMLElement>(
      '[data-testid="space-tab-strip-primary"]',
    );

    const applyDirectFlexBasis = (ratio: number) => {
      const pct = `${String(ratio * 100)}%`;
      const restPct = `${String((1 - ratio) * 100)}%`;
      if (primaryPaneRef.current) {
        primaryPaneRef.current.style.flexBasis = pct;
      }
      if (secondaryPaneRef.current) {
        secondaryPaneRef.current.style.flexBasis = restPct;
      }
      if (primaryStripEl) {
        primaryStripEl.style.width = pct;
      }
    };

    const onMove = (moveEvent: PointerEvent) => {
      if (moveEvent.pointerId !== pointerId) return;
      const rect = container.getBoundingClientRect();
      if (rect.width <= 0) return;
      const minRatio = Math.max(
        SPLIT_RATIO_MIN,
        Math.min(0.45, MIN_SPLIT_PANE_PX / rect.width),
      );
      const maxRatio = Math.min(
        SPLIT_RATIO_MAX,
        Math.max(0.55, 1 - MIN_SPLIT_PANE_PX / rect.width),
      );
      const raw = (moveEvent.clientX - rect.left) / rect.width;
      const clamped = Math.max(minRatio, Math.min(maxRatio, raw));
      latestRatio = clamped;
      applyDirectFlexBasis(clamped);
    };

    const onEnd = (endEvent: PointerEvent) => {
      if (endEvent.pointerId !== pointerId) return;
      if (typeof handleEl.releasePointerCapture === 'function') {
        try {
          handleEl.releasePointerCapture(pointerId);
        } catch {
          // Ignore if already released
        }
      }
      setDraggingDivider(false);
      window.removeEventListener('pointermove', onMove);
      window.removeEventListener('pointerup', onEnd);
      window.removeEventListener('pointercancel', onEnd);
      onSetSplitRatio(latestRatio);
    };

    window.addEventListener('pointermove', onMove);
    window.addEventListener('pointerup', onEnd);
    window.addEventListener('pointercancel', onEnd);
  };

  const isSplit = layout.secondary !== null;
  const showSinglePaneSplitRightZone =
    !isSplit && activeTabDrag !== null && activeTabDrag.fromPane === 'primary';
  const splitRightActive = activeTabDrag?.dropTarget?.kind === 'split-right';
  const crossPaneBodyTarget =
    isSplit && activeTabDrag?.dropTarget?.kind === 'pane-body'
      ? activeTabDrag.dropTarget.pane
      : null;

  return (
    <div
      ref={containerRef}
      data-testid="bot-space-workspace"
      data-space-key={spaceKey}
      data-split={isSplit ? 'true' : 'false'}
      data-pane-dragging={isAnyPaneDragging ? 'true' : 'false'}
      className={cn(
        'relative flex h-full min-h-0 min-w-0 flex-1 overflow-hidden bg-background',
        'data-[pane-dragging=true]:[&_iframe]:pointer-events-none',
        draggingDivider && 'cursor-col-resize select-none',
      )}
    >
      {/* 主分屏（Primary Pane） */}
      <div
        ref={primaryPaneRef}
        data-testid="space-pane-primary"
        data-pane-focused={
          !isSplit || layout.focusedPane === 'primary' ? 'true' : 'false'
        }
        style={
          isSplit
            ? { flexBasis: `${String(layout.splitRatio * 100)}%` }
            : undefined
        }
        onMouseDown={() => {
          if (isSplit && layout.focusedPane !== 'primary') {
            onFocusPane('primary');
          }
        }}
        className={cn(
          'relative isolate z-0 flex h-full min-h-0 min-w-0 flex-col overflow-hidden',
          /* Owner 覆盖裁决 ①：Split 拖拽严格 0ms (transition-none)，仅双击复位 50/50 期间开启平滑过渡 */
          resettingSplit && !draggingDivider
            ? 'transition-[flex-basis] duration-[220ms] ease-[var(--ease-drawer)] motion-reduce:transition-none'
            : 'transition-none',
          isSplit ? 'shrink-0 grow-0' : 'flex-1',
        )}
      >
        <SpacePaneContent
          spaceKey={spaceKey}
          pane="primary"
          tab={primaryActiveTab}
          botId={botId}
          homeSessionId={homeSessionId}
          contextSessionId={contextSessionId}
          browserDraftKey={primaryBrowserDraftKey}
          codeWorktreeId={codeWorktreeId}
          codeWorktreePath={codeWorktreePath}
          terminalWorktreeId={terminalWorktreeId}
          cachedSessions={cachedSessions}
          botsForWorktreeFallback={botsForWorktreeFallback}
          bootstrapWorktrees={bootstrapWorktrees}
          onBindWorktree={handleBindWorktree}
          onCreateTab={onCreateTab}
        />

        {crossPaneBodyTarget === 'primary' ? (
          <div
            data-testid="space-pane-dropzone-primary"
            className="pointer-events-none absolute inset-2 z-40 flex items-center justify-center rounded-[10px] border border-ring/45 bg-accent/45 backdrop-blur-[2px]"
          >
            <span className="inline-flex items-center gap-1.5 rounded-full border border-border bg-popover/95 px-3 py-1.5 text-xs font-medium text-foreground shadow-sm">
              <Columns2
                aria-hidden
                className="size-3.5 text-muted-foreground"
              />
              <span>{pick({ zh: '移至左分屏', en: 'Move to left pane' })}</span>
            </span>
          </div>
        ) : null}
      </div>

      {/* 1px 分隔线 + 左右各 6px 隐形热区，双击恢复 50%/50% */}
      {isSplit ? (
        <div
          role="separator"
          aria-orientation="vertical"
          aria-label={pick({ zh: '调整分屏宽度', en: 'Resize split panes' })}
          data-testid="space-split-divider"
          onPointerDown={handleDividerPointerDown}
          onDoubleClick={handleDoubleClickResetSplit}
          className="group relative z-30 w-px shrink-0 cursor-col-resize bg-border"
        >
          <div
            aria-hidden
            className={cn(
              'absolute inset-y-0 -right-1.5 -left-1.5 transition-colors',
              draggingDivider ? 'bg-ring/25' : 'group-hover:bg-foreground/10',
            )}
          />
        </div>
      ) : null}

      {/* 副分屏（Secondary Pane） */}
      {isSplit ? (
        <div
          ref={secondaryPaneRef}
          data-testid="space-pane-secondary"
          data-pane-focused={
            layout.focusedPane === 'secondary' ? 'true' : 'false'
          }
          style={{ flexBasis: `${String((1 - layout.splitRatio) * 100)}%` }}
          onMouseDown={() => {
            if (layout.focusedPane !== 'secondary') {
              onFocusPane('secondary');
            }
          }}
          className={cn(
            'relative isolate z-0 flex h-full min-h-0 min-w-0 flex-1 flex-col overflow-hidden',
            resettingSplit && !draggingDivider
              ? 'transition-[flex-basis] duration-[220ms] ease-[var(--ease-drawer)] motion-reduce:transition-none'
              : 'transition-none',
          )}
        >
          <SpacePaneContent
            spaceKey={spaceKey}
            pane="secondary"
            tab={secondaryActiveTab}
            botId={botId}
            homeSessionId={homeSessionId}
            contextSessionId={contextSessionId}
            browserDraftKey={secondaryBrowserDraftKey}
            codeWorktreeId={codeWorktreeId}
            codeWorktreePath={codeWorktreePath}
            terminalWorktreeId={terminalWorktreeId}
            cachedSessions={cachedSessions}
            botsForWorktreeFallback={botsForWorktreeFallback}
            bootstrapWorktrees={bootstrapWorktrees}
            onBindWorktree={handleBindWorktree}
            onCreateTab={onCreateTab}
          />

          {crossPaneBodyTarget === 'secondary' ? (
            <div
              data-testid="space-pane-dropzone-secondary"
              className="pointer-events-none absolute inset-2 z-40 flex items-center justify-center rounded-[10px] border border-ring/45 bg-accent/45 backdrop-blur-[2px]"
            >
              <span className="inline-flex items-center gap-1.5 rounded-full border border-border bg-popover/95 px-3 py-1.5 text-xs font-medium text-foreground shadow-sm">
                <Columns2
                  aria-hidden
                  className="size-3.5 text-muted-foreground"
                />
                <span>
                  {pick({ zh: '移至右分屏', en: 'Move to right pane' })}
                </span>
              </span>
            </div>
          ) : null}
        </div>
      ) : null}

      {/* 单栏模式拖拽右缘 35% 半透明中性落点热区 */}
      {showSinglePaneSplitRightZone ? (
        <div
          data-testid="space-right-split-dropzone"
          data-drop-active={splitRightActive ? 'true' : 'false'}
          className={cn(
            'pointer-events-none absolute inset-y-2 right-2 z-40 flex w-[calc(48%-8px)] items-center justify-center rounded-[10px] border backdrop-blur-[2px] transition-opacity duration-[120ms]',
            splitRightActive
              ? 'border-ring/45 bg-accent/45 opacity-100'
              : 'border-border/60 bg-accent/20 opacity-60',
          )}
        >
          <span className="inline-flex items-center gap-1.5 rounded-full border border-border bg-popover/95 px-3 py-1.5 text-xs font-medium text-foreground shadow-sm">
            <Columns2 aria-hidden className="size-3.5 text-muted-foreground" />
            <span>
              {pick({ zh: '松手开启右分屏', en: 'Drop to split right' })}
            </span>
          </span>
        </div>
      ) : null}
    </div>
  );
}
