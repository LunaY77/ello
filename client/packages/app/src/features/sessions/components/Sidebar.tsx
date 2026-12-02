import { useInfiniteQuery } from '@tanstack/react-query';
import {
  Bot,
  ChevronRight,
  Folder,
  FolderGit2,
  FolderOpen,
  FolderPlus,
  GitBranchPlus,
  Globe,
  PanelLeftClose,
  Plus,
  Search,
  SlidersHorizontal,
  SquarePen,
} from 'lucide-react';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { toast } from 'sonner';

import {
  findBot,
  findProject,
  getBotConversations,
  getProjectConversations,
  resolveSessionMeta,
  sessionDisplayTitle,
} from '../model/workbench-sessions';
import {
  getBotExtra,
  getNestedReposForProject,
  getVisibleWorktreesForBot,
  getVisibleWorktreesForProject,
  useWorkbenchWorktreesStore,
  type WorktreeItem,
} from '../model/workbench-worktrees';

import { BotRow } from './BotRow';
import { CreateWorktreeDialog } from './CreateWorktreeDialog';
import { DeleteBotDialog } from './DeleteBotDialog';
import { HandToBotDialog } from './HandToBotDialog';
import { SessionRow } from './SessionRow';
import { SidebarDock } from './SidebarDock';
import { WorktreeDetailsDialog } from './WorktreeDetailsDialog';
import { WorktreeRow } from './WorktreeRow';

