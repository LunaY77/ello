import {
  useQueryClient,
  type InfiniteData,
  type QueryClient,
} from '@tanstack/react-query';
import {
  Bot as BotIcon,
  FolderPlus,
  Plus,
  Search,
  SlidersHorizontal,
  X,
} from 'lucide-react';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
} from 'react';
import { toast } from 'sonner';

import {
  deleteBotWithPolicy,
  markBotUnreadSessionsRead,
  teardownBotSpaceResources,
} from '../model/bot-delete';
import {
  computeBotAttention,
  computeFolderRollup,
  filterSidebarByQuery,
  moveIdByDelta,
  partitionBotSessions,
  reorderIds,
  sortBots,
  type BotAttentionSummary,
} from '../model/sidebar-state';
import {
  botDisplayName,
  collectOpenBotSessionIds,
  collectSecondaryBotSessionIds,
  findProject,
  getBotSearchableSessions,
  getBotSidebarSessions,
  resolveDelegationSourceBotName,
  sessionDisplayTitle,
} from '../model/workbench-sessions';
import { useWorkbenchWorktreesStore } from '../model/workbench-worktrees';

import { BotFolderRow, InlineFolderCreateRow } from './BotFolderRow';
import { BotRow } from './BotRow';
import { DeleteBotDialog } from './DeleteBotDialog';
import { ResetHomeChatDialog } from './ResetHomeChatDialog';
import {
  SessionHandoverDialog,
  type SessionHandoverPayload,
} from './SessionHandoverDialog';
import { SessionRow, type SessionRowPatch } from './SessionRow';
import { SESSIONS_COPY } from './sessions-copy';
import {
  PauseableUndoToast,
  SidebarDragGhost,
  type SidebarDragGhostData,
} from './SidebarFolderOverlays';

import { CollapsibleRegion } from '@/components/motion';
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { Kbd } from '@/components/ui/kbd';
import { Skeleton } from '@/components/ui/skeleton';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import {
  HostSwitcher,
  invalidateWorkItemQueries,
  queryKeys,
  useBootstrap,
  useBootstrapWorktrees,
  useBotFolders,
  useBots,
  useInbox,
  useProjects,
  useSessions,
  useShell,
  useWorkItems,
} from '@/features/connection';
import { resolveDefaultSessionWorkspace } from '@/features/session';
import { useI18n } from '@/hooks/use-i18n';
import {
  ApiError,
  createIdempotencyKey,
  type Bot,
  type BotFolderListResponse,
  type BotFolderView,
  type BotPage,
  type HomeSessionBusyDetails,
  type Session,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import { navigate, navigateBot, useRoute } from '@/lib/navigation';
import { useDialog, useOverlaysActions } from '@/store/overlays';
import {
  getPrefsActions,
  useCollapsedFolderIds,
  useDndPrefs,
  useManualBotOrder,
  usePinnedBotIds,
  usePrefsActions,
  useSidebarSort,
} from '@/store/prefs';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  useSidebarFilter,
  useSpacesByKey,
  useSplitView,
  useWorkbenchActions,
} from '@/store/workbench';
import { cn } from '@/utils/cn';

interface BusyResetState {
  bot: Bot;
  activeRunCount: number;
  pendingInboxCount: number;
  submitting: boolean;
  error: string | null;
}

interface BotDragState {
  kind: 'bot';
  sourceContainerKey: string;
  draggedBotId: string;
  targetBotId: string | null;
  targetPosition: 'before' | 'after';
  hoverFolderId: string | null;
  hoverUngrouped: boolean;
}

interface FolderDragState {
  kind: 'folder';
  draggedFolderId: string;
  targetFolderId: string | null;
  targetPosition: 'before' | 'after';
}

type ActiveDragState = BotDragState | FolderDragState;

interface PendingNewBotFolder {
  folderId: string;
  knownBotIds: Set<string>;
  createdAt: number;
  /** 弹窗关闭时刻（进入短消费窗口；再次通过非文件夹入口打开或超时即自动清零，防止取消后劫持独立新建 Bot）。 */
  dialogClosedAt: number | null;
}

const AUTO_EXPAND_HOVER_MS = 500;
const BOT_DRAG_THRESHOLD_PX = 5;
const FOLDER_DRAG_THRESHOLD_PX = 6;
const CLICK_SUPPRESS_MS = 180;
const PENDING_NEW_BOT_TTL_MS = 5 * 60 * 1000;
const PENDING_NEW_BOT_CLOSE_GRACE_MS = 2500;
const NEEDS_YOU_WORK_ITEMS_QUERY = {
  status: 'needs_you',
  limit: 200,
} as const;

export interface SidebarProps {
  /** 可选底部槽（历史兼容保留，状态栏由 AppRail + StatusBar 接管）。 */
  footer?: ReactNode;
  /** 窄屏抽屉中：选择会话后关闭抽屉。 */
  onNavigate?: () => void;
  onCollapse?: () => void;
  /** 供 Storybook 覆盖加载态。 */
  loadingOverride?: boolean;
  /** 供 Storybook 覆盖错误态。 */
  errorOverride?: string | null;
  /** 仅用于 Storybook/测试默认展开 Bots 分区头 `+` 下拉菜单。 */
  defaultAddMenuOpen?: boolean;
  /** 仅用于 Storybook/测试默认展示顶部原地新建文件夹输入框。 */
  defaultCreatingFolder?: boolean;
}

function parseBusyDetails(details: unknown): HomeSessionBusyDetails | null {
  if (!details || typeof details !== 'object') return null;
  const record = details as Record<string, unknown>;
  const sessionId =
    typeof record.session_id === 'string' ? record.session_id : '';
  const activeRunId =
    typeof record.active_run_id === 'string' ? record.active_run_id : null;
  const pendingInboxIds = Array.isArray(record.pending_inbox_ids)
    ? record.pending_inbox_ids.filter(
        (item): item is string => typeof item === 'string',
      )
    : [];
  return {
    session_id: sessionId,
    active_run_id: activeRunId,
    pending_inbox_ids: pendingInboxIds,
  };
}

function findBotHomeSession(
  bot: Bot,
  sessions: readonly Session[],
): Session | undefined {
  if (bot.home_session_id) {
    const byId = sessions.find((s) => s.id === bot.home_session_id);
    if (byId) return byId;
  }
  return sessions.find(
    (s) => s.session_kind === 'home' && s.bot_id === bot.id && !s.archived_at,
  );
}

function sortFoldersByPosition(
  items: readonly BotFolderView[],
): BotFolderView[] {
  return [...items].sort(
    (a, b) => a.position - b.position || a.id.localeCompare(b.id),
  );
}

function upsertFolderInCache(
  qc: QueryClient,
  folder: BotFolderView,
): BotFolderListResponse | undefined {
  const prev = qc.getQueryData<BotFolderListResponse>(queryKeys.botFolders());
  qc.setQueryData<BotFolderListResponse>(queryKeys.botFolders(), (cur) => {
    const existing = cur?.items ?? [];
    const found = existing.some((f) => f.id === folder.id);
    const merged = found
      ? existing.map((f) => (f.id === folder.id ? folder : f))
      : [...existing, folder];
    return { items: sortFoldersByPosition(merged) };
  });
  return prev;
}

function patchBotInAllCaches(
  qc: QueryClient,
  botId: string,
  updater: (bot: Bot) => Bot,
): void {
  const queries = qc.getQueriesData<InfiniteData<BotPage>>({
    queryKey: ['bots'],
  });
  for (const [key, data] of queries) {
    if (!data) continue;
    qc.setQueryData<InfiniteData<BotPage>>(key, {
      ...data,
      pages: data.pages.map((page) => ({
        ...page,
        items: page.items.map((bot) => (bot.id === botId ? updater(bot) : bot)),
      })),
    });
  }
}

/**
 * 左侧栏：Bot-First 列表 + 单层轻量 `BotFolderRow` 分类。
 * - 独立 Pinned 置顶区（置顶 Bot 仅在此单份渲染，原文件夹保留 `folder_id` 以便取消置顶自动归回）；
 * - 30px 单层 `BotFolderRow`（`0.0px` 共轴 1px 引导线、CSS Grid 展收、折叠态运行/Needs you/未读聚合、原地新建/重命名）；
 * - 全排序模式支持原生 Pointer Events 拖入/拖出文件夹、折叠悬停 `500ms` 自动展开、文件夹拖拽排序与安全解散撤销 Toast。
 */
