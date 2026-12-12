import { Columns2 } from 'lucide-react';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type DragEvent,
  type PointerEvent as ReactPointerEvent,
} from 'react';

import {
  resolveCodeWorktreeId,
  resolveCompanionChatDraftKey,
} from './space-route-helpers';

import type {
  NewSpaceTabAction,
  SpaceTabDragPayload,
} from '@/components/layouts';
import { CodeBrowserPanel } from '@/features/code-review';
import {
  useBootstrapWorktrees,
  useBotDetail,
  useBots,
  useSession,
  useSessions,
} from '@/features/connection';
import { NewSessionView, SessionView } from '@/features/session';
import { BotGroupRoomView } from '@/features/sessions';
import {
  BrowserTab,
  ForkThreadTab,
  HtmlPreviewTab,
  MarkdownRichPreview,
  TerminalTab,
} from '@/features/workspace-panel';
import { useI18n } from '@/hooks/use-i18n';
import { navigate } from '@/lib/navigation';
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
const TAB_DRAG_MIME = 'application/x-ello-space-tab';

export interface BotSpaceWorkspaceProps {
  spaceKey: SpaceKey;
  spaceKind: 'bot' | 'group';
  botId: string | null;
  groupId: string | null;
  layout: BotSpaceLayout;
  draggingTab: SpaceTabDragPayload | null;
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
  groupId: string | null;
  homeSessionId: string | null;
  contextSessionId: string | null;
  /** 分屏配对聊天标签对应的 Composer 草稿键（支持 `draft:${tab.id}`，防止浏览器批注泄漏到 Home）。 */
  browserDraftKey: string;
  codeWorktreeId: string | null;
  codeWorktreePath: string | null;
  terminalWorktreeId: string | null;
  onBindWorktree: () => void;
  onCreateTab: (action: NewSpaceTabAction, targetPane: SpacePaneKey) => void;
}

