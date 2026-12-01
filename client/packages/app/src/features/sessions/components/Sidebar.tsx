import { useInfiniteQuery } from '@tanstack/react-query';
import {
  Bot,
  ChevronRight,
  Folder,
  FolderOpen,
  FolderPlus,
  Globe,
  Loader2,
  PanelLeftClose,
  Plus,
  Search,
  Settings,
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
} from '../model/workbench-sessions';

import { SessionRow } from './SessionRow';
import { SidebarDock } from './SidebarDock';

import { BotAvatar } from '@/components/bot-avatar';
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
import { toPagedList } from '@/lib/query-list';
import { getPrefsState } from '@/store/prefs';
import { getUiState, useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';

const ROOT_QUERY = { parent: 'root' } as const;

interface Props {
  /** 可选底部槽（例如连接状态）。 */
  footer?: ReactNode;
  /** 窄屏抽屉中：选择会话后关闭抽屉。 */
  onNavigate?: () => void;
  onCollapse?: () => void;
}

/** 工作台左侧栏：Ello 品牌顶栏、搜索、中性待办卡、Bots × 项目同步双视图与底部 Dock。 */
export function Sidebar({ footer, onNavigate, onCollapse }: Props) {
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

  const [expandedBots, setExpandedBots] = useState<Record<string, boolean>>({
    'dev-lead': true,
  });
  const [expandedProjects, setExpandedProjects] = useState<
    Record<string, boolean>
  >({});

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

  const filterActive = sidebarFilter.unreadOnly || sidebarFilter.showArchived;
  const onHome = route?.kind === 'home';

  return (
    <nav
      aria-label={`${t('nav.bots')} & ${t('nav.projects')}`}
      className="flex h-full min-h-0 flex-col border-r border-sidebar-border bg-sidebar text-sidebar-foreground"
    >
      {/* Top chrome */}
      <div className="flex shrink-0 flex-col gap-2 px-2.5 pt-2.5 pb-2">
        <div
          className="flex h-8 items-center justify-between gap-1"
          data-tauri-drag-region
        >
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

      {/* Scrollable synchronized Bot-First × Project-Space tree */}
      <div className="min-h-0 flex-1 overflow-y-auto px-1 pb-2">
        {list.status === 'error' && sessions.length === 0 && (
          <div className="flex flex-col items-start gap-1 px-3 py-2 text-sm">
            <p role="alert" className="text-destructive">
              {list.error?.text ?? 'Error'}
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
        )}

        {(shell === null || workbench.isLoading) && !workbench.data ? (
          <SidebarSkeleton />
        ) : (
          <>
            {/* Bots section */}
            <section aria-labelledby="sidebar-bots-heading" className="pt-1">
              <div className="flex items-center justify-between px-2.5 pt-1 pb-1">
                <h2
                  id="sidebar-bots-heading"
                  className="text-2xs font-semibold tracking-wide text-muted-foreground uppercase"
                >
                  {t('nav.bots')}
                </h2>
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

              <div className="flex flex-col gap-0.5">
                {bots.map((bot) => {
                  const botSessions = getBotConversations(
                    bot.id,
                    sessions,
                    sessionMeta,
                    fallbackBotId,
                  );
                  const expanded = Boolean(expandedBots[bot.id]);
                  const botCurrent =
                    route?.kind === 'bot' && route.botId === bot.id;

                  return (
                    <div key={bot.id} className="flex flex-col">
                      <BotRow
                        bot={bot}
                        current={botCurrent}
                        childCount={botSessions.length}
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
                      />
                      {expanded &&
                        botSessions.map((session) => {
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
                              project={findProject(projects, meta?.projectId)}
                              context="bot"
                              current={isSessionCurrent(session.id)}
                              onRename={handleRename}
                              onUpdateMeta={handleUpdateMeta}
                              onDelete={handleDeleteSession}
                              onNavigate={onNavigate}
                            />
                          );
                        })}
                    </div>
                  );
                })}
              </div>
            </section>

            {/* Projects section */}
            <section
              aria-labelledby="sidebar-projects-heading"
              className="mt-3 border-t border-sidebar-border/70 pt-2"
            >
              <div className="flex items-center justify-between px-2.5 pt-1 pb-1">
                <h2
                  id="sidebar-projects-heading"
                  className="text-2xs font-semibold tracking-wide text-muted-foreground uppercase"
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
                    <DropdownMenuContent align="end" className="w-40">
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

              <div className="flex flex-col gap-0.5">
                {projects.map((project) => {
                  const projectSessions = getProjectConversations(
                    project.id,
                    sessions,
                    sessionMeta,
                    sidebarFilter,
                  );
                  const expanded = expandedProjects[project.id] ?? true;

                  return (
                    <div key={project.id} className="flex flex-col">
                      <ProjectRow
                        project={project}
                        expanded={expanded}
                        onToggle={() => {
                          setExpandedProjects((prev) => ({
                            ...prev,
                            [project.id]: !(prev[project.id] ?? true),
                          }));
                        }}
                        onNewChat={() => {
                          const targetBot =
                            project.defaultBot || fallbackBotId || 'dev-lead';
                          void handleCreateChat(targetBot, project.id);
                        }}
                      />
                      {expanded &&
                        (projectSessions.length > 0 ? (
                          projectSessions.map((session) => {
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
                                onNavigate={onNavigate}
                              />
                            );
                          })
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
                        ))}
                    </div>
                  );
                })}
              </div>
            </section>
          </>
        )}

        <div ref={sentinel} aria-hidden className="h-px" />
      </div>

      <SidebarDock route={route} footer={footer} onNavigate={onNavigate} />
    </nav>
  );
}