export function Sidebar({
  footer: _footer,
  onNavigate,
  onCollapse: _onCollapse,
  loadingOverride = false,
  errorOverride = null,
  defaultAddMenuOpen = false,
  defaultCreatingFolder = false,
}: SidebarProps) {
  const shell = useShell();
  const queryClient = useQueryClient();
  const route = useRoute();
  const { t, pick } = useI18n();

  const split = useSplitView();
  const spacesByKey = useSpacesByKey();
  const sidebarFilter = useSidebarFilter();
  const toggleUnreadFilter = useWorkbenchActions().toggleUnreadFilter;
  const toggleArchivedFilter = useWorkbenchActions().toggleArchivedFilter;
  const activeDialog = useDialog();
  const openDialog = useOverlaysActions().openDialog;

  const sidebarSort = useSidebarSort();
  const setSidebarSort = usePrefsActions().setSidebarSort;
  const pinnedBotIds = usePinnedBotIds();
  const setPinnedBotIds = usePrefsActions().setPinnedBotIds;
  const togglePinnedBot = usePrefsActions().togglePinnedBot;
  const manualBotOrder = useManualBotOrder();
  const setManualBotOrder = usePrefsActions().setManualBotOrder;
  const collapsedFolderIds = useCollapsedFolderIds();
  const toggleFolderCollapsed = usePrefsActions().toggleFolderCollapsed;
  const setFolderCollapsed = usePrefsActions().setFolderCollapsed;
  const dnd = useDndPrefs();

  const wtPrefs = useWorkbenchWorktreesStore((s) => s.prefs);
  const toggleHidePausedBots = useWorkbenchWorktreesStore(
    (s) => s.toggleHidePausedBots,
  );

  const bootstrapQuery = useBootstrap();
  const botsQuery = useBots({ include_paused: true });
  const botFoldersQuery = useBotFolders();
  const projectsQuery = useProjects();
  const sessionsQuery = useSessions({
    include_archived: sidebarFilter.showArchived,
    include_home: true,
    limit: 50,
  });
  const inboxQuery = useInbox({ state: 'pending', limit: 50 });
  const needsYouWorkItemsQuery = useWorkItems(NEEDS_YOU_WORK_ITEMS_QUERY);
  const worktrees = useBootstrapWorktrees();

  const [expandedBots, setExpandedBots] = useState<Record<string, boolean>>({});
  const [expandedOlderByBot, setExpandedOlderByBot] = useState<
    Record<string, boolean>
  >({});
  const [inlineSearchOpen, setInlineSearchOpen] = useState(false);
  const [inlineQuery, setInlineQuery] = useState('');
  const [addMenuOpen, setAddMenuOpen] = useState(defaultAddMenuOpen);
  const inlineInputRef = useRef<HTMLInputElement>(null);

  // 原地新建 / 重命名文件夹状态（零模态框）
  const [creatingFolder, setCreatingFolder] = useState<{
    pendingMoveBotId: string | null;
  } | null>(defaultCreatingFolder ? { pendingMoveBotId: null } : null);
  const [renamingFolderId, setRenamingFolderId] = useState<string | null>(null);

  // 「在此新建 Bot」零耦合绑定（不改动 NewBotDialog.tsx，监听新 Bot 出现后自动 PATCH folder_id）
  const pendingNewBotFolderRef = useRef<PendingNewBotFolder | null>(null);
  const pendingNewBotClearTimerRef = useRef<number | null>(null);
  const prevDialogRef = useRef(activeDialog);

  const clearPendingNewBotFolder = useCallback(() => {
    pendingNewBotFolderRef.current = null;
    if (pendingNewBotClearTimerRef.current !== null) {
      window.clearTimeout(pendingNewBotClearTimerRef.current);
      pendingNewBotClearTimerRef.current = null;
    }
  }, []);

  // Modal states
  const [handoffTarget, setHandoffTarget] = useState<Session | null>(null);
  const [deleteBotTarget, setDeleteBotTarget] = useState<Bot | null>(null);
  const [busyReset, setBusyReset] = useState<BusyResetState | null>(null);

  // Pointer-drag state & refs
  const [dragState, setDragState] = useState<ActiveDragState | null>(null);
  const [ghostData, setGhostData] = useState<SidebarDragGhostData | null>(null);
  const ghostRef = useRef<HTMLDivElement>(null);
  const dragStateRef = useRef<ActiveDragState | null>(null);
  const activeDragCleanupRef = useRef<(() => void) | null>(null);
  const autoExpandTimerRef = useRef<number | null>(null);
  const autoExpandTargetRef = useRef<string | null>(null);

  const clearAutoExpandTimer = useCallback(() => {
    if (autoExpandTimerRef.current !== null) {
      window.clearTimeout(autoExpandTimerRef.current);
      autoExpandTimerRef.current = null;
    }
    autoExpandTargetRef.current = null;
  }, []);

  useEffect(() => {
    return () => {
      clearAutoExpandTimer();
      clearPendingNewBotFolder();
      activeDragCleanupRef.current?.();
      activeDragCleanupRef.current = null;
    };
  }, [clearAutoExpandTimer, clearPendingNewBotFolder]);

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

  useEffect(() => {
    if (inlineSearchOpen) {
      inlineInputRef.current?.focus();
    }
  }, [inlineSearchOpen]);

  const bots = botsQuery.bots;
  const botFolders = useMemo(
    () => sortFoldersByPosition(botFoldersQuery.folders),
    [botFoldersQuery.folders],
  );
  const projects = projectsQuery.projects;
  const sessions = sessionsQuery.sessions;
  const pendingInbox = inboxQuery.items;
  const needsYouWorkItems = needsYouWorkItemsQuery.items;
  const allSessionsLoaded =
    !sessionsQuery.hasNextPage && !sessionsQuery.isLoading;

  const collapsedFolderSet = useMemo(
    () => new Set(collapsedFolderIds),
    [collapsedFolderIds],
  );

  // 首次加载时默认展开第一个可见 Bot
  useEffect(() => {
    const first = bots[0];
    if (!first) return;
    setExpandedBots((prev) =>
      Object.keys(prev).length === 0 ? { [first.id]: true } : prev,
    );
  }, [bots]);

  // 监听 NewBotDialog 关闭与重开：取消/Esc/遮罩关闭后超过短消费窗口或任意外部入口重开时立即清零，杜绝劫持独立新建 Bot
  useEffect(() => {
    const prevDialog = prevDialogRef.current;
    prevDialogRef.current = activeDialog;

    if (prevDialog === 'new-bot' && activeDialog !== 'new-bot') {
      const pending = pendingNewBotFolderRef.current;
      if (pending) {
        pending.dialogClosedAt = Date.now();
        if (pendingNewBotClearTimerRef.current !== null) {
          window.clearTimeout(pendingNewBotClearTimerRef.current);
        }
        pendingNewBotClearTimerRef.current = window.setTimeout(() => {
          pendingNewBotFolderRef.current = null;
          pendingNewBotClearTimerRef.current = null;
        }, PENDING_NEW_BOT_CLOSE_GRACE_MS);
      }
      return;
    }

    if (
      prevDialog !== 'new-bot' &&
      activeDialog === 'new-bot' &&
      pendingNewBotFolderRef.current?.dialogClosedAt !== null
    ) {
      clearPendingNewBotFolder();
    }
  }, [activeDialog, clearPendingNewBotFolder]);

  // 监听从文件夹触发「在此新建 Bot」后的新 Bot 出现，自动归入对应文件夹
  useEffect(() => {
    const pending = pendingNewBotFolderRef.current;
    if (!pending || !shell) return;
    if (Date.now() - pending.createdAt > PENDING_NEW_BOT_TTL_MS) {
      clearPendingNewBotFolder();
      return;
    }
    const newlyCreated = bots.find(
      (b) => !b.archived_at && !pending.knownBotIds.has(b.id),
    );
    if (!newlyCreated) return;
    clearPendingNewBotFolder();
    if (newlyCreated.folder_id === pending.folderId) return;
    setFolderCollapsed(pending.folderId, false);
    patchBotInAllCaches(queryClient, newlyCreated.id, (prev) => ({
      ...prev,
      folder_id: pending.folderId,
      folder_position: 0,
    }));
    void shell.api
      .updateBot(newlyCreated.id, {
        expected_revision: newlyCreated.revision,
        folder_id: pending.folderId,
        folder_position: 0,
      })
      .then(() =>
        Promise.all([
          queryClient.invalidateQueries({ queryKey: queryKeys.bots() }),
          queryClient.invalidateQueries({ queryKey: queryKeys.bootstrap() }),
        ]),
      )
      .catch((error: unknown) => {
        toast.error(describeError(error).text);
        void queryClient.invalidateQueries({ queryKey: queryKeys.bots() });
      });
  }, [bots, clearPendingNewBotFolder, queryClient, setFolderCollapsed, shell]);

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

  const pendingInboxSessionIds = useMemo(() => {
    const ids = new Set<string>();
    for (const item of pendingInbox) {
      if (item.state === 'pending' && item.session_id) {
        ids.add(item.session_id);
      }
    }
    return ids;
  }, [pendingInbox]);

  const activeSessionId = route?.kind === 'session' ? route.sessionId : null;

  const sessionsById = useMemo(() => {
    const map = new Map<string, Session>();
    for (const s of sessions) {
      map.set(s.id, s);
    }
    return map;
  }, [sessions]);

  const botsById = useMemo(() => {
    const map = new Map<string, Bot>();
    for (const b of bots) {
      map.set(b.id, b);
    }
    return map;
  }, [bots]);

  const sessionsByBot = useMemo(() => {
    const map = new Map<string, Session[]>();
    for (const bot of visibleBots) {
      map.set(
        bot.id,
        getBotSidebarSessions(bot.id, sessions, {
          filter: sidebarFilter,
          spaceLayout: spacesByKey[botSpaceKey(bot.id)],
          activeSessionId,
          splitSessionId: split?.sessionId ?? null,
          pendingInboxSessionIds,
        }),
      );
    }
    return map;
  }, [
    activeSessionId,
    pendingInboxSessionIds,
    sessions,
    sidebarFilter,
    spacesByKey,
    split?.sessionId,
    visibleBots,
  ]);

  const searchableSessionsByBot = useMemo(() => {
    const map = new Map<string, Session[]>();
    for (const bot of visibleBots) {
      map.set(
        bot.id,
        getBotSearchableSessions(bot.id, sessions, sidebarFilter),
      );
    }
    return map;
  }, [sessions, sidebarFilter, visibleBots]);

  const attentionByBot = useMemo(() => {
    const map = new Map<string, BotAttentionSummary>();
    for (const bot of visibleBots) {
      const botAllSessions = sessions.filter((s) => s.bot_id === bot.id);
      map.set(
        bot.id,
        computeBotAttention(
          bot,
          botAllSessions,
          pendingInbox,
          dnd,
          needsYouWorkItems,
          { allSessionsLoaded },
        ),
      );
    }
    return map;
  }, [
    allSessionsLoaded,
    dnd,
    needsYouWorkItems,
    pendingInbox,
    sessions,
    visibleBots,
  ]);

  const activeBotId = useMemo(() => {
    if (route?.kind === 'bot') return route.botId;
    if (activeSessionId) {
      const hitSession = sessions.find((s) => s.id === activeSessionId);
      if (hitSession?.bot_id) return hitSession.bot_id;
      const hitBot = visibleBots.find(
        (b) => b.home_session_id === activeSessionId,
      );
      if (hitBot) return hitBot.id;
    }
    return null;
  }, [activeSessionId, route, sessions, visibleBots]);

  const isSessionCurrent = useCallback(
    (sid: string) =>
      (route?.kind === 'session' && route.sessionId === sid) ||
      split?.sessionId === sid,
    [route, split?.sessionId],
  );

  const searchMatch = useMemo(
    () =>
      filterSidebarByQuery(
        visibleBots,
        searchableSessionsByBot,
        botFolders,
        inlineQuery,
        activeSessionId,
      ),
    [
      activeSessionId,
      botFolders,
      inlineQuery,
      searchableSessionsByBot,
      visibleBots,
    ],
  );

  const validFolderIds = useMemo(
    () => new Set(botFolders.map((f) => f.id)),
    [botFolders],
  );

  // 置顶去重集合（单一事实源：置顶 Bot 仅在顶部置顶区渲染 1 份，数据库保留原 folder_id）
  const pinnedSet = useMemo(() => new Set(pinnedBotIds), [pinnedBotIds]);

  const pinnedBots = useMemo(() => {
    const matched = visibleBots.filter(
      (bot) => pinnedSet.has(bot.id) && searchMatch.matchedBotIds.has(bot.id),
    );
    return sortBots(matched, sidebarSort, manualBotOrder, attentionByBot);
  }, [
    attentionByBot,
    manualBotOrder,
    pinnedSet,
    searchMatch.matchedBotIds,
    sidebarSort,
    visibleBots,
  ]);

  const ungroupedBots = useMemo(() => {
    const matched = visibleBots.filter(
      (bot) =>
        !pinnedSet.has(bot.id) &&
        (!bot.folder_id || !validFolderIds.has(bot.folder_id)) &&
        searchMatch.matchedBotIds.has(bot.id),
    );
    return sortBots(matched, sidebarSort, manualBotOrder, attentionByBot);
  }, [
    attentionByBot,
    manualBotOrder,
    pinnedSet,
    searchMatch.matchedBotIds,
    sidebarSort,
    validFolderIds,
    visibleBots,
  ]);

  const refreshAfterMutation = useCallback(async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: queryKeys.bootstrap() }),
      queryClient.invalidateQueries({ queryKey: queryKeys.bots() }),
      queryClient.invalidateQueries({ queryKey: queryKeys.botFolders() }),
      queryClient.invalidateQueries({ queryKey: queryKeys.sessions() }),
    ]);
  }, [queryClient]);

  // --- Bot 操作 ---

  const handleOpenBotHome = useCallback(
    (bot: Bot, options?: { openNeedsYou?: boolean }) => {
      const wb = getWorkbenchActions();
      wb.openHomeTab(bot.id);
      const homeSession = findBotHomeSession(bot, sessions);
      const homeSessionId = homeSession?.id ?? bot.home_session_id ?? null;
      if (homeSessionId) {
        navigate(homeSessionId);
      } else {
        navigateBot(bot.id);
      }
      if (options?.openNeedsYou) {
        // 含待处理项时同步展开右侧栏并切至「主页」Tab，清除旧详情钻取使 Needs you 待办置顶立即可见。
        wb.selectItem(null);
        wb.selectInbox(null);
        wb.setBotDrill(null);
        wb.setInspectorTab('home');
        getPrefsActions().setRightPanelOpen(true);
      }
      onNavigate?.();
    },
    [onNavigate, sessions],
  );

  const handleNewBotChat = useCallback(
    async (bot: Bot) => {
      if (!shell) return;
      const workspace = resolveDefaultSessionWorkspace({ bot, worktrees });
      try {
        const created = await shell.api.createSession({
          bot_id: bot.id,
          project_id: workspace.projectId,
          worktree_id: workspace.worktreeId,
          session_kind: 'project',
          title: '',
        });
        await queryClient.invalidateQueries({ queryKey: queryKeys.sessions() });
        setExpandedBots((prev) => ({ ...prev, [bot.id]: true }));
        getWorkbenchActions().openSessionTab({
          botId: bot.id,
          sessionId: created.id,
          title: created.title || t('nav.newChat'),
        });
        navigate(created.id);
        onNavigate?.();
      } catch (error: unknown) {
        toast.error(describeError(error).text);
      }
    },
    [onNavigate, queryClient, shell, t, worktrees],
  );

  const handleStartFreshHomeChat = useCallback(
    async (bot: Bot) => {
      if (!shell) return;
      try {
        const res = await shell.api.resetBotHomeSession(
          bot.id,
          { force_stop: false },
          undefined,
          createIdempotencyKey(),
        );
        await Promise.all([
          queryClient.invalidateQueries({ queryKey: queryKeys.bots() }),
          queryClient.invalidateQueries({ queryKey: queryKeys.sessions() }),
        ]);
        getWorkbenchActions().openHomeTab(bot.id);
        navigate(res.session.id);
        onNavigate?.();
        toast.success(t('bot.freshHomeDone'));
      } catch (error: unknown) {
        if (
          error instanceof ApiError &&
          error.status === 409 &&
          error.code === 'HOME_SESSION_BUSY'
        ) {
          const parsed = parseBusyDetails(error.details);
          setBusyReset({
            bot,
            activeRunCount: parsed?.active_run_id ? 1 : 0,
            pendingInboxCount: parsed?.pending_inbox_ids.length ?? 0,
            submitting: false,
            error: null,
          });
          return;
        }
        toast.error(describeError(error).text);
      }
    },
    [onNavigate, queryClient, shell, t],
  );

  const handleForceResetHomeChat = useCallback(async () => {
    if (!shell || !busyReset) return;
    setBusyReset((prev) =>
      prev ? { ...prev, submitting: true, error: null } : null,
    );
    try {
      const res = await shell.api.resetBotHomeSession(
        busyReset.bot.id,
        { force_stop: true },
        undefined,
        createIdempotencyKey(),
      );
      setBusyReset(null);
      invalidateWorkItemQueries(queryClient);
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: queryKeys.bots() }),
        queryClient.invalidateQueries({ queryKey: queryKeys.sessions() }),
        queryClient.invalidateQueries({ queryKey: queryKeys.inbox() }),
      ]);
      getWorkbenchActions().openHomeTab(busyReset.bot.id);
      navigate(res.session.id);
      onNavigate?.();
      toast.success(t('bot.freshHomeDone'));
    } catch (error: unknown) {
      const errorText = describeError(error).text;
      setBusyReset((prev) =>
        prev ? { ...prev, submitting: false, error: errorText } : null,
      );
    }
  }, [busyReset, onNavigate, queryClient, shell, t]);

  const handleOpenBotSettings = useCallback((bot: Bot) => {
    navigateBot(bot.id);
    getWorkbenchActions().setInspectorTab('settings');
    getPrefsActions().setRightPanelOpen(true);
  }, []);

  const handleTogglePauseBot = useCallback(
    async (bot: Bot) => {
      if (!shell) return;
      const isPaused = bot.paused || !bot.enabled;
      try {
        if (isPaused) {
          await shell.api.resumeBot(bot.id, bot.revision);
        } else {
          await shell.api.pauseBot(bot.id, bot.revision);
        }
        await refreshAfterMutation();
        const name = botDisplayName(bot);
        toast(
          pick(
            isPaused
              ? SESSIONS_COPY.resumedToast(name)
              : SESSIONS_COPY.pausedToast(name),
          ),
        );
      } catch (error: unknown) {
        toast.error(describeError(error).text);
      }
    },
    [pick, refreshAfterMutation, shell],
  );

  const handleMarkBotRead = useCallback(
    async (bot: Bot) => {
      if (!shell) return;
      try {
        await markBotUnreadSessionsRead(shell.api, bot.id, sessions);
        patchBotInAllCaches(queryClient, bot.id, (prev) => ({
          ...prev,
          runtime_summary: {
            ...prev.runtime_summary,
            unread_session_count: 0,
          },
        }));
        await refreshAfterMutation();
        toast(pick(SESSIONS_COPY.botMarkedReadToast(botDisplayName(bot))));
      } catch (error: unknown) {
        toast.error(describeError(error).text);
      }
    },
    [pick, queryClient, refreshAfterMutation, sessions, shell],
  );

  const handleToggleMuteBot = useCallback(
    async (bot: Bot) => {
      if (!shell) return;
      try {
        if (bot.muted) {
          await shell.api.unmuteBot(bot.id, bot.revision);
        } else {
          await shell.api.muteBot(bot.id, bot.revision);
        }
        await refreshAfterMutation();
        toast(t(bot.muted ? 'session.mutedOff' : 'session.mutedOn'));
      } catch (error: unknown) {
        toast.error(describeError(error).text);
      }
    },
    [refreshAfterMutation, shell, t],
  );

  // --- Bot 文件夹分类操作（/v1/bot-folders + PATCH /v1/bots/{id}） ---

  const handleStartInlineCreateFolder = useCallback(
    (pendingMoveBotId: string | null = null) => {
      setRenamingFolderId(null);
      setCreatingFolder({ pendingMoveBotId });
    },
    [],
  );

  const handleCommitInlineCreateFolder = useCallback(
    async (name: string) => {
      const pendingMoveBotId = creatingFolder?.pendingMoveBotId ?? null;
      setCreatingFolder(null);
      if (!shell) return;
      const moveBotIds = pendingMoveBotId ? [pendingMoveBotId] : [];
      try {
        const created = await shell.api.createBotFolder({
          name,
          position: 0,
          bot_ids: moveBotIds,
        });
        setFolderCollapsed(created.id, false);
        if (pendingMoveBotId && pinnedSet.has(pendingMoveBotId)) {
          setPinnedBotIds(pinnedBotIds.filter((id) => id !== pendingMoveBotId));
        }
        await refreshAfterMutation();
        if (pendingMoveBotId) {
          const movedBot = bots.find((b) => b.id === pendingMoveBotId);
          if (movedBot) {
            toast(
              t('bot.movedToFolderToast', {
                bot: botDisplayName(movedBot),
                folder: created.name,
              }),
            );
          }
        }
      } catch (error: unknown) {
        toast.error(describeError(error).text);
      }
    },
    [
      bots,
      creatingFolder?.pendingMoveBotId,
      pinnedBotIds,
      pinnedSet,
      refreshAfterMutation,
      setFolderCollapsed,
      setPinnedBotIds,
      shell,
      t,
    ],
  );

  const handleCommitRenameFolder = useCallback(
    async (folder: BotFolderView, nextName: string) => {
      setRenamingFolderId(null);
      if (!shell || nextName === folder.name) return;
      const prevCache = upsertFolderInCache(queryClient, {
        ...folder,
        name: nextName,
      });
      try {
        const updated = await shell.api.updateBotFolder(folder.id, {
          name: nextName,
          expected_revision: folder.revision,
        });
        upsertFolderInCache(queryClient, updated);
      } catch (error: unknown) {
        if (prevCache) {
          queryClient.setQueryData(queryKeys.botFolders(), prevCache);
        } else {
          void queryClient.invalidateQueries({
            queryKey: queryKeys.botFolders(),
          });
        }
        toast.error(describeError(error).text);
      }
    },
    [queryClient, shell],
  );

  const handleNewBotInFolder = useCallback(
    (folderId: string) => {
      clearPendingNewBotFolder();
      pendingNewBotFolderRef.current = {
        folderId,
        knownBotIds: new Set(bots.map((b) => b.id)),
        createdAt: Date.now(),
        dialogClosedAt: null,
      };
      openDialog('new-bot');
    },
    [bots, clearPendingNewBotFolder, openDialog],
  );

  const handleMoveBotToFolder = useCallback(
    async (
      bot: Bot,
      targetFolderId: string | null,
      options?: { unpinIfPinned?: boolean; silentIfSame?: boolean },
    ) => {
      if (!shell) return;
      const currentFolderId = bot.folder_id ?? null;
      const wasPinned = pinnedSet.has(bot.id);

      // Owner 拍板规则：拖入文件夹自动解除置顶
      if (targetFolderId && options?.unpinIfPinned && wasPinned) {
        setPinnedBotIds(pinnedBotIds.filter((id) => id !== bot.id));
      }

      if (currentFolderId === targetFolderId) {
        if (options?.silentIfSame) return;
        return;
      }

      const prevFolderId = currentFolderId;
      const prevFolderPos = bot.folder_position;
      const nextPos = targetFolderId
        ? visibleBots.filter((b) => b.folder_id === targetFolderId).length
        : 0;

      patchBotInAllCaches(queryClient, bot.id, (prev) => ({
        ...prev,
        folder_id: targetFolderId,
        folder_position: nextPos,
      }));
      if (targetFolderId) {
        setFolderCollapsed(targetFolderId, false);
      }

      try {
        const updated = await shell.api.updateBot(bot.id, {
          expected_revision: bot.revision,
          folder_id: targetFolderId,
          folder_position: nextPos,
        });
        patchBotInAllCaches(queryClient, bot.id, () => updated);
        void queryClient.invalidateQueries({ queryKey: queryKeys.bootstrap() });
        if (targetFolderId) {
          const targetFolder = botFolders.find((f) => f.id === targetFolderId);
          if (targetFolder) {
            toast(
              t('bot.movedToFolderToast', {
                bot: botDisplayName(bot),
                folder: targetFolder.name,
              }),
            );
          }
        } else {
          toast(
            t('bot.removedFromFolderToast', {
              bot: botDisplayName(bot),
            }),
          );
        }
      } catch (error: unknown) {
        patchBotInAllCaches(queryClient, bot.id, (prev) => ({
          ...prev,
          folder_id: prevFolderId,
          folder_position: prevFolderPos,
        }));
        void queryClient.invalidateQueries({ queryKey: queryKeys.bots() });
        toast.error(describeError(error).text);
      }
    },
    [
      botFolders,
      pinnedBotIds,
      pinnedSet,
      queryClient,
      setFolderCollapsed,
      setPinnedBotIds,
      shell,
      t,
      visibleBots,
    ],
  );

  const handleMarkFolderRead = useCallback(
    async (folder: BotFolderView) => {
      if (!shell) return;
      const folderMembers = bots.filter(
        (b) => !b.archived_at && b.folder_id === folder.id,
      );
      const hasPinnedMember = folderMembers.some((b) => pinnedSet.has(b.id));
      try {
        if (hasPinnedMember) {
          const unpinnedMembers = folderMembers.filter(
            (b) => !pinnedSet.has(b.id),
          );
          await Promise.all(
            unpinnedMembers.map((member) =>
              markBotUnreadSessionsRead(shell.api, member.id, sessions),
            ),
          );
          for (const member of unpinnedMembers) {
            patchBotInAllCaches(queryClient, member.id, (prev) => ({
              ...prev,
              runtime_summary: {
                ...prev.runtime_summary,
                unread_session_count: 0,
              },
            }));
          }
        } else {
          await shell.api.markBotFolderRead(folder.id);
        }
        await refreshAfterMutation();
        toast(t('folder.markedReadToast', { name: folder.name }));
      } catch (error: unknown) {
        toast.error(describeError(error).text);
      }
    },
    [bots, pinnedSet, queryClient, refreshAfterMutation, sessions, shell, t],
  );

  const handleUngroupFolder = useCallback(
    async (folder: BotFolderView) => {
      if (!shell) return;
      const memberBotIds = bots
        .filter((b) => !b.archived_at && b.folder_id === folder.id)
        .sort((a, b) => a.folder_position - b.folder_position)
        .map((b) => b.id);
      const snapshot = {
        name: folder.name,
        position: folder.position,
        memberBotIds,
      };
      const prevFoldersCache = queryClient.getQueryData<BotFolderListResponse>(
        queryKeys.botFolders(),
      );

      // 乐观移除文件夹并释放全部成员 Bot 回未分组（0 Bot 删除）
      queryClient.setQueryData<BotFolderListResponse>(
        queryKeys.botFolders(),
        (cur) =>
          cur
            ? { items: cur.items.filter((item) => item.id !== folder.id) }
            : cur,
      );
      for (const bid of memberBotIds) {
        patchBotInAllCaches(queryClient, bid, (prev) => ({
          ...prev,
          folder_id: null,
          folder_position: 0,
        }));
      }
      setFolderCollapsed(folder.id, false);

      try {
        await shell.api.deleteBotFolder(folder.id);
        void refreshAfterMutation();
        toast.custom(
          (toastId) => (
            <PauseableUndoToast
              toastId={toastId}
              message={t('folder.ungroupedToast', { name: snapshot.name })}
              undoLabel={t('folder.undo')}
              durationMs={4800}
              onUndo={async () => {
                try {
                  const restored = await shell.api.createBotFolder({
                    name: snapshot.name,
                    position: snapshot.position,
                    bot_ids: snapshot.memberBotIds,
                  });
                  setFolderCollapsed(restored.id, false);
                  await refreshAfterMutation();
                } catch (undoErr: unknown) {
                  toast.error(describeError(undoErr).text);
                }
              }}
            />
          ),
          { duration: Infinity },
        );
      } catch (error: unknown) {
        if (prevFoldersCache) {
          queryClient.setQueryData(queryKeys.botFolders(), prevFoldersCache);
        }
        await refreshAfterMutation();
        toast.error(describeError(error).text);
      }
    },
    [bots, queryClient, refreshAfterMutation, setFolderCollapsed, shell, t],
  );

  const handleReorderFolders = useCallback(
    async (orderedIds: string[]) => {
      if (!shell) return;
      const prevCache = queryClient.getQueryData<BotFolderListResponse>(
        queryKeys.botFolders(),
      );
      const byId = new Map(botFolders.map((f) => [f.id, f]));
      const nextItems = orderedIds
        .map((id, idx) => {
          const item = byId.get(id);
          return item ? { ...item, position: idx } : null;
        })
        .filter((f): f is BotFolderView => f !== null);
      queryClient.setQueryData<BotFolderListResponse>(queryKeys.botFolders(), {
        items: nextItems,
      });

      try {
        const res = await shell.api.reorderBotFolders({
          ordered_ids: orderedIds,
        });
        queryClient.setQueryData<BotFolderListResponse>(
          queryKeys.botFolders(),
          res,
        );
      } catch (error: unknown) {
        if (prevCache) {
          queryClient.setQueryData(queryKeys.botFolders(), prevCache);
        } else {
          void queryClient.invalidateQueries({
            queryKey: queryKeys.botFolders(),
          });
        }
        toast.error(describeError(error).text);
      }
    },
    [botFolders, queryClient, shell],
  );

  // --- Pointer Events 原生跟手拖拽（Bot 跨文件夹归类 + Manual 同级排序 + 文件夹重排） ---

  const commitManualContainerOrder = useCallback(
    (containerKey: string, nextIds: string[]) => {
      const inContainer = new Set(nextIds);
      const others = manualBotOrder.filter((id) => !inContainer.has(id));
      setManualBotOrder([...nextIds, ...others]);

      // 文件夹内手动排序时同步落盘 folder_position
      if (containerKey.startsWith('folder:') && shell) {
        nextIds.forEach((bid, idx) => {
          const bot = visibleBots.find((b) => b.id === bid);
          if (!bot || bot.folder_position === idx) return;
          patchBotInAllCaches(queryClient, bid, (prev) => ({
            ...prev,
            folder_position: idx,
          }));
          void shell.api
            .updateBot(bid, {
              expected_revision: bot.revision,
              folder_position: idx,
            })
            .catch(() => {
              void queryClient.invalidateQueries({
                queryKey: queryKeys.bots(),
              });
            });
        });
      }
    },
    [manualBotOrder, queryClient, setManualBotOrder, shell, visibleBots],
  );

  const installTrailingClickSuppression = useCallback(() => {
    const suppressClick = (clickEvent: MouseEvent) => {
      clickEvent.preventDefault();
      clickEvent.stopPropagation();
    };
    window.addEventListener('click', suppressClick, {
      capture: true,
      once: true,
    });
    const timer = window.setTimeout(() => {
      window.removeEventListener('click', suppressClick, true);
    }, CLICK_SUPPRESS_MS);
    activeDragCleanupRef.current = () => {
      window.clearTimeout(timer);
      window.removeEventListener('click', suppressClick, true);
    };
  }, []);

  const handleBotPointerDown = useCallback(
    (
      containerKey: string,
      bot: Bot,
      siblingIds: string[],
      event: ReactPointerEvent<HTMLDivElement>,
    ) => {
      if (event.button !== 0) return;
      const target = event.target as HTMLElement;
      if (target.closest('a, input, [role="menuitem"], [data-no-drag]')) return;

      activeDragCleanupRef.current?.();
      clearAutoExpandTimer();

      const startX = event.clientX;
      const startY = event.clientY;
      let started = false;
      const allowManualReorder = sidebarSort === 'manual';

      const handleMove = (moveEvent: PointerEvent) => {
        const dx = moveEvent.clientX - startX;
        const dy = moveEvent.clientY - startY;
        if (!started && Math.hypot(dx, dy) < BOT_DRAG_THRESHOLD_PX) return;
        if (!started) {
          started = true;
          setGhostData({
            kind: 'bot',
            bot,
            displayName: botDisplayName(bot),
          });
        }
        if (ghostRef.current) {
          ghostRef.current.style.transform = `translate3d(${String(moveEvent.clientX + 12)}px, ${String(moveEvent.clientY - 17)}px, 0)`;
        }

        const hitEl =
          typeof document.elementFromPoint === 'function'
            ? document.elementFromPoint(moveEvent.clientX, moveEvent.clientY)
            : null;
        const folderBlock = hitEl?.closest<HTMLElement>(
          '[data-folder-block-id]',
        );
        const hoverFolderId = folderBlock?.dataset.folderBlockId ?? null;
        const ungroupedZone = hitEl?.closest<HTMLElement>(
          '[data-ungrouped-zone="true"]',
        );
        const hoverUngrouped = !hoverFolderId && Boolean(ungroupedZone);

        // 悬停折叠态文件夹连续 500ms 自动展开
        if (hoverFolderId && folderBlock?.dataset.folderExpanded === 'false') {
          if (autoExpandTargetRef.current !== hoverFolderId) {
            clearAutoExpandTimer();
            autoExpandTargetRef.current = hoverFolderId;
            autoExpandTimerRef.current = window.setTimeout(() => {
              setFolderCollapsed(hoverFolderId, false);
              autoExpandTimerRef.current = null;
              autoExpandTargetRef.current = null;
            }, AUTO_EXPAND_HOVER_MS);
          }
        } else {
          clearAutoExpandTimer();
        }

        const hoveredBot = hitEl?.closest<HTMLElement>('[data-bot-id]');
        const hoveredBotId = hoveredBot?.dataset.botId ?? null;
        const isSiblingTarget =
          allowManualReorder &&
          Boolean(
            hoveredBot && hoveredBotId && siblingIds.includes(hoveredBotId),
          );
        const targetPosition: 'before' | 'after' =
          isSiblingTarget && hoveredBot
            ? moveEvent.clientY <
              hoveredBot.getBoundingClientRect().top +
                hoveredBot.getBoundingClientRect().height / 2
              ? 'before'
              : 'after'
            : 'after';

        const nextDrag: BotDragState = {
          kind: 'bot',
          sourceContainerKey: containerKey,
          draggedBotId: bot.id,
          targetBotId: isSiblingTarget ? hoveredBotId : null,
          targetPosition,
          hoverFolderId,
          hoverUngrouped,
        };
        dragStateRef.current = nextDrag;
        setDragState(nextDrag);
      };

      const cleanupListeners = () => {
        clearAutoExpandTimer();
        window.removeEventListener('pointermove', handleMove);
        window.removeEventListener('pointerup', handleUp);
        window.removeEventListener('pointercancel', handleCancel);
      };

      const handleCancel = () => {
        cleanupListeners();
        activeDragCleanupRef.current = null;
        dragStateRef.current = null;
        setDragState(null);
        setGhostData(null);
      };

      const handleUp = () => {
        cleanupListeners();
        activeDragCleanupRef.current = null;
        const finalDrag = dragStateRef.current;
        dragStateRef.current = null;
        setDragState(null);
        setGhostData(null);

        if (started) {
          installTrailingClickSuppression();
        }

        if (!finalDrag || finalDrag.kind !== 'bot') return;

        // 1. 拖入任意文件夹（自动解除置顶）
        if (finalDrag.hoverFolderId) {
          const isSameFolder =
            (bot.folder_id ?? null) === finalDrag.hoverFolderId &&
            !pinnedSet.has(bot.id);
          if (!isSameFolder) {
            void handleMoveBotToFolder(bot, finalDrag.hoverFolderId, {
              unpinIfPinned: true,
              silentIfSame: true,
            });
            return;
          }
        }

        // 2. 拖回底部未分组区
        if (finalDrag.hoverUngrouped && (bot.folder_id ?? null) !== null) {
          void handleMoveBotToFolder(bot, null);
          return;
        }

        // 3. Manual 模式同级排序
        if (
          allowManualReorder &&
          finalDrag.targetBotId &&
          finalDrag.targetBotId !== finalDrag.draggedBotId
        ) {
          const reordered = reorderIds(
            siblingIds,
            finalDrag.draggedBotId,
            finalDrag.targetBotId,
            finalDrag.targetPosition,
          );
          commitManualContainerOrder(finalDrag.sourceContainerKey, reordered);
        }
      };

      activeDragCleanupRef.current = cleanupListeners;
      window.addEventListener('pointermove', handleMove);
      window.addEventListener('pointerup', handleUp);
      window.addEventListener('pointercancel', handleCancel);
    },
    [
      clearAutoExpandTimer,
      commitManualContainerOrder,
      handleMoveBotToFolder,
      installTrailingClickSuppression,
      pinnedSet,
      setFolderCollapsed,
      sidebarSort,
    ],
  );

  const handleFolderPointerDown = useCallback(
    (folder: BotFolderView, event: ReactPointerEvent<HTMLDivElement>) => {
      if (event.button !== 0) return;
      const target = event.target as HTMLElement;
      if (target.closest('a, input, [role="menuitem"], [data-no-drag]')) {
        return;
      }

      activeDragCleanupRef.current?.();
      clearAutoExpandTimer();

      const startX = event.clientX;
      const startY = event.clientY;
      let started = false;
      const orderedFolderIds = botFolders.map((f) => f.id);

      const handleMove = (moveEvent: PointerEvent) => {
        const dx = moveEvent.clientX - startX;
        const dy = moveEvent.clientY - startY;
        if (!started && Math.hypot(dx, dy) < FOLDER_DRAG_THRESHOLD_PX) return;
        if (!started) {
          started = true;
          setGhostData({ kind: 'folder', name: folder.name });
        }
        if (ghostRef.current) {
          ghostRef.current.style.transform = `translate3d(${String(moveEvent.clientX + 12)}px, ${String(moveEvent.clientY - 17)}px, 0)`;
        }

        const hitEl =
          typeof document.elementFromPoint === 'function'
            ? document.elementFromPoint(moveEvent.clientX, moveEvent.clientY)
            : null;
        const hoveredBlock = hitEl?.closest<HTMLElement>(
          '[data-folder-block-id]',
        );
        const targetFolderId = hoveredBlock?.dataset.folderBlockId ?? null;
        const targetPosition: 'before' | 'after' = hoveredBlock
          ? moveEvent.clientY <
            hoveredBlock.getBoundingClientRect().top +
              hoveredBlock.getBoundingClientRect().height / 2
            ? 'before'
            : 'after'
          : 'after';

        const nextDrag: FolderDragState = {
          kind: 'folder',
          draggedFolderId: folder.id,
          targetFolderId,
          targetPosition,
        };
        dragStateRef.current = nextDrag;
        setDragState(nextDrag);
      };

      const cleanupListeners = () => {
        window.removeEventListener('pointermove', handleMove);
        window.removeEventListener('pointerup', handleUp);
        window.removeEventListener('pointercancel', handleCancel);
      };

      const handleCancel = () => {
        cleanupListeners();
        activeDragCleanupRef.current = null;
        dragStateRef.current = null;
        setDragState(null);
        setGhostData(null);
      };

      const handleUp = () => {
        cleanupListeners();
        activeDragCleanupRef.current = null;
        const finalDrag = dragStateRef.current;
        dragStateRef.current = null;
        setDragState(null);
        setGhostData(null);

        if (started) {
          installTrailingClickSuppression();
        }

        if (
          finalDrag &&
          finalDrag.kind === 'folder' &&
          finalDrag.targetFolderId &&
          finalDrag.targetFolderId !== finalDrag.draggedFolderId
        ) {
          const reordered = reorderIds(
            orderedFolderIds,
            finalDrag.draggedFolderId,
            finalDrag.targetFolderId,
            finalDrag.targetPosition,
          );
          if (reordered.some((id, idx) => id !== orderedFolderIds[idx])) {
            void handleReorderFolders(reordered);
          }
        }
      };

      activeDragCleanupRef.current = cleanupListeners;
      window.addEventListener('pointermove', handleMove);
      window.addEventListener('pointerup', handleUp);
      window.addEventListener('pointercancel', handleCancel);
    },
    [
      botFolders,
      clearAutoExpandTimer,
      handleReorderFolders,
      installTrailingClickSuppression,
    ],
  );

  // --- 会话操作 ---

  const handlePatchSession = useCallback(
    async (session: Session, patch: SessionRowPatch) => {
      if (!shell) return;
      await shell.api.patchSession(session.id, {
        ...patch,
        expected_revision: session.revision,
      });
      const invalidations: Promise<unknown>[] = [
        queryClient.invalidateQueries({ queryKey: queryKeys.sessions() }),
      ];
      if (
        patch.mark_read_seq !== undefined ||
        patch.muted !== undefined ||
        patch.archived !== undefined
      ) {
        invalidations.push(
          queryClient.invalidateQueries({ queryKey: queryKeys.bots() }),
        );
      }
      await Promise.all(invalidations);
    },
    [queryClient, shell],
  );

  const handleDeleteSession = useCallback(
    async (sid: string) => {
      if (!shell) return;
      await shell.api.deleteSession(sid);
      await queryClient.invalidateQueries({ queryKey: queryKeys.sessions() });
    },
    [queryClient, shell],
  );

  const handleConfirmHandoff = useCallback(
    async (payload: SessionHandoverPayload) => {
      if (!shell || !handoffTarget) return;
      const targetBot = bots.find((b) => b.id === payload.targetBotId);
      const res = await shell.api.handoverSession(handoffTarget.id, {
        target_bot_id: payload.targetBotId,
        handoff_strategy: payload.strategy,
        harness_policy: 'fork_new_session',
        transfer_worktree: true,
        auto_start_run: true,
        instruction: payload.note.trim() || null,
        expected_revision: handoffTarget.revision,
      });
      queryClient.setQueryData(queryKeys.session(res.session.id), res.session);
      getWorkbenchActions().openSessionTab({
        botId: res.target_bot_id,
        sessionId: res.session.id,
        title: res.session.title || t('nav.newChat'),
      });
      navigate(res.session.id);
      onNavigate?.();
      setHandoffTarget(null);
      await refreshAfterMutation();
      if (targetBot) {
        toast.success(
          t('bot.handToBotDone', {
            name: targetBot.name,
          }),
        );
      }
    },
    [
      bots,
      handoffTarget,
      onNavigate,
      queryClient,
      refreshAfterMutation,
      shell,
      t,
    ],
  );

  const handleHardDeleteBot = useCallback(
    async (botId: string, reassignToBotId: string) => {
      if (!shell) return;
      const target = bots.find((b) => b.id === botId);
      await deleteBotWithPolicy(shell.api, botId, reassignToBotId);
      teardownBotSpaceResources(botId, shell.api);
      await refreshAfterMutation();
      if (target) {
        const deletedName = botDisplayName(target);
        if (reassignToBotId) {
          const reassignTarget = bots.find((b) => b.id === reassignToBotId);
          toast(
            pick(
              SESSIONS_COPY.deletedReassignToast(
                deletedName,
                reassignTarget
                  ? botDisplayName(reassignTarget)
                  : reassignToBotId,
              ),
            ),
          );
        } else {
          toast(pick(SESSIONS_COPY.deletedOrphanToast(deletedName)));
        }
      }
      setDeleteBotTarget(null);
    },
    [bots, pick, refreshAfterMutation, shell],
  );

  const handleOpenSessionInWorkspace = useCallback(
    (bot: Bot, targetSession: Session) => {
      if (targetSession.session_kind === 'home') {
        getWorkbenchActions().openHomeTab(bot.id);
        return;
      }
      const spaceKey = botSpaceKey(bot.id);
      const layout = getWorkbenchState().spacesByKey[spaceKey];
      const existingSecTab = layout?.secondary?.tabs.find(
        (tab) => tab.kind === 'session' && tab.sessionId === targetSession.id,
      );
      if (existingSecTab) {
        getWorkbenchActions().selectSpaceTab(
          spaceKey,
          'secondary',
          existingSecTab.id,
        );
        return;
      }
      getWorkbenchActions().openSessionTab({
        botId: bot.id,
        sessionId: targetSession.id,
        title: sessionDisplayTitle(targetSession, t('nav.newChat')),
      });
    },
    [t],
  );

  // 渲染单个 Bot 及其显式 Home 首行与工作区打开/活跃委派会话列表
  const renderBotBlock = (
    bot: Bot,
    containerKey: string,
    siblingIds: string[],
    currentFolderId: string | null,
  ) => {
    const inFolder = currentFolderId !== null;
    const homeSession = findBotHomeSession(bot, sessions);
    const spaceLayout = spacesByKey[botSpaceKey(bot.id)];
    const openTabSessionIds = collectOpenBotSessionIds(spaceLayout);
    const secondarySessionIds = collectSecondaryBotSessionIds(spaceLayout);

    const botSessionsAll = sessionsByBot.get(bot.id) ?? [];
    const botSearchableAll = searchableSessionsByBot.get(bot.id) ?? [];
    const matchedSessionIds = searchMatch.matchedSessionIdsByBot.get(bot.id);
    const botSessionsFiltered = (
      searchMatch.active && matchedSessionIds && matchedSessionIds.size > 0
        ? botSearchableAll.filter((s) => matchedSessionIds.has(s.id))
        : botSessionsAll
    ).filter((s) => s.id !== homeSession?.id);

    const isHomeRoute =
      route?.kind === 'bot'
        ? route.botId === bot.id
        : Boolean(
            bot.home_session_id && isSessionCurrent(bot.home_session_id),
          ) || Boolean(homeSession && isSessionCurrent(homeSession.id));

    const showHomeRow =
      homeSession !== undefined &&
      (!sidebarFilter.unreadOnly ||
        homeSession.unread_count > 0 ||
        isHomeRoute) &&
      !(
        searchMatch.active &&
        matchedSessionIds &&
        matchedSessionIds.size > 0 &&
        !matchedSessionIds.has(homeSession.id)
      );

    const { visible: visibleSessions, older: olderSessions } =
      partitionBotSessions(
        botSessionsFiltered,
        activeSessionId,
        undefined,
        pendingInboxSessionIds,
        openTabSessionIds,
      );

    const childCount = (showHomeRow ? 1 : 0) + botSessionsFiltered.length;
    const isExpanded =
      searchMatch.forceExpandedBotIds.has(bot.id) ||
      Boolean(expandedBots[bot.id]);
    const showOlder =
      searchMatch.forceExpandedOlderBotIds.has(bot.id) ||
      Boolean(expandedOlderByBot[bot.id]);

    const visibleHomeSession = showHomeRow ? homeSession : undefined;
    const homeRowVisible = isExpanded && visibleHomeSession !== undefined;
    const botRowCurrent = isHomeRoute && !homeRowVisible;
    const homeRowCurrent = isHomeRoute && homeRowVisible;

    const attention = attentionByBot.get(bot.id) ?? {
      needsYouCount: 0,
      isRunning: false,
      unreadCount: 0,
      lastActiveAt: bot.updated_at,
      latestPreview: null,
      avatarStatus: 'none' as const,
    };

    const dropIndicator =
      dragState?.kind === 'bot' &&
      dragState.sourceContainerKey === containerKey &&
      dragState.targetBotId === bot.id &&
      dragState.draggedBotId !== bot.id
        ? dragState.targetPosition
        : null;

    const sessionsToRender = showOlder
      ? [...visibleSessions, ...olderSessions]
      : visibleSessions;

    return (
      <div key={`${containerKey}:${bot.id}`} className="mb-0.5">
        <BotRow
          bot={bot}
          current={botRowCurrent}
          childCount={childCount}
          expanded={isExpanded}
          pinned={pinnedSet.has(bot.id)}
          dndEnabled={dnd.enabled}
          attention={attention}
          folders={botFolders}
          currentFolderId={bot.folder_id ?? null}
          inFolder={inFolder}
          manualSortable={sidebarSort === 'manual'}
          isDragging={
            dragState?.kind === 'bot' && dragState.draggedBotId === bot.id
          }
          dropIndicator={dropIndicator}
          onDragPointerDown={(event) => {
            handleBotPointerDown(containerKey, bot, siblingIds, event);
          }}
          onMoveByKeyboard={(delta) => {
            const next = moveIdByDelta(siblingIds, bot.id, delta);
            commitManualContainerOrder(containerKey, next);
          }}
          onToggle={() => {
            setExpandedBots((prev) => ({
              ...prev,
              [bot.id]: !prev[bot.id],
            }));
          }}
          onOpenHome={() => {
            handleOpenBotHome(bot, {
              openNeedsYou: attention.needsYouCount > 0,
            });
          }}
          onNewChat={() => {
            void handleNewBotChat(bot);
          }}
          onStartFreshHomeChat={() => {
            void handleStartFreshHomeChat(bot);
          }}
          onTogglePin={() => {
            togglePinnedBot(bot.id);
          }}
          onMoveToFolder={(folderId) => {
            void handleMoveBotToFolder(bot, folderId, {
              unpinIfPinned: Boolean(folderId),
            });
          }}
          onNewFolderAndMove={() => {
            handleStartInlineCreateFolder(bot.id);
          }}
          onOpenSettings={() => {
            handleOpenBotSettings(bot);
          }}
          onMarkAllRead={() => {
            void handleMarkBotRead(bot);
          }}
          onTogglePause={() => {
            void handleTogglePauseBot(bot);
          }}
          onToggleMute={() => {
            void handleToggleMuteBot(bot);
          }}
          onDeleteBot={() => {
            setDeleteBotTarget(bot);
          }}
        />

        {childCount > 0 ? (
          <CollapsibleRegion
            open={isExpanded}
            slot="bot-children-region"
            testId={`bot-children-${bot.id}`}
          >
            <div
              data-slot="bot-children-list"
              className={
                inFolder
                  ? 'mt-0.5 mb-0.5 space-y-px'
                  : 'mt-0.5 mb-1 ml-[9.5px] space-y-px border-l border-border pl-[6px]'
              }
            >
              {visibleHomeSession ? (
                <SessionRow
                  key={visibleHomeSession.id}
                  session={visibleHomeSession}
                  bot={bot}
                  project={findProject(projects, visibleHomeSession.project_id)}
                  context="bot"
                  inFolder={inFolder}
                  current={homeRowCurrent}
                  hasPendingInbox={pendingInboxSessionIds.has(
                    visibleHomeSession.id,
                  )}
                  onPatchSession={handlePatchSession}
                  onDelete={handleDeleteSession}
                  onStartFreshHomeChat={() => {
                    void handleStartFreshHomeChat(bot);
                  }}
                  onHandToBot={(targetSession) => {
                    setHandoffTarget(targetSession);
                  }}
                  onOpenSession={(targetSession) => {
                    handleOpenSessionInWorkspace(bot, targetSession);
                  }}
                  onNavigate={onNavigate}
                />
              ) : null}

              {sessionsToRender.map((session) => (
                <SessionRow
                  key={session.id}
                  session={session}
                  bot={bot}
                  project={findProject(projects, session.project_id)}
                  context="bot"
                  inFolder={inFolder}
                  current={isSessionCurrent(session.id)}
                  hasPendingInbox={pendingInboxSessionIds.has(session.id)}
                  delegationSourceBotName={resolveDelegationSourceBotName(
                    session,
                    sessionsById,
                    botsById,
                  )}
                  inSecondarySplit={secondarySessionIds.has(session.id)}
                  onPatchSession={handlePatchSession}
                  onDelete={handleDeleteSession}
                  onHandToBot={(targetSession) => {
                    setHandoffTarget(targetSession);
                  }}
                  onOpenSession={(targetSession) => {
                    handleOpenSessionInWorkspace(bot, targetSession);
                  }}
                  onNavigate={onNavigate}
                />
              ))}

              {olderSessions.length > 0 &&
              !searchMatch.forceExpandedOlderBotIds.has(bot.id) ? (
                <button
                  type="button"
                  onClick={() => {
                    setExpandedOlderByBot((prev) => ({
                      ...prev,
                      [bot.id]: !prev[bot.id],
                    }));
                  }}
                  className={cn(
                    'flex h-6 w-full items-center rounded-[6px] pr-[6px] text-left text-[11px] text-muted-foreground transition-colors hover:bg-accent/50 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring',
                    inFolder ? 'pl-[14px]' : 'pl-2',
                  )}
                >
                  {showOlder
                    ? t('sidebar.hideOlder')
                    : t('sidebar.showOlder', {
                        count: String(olderSessions.length),
                      })}
                </button>
              ) : null}
            </div>
          </CollapsibleRegion>
        ) : null}
      </div>
    );
  };

  const isLoading =
    loadingOverride ||
    ((shell === null || bootstrapQuery.isLoading || botsQuery.isLoading) &&
      bots.length === 0);
  const errorMessage =
    errorOverride ??
    (botsQuery.isError && bots.length === 0
      ? describeError(botsQuery.error).text
      : null);

  const hasVisibleMatches =
    pinnedBots.length > 0 ||
    ungroupedBots.length > 0 ||
    botFolders.some(
      (folder) =>
        searchMatch.matchedFolderIds.has(folder.id) ||
        visibleBots.some(
          (b) =>
            b.folder_id === folder.id &&
            !pinnedSet.has(b.id) &&
            searchMatch.matchedBotIds.has(b.id),
        ),
    );

  const isDraggingBotFromFolder =
    dragState?.kind === 'bot' &&
    dragState.sourceContainerKey.startsWith('folder:');

  return (
    <nav
      aria-label={t('nav.bots')}
      data-slot="sidebar"
      className="flex h-full min-h-0 flex-col bg-sidebar text-sidebar-foreground select-none"
    >
      {/* 顶部 Search 触发条（唤起 ⌘K） */}
      <div className="shrink-0 px-2 pt-2 pb-1.5">
        <button
          type="button"
          data-testid="sidebar-search-trigger"
          onClick={() => {
            openDialog('palette');
          }}
          className="flex h-7 w-full items-center justify-between rounded-[6px] border border-border bg-background/60 px-2 text-[12px] text-muted-foreground transition-colors hover:border-[var(--input)] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
        >
          <span className="flex min-w-0 items-center gap-1.5">
            <Search aria-hidden="true" className="size-3.5 shrink-0" />
            <span className="truncate">{t('sidebar.searchTrigger')}</span>
          </span>
          <Kbd>⌘K</Kbd>
        </button>
      </div>

      {/* Bots 分区头 + 3 枚 icon-xs 微钮 */}
      <div className="flex h-7 shrink-0 items-center justify-between px-2.5">
        <span className="text-[11px] font-medium text-muted-foreground">
          {t('nav.bots')}
        </span>
        <div className="flex items-center gap-0.5">
          <Tooltip>
            <TooltipTrigger asChild>
              <button
                type="button"
                aria-label={t('sidebar.inlineSearchToggle')}
                aria-pressed={inlineSearchOpen}
                data-testid="sidebar-inline-search-toggle"
                onClick={() => {
                  setInlineSearchOpen((prev) => {
                    if (prev) setInlineQuery('');
                    return !prev;
                  });
                }}
                className={cn(
                  'flex size-6 items-center justify-center rounded-[6px] text-muted-foreground transition-colors hover:bg-accent/70 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring',
                  inlineSearchOpen && 'bg-accent text-foreground',
                )}
              >
                <Search aria-hidden="true" className="size-3.5" />
              </button>
            </TooltipTrigger>
            <TooltipContent>{t('sidebar.inlineSearchToggle')}</TooltipContent>
          </Tooltip>

          <DropdownMenu>
            <Tooltip>
              <TooltipTrigger asChild>
                <DropdownMenuTrigger asChild>
                  <button
                    type="button"
                    aria-label={t('sidebar.sortAndView')}
                    data-testid="sidebar-sort-menu"
                    className="flex size-6 items-center justify-center rounded-[6px] text-muted-foreground transition-colors hover:bg-accent/70 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                  >
                    <SlidersHorizontal
                      aria-hidden="true"
                      className="size-3.5"
                    />
                  </button>
                </DropdownMenuTrigger>
              </TooltipTrigger>
              <TooltipContent>{t('sidebar.sortAndView')}</TooltipContent>
            </Tooltip>
            <DropdownMenuContent align="end" className="w-48">
              <DropdownMenuLabel>{t('sidebar.sortLabel')}</DropdownMenuLabel>
              <DropdownMenuRadioGroup
                value={sidebarSort}
                onValueChange={(value) => {
                  if (
                    value === 'recent' ||
                    value === 'activity' ||
                    value === 'manual'
                  ) {
                    setSidebarSort(value);
                  }
                }}
              >
                <DropdownMenuRadioItem value="recent">
                  {t('sidebar.sortRecent')}
                </DropdownMenuRadioItem>
                <DropdownMenuRadioItem value="activity">
                  {t('sidebar.sortActivity')}
                </DropdownMenuRadioItem>
                <DropdownMenuRadioItem value="manual">
                  {t('sidebar.sortManual')}
                </DropdownMenuRadioItem>
              </DropdownMenuRadioGroup>
              <DropdownMenuSeparator />
              <DropdownMenuCheckboxItem
                checked={sidebarFilter.unreadOnly}
                onSelect={(e) => {
                  e.preventDefault();
                  toggleUnreadFilter();
                }}
              >
                {t('nav.onlyUnread')}
              </DropdownMenuCheckboxItem>
              <DropdownMenuCheckboxItem
                checked={sidebarFilter.showArchived}
                onSelect={(e) => {
                  e.preventDefault();
                  toggleArchivedFilter();
                }}
              >
                {t('nav.showArchived')}
              </DropdownMenuCheckboxItem>
              <DropdownMenuCheckboxItem
                checked={wtPrefs.hidePausedBots}
                onSelect={(e) => {
                  e.preventDefault();
                  toggleHidePausedBots();
                }}
              >
                {t('nav.hidePausedBots')}
              </DropdownMenuCheckboxItem>
            </DropdownMenuContent>
          </DropdownMenu>

          <DropdownMenu
            modal={!defaultAddMenuOpen}
            open={addMenuOpen}
            onOpenChange={setAddMenuOpen}
          >
            <Tooltip>
              <TooltipTrigger asChild>
                <DropdownMenuTrigger asChild>
                  <button
                    type="button"
                    aria-label={t('sidebar.addMenu')}
                    data-testid="sidebar-add-menu"
                    className={cn(
                      'flex size-6 items-center justify-center rounded-[6px] text-muted-foreground transition-colors hover:bg-accent/70 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring',
                      addMenuOpen && 'bg-accent text-foreground',
                    )}
                  >
                    <Plus aria-hidden="true" className="size-3.5" />
                  </button>
                </DropdownMenuTrigger>
              </TooltipTrigger>
              <TooltipContent>{t('sidebar.addMenu')}</TooltipContent>
            </Tooltip>
            <DropdownMenuContent
              align="end"
              className="min-w-[152px]"
              onCloseAutoFocus={(event) => {
                if (creatingFolder !== null) {
                  event.preventDefault();
                }
              }}
            >
              <DropdownMenuItem
                data-testid="sidebar-menu-new-bot"
                onSelect={() => {
                  clearPendingNewBotFolder();
                  openDialog('new-bot');
                }}
              >
                <BotIcon aria-hidden="true" className="size-4" />
                {t('nav.newBot')}
              </DropdownMenuItem>
              <DropdownMenuItem
                data-testid="sidebar-menu-new-folder"
                onSelect={() => {
                  handleStartInlineCreateFolder(null);
                }}
              >
                <FolderPlus aria-hidden="true" className="size-4" />
                {t('folder.new')}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </div>

      {/* 行内轻搜输入框 */}
      {inlineSearchOpen ? (
        <div className="shrink-0 px-2 pb-1.5">
          <div className="flex h-7 items-center gap-1.5 rounded-[6px] border border-border bg-background px-2 focus-within:border-ring">
            <Search
              aria-hidden="true"
              className="size-3 shrink-0 text-muted-foreground"
            />
            <input
              ref={inlineInputRef}
              type="text"
              value={inlineQuery}
              aria-label={t('sidebar.inlineSearchPlaceholder')}
              placeholder={t('sidebar.inlineSearchPlaceholder')}
              onChange={(event) => {
                setInlineQuery(event.target.value);
              }}
              onKeyDown={(event) => {
                if (event.key === 'Escape') {
                  event.preventDefault();
                  setInlineQuery('');
                  setInlineSearchOpen(false);
                }
              }}
              className="min-w-0 flex-1 bg-transparent text-[12px] text-foreground placeholder:text-muted-foreground focus:outline-none"
            />
            {inlineQuery ? (
              <button
                type="button"
                aria-label={t('common.clearAll')}
                onClick={() => {
                  setInlineQuery('');
                  inlineInputRef.current?.focus();
                }}
                className="flex size-4 items-center justify-center rounded text-muted-foreground hover:text-foreground"
              >
                <X aria-hidden="true" className="size-3" />
              </button>
            ) : null}
          </div>
        </div>
      ) : null}

      {/* 主滚动列表区 */}
      <div
        role="region"
        aria-label={t('nav.bots')}
        className="min-h-0 flex-1 overflow-y-auto px-1.5 pb-2"
      >
        {isLoading ? (
          <div className="space-y-2 px-0.5 py-2">
            <Skeleton className="h-10 w-full rounded-[6px]" />
            <Skeleton className="h-10 w-full rounded-[6px]" />
            <Skeleton className="h-10 w-full rounded-[6px]" />
          </div>
        ) : errorMessage ? (
          <div
            role="alert"
            className="mx-0.5 my-2 rounded-[6px] border border-destructive/30 bg-card px-2.5 py-2 text-xs text-destructive"
          >
            {errorMessage}
          </div>
        ) : (
          <div className="flex flex-col gap-0.5">
            {/* 独立 Pinned 置顶区（单份去重显示） */}
            {pinnedBots.length > 0 ? (
              <section aria-label="Pinned Bots" data-slot="sidebar-pinned">
                {pinnedBots.map((bot) =>
                  renderBotBlock(
                    bot,
                    'pinned',
                    pinnedBots.map((b) => b.id),
                    null,
                  ),
                )}
                <div
                  role="separator"
                  className="mx-1.5 my-1.5 h-px bg-border/75"
                />
              </section>
            ) : null}

            {/* 原地新建文件夹输入行（置顶于文件夹区首位，零模态框） */}
            {creatingFolder ? (
              <InlineFolderCreateRow
                defaultName={t('folder.untitled')}
                onCommit={(name) => {
                  void handleCommitInlineCreateFolder(name);
                }}
                onCancel={() => {
                  setCreatingFolder(null);
                }}
              />
            ) : null}

            {/* 单层 Bot 文件夹分类列表（30px BotFolderRow） */}
            {botFolders.map((folder) => {
              const allFolderMembers = visibleBots.filter(
                (b) => b.folder_id === folder.id,
              );
              const unpinnedFolderMembers = allFolderMembers.filter(
                (b) => !pinnedSet.has(b.id),
              );
              const filteredFolderBots = unpinnedFolderMembers.filter((b) =>
                searchMatch.matchedBotIds.has(b.id),
              );

              // Manual 模式下优先遵循 folder_position + manualBotOrder，其余按 sortBots 排序
              const sortedFolderBots =
                sidebarSort === 'manual'
                  ? [...filteredFolderBots].sort((a, b) => {
                      const pa = a.folder_position;
                      const pb = b.folder_position;
                      if (pa !== pb) return pa - pb;
                      return a.name.localeCompare(b.name);
                    })
                  : sortBots(
                      filteredFolderBots,
                      sidebarSort,
                      manualBotOrder,
                      attentionByBot,
                    );

              if (
                searchMatch.active &&
                !searchMatch.forceExpandedFolderIds.has(folder.id) &&
                sortedFolderBots.length === 0
              ) {
                return null;
              }

              const isCollapsed = collapsedFolderSet.has(folder.id);
              const isExpanded = searchMatch.active
                ? searchMatch.forceExpandedFolderIds.has(folder.id) ||
                  !isCollapsed
                : !isCollapsed;

              const rollup = computeFolderRollup(
                unpinnedFolderMembers,
                attentionByBot,
                dnd,
                activeBotId,
              );

              const folderDropIndicator =
                dragState?.kind === 'folder' &&
                dragState.targetFolderId === folder.id &&
                dragState.draggedFolderId !== folder.id
                  ? dragState.targetPosition
                  : null;

              return (
                <BotFolderRow
                  key={folder.id}
                  folder={folder}
                  expanded={isExpanded}
                  rollup={rollup}
                  totalMemberCount={allFolderMembers.length}
                  visibleMemberCount={sortedFolderBots.length}
                  editing={renamingFolderId === folder.id}
                  isDropTarget={
                    dragState?.kind === 'bot' &&
                    dragState.hoverFolderId === folder.id
                  }
                  isDragging={
                    dragState?.kind === 'folder' &&
                    dragState.draggedFolderId === folder.id
                  }
                  dropIndicator={folderDropIndicator}
                  onToggleExpand={() => {
                    toggleFolderCollapsed(folder.id);
                  }}
                  onStartRename={() => {
                    setCreatingFolder(null);
                    setRenamingFolderId(folder.id);
                  }}
                  onCommitRename={(nextName) => {
                    void handleCommitRenameFolder(folder, nextName);
                  }}
                  onCancelRename={() => {
                    setRenamingFolderId(null);
                  }}
                  onNewBotHere={() => {
                    handleNewBotInFolder(folder.id);
                  }}
                  onMarkAllRead={() => {
                    void handleMarkFolderRead(folder);
                  }}
                  onUngroup={() => {
                    void handleUngroupFolder(folder);
                  }}
                  onDragPointerDown={(event) => {
                    handleFolderPointerDown(folder, event);
                  }}
                >
                  {sortedFolderBots.map((bot) =>
                    renderBotBlock(
                      bot,
                      `folder:${folder.id}`,
                      sortedFolderBots.map((b) => b.id),
                      folder.id,
                    ),
                  )}
                </BotFolderRow>
              );
            })}

            {/* 未分组独立 Bot 区（拖离文件夹落点热区，与顶层文件夹 10.0px 共轴） */}
            <div
              data-slot="sidebar-ungrouped"
              data-ungrouped-zone="true"
              data-drop-target={
                dragState?.kind === 'bot' &&
                dragState.hoverUngrouped &&
                isDraggingBotFromFolder
                  ? 'true'
                  : 'false'
              }
              className={cn(
                'flex flex-col gap-0.5 rounded-[7px] transition-[background-color,box-shadow] duration-[180ms] ease-out motion-reduce:transition-none',
                (ungroupedBots.length > 0 || isDraggingBotFromFolder) &&
                  'min-h-[44px] py-0.5',
                dragState?.kind === 'bot' &&
                  dragState.hoverUngrouped &&
                  isDraggingBotFromFolder &&
                  'bg-[color-mix(in_srgb,var(--foreground)_6%,var(--sidebar))] shadow-[inset_0_0_0_1.5px_color-mix(in_srgb,var(--ring)_80%,transparent)]',
              )}
            >
              {ungroupedBots.map((bot) =>
                renderBotBlock(
                  bot,
                  'ungrouped',
                  ungroupedBots.map((b) => b.id),
                  null,
                ),
              )}
            </div>

            {searchMatch.active && !hasVisibleMatches ? (
              <div className="px-3 py-6 text-center text-xs text-muted-foreground">
                {t('sidebar.noFilterMatch')}
              </div>
            ) : visibleBots.length === 0 &&
              botFolders.length === 0 &&
              !creatingFolder &&
              !searchMatch.active ? (
              <div
                data-testid="sidebar-empty-bots"
                className="flex items-center justify-between px-3 py-3 text-xs text-muted-foreground"
              >
                <span>{t('sidebar.emptyBotsHint')}</span>
                <button
                  type="button"
                  onClick={() => {
                    clearPendingNewBotFolder();
                    openDialog('new-bot');
                  }}
                  className="inline-flex h-6 items-center gap-1 rounded-[6px] px-2 text-xs font-medium text-foreground transition-colors hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <Plus aria-hidden="true" className="size-3" />
                  {t('nav.newBot')}
                </button>
              </div>
            ) : null}

            <div ref={sentinel} aria-hidden="true" className="h-1" />
          </div>
        )}
      </div>

      {/* 左侧栏底部紧凑多主机秒切选择器 */}
      <HostSwitcher />

      {/* 跟手拖拽 Ghost 胶囊 */}
      <SidebarDragGhost data={ghostData} ghostRef={ghostRef} />

      {/* 弹窗组 */}
      <SessionHandoverDialog
        open={handoffTarget !== null}
        onOpenChange={(open) => {
          if (!open) setHandoffTarget(null);
        }}
        sessionTitle={handoffTarget?.title || t('nav.newChat')}
        hasProject={Boolean(
          handoffTarget?.project_id || handoffTarget?.worktree_id,
        )}
        currentBotId={handoffTarget?.bot_id ?? null}
        bots={bots}
        onConfirm={handleConfirmHandoff}
      />

      <DeleteBotDialog
        open={deleteBotTarget !== null}
        bot={deleteBotTarget}
        allBots={bots}
        ownedWorktreeCount={
          deleteBotTarget
            ? worktrees.filter((w) => w.owner_bot_id === deleteBotTarget.id)
                .length
            : 0
        }
        onOpenChange={(open) => {
          if (!open) setDeleteBotTarget(null);
        }}
        onHardDelete={handleHardDeleteBot}
      />

      <ResetHomeChatDialog
        open={busyReset !== null}
        botName={busyReset ? botDisplayName(busyReset.bot) : ''}
        activeRunCount={busyReset?.activeRunCount ?? 0}
        pendingInboxCount={busyReset?.pendingInboxCount ?? 0}
        submitting={busyReset?.submitting ?? false}
        error={busyReset?.error ?? null}
        onCancel={() => {
          setBusyReset(null);
        }}
        onForceReset={() => {
          void handleForceResetHomeChat();
        }}
      />
    </nav>
  );
}