import { Button } from '@/components/ui/button';
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { Skeleton } from '@/components/ui/skeleton';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { paths } from '@/config/paths';
import { queryKeys, useShell, useWorkbench } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type {
  Page,
  Session,
  SessionWorkbenchMeta,
  WorkbenchBot,
  WorkbenchProject,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import { ariaShortcut, shortcutText } from '@/lib/keymap';
import { navigate, navigateBot, navigateTo, useRoute } from '@/lib/navigation';
import { isDesktop, isMac } from '@/lib/platform';
import { toPagedList } from '@/lib/query-list';
import { getPrefsState } from '@/store/prefs';
import { getUiState, useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';

const ROOT_QUERY = { parent: 'root' } as const;

type HandoffTarget =
  | { kind: 'worktree'; worktree: WorktreeItem }
  | { kind: 'session'; session: Session; currentBotId: string | null }
  | { kind: 'bot'; bot: WorkbenchBot };

export interface SidebarProps {
  /** 可选底部槽（例如连接状态）。 */
  footer?: ReactNode;
  /** 窄屏抽屉中：选择会话后关闭抽屉。 */
  onNavigate?: () => void;
  onCollapse?: () => void;
  /** 供 Storybook 覆盖加载态。 */
  loadingOverride?: boolean;
  /** 供 Storybook 覆盖错误态。 */
  errorOverride?: string | null;
}

/** 工作台左侧栏：Ello 极简呼吸两栏壳、中性待办卡、Bots × Projects 工作树去重树与全量弹窗闭环。 */
export function Sidebar({
  footer,
  onNavigate,
  onCollapse,
  loadingOverride = false,
  errorOverride = null,
}: SidebarProps) {
  const shell = useShell();
  const route = useRoute();
  const { t, pick } = useI18n();
  const workbench = useWorkbench();
  const split = useUiStore((state) => state.split);
  const sidebarFilter = useUiStore((state) => state.sidebarFilter);
  const toggleUnreadFilter = useUiStore((state) => state.toggleUnreadFilter);
  const toggleArchivedFilter = useUiStore(
    (state) => state.toggleArchivedFilter,
  );

  const nestedRepos = useWorkbenchWorktreesStore((s) => s.nestedRepos);
  const worktrees = useWorkbenchWorktreesStore((s) => s.worktrees);
  const botExtras = useWorkbenchWorktreesStore((s) => s.botExtras);
  const wtPrefs = useWorkbenchWorktreesStore((s) => s.prefs);
  const toggleHideBotWorkspaces = useWorkbenchWorktreesStore(
    (s) => s.toggleHideBotWorkspaces,
  );
  const toggleHidePausedBots = useWorkbenchWorktreesStore(
    (s) => s.toggleHidePausedBots,
  );
  const toggleHideSleepingWorktrees = useWorkbenchWorktreesStore(
    (s) => s.toggleHideSleepingWorktrees,
  );
  const createWorktrees = useWorkbenchWorktreesStore((s) => s.createWorktrees);
  const updateWorktreeDetails = useWorkbenchWorktreesStore(
    (s) => s.updateWorktreeDetails,
  );
  const toggleWorktreeSleep = useWorkbenchWorktreesStore(
    (s) => s.toggleWorktreeSleep,
  );
  const handWorktreeToBot = useWorkbenchWorktreesStore(
    (s) => s.handWorktreeToBot,
  );
  const recordHandoff = useWorkbenchWorktreesStore((s) => s.recordHandoff);
  const toggleBotPaused = useWorkbenchWorktreesStore((s) => s.toggleBotPaused);
  const toggleBotUnread = useWorkbenchWorktreesStore((s) => s.toggleBotUnread);
  const archiveBotLocal = useWorkbenchWorktreesStore((s) => s.archiveBot);
  const hardDeleteBotLocal = useWorkbenchWorktreesStore((s) => s.hardDeleteBot);

  const [expandedBots, setExpandedBots] = useState<Record<string, boolean>>({
    'dev-lead': true,
  });
  const [expandedProjects, setExpandedProjects] = useState<
    Record<string, boolean>
  >({});

  // Modal states
  const [handoffTarget, setHandoffTarget] = useState<HandoffTarget | null>(
    null,
  );
  const [deleteBotTarget, setDeleteBotTarget] = useState<WorkbenchBot | null>(
    null,
  );
  const [createWtProject, setCreateWtProject] =
    useState<WorkbenchProject | null>(null);
  const [editWtTarget, setEditWtTarget] = useState<WorktreeItem | null>(null);

  const sessionsQuery = useInfiniteQuery<
    Page<Session>,
    Error,
    { pages: Page<Session>[]; pageParams: (string | null)[] },
    ReturnType<typeof queryKeys.sessions>,
    string | null
  >({
    queryKey: queryKeys.sessions(ROOT_QUERY),
    initialPageParam: null,
    queryFn: ({ pageParam, signal }) => {
      if (!shell) throw new Error('未连接');
      return shell.api.listSessions(
        { ...ROOT_QUERY, cursor: pageParam, limit: 50 },
        signal,
      );
    },
    getNextPageParam: (lastPage, _allPages, lastParam) => {
      if (!lastPage.next_cursor || lastPage.next_cursor === lastParam) {
        return undefined;
      }
      return lastPage.next_cursor;
    },
    enabled: shell !== null,
  });

  const list = toPagedList(sessionsQuery);
  const sessions = list.items;
  const sentinel = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const node = sentinel.current;
    if (!node || !list.nextCursor || !shell) return;
    if (typeof IntersectionObserver === 'undefined') return;
    const observer = new IntersectionObserver(
      (records) => {
        if (
          records.some((record) => record.isIntersecting) &&
          sessionsQuery.hasNextPage &&
          !sessionsQuery.isFetchingNextPage
        ) {
          void sessionsQuery.fetchNextPage();
        }
      },
      { rootMargin: '0px 0px 200px 0px' },
    );
    observer.observe(node);
    return () => {
      observer.disconnect();
    };
  }, [shell, list.nextCursor, sessionsQuery]);

  const bots = useMemo(
    () => workbench.data?.bots ?? [],
    [workbench.data?.bots],
  );
  const visibleBots = useMemo(
    () =>
      bots.filter((bot) => {
        const extra = getBotExtra(botExtras, bot.id);
        if (extra.archived) return false;
        if (wtPrefs.hidePausedBots && (extra.paused || !bot.enabled)) {
          return false;
        }
        return true;
      }),
    [bots, botExtras, wtPrefs.hidePausedBots],
  );
  const projects = useMemo(
    () => workbench.data?.projects ?? [],
    [workbench.data?.projects],
  );
  const sessionMeta = workbench.data?.sessionMeta;
  const pendingInbox = useMemo(
    () =>
      (workbench.data?.inbox ?? []).filter((item) => item.state === 'pending'),
    [workbench.data?.inbox],
  );
  const fallbackBotId = bots[0]?.id ?? null;

  const activeSessionId = route?.kind === 'session' ? route.sessionId : null;
  const isSessionCurrent = useCallback(
    (sessionId: string) =>
      activeSessionId === sessionId || split?.sessionId === sessionId,
    [activeSessionId, split?.sessionId],
  );

  const handleRename = useCallback(
    async (id: string, title: string) => {
      if (!shell) return;
      await shell.renameSession(id, title);
    },
    [shell],
  );

  const handleUpdateMeta = useCallback(
    async (id: string, patch: Partial<SessionWorkbenchMeta>) => {
      if (!shell) return;
      await shell.api.updateSessionMeta(id, patch);
      await workbench.refresh();
    },
    [shell, workbench],
  );

  const handleDeleteSession = useCallback(
    async (id: string) => {
      if (!shell) return;
      await shell.api.deleteSession(id);
      if (getUiState().split?.sessionId === id) {
        getUiState().setSplit(null);
      }
      if (route?.sessionId === id) {
        navigate(null);
      }
      await workbench.refresh();
    },
    [route?.sessionId, shell, workbench],
  );

  const handleCreateChat = useCallback(
    async (botId: string, projectId: string | null) => {
      if (!shell) return;
      try {
        const created = await shell.api.createWorkbenchSession({
          botId,
          projectId,
        });
        setExpandedBots((prev) => ({ ...prev, [botId]: true }));
        if (projectId) {
          setExpandedProjects((prev) => ({ ...prev, [projectId]: true }));
        }
        await workbench.refresh();
        navigate(created.id);
        onNavigate?.();
      } catch (error: unknown) {
        toast.error(describeError(error).text);
      }
    },
    [onNavigate, shell, workbench],
  );

  const handleOpenBotSettings = useCallback(
    (botId: string) => {
      navigateBot(botId);
      getPrefsState().setRightPanelOpen(true);
      getUiState().setActiveTab('info');
      onNavigate?.();
    },
    [onNavigate],
  );

  const handleToggleBotMute = useCallback(
    async (bot: WorkbenchBot) => {
      if (!shell) return;
      try {
        await shell.api.updateBot(bot.id, { mute: !bot.mute });
        await workbench.refresh();
        toast(t(!bot.mute ? 'session.mutedOn' : 'session.mutedOff'));
      } catch (error: unknown) {
        toast.error(describeError(error).text);
      }
    },
    [shell, t, workbench],
  );

  const handleHandOver = useCallback(
    async (targetBotId: string, instruction: string) => {
      if (!handoffTarget) return;
      if (handoffTarget.kind === 'worktree') {
        const wt = handoffTarget.worktree;
        handWorktreeToBot(wt.id, targetBotId, instruction);
        if (wt.linkedSessionId && shell) {
          await shell.api.updateSessionMeta(wt.linkedSessionId, {
            botId: targetBotId,
          });
          if (instruction) {
            await shell.send(wt.linkedSessionId, instruction);
          }
          await workbench.refresh();
        }
      } else if (handoffTarget.kind === 'session') {
        const s = handoffTarget.session;
        if (shell) {
          await shell.api.updateSessionMeta(s.id, { botId: targetBotId });
          if (instruction) {
            await shell.send(s.id, instruction);
          }
          await workbench.refresh();
        }
        recordHandoff(
          sessionDisplayTitle(s, t('nav.newChat')),
          targetBotId,
          instruction,
        );
      } else {
        const botWorktrees = worktrees.filter(
          (wt) => wt.ownerBotId === handoffTarget.bot.id,
        );
        for (const wt of botWorktrees) {
          handWorktreeToBot(wt.id, targetBotId, instruction);
        }
        recordHandoff(`@${handoffTarget.bot.id}`, targetBotId, instruction);
      }
      setExpandedBots((prev) => ({ ...prev, [targetBotId]: true }));
      toast.success(t('bot.handToBotDone', { id: targetBotId }));
    },
    [
      handWorktreeToBot,
      handoffTarget,
      recordHandoff,
      shell,
      t,
      workbench,
      worktrees,
    ],
  );

  const handleArchiveBot = useCallback(
    async (botId: string) => {
      if (shell) {
        await shell.api.updateBot(botId, { enabled: false });
        await workbench.refresh();
      }
      archiveBotLocal(botId);
      toast.success(t('bot.archivedToast', { id: botId }));
    },
    [archiveBotLocal, shell, t, workbench],
  );

  const handleHardDeleteBot = useCallback(
    async (botId: string, reassignToBotId: string) => {
      if (shell) {
        // Reassign owned sessions before removing the Bot.
        const metaEntries = Object.values(workbench.data?.sessionMeta ?? {});
        for (const meta of metaEntries) {
          if (meta.botId === botId && !meta.isHome) {
            await shell.api.updateSessionMeta(meta.sessionId, {
              botId: reassignToBotId,
            });
          }
        }
        await shell.api.deleteBot(botId);
        await workbench.refresh();
      }
      hardDeleteBotLocal(botId, reassignToBotId);
      if (route?.kind === 'bot' && route.botId === botId) {
        navigateTo(paths.root.getHref());
      }
      toast.success(
        t('bot.hardDeletedToast', { id: botId, target: reassignToBotId }),
      );
    },
    [hardDeleteBotLocal, route, shell, t, workbench],
  );

  const filterActive =
    sidebarFilter.unreadOnly ||
    sidebarFilter.showArchived ||
    wtPrefs.hideSleepingWorktrees ||
    !wtPrefs.hideBotWorkspaces;
  const botFilterActive =
    wtPrefs.hidePausedBots || wtPrefs.hideSleepingWorktrees;
  const onHome = route?.kind === 'home';

  const handoffTargetName = handoffTarget
    ? handoffTarget.kind === 'worktree'
      ? handoffTarget.worktree.displayName || handoffTarget.worktree.name
      : handoffTarget.kind === 'session'
        ? sessionDisplayTitle(handoffTarget.session, t('nav.newChat'))
        : `@${handoffTarget.bot.id}`
    : '';
  const handoffCurrentBotId = handoffTarget
    ? handoffTarget.kind === 'worktree'
      ? handoffTarget.worktree.ownerBotId
      : handoffTarget.kind === 'session'
        ? handoffTarget.currentBotId
        : handoffTarget.bot.id
    : null;

  const showError =
    Boolean(errorOverride) ||
    (list.status === 'error' && sessions.length === 0);
  const showLoading =
    loadingOverride ||
    ((shell === null || workbench.isLoading) && !workbench.data);

  return (
    <nav
      aria-label={`${t('nav.bots')} & ${t('nav.projects')}`}
      className="flex h-full min-h-0 flex-col border-r border-sidebar-border bg-sidebar text-sidebar-foreground"
    >
      {/* Top chrome */}
      <div
        className={cn(
          'flex shrink-0 flex-col gap-2 px-2.5 pb-2',
          isDesktop() && isMac() ? 'app-drag-region pt-9' : 'pt-2.5',
        )}
      >
        <div className="app-drag-region flex h-8 items-center justify-between gap-1">
          <button
            type="button"
            onClick={() => {
              navigateTo(paths.root.getHref());
              onNavigate?.();
            }}
            className="flex items-center gap-2 rounded-md px-1 py-0.5 text-sm font-semibold tracking-tight text-sidebar-foreground hover:bg-sidebar-accent/70 focus-visible:outline-2 focus-visible:outline-ring"
          >
            <span
              aria-hidden
              className="inline-grid size-5 place-items-center rounded-[6px] bg-primary text-primary-foreground shadow-sm"
            >
              <Bot className="size-3.5" />
            </span>
            <span>Ello</span>
          </button>

          <div className="flex items-center gap-0.5">
            <Tooltip>
              <TooltipTrigger asChild>
                <Button
                  variant="ghost"
                  size="icon-sm"
                  aria-label={t('nav.newChat')}
                  aria-keyshortcuts={ariaShortcut('app.new-session')}
                  onClick={() => {
                    navigateTo(paths.root.getHref());
                    onNavigate?.();
                    window.dispatchEvent(
                      new CustomEvent('ello:focus-composer'),
                    );
                  }}
                >
                  <SquarePen />
                </Button>
              </TooltipTrigger>
              <TooltipContent>
                {t('nav.newChat')} {shortcutText('app.new-session')}
              </TooltipContent>
            </Tooltip>

            {onCollapse && (
              <Tooltip>
                <TooltipTrigger asChild>
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    aria-label={t('nav.collapseSidebar')}
                    aria-keyshortcuts={ariaShortcut('app.sidebar')}
                    onClick={onCollapse}
                  >
                    <PanelLeftClose />
                  </Button>
                </TooltipTrigger>
                <TooltipContent>
                  {t('nav.collapseSidebar')} {shortcutText('app.sidebar')}
                </TooltipContent>
              </Tooltip>
            )}
          </div>
        </div>

        {/* Search trigger (zero shortcut text on button face) */}
        <Tooltip>
          <TooltipTrigger asChild>
            <button
              type="button"
              aria-label={t('nav.search')}
              aria-keyshortcuts={ariaShortcut('app.palette')}
              onClick={() => {
                getUiState().openDialog('palette');
              }}
              className="flex h-8 w-full items-center gap-2 rounded-md border border-sidebar-border bg-background/80 px-2.5 text-sm text-muted-foreground transition-colors hover:bg-card hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
            >
              <Search aria-hidden className="size-3.5 shrink-0" />
              <span className="truncate">{t('nav.search')}</span>
            </button>
          </TooltipTrigger>
          <TooltipContent>
            {t('nav.search')} {shortcutText('app.palette')}
          </TooltipContent>
        </Tooltip>

        {/* Neutral Inbox card */}
        <button
          type="button"
          aria-current={onHome ? 'page' : undefined}
          onClick={() => {
            navigateTo(paths.root.getHref());
            onNavigate?.();
          }}
          className={cn(
            'flex w-full flex-col gap-1.5 rounded-lg border border-border bg-card px-2.5 py-2 text-left transition-colors hover:border-foreground/20 focus-visible:outline-2 focus-visible:outline-ring',
            onHome && 'border-primary/40 ring-1 ring-primary/20',
          )}
        >
          <span className="flex items-center gap-1.5 text-xs font-semibold text-card-foreground">
            <span
              aria-hidden
              className={cn(
                'size-1.5 rounded-full',
                pendingInbox.length > 0 ? 'bg-primary' : 'bg-success',
              )}
            />
            <span className="flex-1">{t('nav.inbox')}</span>
            {pendingInbox.length > 0 && (
              <span className="rounded-full bg-secondary px-1.5 py-0.5 font-mono text-2xs leading-none font-medium text-foreground tabular-nums">
                {pendingInbox.length}
              </span>
            )}
          </span>
          {pendingInbox.length > 0 ? (
            <span className="flex flex-col gap-1">
              {pendingInbox.slice(0, 2).map((item) => (
                <span
                  key={item.id}
                  className="flex items-baseline gap-1.5 text-2xs text-muted-foreground"
                >
                  <span className="shrink-0 font-mono font-medium text-foreground">
                    @{item.botId}
                  </span>
                  <span className="min-w-0 flex-1 truncate">
                    {pick(item.title)}
                  </span>
                </span>
              ))}
            </span>
          ) : (
            <span className="text-2xs text-muted-foreground">
              {t('nav.inboxClear')}
            </span>
          )}
        </button>
      </div>

      {/* Scrollable deduplicated Bots × Projects + Worktrees tree */}
      <div className="min-h-0 flex-1 overflow-y-auto px-1 pb-2">
        {showError ? (
          <div className="flex flex-col items-start gap-1.5 px-3 py-3 text-sm">
            <p role="alert" className="text-xs text-destructive">
              {errorOverride ?? list.error?.text ?? 'Error'}
            </p>
            <button
              type="button"
              onClick={() => {
                void sessionsQuery.refetch();
                void workbench.refetch();
              }}
              className="text-xs text-muted-foreground underline underline-offset-2 hover:text-foreground"
            >
              {t('home.retry')}
            </button>
          </div>
        ) : showLoading ? (
          <SidebarSkeleton />
        ) : (
          <>
            {/* Bots section */}
            <section aria-labelledby="sidebar-bots-heading" className="pt-1">
              <div className="flex items-center justify-between px-2.5 pt-1 pb-1">
                <h2
                  id="sidebar-bots-heading"
                  className="text-xs font-semibold text-muted-foreground"
                >
                  {t('nav.bots')}
                </h2>
                <div className="flex items-center gap-0.5">
                  <DropdownMenu>
                    <Tooltip>
                      <TooltipTrigger asChild>
                        <DropdownMenuTrigger asChild>
                          <Button
                            variant="ghost"
                            size="icon-xs"
                            aria-label={t('nav.botOptions')}
                            aria-pressed={botFilterActive}
                            className={cn(
                              botFilterActive &&
                                'bg-sidebar-accent text-primary',
                            )}
                          >
                            <SlidersHorizontal />
                          </Button>
                        </DropdownMenuTrigger>
                      </TooltipTrigger>
                      <TooltipContent>{t('nav.botOptions')}</TooltipContent>
                    </Tooltip>
                    <DropdownMenuContent align="end" className="w-48">
                      <DropdownMenuCheckboxItem
                        checked={wtPrefs.hidePausedBots}
                        onSelect={toggleHidePausedBots}
                      >
                        {t('nav.hidePausedBots')}
                      </DropdownMenuCheckboxItem>
                      <DropdownMenuCheckboxItem
                        checked={wtPrefs.hideSleepingWorktrees}
                        onSelect={toggleHideSleepingWorktrees}
                      >
                        {t('nav.hideSleepingWorkers')}
                      </DropdownMenuCheckboxItem>
                    </DropdownMenuContent>
                  </DropdownMenu>

                  <Tooltip>
                    <TooltipTrigger asChild>
                      <Button
                        variant="ghost"
                        size="icon-xs"
                        aria-label={t('nav.newBot')}
                        onClick={() => {
                          getUiState().openDialog('new-bot');
                        }}
                      >
                        <Plus />
                      </Button>
                    </TooltipTrigger>
                    <TooltipContent>{t('nav.newBot')}</TooltipContent>
                  </Tooltip>
                </div>
              </div>

              {visibleBots.length === 0 ? (
                <div className="flex flex-col items-start gap-1 px-3 py-2 text-xs text-muted-foreground">
                  <span>{t('panel.noResults')}</span>
                  <button
                    type="button"
                    onClick={() => {
                      if (wtPrefs.hidePausedBots) {
                        toggleHidePausedBots();
                      } else {
                        getUiState().openDialog('new-bot');
                      }
                    }}
                    className="text-link underline-offset-2 hover:underline"
                  >
                    {wtPrefs.hidePausedBots
                      ? t('nav.hidePausedBots')
                      : t('nav.newBot')}
                  </button>
                </div>
              ) : (
                <div className="flex flex-col gap-0.5">
                  {visibleBots.map((bot) => {
                    const extra = getBotExtra(botExtras, bot.id);
                    const botWorktrees = getVisibleWorktreesForBot(
                      bot.id,
                      worktrees,
                      wtPrefs,
                    );
                    const botSessions = getBotConversations(
                      bot.id,
                      sessions,
                      sessionMeta,
                      fallbackBotId,
                    );
                    const expanded = Boolean(expandedBots[bot.id]);
                    const botCurrent =
                      route?.kind === 'bot' && route.botId === bot.id;
                    const childCount = botWorktrees.length + botSessions.length;

                    return (
                      <div key={bot.id} className="flex flex-col">
                        <BotRow
                          bot={bot}
                          extra={extra}
                          current={botCurrent}
                          childCount={childCount}
                          expanded={expanded}
                          onToggle={() => {
                            setExpandedBots((prev) => ({
                              ...prev,
                              [bot.id]: !prev[bot.id],
                            }));
                          }}
                          onOpenHome={() => {
                            navigateBot(bot.id);
                            onNavigate?.();
                          }}
                          onNewChat={() => {
                            void handleCreateChat(
                              bot.id,
                              bot.projects[0] ?? null,
                            );
                          }}
                          onOpenSettings={() => {
                            handleOpenBotSettings(bot.id);
                          }}
                          onTogglePause={() => {
                            const nextPaused = !extra.paused;
                            toggleBotPaused(bot.id);
                            toast(
                              t(
                                nextPaused
                                  ? 'bot.pausedToast'
                                  : 'bot.resumedToast',
                                { id: bot.id },
                              ),
                            );
                          }}
                          onToggleMute={() => {
                            void handleToggleBotMute(bot);
                          }}
                          onToggleUnread={() => {
                            toggleBotUnread(bot.id);
                          }}
                          onHandToBot={() => {
                            setHandoffTarget({ kind: 'bot', bot });
                          }}
                          onDeleteBot={() => {
                            setDeleteBotTarget(bot);
                          }}
                        />

                        {expanded ? (
                          <>
                            {botWorktrees.map((wt) => (
                              <WorktreeRow
                                key={`bot-wt-${bot.id}-${wt.id}`}
                                worktree={wt}
                                project={findProject(projects, wt.projectId)}
                                context="bot"
                                onHandToBot={(target) => {
                                  setHandoffTarget({
                                    kind: 'worktree',
                                    worktree: target,
                                  });
                                }}
                                onEditDetails={setEditWtTarget}
                                onToggleSleep={(target) => {
                                  toggleWorktreeSleep(target.id);
                                  toast(
                                    t(
                                      target.sleeping
                                        ? 'wt.wokeToast'
                                        : 'wt.sleptToast',
                                    ),
                                  );
                                }}
                                onNavigate={onNavigate}
                              />
                            ))}

                            {botSessions.map((session) => {
                              const meta = resolveSessionMeta(
                                session,
                                sessionMeta,
                                fallbackBotId,
                              );
                              return (
                                <SessionRow
                                  key={`bot-${bot.id}-${session.id}`}
                                  session={session}
                                  meta={meta}
                                  bot={bot}
                                  project={findProject(
                                    projects,
                                    meta?.projectId,
                                  )}
                                  context="bot"
                                  current={isSessionCurrent(session.id)}
                                  onRename={handleRename}
                                  onUpdateMeta={handleUpdateMeta}
                                  onDelete={handleDeleteSession}
                                  onHandToBot={(target, curBotId) => {
                                    setHandoffTarget({
                                      kind: 'session',
                                      session: target,
                                      currentBotId: curBotId,
                                    });
                                  }}
                                  onNavigate={onNavigate}
                                />
                              );
                            })}
                          </>
                        ) : null}
                      </div>
                    );
                  })}
                </div>
              )}
            </section>

            {/* Projects -> Worktrees section */}
            <section
              aria-labelledby="sidebar-projects-heading"
              className="mt-3 border-t border-sidebar-border/70 pt-2"
            >
              <div className="flex items-center justify-between px-2.5 pt-1 pb-1">
                <h2
                  id="sidebar-projects-heading"
                  className="text-xs font-semibold text-muted-foreground"
                >
                  {t('nav.projects')}
                </h2>
                <div className="flex items-center gap-0.5">
                  <DropdownMenu>
                    <Tooltip>
                      <TooltipTrigger asChild>
                        <DropdownMenuTrigger asChild>
                          <Button
                            variant="ghost"
                            size="icon-xs"
                            aria-label={t('nav.filter')}
                            aria-pressed={filterActive}
                            className={cn(
                              filterActive && 'bg-sidebar-accent text-primary',
                            )}
                          >
                            <SlidersHorizontal />
                          </Button>
                        </DropdownMenuTrigger>
                      </TooltipTrigger>
                      <TooltipContent>{t('nav.filter')}</TooltipContent>
                    </Tooltip>
                    <DropdownMenuContent align="end" className="w-52">
                      <DropdownMenuCheckboxItem
                        checked={wtPrefs.hideBotWorkspaces}
                        onSelect={toggleHideBotWorkspaces}
                      >
                        {t('nav.hideBotWorkspaces')}
                      </DropdownMenuCheckboxItem>
                      <DropdownMenuCheckboxItem
                        checked={wtPrefs.hideSleepingWorktrees}
                        onSelect={toggleHideSleepingWorktrees}
                      >
                        {t('nav.hideSleepingWorkers')}
                      </DropdownMenuCheckboxItem>
                      <DropdownMenuSeparator />
                      <DropdownMenuCheckboxItem
                        checked={sidebarFilter.unreadOnly}
                        onSelect={toggleUnreadFilter}
                      >
                        {t('nav.onlyUnread')}
                      </DropdownMenuCheckboxItem>
                      <DropdownMenuCheckboxItem
                        checked={sidebarFilter.showArchived}
                        onSelect={toggleArchivedFilter}
                      >
                        {t('nav.showArchived')}
                      </DropdownMenuCheckboxItem>
                    </DropdownMenuContent>
                  </DropdownMenu>

                  <DropdownMenu>
                    <Tooltip>
                      <TooltipTrigger asChild>
                        <DropdownMenuTrigger asChild>
                          <Button
                            variant="ghost"
                            size="icon-xs"
                            aria-label={t('nav.addProject')}
                          >
                            <FolderPlus />
                          </Button>
                        </DropdownMenuTrigger>
                      </TooltipTrigger>
                      <TooltipContent>{t('nav.addProject')}</TooltipContent>
                    </Tooltip>
                    <DropdownMenuContent align="end" className="w-56">
                      <DropdownMenuLabel className="flex items-center justify-between text-2xs font-normal text-muted-foreground">
                        <span>{t('nav.addProject')}</span>
                        <span className="font-mono">{t('bot.localMac')}</span>
                      </DropdownMenuLabel>
                      <DropdownMenuSeparator />
                      <DropdownMenuItem
                        onSelect={() => {
                          getUiState().setAddProjectMode('browse');
                          getUiState().openDialog('add-project');
                        }}
                      >
                        <FolderOpen aria-hidden className="size-4" />
                        <span>{t('project.browseFolder')}</span>
                      </DropdownMenuItem>
                      <DropdownMenuItem
                        onSelect={() => {
                          getUiState().setAddProjectMode('clone');
                          getUiState().openDialog('add-project');
                        }}
                      >
                        <Globe aria-hidden className="size-4" />
                        <span>{t('project.cloneUrl')}</span>
                      </DropdownMenuItem>
                      <DropdownMenuItem
                        onSelect={() => {
                          getUiState().setAddProjectMode('create');
                          getUiState().openDialog('add-project');
                        }}
                      >
                        <Plus aria-hidden className="size-4" />
                        <span>{t('project.createNew')}</span>
                      </DropdownMenuItem>
                    </DropdownMenuContent>
                  </DropdownMenu>
                </div>
              </div>

              {projects.length === 0 ? (
                <div className="flex flex-col items-start gap-1 px-3 py-2 text-xs text-muted-foreground">
                  <span>{t('nav.noSessions')}</span>
                  <button
                    type="button"
                    onClick={() => {
                      getUiState().setAddProjectMode('browse');
                      getUiState().openDialog('add-project');
                    }}
                    className="text-link underline-offset-2 hover:underline"
                  >
                    {t('nav.addProject')}
                  </button>
                </div>
              ) : (
                <div className="flex flex-col gap-0.5">
                  {projects.map((project) => {
                    const repos = getNestedReposForProject(
                      project.id,
                      project.name,
                      nestedRepos,
                    );
                    const projectWorktrees = getVisibleWorktreesForProject(
                      project.id,
                      worktrees,
                      wtPrefs,
                    );
                    const projectSessions = getProjectConversations(
                      project.id,
                      sessions,
                      sessionMeta,
                      sidebarFilter,
                    );
                    const expanded = expandedProjects[project.id] ?? true;
                    const hasAnyItems =
                      projectWorktrees.length > 0 || projectSessions.length > 0;

                    return (
                      <div key={project.id} className="flex flex-col">
                        <ProjectRow
                          project={project}
                          repoCount={repos.length}
                          expanded={expanded}
                          onToggle={() => {
                            setExpandedProjects((prev) => ({
                              ...prev,
                              [project.id]: !(prev[project.id] ?? true),
                            }));
                          }}
                          onCreateWorktree={() => {
                            setCreateWtProject(project);
                          }}
                          onNewChat={() => {
                            const targetBot =
                              project.defaultBot || fallbackBotId || 'dev-lead';
                            void handleCreateChat(targetBot, project.id);
                          }}
                        />

                        {expanded ? (
                          hasAnyItems ? (
                            <>
                              {projectWorktrees.map((wt) => (
                                <WorktreeRow
                                  key={`proj-wt-${project.id}-${wt.id}`}
                                  worktree={wt}
                                  project={project}
                                  context="project"
                                  onHandToBot={(target) => {
                                    setHandoffTarget({
                                      kind: 'worktree',
                                      worktree: target,
                                    });
                                  }}
                                  onEditDetails={setEditWtTarget}
                                  onToggleSleep={(target) => {
                                    toggleWorktreeSleep(target.id);
                                    toast(
                                      t(
                                        target.sleeping
                                          ? 'wt.wokeToast'
                                          : 'wt.sleptToast',
                                      ),
                                    );
                                  }}
                                  onNavigate={onNavigate}
                                />
                              ))}

                              {projectSessions.map((session) => {
                                const meta = sessionMeta?.[session.id];
                                return (
                                  <SessionRow
                                    key={`proj-${project.id}-${session.id}`}
                                    session={session}
                                    meta={meta}
                                    bot={findBot(bots, meta?.botId)}
                                    project={project}
                                    context="project"
                                    current={isSessionCurrent(session.id)}
                                    onRename={handleRename}
                                    onUpdateMeta={handleUpdateMeta}
                                    onDelete={handleDeleteSession}
                                    onHandToBot={(target, curBotId) => {
                                      setHandoffTarget({
                                        kind: 'session',
                                        session: target,
                                        currentBotId: curBotId,
                                      });
                                    }}
                                    onNavigate={onNavigate}
                                  />
                                );
                              })}
                            </>
                          ) : (
                            <div className="flex items-center gap-1 px-6 py-1 text-2xs text-muted-foreground">
                              <span>{t('nav.noSessions')}</span>
                              <span aria-hidden>·</span>
                              <button
                                type="button"
                                onClick={() => {
                                  const targetBot =
                                    project.defaultBot ||
                                    fallbackBotId ||
                                    'dev-lead';
                                  void handleCreateChat(targetBot, project.id);
                                }}
                                className="text-link underline-offset-2 hover:underline"
                              >
                                {t('nav.startOne')}
                              </button>
                            </div>
                          )
                        ) : null}
                      </div>
                    );
                  })}
                </div>
              )}
            </section>
          </>
        )}

        <div ref={sentinel} aria-hidden className="h-px" />
      </div>

      <SidebarDock route={route} footer={footer} onNavigate={onNavigate} />

      {/* Zero-interrupt Hand to bot modal */}
      <HandToBotDialog
        open={handoffTarget !== null}
        onOpenChange={(open) => {
          if (!open) setHandoffTarget(null);
        }}
        targetName={handoffTargetName}
        currentBotId={handoffCurrentBotId}
        bots={bots}
        onHandOver={handleHandOver}
      />

      {/* D6 Two-step Bot deletion modal */}
      <DeleteBotDialog
        open={deleteBotTarget !== null}
        onOpenChange={(open) => {
          if (!open) setDeleteBotTarget(null);
        }}
        bot={deleteBotTarget}
        allBots={bots}
        ownedWorktreeCount={
          deleteBotTarget
            ? worktrees.filter((wt) => wt.ownerBotId === deleteBotTarget.id)
                .length
            : 0
        }
        onArchive={handleArchiveBot}
        onHardDelete={handleHardDeleteBot}
      />

      {/* Multi-repo Create worktree dialog */}
      <CreateWorktreeDialog
        open={createWtProject !== null}
        onOpenChange={(open) => {
          if (!open) setCreateWtProject(null);
        }}
        project={createWtProject}
        repos={
          createWtProject
            ? getNestedReposForProject(
                createWtProject.id,
                createWtProject.name,
                nestedRepos,
              )
            : []
        }
        bots={bots}
        onCreate={(input) => {
          const created = createWorktrees(input);
          const owner = input.ownerBotId;
          if (owner) {
            setExpandedBots((prev) => ({
              ...prev,
              [owner]: true,
            }));
          }
          setExpandedProjects((prev) => ({
            ...prev,
            [input.projectId]: true,
          }));
          toast.success(t('wt.created', { n: created.length }));
        }}
      />

      {/* Worktree Edit Details dialog */}
      <WorktreeDetailsDialog
        open={editWtTarget !== null}
        onOpenChange={(open) => {
          if (!open) setEditWtTarget(null);
        }}
        worktree={editWtTarget}
        onSave={(worktreeId, patch) => {
          updateWorktreeDetails(worktreeId, patch);
          toast.success(t('wt.detailsSaved'));
        }}
      />
    </nav>
  );
}