function BotRow({
  bot,
  current,
  childCount,
  expanded,
  onToggle,
  onOpenHome,
  onNewChat,
  onOpenSettings,
}: {
  bot: WorkbenchBot;
  current: boolean;
  childCount: number;
  expanded: boolean;
  onToggle: () => void;
  onOpenHome: () => void;
  onNewChat: () => void;
  onOpenSettings: () => void;
}) {
  const { t, pick } = useI18n();
  const hasChildren = childCount > 0;

  return (
    <div
      className={cn(
        'group/bot relative mx-1.5 my-0.5 flex min-h-[50px] items-center gap-1 rounded-lg px-1.5 py-1.5 transition-colors duration-[120ms]',
        current
          ? 'bg-sidebar-accent text-sidebar-accent-foreground ring-1 ring-border/70'
          : 'text-sidebar-foreground hover:bg-sidebar-accent/70',
        !bot.enabled && 'opacity-60',
      )}
    >
      <button
        type="button"
        aria-current={current ? 'page' : undefined}
        onClick={onOpenHome}
        className="flex min-w-0 flex-1 items-center gap-2.5 rounded-md text-left outline-none focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
      >
        <BotAvatar
          icon={bot.icon}
          color={bot.color}
          avatar={bot.avatar}
          size="md"
        />
        <span className="flex min-w-0 flex-1 flex-col gap-0.5">
          <span className="flex items-center gap-1.5">
            <span className="min-w-0 flex-1 truncate font-mono text-sm font-medium text-foreground">
              @{bot.id}
            </span>
            <span className="flex shrink-0 items-center gap-1 group-focus-within/bot:hidden group-hover/bot:hidden">
              <BotStatusBadge bot={bot} />
            </span>
          </span>
          <span className="flex items-center gap-1.5 text-2xs text-muted-foreground">
            <span className="min-w-0 flex-1 truncate">{pick(bot.role)}</span>
            {hasChildren && (
              <span className="shrink-0 rounded-full bg-secondary px-1.5 py-0.5 font-mono text-2xs leading-none tabular-nums group-focus-within/bot:hidden group-hover/bot:hidden">
                {childCount}
              </span>
            )}
          </span>
        </span>
      </button>

      <div className="flex shrink-0 items-center gap-0.5">
        <div className="hidden items-center gap-0.5 group-focus-within/bot:flex group-hover/bot:flex">
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                variant="ghost"
                size="icon-xs"
                aria-label={`${t('nav.newChat')} @${bot.id}`}
                onClick={onNewChat}
              >
                <Plus />
              </Button>
            </TooltipTrigger>
            <TooltipContent>{t('nav.newChat')}</TooltipContent>
          </Tooltip>
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                variant="ghost"
                size="icon-xs"
                aria-label={`${t('panel.tabInfo')} @${bot.id}`}
                onClick={onOpenSettings}
              >
                <Settings />
              </Button>
            </TooltipTrigger>
            <TooltipContent>{t('panel.tabInfo')}</TooltipContent>
          </Tooltip>
        </div>

        {hasChildren && (
          <button
            type="button"
            aria-expanded={expanded}
            aria-label={`@${bot.id}`}
            onClick={onToggle}
            className="flex size-5 shrink-0 items-center justify-center rounded-sm text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <ChevronRight
              className={cn(
                'size-3.5 transition-transform duration-150',
                expanded && 'rotate-90',
              )}
            />
          </button>
        )}
      </div>
    </div>
  );
}

function BotStatusBadge({ bot }: { bot: WorkbenchBot }) {
  const { t } = useI18n();
  if (!bot.enabled) {
    return (
      <span className="text-2xs text-muted-foreground">
        {t('status.disabled')}
      </span>
    );
  }
  if (bot.status === 'running') {
    return (
      <Loader2
        aria-label={t('status.running')}
        className="size-3.5 animate-spin text-running"
      />
    );
  }
  if (bot.status === 'watch') {
    return (
      <span className="inline-flex items-center gap-1 text-2xs text-muted-foreground">
        <span aria-hidden className="size-1.5 rounded-full bg-success" />
        {t('status.watching')}
      </span>
    );
  }
  if (bot.status === 'sched' && bot.meta) {
    return (
      <span className="font-mono text-2xs text-muted-foreground tabular-nums">
        {bot.meta}
      </span>
    );
  }
  return null;
}

function ProjectRow({
  project,
  expanded,
  onToggle,
  onNewChat,
}: {
  project: WorkbenchProject;
  expanded: boolean;
  onToggle: () => void;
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
        <span className="min-w-0 flex-1 truncate font-mono text-2xs text-muted-foreground">
          {project.path}
        </span>
      </button>

      <div className="mr-1 hidden shrink-0 items-center group-focus-within/proj:flex group-hover/proj:flex">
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
