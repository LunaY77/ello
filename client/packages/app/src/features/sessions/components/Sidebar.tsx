import { useQueryClient } from '@tanstack/react-query';
import {
  Bot as BotIcon,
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
  sessionDisplayTitle,
} from '../model/workbench-sessions';
import {
  getVisibleWorktreesForBot,
  getVisibleWorktreesForProject,
  useWorkbenchWorktreesStore,
  type CreateWorktreesInput,
  type SidebarWorktree,
  type WorktreeDetailsPatch,
} from '../model/workbench-worktrees';

import { BotRow } from './BotRow';
import { CreateWorktreeDialog } from './CreateWorktreeDialog';
import { DeleteBotDialog } from './DeleteBotDialog';
import { HandToBotDialog } from './HandToBotDialog';
import { SessionRow, type SessionRowPatch } from './SessionRow';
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
import {
  queryKeys,
  useBootstrap,
  useBootstrapWorktrees,
  useBots,
  useInbox,
  useProjects,
  useSessions,
  useShell,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import {
  ApiError,
  type Bot,
  type NestedRepoInfo,
  type Project,
  type Session,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import { ariaShortcut, shortcutText } from '@/lib/keymap';
import { navigate, navigateBot, navigateTo, useRoute } from '@/lib/navigation';
import { isDesktop, isMac } from '@/lib/platform';
import { getPrefsState } from '@/store/prefs';
import { getUiState, useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';

type HandoffTarget =
  | { kind: 'worktree'; worktree: SidebarWorktree }
  | { kind: 'session'; session: Session }
  | { kind: 'bot'; bot: Bot };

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

/** 工作台左侧栏：全面基于 v2 独立资源查询（`/v1/bootstrap`、`/v1/bots`、`/v1/projects`、`/v1/sessions`、`/v1/inbox`）与乐观锁写接口。 */
export function Sidebar({
  footer,
  onNavigate,
  onCollapse,
  loadingOverride = false,
  errorOverride = null,
}: SidebarProps) {
  const shell = useShell();
  const queryClient = useQueryClient();
  const route = useRoute();
  const { t } = useI18n();
  const split = useUiStore((state) => state.split);
  const sidebarFilter = useUiStore((state) => state.sidebarFilter);
  const toggleUnreadFilter = useUiStore((state) => state.toggleUnreadFilter);
  const toggleArchivedFilter = useUiStore(
    (state) => state.toggleArchivedFilter,
  );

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

  const bootstrapQuery = useBootstrap();
  const botsQuery = useBots({ include_paused: true });
  const projectsQuery = useProjects();
  const sessionsQuery = useSessions({
    include_archived: sidebarFilter.showArchived,
    limit: 50,
  });
  const inboxQuery = useInbox({ state: 'pending', limit: 20 });
  const worktrees = useBootstrapWorktrees();

  const [expandedBots, setExpandedBots] = useState<Record<string, boolean>>({});
  const [expandedProjects, setExpandedProjects] = useState<
    Record<string, boolean>
  >({});

  // Modal states
  const [handoffTarget, setHandoffTarget] = useState<HandoffTarget | null>(
    null,
  );
  const [deleteBotTarget, setDeleteBotTarget] = useState<Bot | null>(null);
  const [createWtProject, setCreateWtProject] = useState<Project | null>(null);
  const [createWtRepos, setCreateWtRepos] = useState<NestedRepoInfo[]>([]);
  const [editWtTarget, setEditWtTarget] = useState<SidebarWorktree | null>(
    null,
  );

  const sentinel = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const node = sentinel.current;
    if (!node || !sessionsQuery.hasNextPage || !shell) return;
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
  }, [shell, sessionsQuery]);

  // 懒加载项目嵌套子仓列表供新建工作树弹窗使用
  useEffect(() => {
    if (!createWtProject) {
      setCreateWtRepos([]);
      return;
    }
    const fallbackRepo: NestedRepoInfo = {
      rel_path: '.',
      path: createWtProject.root_path,
      branch: createWtProject.default_branch ?? 'main',
      default_branch: createWtProject.default_branch ?? 'main',
      is_dirty: false,
      is_worktree: false,
    };
    if (!shell) {
      setCreateWtRepos([fallbackRepo]);
      return;
    }
    let active = true;
    void shell.api
      .listProjectRepos(createWtProject.id)
      .then((res) => {
        if (!active) return;
        setCreateWtRepos(res.items.length > 0 ? res.items : [fallbackRepo]);
      })
      .catch(() => {
        if (active) setCreateWtRepos([fallbackRepo]);
      });
    return () => {
      active = false;
    };
  }, [createWtProject, shell]);

  const bots = botsQuery.bots;
  const projects = projectsQuery.projects;
  const sessions = sessionsQuery.sessions;
  const pendingInbox = inboxQuery.items;

  // 首次加载时默认展开第一个 Bot
  useEffect(() => {
    const first = bots[0];
    if (!first) return;
    setExpandedBots((prev) =>
      Object.keys(prev).length === 0 ? { [first.id]: true } : prev,
    );
  }, [bots]);

  const visibleBots = useMemo(
    () =>
      bots.filter((bot) => {
        if (bot.archived_at) return false;
        if (wtPrefs.hidePausedBots && (bot.paused || !bot.enabled)) {
          return false;
        }
        return true;
      }),
    [bots, wtPrefs.hidePausedBots],
  );

  const fallbackBotId = bots[0]?.id ?? null;

  const activeSessionId = route?.kind === 'session' ? route.sessionId : null;
  const isSessionCurrent = useCallback(
    (sessionId: string) =>
      activeSessionId === sessionId || split?.sessionId === sessionId,
    [activeSessionId, split?.sessionId],
  );

  const refreshSidebarData = useCallback(() => {
    void queryClient.invalidateQueries({ queryKey: queryKeys.bootstrap() });
    void queryClient.invalidateQueries({ queryKey: queryKeys.bots() });
    void queryClient.invalidateQueries({ queryKey: queryKeys.projects() });
    void queryClient.invalidateQueries({ queryKey: queryKeys.sessions() });
  }, [queryClient]);

  const handlePatchSession = useCallback(
    async (session: Session, patch: SessionRowPatch) => {
      if (!shell) return;
      try {
        await shell.api.patchSession(session.id, {
          expected_revision: session.revision,
          ...patch,
        });
        void queryClient.invalidateQueries({ queryKey: queryKeys.sessions() });
        void queryClient.invalidateQueries({
          queryKey: queryKeys.session(session.id),
        });
      } catch (error: unknown) {
        if (error instanceof ApiError && error.conflict) {
          refreshSidebarData();
        }
        throw error;
      }
    },
    [queryClient, refreshSidebarData, shell],
  );

  const handleDeleteSession = useCallback(
    async (id: string) => {
      if (!shell) return;
      await shell.api.deleteSession(id);
      if (getUiState().split?.sessionId === id) {
        getUiState().setSplit(null);
      }
      if (route?.kind === 'session' && route.sessionId === id) {
        navigate(null);
      }
      void queryClient.invalidateQueries({ queryKey: queryKeys.sessions() });
    },
    [queryClient, route, shell],
  );

  const handleCreateChat = useCallback(
    async (botId: string, projectId: string | null) => {
      if (!shell) return;
      const primaryWt = projectId
        ? (worktrees.find((w) => w.project_id === projectId && w.is_primary) ??
          worktrees.find((w) => w.project_id === projectId))
        : undefined;
      try {
        const created = await shell.api.createSession({
          bot_id: botId,
          project_id: projectId,
          worktree_id: primaryWt?.id ?? null,
          session_kind: projectId ? 'project' : 'home',
          title: '',
        });
        setExpandedBots((prev) => ({ ...prev, [botId]: true }));
        if (projectId) {
          setExpandedProjects((prev) => ({ ...prev, [projectId]: true }));
        }
        void queryClient.invalidateQueries({ queryKey: queryKeys.sessions() });
        navigate(created.id);
        onNavigate?.();
      } catch (error: unknown) {
        toast.error(describeError(error).text);
      }
    },
    [onNavigate, queryClient, shell, worktrees],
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

  const handleToggleBotPause = useCallback(
    async (bot: Bot) => {
      if (!shell) return;
      try {
        if (bot.paused) {
          await shell.api.resumeBot(bot.id, bot.revision);
        } else {
          await shell.api.pauseBot(bot.id, bot.revision);
        }
        void queryClient.invalidateQueries({ queryKey: queryKeys.bots() });
        void queryClient.invalidateQueries({ queryKey: queryKeys.bootstrap() });
        toast(
          t(bot.paused ? 'bot.resumedToast' : 'bot.pausedToast', {
            id: bot.handle,
          }),
        );
      } catch (error: unknown) {
        if (error instanceof ApiError && error.conflict) {
          refreshSidebarData();
        }
        toast.error(describeError(error).text);
      }
    },
    [queryClient, refreshSidebarData, shell, t],
  );

  const handleToggleBotMute = useCallback(
    async (bot: Bot) => {
      if (!shell) return;
      try {
        if (bot.muted) {
          await shell.api.unmuteBot(bot.id, bot.revision);
        } else {
          await shell.api.muteBot(bot.id, bot.revision);
        }
        void queryClient.invalidateQueries({ queryKey: queryKeys.bots() });
        toast(t(!bot.muted ? 'session.mutedOn' : 'session.mutedOff'));
      } catch (error: unknown) {
        if (error instanceof ApiError && error.conflict) {
          refreshSidebarData();
        }
        toast.error(describeError(error).text);
      }
    },
    [queryClient, refreshSidebarData, shell, t],
  );

  const handleHandOver = useCallback(
    async (targetBotId: string, instruction: string) => {
      if (!handoffTarget || !shell) return;
      const targetBot = findBot(bots, targetBotId);
      const targetHandle = targetBot?.handle ?? targetBotId;
      try {
        if (handoffTarget.kind === 'worktree') {
          const wt = handoffTarget.worktree;
          await shell.api.handoverWorktree(wt.id, {
            target_bot_id: targetBotId,
            harness_policy: 'keep_current',
            instruction: instruction || null,
            expected_revision: wt.revision,
          });
        } else if (handoffTarget.kind === 'session') {
          const s = handoffTarget.session;
          await shell.api.handoverSession(s.id, {
            target_bot_id: targetBotId,
            handoff_strategy: 'latest_status',
            harness_policy: 'keep_current',
            instruction: instruction || null,
            expected_revision: s.revision,
          });
        } else {
          const botWorktrees = worktrees.filter(
            (wt) => wt.owner_bot_id === handoffTarget.bot.id,
          );
          for (const wt of botWorktrees) {
            await shell.api.handoverWorktree(wt.id, {
              target_bot_id: targetBotId,
              harness_policy: 'keep_current',
              instruction: instruction || null,
              expected_revision: wt.revision,
            });
          }
        }
        refreshSidebarData();
        setExpandedBots((prev) => ({ ...prev, [targetBotId]: true }));
        toast.success(t('bot.handToBotDone', { id: targetHandle }));
      } catch (error: unknown) {
        if (error instanceof ApiError && error.conflict) {
          refreshSidebarData();
        }
        throw error;
      }
    },
    [bots, handoffTarget, refreshSidebarData, shell, t, worktrees],
  );

  const handleArchiveBot = useCallback(
    async (botId: string) => {
      if (!shell) return;
      const target = findBot(bots, botId);
      await shell.api.deleteBot(botId, { mode: 'archive' });
      refreshSidebarData();
      toast.success(t('bot.archivedToast', { id: target?.handle ?? botId }));
    },
    [bots, refreshSidebarData, shell, t],
  );

  const handleHardDeleteBot = useCallback(
    async (botId: string, reassignToBotId: string) => {
      if (!shell) return;
      const target = findBot(bots, botId);
      const nextOwner = findBot(bots, reassignToBotId);
      await shell.api.deleteBot(botId, {
        mode: 'hard',
        reassign_to_bot_id: reassignToBotId,
      });
      refreshSidebarData();
      if (route?.kind === 'bot' && route.botId === botId) {
        navigateTo(paths.root.getHref());
      }
      toast.success(
        t('bot.hardDeletedToast', {
          id: target?.handle ?? botId,
          target: nextOwner?.handle ?? reassignToBotId,
        }),
      );
    },
    [bots, refreshSidebarData, route, shell, t],
  );

  const handleToggleWorktreeSleep = useCallback(
    async (wt: SidebarWorktree) => {
      if (!shell) return;
      const wasSleeping = wt.sleep_state === 'sleeping';
      try {
        if (wasSleeping) {
          await shell.api.wakeWorktree(wt.id, wt.revision);
        } else {
          await shell.api.sleepWorktree(wt.id, wt.revision);
        }
        void queryClient.invalidateQueries({ queryKey: queryKeys.bootstrap() });
        void queryClient.invalidateQueries({
          queryKey: queryKeys.worktrees(wt.project_id),
        });
        toast(t(wasSleeping ? 'wt.wokeToast' : 'wt.sleptToast'));
      } catch (error: unknown) {
        if (error instanceof ApiError && error.conflict) {
          refreshSidebarData();
        }
        toast.error(describeError(error).text);
      }
    },
    [queryClient, refreshSidebarData, shell, t],
  );

  const handleCreateWorktrees = useCallback(
    async (input: CreateWorktreesInput) => {
      if (!shell) return;
      const slug = input.name
        .trim()
        .toLowerCase()
        .replace(/[^a-z0-9-_]+/g, '-')
        .replace(/^-+|-+$/g, '');
      const branch = `${input.baseBranch.trim() || 'feat'}/${slug || 'worktree'}`;
      try {
        const res = await shell.api.createWorktree(input.projectId, {
          branch,
          base_branch: input.baseBranch,
          create_branch: true,
          start_from_remote: false,
          display_name: input.name,
          owner_bot_id: input.ownerBotId,
          repo_rel_paths: [...input.repos],
        });
        refreshSidebarData();
        if (input.ownerBotId) {
          setExpandedBots((prev) => ({
            ...prev,
            [input.ownerBotId as string]: true,
          }));
        }
        setExpandedProjects((prev) => ({
          ...prev,
          [input.projectId]: true,
        }));
        toast.success(t('wt.created', { n: res.items.length || 1 }));
      } catch (error: unknown) {
        toast.error(describeError(error).text);
      }
    },
    [refreshSidebarData, shell, t],
  );

  const handleSaveWorktreeDetails = useCallback(
    async (wt: SidebarWorktree, patch: WorktreeDetailsPatch) => {
      if (!shell) return;
      try {
        await shell.api.updateWorktree(wt.id, {
          expected_revision: wt.revision,
          ...patch,
        });
        refreshSidebarData();
        toast.success(t('wt.detailsSaved'));
      } catch (error: unknown) {
        if (error instanceof ApiError && error.conflict) {
          refreshSidebarData();
        }
        toast.error(describeError(error).text);
      }
    },
    [refreshSidebarData, shell, t],
  );

  const handleOpenEditWorktree = useCallback(
    async (wt: SidebarWorktree) => {
      setEditWtTarget(wt);
      if (!shell) return;
      try {
        const full = await shell.api.getWorktree(wt.id);
        setEditWtTarget({
          ...wt,
          ...full,
          name: wt.name,
        });
      } catch {
        // 保留已打开的轻量摘要
      }
    },
    [shell],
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
      ? handoffTarget.worktree.display_name ||
        handoffTarget.worktree.name ||
        handoffTarget.worktree.branch
      : handoffTarget.kind === 'session'
        ? sessionDisplayTitle(handoffTarget.session, t('nav.newChat'))
        : `@${handoffTarget.bot.handle}`
    : '';
  const handoffCurrentBotId = handoffTarget
    ? handoffTarget.kind === 'worktree'
      ? (handoffTarget.worktree.owner_bot_id ?? null)
      : handoffTarget.kind === 'session'
        ? handoffTarget.session.bot_id
        : handoffTarget.bot.id
    : null;

  const showError =
    Boolean(errorOverride) ||
    (sessionsQuery.isError &&
      sessions.length === 0 &&
      botsQuery.isError &&
      bots.length === 0);
  const showLoading =
    loadingOverride ||
    ((shell === null || bootstrapQuery.isLoading || botsQuery.isLoading) &&
      bots.length === 0 &&
      projects.length === 0);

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
              <BotIcon className="size-3.5" />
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

        {/* Search trigger */}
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
              {pendingInbox.slice(0, 2).map((item) => {
                const itemBot = findBot(bots, item.bot_id);
                return (
                  <span
                    key={item.id}
                    className="flex items-baseline gap-1.5 text-2xs text-muted-foreground"
                  >
                    <span className="shrink-0 font-mono font-medium text-foreground">
                      @{itemBot?.handle ?? (item.bot_id || 'ello')}
                    </span>
                    <span className="min-w-0 flex-1 truncate">
                      {item.title}
                    </span>
                  </span>
                );
              })}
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
              {errorOverride ??
                describeError(sessionsQuery.error ?? botsQuery.error).text}
            </p>
            <button
              type="button"
              onClick={() => {
                refreshSidebarData();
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
                    const botWorktrees = getVisibleWorktreesForBot(
                      bot.id,
                      worktrees,
                      wtPrefs,
                    );
                    const botSessions = getBotConversations(bot.id, sessions);
                    const expanded = Boolean(expandedBots[bot.id]);
                    const botCurrent =
                      route?.kind === 'bot' && route.botId === bot.id;
                    const childCount = botWorktrees.length + botSessions.length;

                    return (
                      <div key={bot.id} className="flex flex-col">
                        <BotRow
                          bot={bot}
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
                              bot.project_ids[0] ?? null,
                            );
                          }}
                          onOpenSettings={() => {
                            handleOpenBotSettings(bot.id);
                          }}
                          onTogglePause={() => {
                            void handleToggleBotPause(bot);
                          }}
                          onToggleMute={() => {
                            void handleToggleBotMute(bot);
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
                            {botWorktrees.map((wt) => {
                              const linked = sessions.find(
                                (s) => s.worktree_id === wt.id,
                              );
                              return (
                                <WorktreeRow
                                  key={`bot-wt-${bot.id}-${wt.id}`}
                                  worktree={wt}
                                  ownerBotHandle={bot.handle}
                                  project={findProject(projects, wt.project_id)}
                                  linkedSessionId={linked?.id}
                                  context="bot"
                                  onHandToBot={(target) => {
                                    setHandoffTarget({
                                      kind: 'worktree',
                                      worktree: target,
                                    });
                                  }}
                                  onEditDetails={(target) => {
                                    void handleOpenEditWorktree(target);
                                  }}
                                  onToggleSleep={(target) => {
                                    void handleToggleWorktreeSleep(target);
                                  }}
                                  onNavigate={onNavigate}
                                />
                              );
                            })}

                            {botSessions.map((session) => (
                              <SessionRow
                                key={`bot-${bot.id}-${session.id}`}
                                session={session}
                                bot={bot}
                                project={findProject(
                                  projects,
                                  session.project_id,
                                )}
                                context="bot"
                                current={isSessionCurrent(session.id)}
                                onPatchSession={handlePatchSession}
                                onDelete={handleDeleteSession}
                                onHandToBot={(target) => {
                                  setHandoffTarget({
                                    kind: 'session',
                                    session: target,
                                  });
                                }}
                                onNavigate={onNavigate}
                              />
                            ))}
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
                    const repoCount = Math.max(
                      1,
                      project.nested_repos?.length ?? 0,
                    );
                    const projectWorktrees = getVisibleWorktreesForProject(
                      project.id,
                      worktrees,
                      wtPrefs,
                    );
                    const projectSessions = getProjectConversations(
                      project.id,
                      sessions,
                      sidebarFilter,
                    );
                    const expanded = expandedProjects[project.id] ?? true;
                    const hasAnyItems =
                      projectWorktrees.length > 0 || projectSessions.length > 0;
                    const defaultBot = findBot(bots, project.default_bot_id);

                    return (
                      <div key={project.id} className="flex flex-col">
                        <ProjectRow
                          project={project}
                          defaultBotHandle={defaultBot?.handle}
                          repoCount={repoCount}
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
                            const targetBotId =
                              project.default_bot_id || fallbackBotId;
                            if (!targetBotId) {
                              toast.info(t('home.needBot'));
                              return;
                            }
                            void handleCreateChat(targetBotId, project.id);
                          }}
                        />

                        {expanded ? (
                          hasAnyItems ? (
                            <>
                              {projectWorktrees.map((wt) => {
                                const ownerBot = findBot(bots, wt.owner_bot_id);
                                const linked = sessions.find(
                                  (s) => s.worktree_id === wt.id,
                                );
                                return (
                                  <WorktreeRow
                                    key={`proj-wt-${project.id}-${wt.id}`}
                                    worktree={wt}
                                    ownerBotHandle={ownerBot?.handle}
                                    project={project}
                                    linkedSessionId={linked?.id}
                                    context="project"
                                    onHandToBot={(target) => {
                                      setHandoffTarget({
                                        kind: 'worktree',
                                        worktree: target,
                                      });
                                    }}
                                    onEditDetails={(target) => {
                                      void handleOpenEditWorktree(target);
                                    }}
                                    onToggleSleep={(target) => {
                                      void handleToggleWorktreeSleep(target);
                                    }}
                                    onNavigate={onNavigate}
                                  />
                                );
                              })}

                              {projectSessions.map((session) => (
                                <SessionRow
                                  key={`proj-${project.id}-${session.id}`}
                                  session={session}
                                  bot={findBot(bots, session.bot_id)}
                                  project={project}
                                  context="project"
                                  current={isSessionCurrent(session.id)}
                                  onPatchSession={handlePatchSession}
                                  onDelete={handleDeleteSession}
                                  onHandToBot={(target) => {
                                    setHandoffTarget({
                                      kind: 'session',
                                      session: target,
                                    });
                                  }}
                                  onNavigate={onNavigate}
                                />
                              ))}
                            </>
                          ) : (
                            <div className="flex items-center gap-1 px-6 py-1 text-2xs text-muted-foreground">
                              <span>{t('nav.noSessions')}</span>
                              <span aria-hidden>·</span>
                              <button
                                type="button"
                                onClick={() => {
                                  const targetBotId =
                                    project.default_bot_id || fallbackBotId;
                                  if (!targetBotId) {
                                    toast.info(t('home.needBot'));
                                    return;
                                  }
                                  void handleCreateChat(
                                    targetBotId,
                                    project.id,
                                  );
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

      {/* Two-step Bot deletion modal */}
      <DeleteBotDialog
        open={deleteBotTarget !== null}
        onOpenChange={(open) => {
          if (!open) setDeleteBotTarget(null);
        }}
        bot={deleteBotTarget}
        allBots={bots}
        ownedWorktreeCount={
          deleteBotTarget
            ? worktrees.filter((wt) => wt.owner_bot_id === deleteBotTarget.id)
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
        repos={createWtRepos}
        bots={bots}
        onCreate={handleCreateWorktrees}
      />

      {/* Worktree Edit Details dialog */}
      <WorktreeDetailsDialog
        open={editWtTarget !== null}
        onOpenChange={(open) => {
          if (!open) setEditWtTarget(null);
        }}
        worktree={editWtTarget}
        onSave={handleSaveWorktreeDetails}
      />
    </nav>
  );
}

function ProjectRow({
  project,
  defaultBotHandle,
  repoCount,
  expanded,
  onToggle,
  onCreateWorktree,
  onNewChat,
}: {
  project: Project;
  defaultBotHandle?: string;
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
          {project.root_path}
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
            {defaultBotHandle
              ? `${t('nav.newChat')} · @${defaultBotHandle}`
              : t('nav.newChat')}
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