function SpacePaneContent({
  spaceKey,
  pane,
  tab,
  botId,
  groupId,
  homeSessionId,
  contextSessionId,
  browserDraftKey,
  codeWorktreeId,
  codeWorktreePath,
  terminalWorktreeId,
  onBindWorktree,
  onCreateTab,
}: SpacePaneContentProps) {
  const { pick } = useI18n();
  const wbActions = getWorkbenchActions();

  if (!tab) {
    return (
      <div className="flex h-full items-center justify-center p-6 text-xs text-muted-foreground">
        {pick({ zh: '请选择或新建标签页', en: 'Select or open a tab' })}
      </div>
    );
  }

  switch (tab.kind) {
    case 'group': {
      const gid = tab.groupId ?? groupId;
      if (!gid) return null;
      return <BotGroupRoomView key={gid} groupId={gid} />;
    }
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
    case 'terminal': {
      const tid = tab.terminalId ?? tab.id;
      return (
        <TerminalTab
          key={tid}
          tabId={tid}
          tabTitle={tab.title}
          sessionId={contextSessionId}
          worktreeId={terminalWorktreeId}
          keepAlive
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
                reuseOrigin: true,
              },
              'secondary',
            );
          }}
          onOpenFile={(filePath, line) => {
            if (!botId) return;
            wbActions.openToolTab(
              botId,
              {
                kind: 'file',
                title: filePath.split('/').pop() || filePath,
                filePath,
              },
              pane,
            );
            if (typeof line === 'number' && line > 0) {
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
      return (
        <BrowserTab
          key={btabId}
          browserTabId={btabId}
          sessionId={contextSessionId}
          draftKeyOverride={browserDraftKey}
          url={tab.url ?? ''}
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
      const isMarkdown = /\.(md|mdx)$/i.test(filePath);
      const codePanel = (
        <CodeBrowserPanel
          key={tab.id}
          file={filePath}
          sessionId={contextSessionId}
          worktreeId={codeWorktreeId}
          onBindWorktree={onBindWorktree}
        />
      );
      if (isMarkdown && tab.viewMode !== undefined) {
        const mode = tab.viewMode;
        return (
          <MarkdownRichPreview
            key={tab.id}
            filePath={filePath}
            worktreeId={codeWorktreeId}
            viewMode={mode}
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
    case 'preview': {
      return (
        <HtmlPreviewTab
          key={tab.id}
          title={tab.title}
          filePath={tab.filePath}
          worktreeId={codeWorktreeId}
          worktreePath={codeWorktreePath}
          htmlOverride={tab.previewHtml}
          onOpenSource={
            botId
              ? (targetPath) => {
                  wbActions.openToolTab(
                    botId,
                    {
                      kind: 'file',
                      title: targetPath.split('/').pop() || targetPath,
                      filePath: targetPath,
                      viewMode: 'source',
                    },
                    pane,
                  );
                }
              : undefined
          }
        />
      );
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
  }
}

/**
 * Bot Spaces v2 主工作区容器（1–2 Pane Split）：
 * - 左栏主分屏 + 可选右栏副分屏，中间 1px 分隔线附带左右各 6px 隐形拖拽热区（每栏最小 300px，双击恢复 50%/50%）；
 * - 单栏拖拽非 Home 标签至主区右缘 25% 落点框即可自动分屏；
 * - 统一调度 Home / 子会话 / 草稿原位晋升 / 常驻 Terminal / 6-LRU 保活 Browser / 文件代码浏览器。
 */
export function BotSpaceWorkspace({
  spaceKey,
  spaceKind,
  botId,
  groupId,
  layout,
  draggingTab,
  onClearDraggingTab,
  onFocusPane,
  onMoveTabAcrossPanes,
  onCreateTab,
  onSetSplitRatio,
  onResetSplitRatio,
}: BotSpaceWorkspaceProps) {
  const { pick } = useI18n();
  const containerRef = useRef<HTMLDivElement>(null);
  const [draggingDivider, setDraggingDivider] = useState(false);
  const [rightDropHover, setRightDropHover] = useState(false);

  const { bots } = useBots({ include_paused: true });
  const { data: botDetail } = useBotDetail(botId);
  const bootstrapWorktrees = useBootstrapWorktrees();
  const homeSessionsQuery = useSessions(
    botId
      ? { bot_id: botId, session_kind: 'home', include_home: true, limit: 5 }
      : { limit: 1 },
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

  const contextSessionId = useMemo(() => {
    const focused =
      layout.focusedPane === 'secondary' && secondaryActiveTab
        ? secondaryActiveTab
        : primaryActiveTab;
    if (focused?.kind === 'session' && focused.sessionId) {
      return focused.sessionId;
    }
    if (primaryActiveTab?.kind === 'session' && primaryActiveTab.sessionId) {
      return primaryActiveTab.sessionId;
    }
    return homeSessionId;
  }, [homeSessionId, layout.focusedPane, primaryActiveTab, secondaryActiveTab]);

  const primaryBrowserDraftKey = useMemo(
    () =>
      resolveCompanionChatDraftKey({
        pane: 'primary',
        primaryActiveTab,
        secondaryActiveTab,
        botId,
        homeSessionId,
        contextSessionId,
      }),
    [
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
        botId,
        homeSessionId,
        contextSessionId,
      }),
    [
      botId,
      contextSessionId,
      homeSessionId,
      primaryActiveTab,
      secondaryActiveTab,
    ],
  );

  const { data: contextSession } = useSession(contextSessionId);

  const codeWorktreeId = useMemo(
    () =>
      resolveCodeWorktreeId({
        contextSession,
        botId,
        bots,
        bootstrapWorktrees,
      }),
    [bootstrapWorktrees, botId, bots, contextSession],
  );
  const codeWorktreePath = useMemo(() => {
    if (!codeWorktreeId) return null;
    return (
      bootstrapWorktrees.find((w) => w.id === codeWorktreeId)?.path ?? null
    );
  }, [bootstrapWorktrees, codeWorktreeId]);
  const terminalWorktreeId =
    codeWorktreeId ?? bootstrapWorktrees[0]?.id ?? null;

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

    setDraggingDivider(true);
    const onMove = (moveEvent: PointerEvent) => {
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
      onSetSplitRatio(clamped);
    };
    const onUp = () => {
      setDraggingDivider(false);
      window.removeEventListener('pointermove', onMove);
      window.removeEventListener('pointerup', onUp);
      window.removeEventListener('pointercancel', onUp);
    };

    window.addEventListener('pointermove', onMove);
    window.addEventListener('pointerup', onUp);
    window.addEventListener('pointercancel', onUp);
  };

  useEffect(() => {
    if (!draggingTab) {
      setRightDropHover(false);
    }
  }, [draggingTab]);

  const isSplit = spaceKind === 'bot' && layout.secondary !== null;
  const showRightSplitDropZone =
    spaceKind === 'bot' && !isSplit && draggingTab !== null;

  const handleRightEdgeDrop = (event: DragEvent<HTMLDivElement>) => {
    event.preventDefault();
    setRightDropHover(false);
    onClearDraggingTab?.();
    const raw = event.dataTransfer.getData(TAB_DRAG_MIME);
    if (!raw) return;
    try {
      const parsed = JSON.parse(raw) as Partial<SpaceTabDragPayload>;
      if (typeof parsed.tabId === 'string' && parsed.fromPane === 'primary') {
        onMoveTabAcrossPanes('primary', parsed.tabId, 'secondary');
      }
    } catch {
      // Ignore invalid payloads
    }
  };

  return (
    <div
      ref={containerRef}
      data-testid="bot-space-workspace"
      data-space-key={spaceKey}
      data-split={isSplit ? 'true' : 'false'}
      className={cn(
        'relative flex h-full min-h-0 min-w-0 flex-1 overflow-hidden bg-background',
        draggingDivider && 'cursor-col-resize select-none',
      )}
    >
      {/* 主分屏（Primary Pane） */}
      <div
        data-testid="space-pane-primary"
        data-pane-focused={
          !isSplit || layout.focusedPane === 'primary' ? 'true' : 'false'
        }
        style={
          isSplit ? { width: `${String(layout.splitRatio * 100)}%` } : undefined
        }
        onMouseDown={() => {
          if (isSplit && layout.focusedPane !== 'primary') {
            onFocusPane('primary');
          }
        }}
        className={cn(
          'flex h-full min-h-0 min-w-0 flex-col overflow-hidden',
          isSplit ? 'shrink-0' : 'flex-1',
        )}
      >
        <SpacePaneContent
          spaceKey={spaceKey}
          pane="primary"
          tab={primaryActiveTab}
          botId={botId}
          groupId={groupId}
          homeSessionId={homeSessionId}
          contextSessionId={contextSessionId}
          browserDraftKey={primaryBrowserDraftKey}
          codeWorktreeId={codeWorktreeId}
          codeWorktreePath={codeWorktreePath}
          terminalWorktreeId={terminalWorktreeId}
          onBindWorktree={handleBindWorktree}
          onCreateTab={onCreateTab}
        />
      </div>

      {/* 1px 分隔线 + 左右各 6px 隐形热区，双击恢复 50%/50% */}
      {isSplit ? (
        <div
          role="separator"
          aria-orientation="vertical"
          aria-label={pick({ zh: '调整分屏宽度', en: 'Resize split panes' })}
          data-testid="space-split-divider"
          onPointerDown={handleDividerPointerDown}
          onDoubleClick={() => {
            onResetSplitRatio();
          }}
          className="group relative z-20 w-px shrink-0 cursor-col-resize bg-border"
        >
          <div
            aria-hidden
            className={cn(
              'absolute inset-y-0 -right-1.5 -left-1.5 transition-colors',
              draggingDivider
                ? 'bg-primary/20'
                : 'group-hover:bg-foreground/10',
            )}
          />
        </div>
      ) : null}

      {/* 副分屏（Secondary Pane） */}
      {isSplit ? (
        <div
          data-testid="space-pane-secondary"
          data-pane-focused={
            layout.focusedPane === 'secondary' ? 'true' : 'false'
          }
          onMouseDown={() => {
            if (layout.focusedPane !== 'secondary') {
              onFocusPane('secondary');
            }
          }}
          className="flex h-full min-h-0 min-w-0 flex-1 flex-col overflow-hidden"
        >
          <SpacePaneContent
            spaceKey={spaceKey}
            pane="secondary"
            tab={secondaryActiveTab}
            botId={botId}
            groupId={groupId}
            homeSessionId={homeSessionId}
            contextSessionId={contextSessionId}
            browserDraftKey={secondaryBrowserDraftKey}
            codeWorktreeId={codeWorktreeId}
            codeWorktreePath={codeWorktreePath}
            terminalWorktreeId={terminalWorktreeId}
            onBindWorktree={handleBindWorktree}
            onCreateTab={onCreateTab}
          />
        </div>
      ) : null}

      {/* 单栏模式拖拽右缘 25% 自动分屏落点框 */}
      {showRightSplitDropZone ? (
        <div
          data-testid="space-right-split-dropzone"
          onDragOver={(event) => {
            if (event.dataTransfer.types.includes(TAB_DRAG_MIME)) {
              event.preventDefault();
              event.dataTransfer.dropEffect = 'move';
              setRightDropHover(true);
            }
          }}
          onDragLeave={() => {
            setRightDropHover(false);
          }}
          onDrop={handleRightEdgeDrop}
          className={cn(
            'absolute inset-y-2 right-2 z-30 flex w-1/4 min-w-[160px] flex-col items-center justify-center gap-2 rounded-xl border-2 border-dashed transition-colors',
            rightDropHover
              ? 'border-primary bg-primary/10 text-foreground'
              : 'border-border bg-background/80 text-muted-foreground',
          )}
        >
          <Columns2 aria-hidden className="size-5 opacity-80" />
          <span className="px-3 text-center text-xs font-medium">
            {pick({ zh: '拖放至此开启右侧分屏', en: 'Drop to split right' })}
          </span>
        </div>
      ) : null}
    </div>
  );
}