function ProjectRow({
  project,
  repoCount,
  expanded,
  onToggle,
  onCreateWorktree,
  onNewChat,
}: {
  project: WorkbenchProject;
  repoCount: number;
  expanded: boolean;
  onToggle: () => void;
  onCreateWorktree: () => void;
  onNewChat: () => void;
}) {
  const { t } = useI18n();

  return (
    <div className="group/proj relative mx-1.5 flex h-8 items-center rounded-md text-sidebar-foreground transition-colors duration-[120ms] hover:bg-sidebar-accent/70">
      <button
        type="button"
        aria-expanded={expanded}
        onClick={onToggle}
        className="flex h-full min-w-0 flex-1 items-center gap-1.5 rounded-md px-1.5 text-left text-sm outline-none focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring"
      >
        <ChevronRight
          aria-hidden
          className={cn(
            'size-3.5 shrink-0 text-muted-foreground transition-transform duration-150',
            expanded && 'rotate-90',
          )}
        />
        <Folder
          aria-hidden
          className="size-3.5 shrink-0 text-muted-foreground"
        />
        <span className="shrink-0 font-medium">{project.name}</span>
        {repoCount > 1 ? (
          <Tooltip>
            <TooltipTrigger asChild>
              <span className="inline-flex shrink-0 items-center gap-0.5 rounded bg-secondary px-1 py-0.5 font-mono text-2xs text-muted-foreground tabular-nums">
                <FolderGit2 aria-hidden className="size-2.5" />
                {repoCount}r
              </span>
            </TooltipTrigger>
            <TooltipContent>
              {t('nav.nestedRepos', { n: repoCount })}
            </TooltipContent>
          </Tooltip>
        ) : null}
        <span className="min-w-0 flex-1 truncate font-mono text-2xs text-muted-foreground">
          {project.path}
        </span>
      </button>

      <div className="mr-1 hidden shrink-0 items-center gap-0.5 group-focus-within/proj:flex group-hover/proj:flex">
        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              variant="ghost"
              size="icon-xs"
              aria-label={`${t('nav.createWorktree')} ${project.name}`}
              onClick={onCreateWorktree}
            >
              <GitBranchPlus />
            </Button>
          </TooltipTrigger>
          <TooltipContent>{t('nav.createWorktree')}</TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              variant="ghost"
              size="icon-xs"
              aria-label={`${t('nav.newChat')} ${project.name}`}
              onClick={onNewChat}
            >
              <Plus />
            </Button>
          </TooltipTrigger>
          <TooltipContent>
            {t('nav.newChat')} · @{project.defaultBot}
          </TooltipContent>
        </Tooltip>
      </div>
    </div>
  );
}

function SidebarSkeleton() {
  return (
    <div className="flex flex-col gap-2 px-3 pt-2" aria-hidden>
      {[76, 62, 84, 58].map((width) => (
        <Skeleton
          key={width}
          className="h-5 animate-shimmer rounded-md bg-sidebar-accent"
          style={{ width: `${width}%` }}
        />
      ))}
    </div>
  );
}
