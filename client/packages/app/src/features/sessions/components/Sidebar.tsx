import { useQueryClient } from '@tanstack/react-query';
import {
  Bot as BotIcon,
  Plus,
  Search,
  SlidersHorizontal,
  Users,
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
  removeBotGroupFromCache,
  toGroupRoomPreview,
  upsertBotGroupInCache,
  useBotGroupsStore,
} from '../model/bot-groups';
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
  findProject,
  getBotConversations,
} from '../model/workbench-sessions';
import { useWorkbenchWorktreesStore } from '../model/workbench-worktrees';

import {
  BotGroupMembersDialog,
  DeleteGroupDialog,
} from './BotGroupMembersDialog';
import { BotGroupRow } from './BotGroupRow';
import { BotRow } from './BotRow';
import { DeleteBotDialog } from './DeleteBotDialog';
import { HandToBotDialog } from './HandToBotDialog';
import { ResetHomeChatDialog } from './ResetHomeChatDialog';
import { SessionRow, type SessionRowPatch } from './SessionRow';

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
  queryKeys,
  useBootstrap,
  useBootstrapWorktrees,
  useBotGroups,
  useBots,
  useInbox,
  useProjects,
  useSessions,
  useShell,
} from '@/features/connection';
import {
  destroyPtyEntriesByPrefix,
  usePtyStore,
} from '@/features/workspace-panel';
import { useI18n } from '@/hooks/use-i18n';
import {
  ApiError,
  createIdempotencyKey,
  type Bot,
  type BotGroupView,
  type HomeSessionBusyDetails,
  type Session,
} from '@/lib/api';
import { closeDesktopBrowserTab, isElectronDesktop } from '@/lib/desktop';
import { describeError } from '@/lib/errors';
import {
  navigate,
  navigateBot,
  navigateGroup,
  useRoute,
} from '@/lib/navigation';
import { useOverlaysActions } from '@/store/overlays';
import {
  getPrefsActions,
  type TeamFolder,
  useCollapsedGroupIds,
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
  useSplitView,
  useWorkbenchActions,
} from '@/store/workbench';
import { cn } from '@/utils/cn';

type HandoffTarget =
  { kind: 'session'; session: Session } | { kind: 'bot'; bot: Bot };

interface BusyResetState {
  bot: Bot;
  activeRunCount: number;
  pendingInboxCount: number;
  submitting: boolean;
  error: string | null;
}

type GroupModalState = { mode: 'create' } | { mode: 'edit'; groupId: string };
interface DragState {
  containerKey: string;
  draggedBotId: string;
  targetBotId: string | null;
  position: 'before' | 'after';
}

export interface SidebarProps {
  /** 可选底部槽（历史兼容保留，Batch 2 后状态栏已由 AppRail + StatusBar 接管）。 */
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

/**
 * C09：纯 Bot-First 左侧栏。
 * - 零 Projects 树、零顶部 Inbox 大卡片、零 SidebarDock、零 WorktreeRow、零 border-r；
 * - 顶部 Search 触发条（⌘K）+ Bots 分区头（行内轻搜 / 排序与视图菜单 / 新建 Bot）；
 * - 独立 Pinned 置顶区（去重防双行）+ TeamFolder 竖线缩进分组 + 未分组 Bot + 显式 Home 首行与 24px 紧凑会话行。
 */
export function Sidebar({
  footer: _footer,
  onNavigate,
  onCollapse: _onCollapse,
  loadingOverride = false,
  errorOverride = null,
  defaultAddMenuOpen = false,
}: SidebarProps) {
  const shell = useShell();
  const queryClient = useQueryClient();
  const route = useRoute();
  const { t } = useI18n();

  const split = useSplitView();
  const sidebarFilter = useSidebarFilter();
  const toggleUnreadFilter = useWorkbenchActions().toggleUnreadFilter;
  const toggleArchivedFilter = useWorkbenchActions().toggleArchivedFilter;
  const openDialog = useOverlaysActions().openDialog;

  const sidebarSort = useSidebarSort();
  const setSidebarSort = usePrefsActions().setSidebarSort;
  const pinnedBotIds = usePinnedBotIds();
  const togglePinnedBot = usePrefsActions().togglePinnedBot;
  const manualBotOrder = useManualBotOrder();
  const setManualBotOrder = usePrefsActions().setManualBotOrder;
  const collapsedGroupIds = useCollapsedGroupIds();
  const toggleGroupCollapsed = usePrefsActions().toggleGroupCollapsed;
  const setGroupCollapsed = usePrefsActions().setGroupCollapsed;
  const dnd = useDndPrefs();

  const wtPrefs = useWorkbenchWorktreesStore((s) => s.prefs);
  const toggleHidePausedBots = useWorkbenchWorktreesStore(
    (s) => s.toggleHidePausedBots,
  );

  const manuallyUnreadByGroupId = useBotGroupsStore(
    (s) => s.manuallyUnreadByGroupId,
  );
  const setManuallyUnread = useBotGroupsStore((s) => s.setManuallyUnread);
  const clearGroup = useBotGroupsStore((s) => s.clearGroup);

  const bootstrapQuery = useBootstrap();
  const botsQuery = useBots({ include_paused: true });
  const botGroupsQuery = useBotGroups();
  const projectsQuery = useProjects();
  const sessionsQuery = useSessions({
    include_archived: sidebarFilter.showArchived,
    include_home: true,
    limit: 50,
  });
  const inboxQuery = useInbox({ state: 'pending', limit: 50 });
  const worktrees = useBootstrapWorktrees();

  const [expandedBots, setExpandedBots] = useState<Record<string, boolean>>({});
  const [expandedOlderByBot, setExpandedOlderByBot] = useState<
    Record<string, boolean>
  >({});
  const [inlineSearchOpen, setInlineSearchOpen] = useState(false);
  const [inlineQuery, setInlineQuery] = useState('');
  const [addMenuOpen, setAddMenuOpen] = useState(defaultAddMenuOpen);
  const inlineInputRef = useRef<HTMLInputElement>(null);

  // Modal states
  const [handoffTarget, setHandoffTarget] = useState<HandoffTarget | null>(
    null,
  );
  const [deleteBotTarget, setDeleteBotTarget] = useState<Bot | null>(null);
  const [busyReset, setBusyReset] = useState<BusyResetState | null>(null);
  const [groupModal, setGroupModal] = useState<GroupModalState | null>(null);
  const [deleteGroupTarget, setDeleteGroupTarget] =
    useState<BotGroupView | null>(null);

  // Manual pointer-drag state & unmount cleanup
  const [dragState, setDragState] = useState<DragState | null>(null);
  const dragStateRef = useRef<DragState | null>(null);
  const dragOrderRef = useRef<string[]>([]);
  const activeDragCleanupRef = useRef<(() => void) | null>(null);

  useEffect(() => {
    return () => {
      activeDragCleanupRef.current?.();
      activeDragCleanupRef.current = null;
    };
  }, []);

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
  const botGroups = botGroupsQuery.groups;
  const projects = projectsQuery.projects;
  const sessions = sessionsQuery.sessions;
  const pendingInbox = inboxQuery.items;

  const collapsedGroupSet = useMemo(
    () => new Set(collapsedGroupIds),
    [collapsedGroupIds],
  );

  const groupFolders = useMemo<TeamFolder[]>(
    () =>
      botGroups.map((group) => ({
        id: group.id,
        name: group.name,
        botIds: group.member_bot_ids,
        collapsed: collapsedGroupSet.has(group.id),
      })),
    [botGroups, collapsedGroupSet],
  );

  // 首次加载时默认展开第一个可见 Bot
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

  const botsById = useMemo(() => {
    const map = new Map<string, Bot>();
    for (const bot of visibleBots) {
      map.set(bot.id, bot);
    }
    return map;
  }, [visibleBots]);

  const sessionsByBot = useMemo(() => {
    const map = new Map<string, Session[]>();
    for (const bot of visibleBots) {
      map.set(bot.id, getBotConversations(bot.id, sessions, sidebarFilter));
    }
    return map;
  }, [sessions, sidebarFilter, visibleBots]);

  const attentionByBot = useMemo(() => {
    const map = new Map<string, BotAttentionSummary>();
    for (const bot of visibleBots) {
      const botAllSessions = sessions.filter((s) => s.bot_id === bot.id);
      map.set(
        bot.id,
        computeBotAttention(bot, botAllSessions, pendingInbox, dnd),
      );
    }
    return map;
  }, [dnd, pendingInbox, sessions, visibleBots]);

  const activeSessionId = route?.kind === 'session' ? route.sessionId : null;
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
        sessionsByBot,
        groupFolders,
        inlineQuery,
        activeSessionId,
      ),
    [activeSessionId, groupFolders, inlineQuery, sessionsByBot, visibleBots],
  );

  // Pinned 去重集合（单一事实源）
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

  // 已归入群聊的 Bot（不含置顶）
  const folderedBotIds = useMemo(() => {
    const set = new Set<string>();
    for (const group of botGroups) {
      for (const id of group.member_bot_ids) {
        if (!pinnedSet.has(id) && botsById.has(id)) {
          set.add(id);
        }
      }
    }
    return set;
  }, [botGroups, botsById, pinnedSet]);

  const ungroupedBots = useMemo(() => {
    const matched = visibleBots.filter(
      (bot) =>
        !pinnedSet.has(bot.id) &&
        !folderedBotIds.has(bot.id) &&
        searchMatch.matchedBotIds.has(bot.id),
    );
    return sortBots(matched, sidebarSort, manualBotOrder, attentionByBot);
  }, [
    attentionByBot,
    folderedBotIds,
    manualBotOrder,
    pinnedSet,
    searchMatch.matchedBotIds,
    sidebarSort,
    visibleBots,
  ]);

  const refreshAfterMutation = useCallback(async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: queryKeys.bootstrap() }),
      queryClient.invalidateQueries({ queryKey: queryKeys.bots() }),
      queryClient.invalidateQueries({ queryKey: queryKeys.sessions() }),
    ]);
  }, [queryClient]);

  // --- Bot 操作 ---

  const handleOpenBotHome = useCallback(
    (bot: Bot) => {
      getWorkbenchActions().openHomeTab(bot.id);
      const homeSession = findBotHomeSession(bot, sessions);
      const homeSessionId = homeSession?.id ?? bot.home_session_id ?? null;
      if (homeSessionId) {
        navigate(homeSessionId);
      } else {
        navigateBot(bot.id);
      }
      onNavigate?.();
    },
    [onNavigate, sessions],
  );

  const handleNewBotChat = useCallback(
    async (bot: Bot) => {
      if (!shell) return;
      try {
        const created = await shell.api.createSession({
          bot_id: bot.id,
          session_kind: 'project',
          title: '',
        });
        await queryClient.invalidateQueries({ queryKey: queryKeys.sessions() });
        setExpandedBots((prev) => ({ ...prev, [bot.id]: true }));
        navigate(created.id);
        onNavigate?.();
      } catch (error: unknown) {
        toast.error(describeError(error).text);
      }
    },
    [onNavigate, queryClient, shell],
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
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: queryKeys.bots() }),
        queryClient.invalidateQueries({ queryKey: queryKeys.sessions() }),
      ]);
      getWorkbenchActions().openHomeTab(busyReset.bot.id);
      navigate(res.session.id);
      onNavigate?.();
      toast.success(t('bot.freshHomeDone'));
    } catch (error: unknown) {
      setBusyReset((prev) =>
        prev
          ? { ...prev, submitting: false, error: describeError(error).text }
          : null,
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
      try {
        if (bot.paused) {
          await shell.api.resumeBot(bot.id, bot.revision);
        } else {
          await shell.api.pauseBot(bot.id, bot.revision);
        }
        await refreshAfterMutation();
        toast(
          t(bot.paused ? 'bot.resumedToast' : 'bot.pausedToast', {
            id: bot.name,
          }),
        );
      } catch (error: unknown) {
        toast.error(describeError(error).text);
      }
    },
    [refreshAfterMutation, shell, t],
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

  // --- 可折叠群聊容器（方案 A，接入真实 /v1/bot-groups API） ---

  const handleOpenCreateGroup = useCallback(() => {
    setGroupModal({ mode: 'create' });
  }, []);

  const handleOpenGroupRoom = useCallback(
    (group: BotGroupView) => {
      setManuallyUnread(group.id, false);
      if (shell && group.unread) {
        upsertBotGroupInCache(queryClient, { ...group, unread: false });
        void shell.api
          .markBotGroupRead(group.id, { unread: false })
          .then((updated) => {
            upsertBotGroupInCache(queryClient, updated);
          })
          .catch(() => {
            upsertBotGroupInCache(queryClient, group);
          });
      }
      navigateGroup(group.id);
      onNavigate?.();
    },
    [onNavigate, queryClient, setManuallyUnread, shell],
  );

  const handleToggleFolderCollapsed = useCallback(
    (groupId: string) => {
      toggleGroupCollapsed(groupId);
    },
    [toggleGroupCollapsed],
  );

  const handleRenameFolder = useCallback(
    async (group: BotGroupView, name: string) => {
      if (!shell) return;
      const previous = group;
      upsertBotGroupInCache(queryClient, { ...group, name });
      try {
        const updated = await shell.api.updateBotGroup(group.id, { name });
        upsertBotGroupInCache(queryClient, updated);
      } catch (error: unknown) {
        upsertBotGroupInCache(queryClient, previous);
        toast.error(describeError(error).text);
      }
    },
    [queryClient, shell],
  );

  const handleMoveBotToFolder = useCallback(
    async (botId: string, targetGroupId: string | null) => {
      if (!shell) return;
      try {
        const updates: Promise<BotGroupView>[] = [];
        for (const group of botGroups) {
          const isMember = group.member_bot_ids.includes(botId);
          if (group.id === targetGroupId) {
            if (!isMember) {
              updates.push(
                shell.api.updateBotGroup(group.id, { add_bot_ids: [botId] }),
              );
            }
          } else if (isMember && group.member_bot_ids.length > 1) {
            updates.push(
              shell.api.updateBotGroup(group.id, { remove_bot_ids: [botId] }),
            );
          }
        }
        const results = await Promise.all(updates);
        for (const updated of results) {
          upsertBotGroupInCache(queryClient, updated);
        }
      } catch (error: unknown) {
        void queryClient.invalidateQueries({ queryKey: queryKeys.botGroups() });
        toast.error(describeError(error).text);
      }
    },
    [botGroups, queryClient, shell],
  );

  const handleSaveGroupModal = useCallback(
    async (payload: { name: string; botIds: string[] }) => {
      if (!groupModal || !shell) return;
      if (groupModal.mode === 'create') {
        try {
          const created = await shell.api.createBotGroup({
            name: payload.name,
            member_bot_ids: payload.botIds,
          });
          upsertBotGroupInCache(queryClient, created);
          setGroupCollapsed(created.id, false);
          setGroupModal(null);
          navigateGroup(created.id);
          onNavigate?.();
        } catch (error: unknown) {
          toast.error(describeError(error).text);
        }
        return;
      }
      const existing = botGroups.find((g) => g.id === groupModal.groupId);
      if (!existing) {
        setGroupModal(null);
        return;
      }
      upsertBotGroupInCache(queryClient, {
        ...existing,
        name: payload.name,
        member_bot_ids: payload.botIds,
      });
      setGroupModal(null);
      try {
        const updated = await shell.api.updateBotGroup(existing.id, {
          name: payload.name,
          member_bot_ids: payload.botIds,
        });
        upsertBotGroupInCache(queryClient, updated);
      } catch (error: unknown) {
        upsertBotGroupInCache(queryClient, existing);
        toast.error(describeError(error).text);
      }
    },
    [botGroups, groupModal, onNavigate, queryClient, setGroupCollapsed, shell],
  );

  const handleConfirmDeleteGroup = useCallback(async () => {
    if (!deleteGroupTarget || !shell) return;
    const previous = deleteGroupTarget;
    const targetId = previous.id;
    removeBotGroupFromCache(queryClient, targetId);
    setGroupCollapsed(targetId, false);
    clearGroup(targetId);
    setDeleteGroupTarget(null);
    try {
      await shell.api.deleteBotGroup(targetId);
      getWorkbenchActions().removeGroupSpace(targetId);
      toast(t('group.deletedToast'));
      if (route?.kind === 'group' && route.groupId === targetId) {
        navigate(null);
      }
    } catch (error: unknown) {
      upsertBotGroupInCache(queryClient, previous);
      void queryClient.invalidateQueries({ queryKey: queryKeys.botGroups() });
      toast.error(describeError(error).text);
    }
  }, [
    clearGroup,
    deleteGroupTarget,
    queryClient,
    route,
    setGroupCollapsed,
    shell,
    t,
  ]);

  /** R3.5.4：群聊静音仅静音该群聊房间本身，绝不批量修改单个 Bot 的静音态。 */
  const handleToggleMuteGroup = useCallback(
    async (group: BotGroupView) => {
      if (!shell) return;
      const previous = group;
      const nextMuted = !group.muted;
      upsertBotGroupInCache(queryClient, { ...group, muted: nextMuted });
      try {
        const updated = await shell.api.updateBotGroup(group.id, {
          muted: nextMuted,
        });
        upsertBotGroupInCache(queryClient, updated);
        toast(t(nextMuted ? 'group.mutedToast' : 'group.unmutedToast'));
      } catch (error: unknown) {
        upsertBotGroupInCache(queryClient, previous);
        toast.error(describeError(error).text);
      }
    },
    [queryClient, shell, t],
  );

  const handleToggleUnreadGroup = useCallback(
    async (group: BotGroupView) => {
      if (!shell) return;
      const previous = group;
      const nextUnread = !group.unread;
      setManuallyUnread(group.id, nextUnread);
      upsertBotGroupInCache(queryClient, { ...group, unread: nextUnread });
      try {
        const updated = await shell.api.markBotGroupRead(group.id, {
          unread: nextUnread,
        });
        upsertBotGroupInCache(queryClient, updated);
      } catch (error: unknown) {
        setManuallyUnread(group.id, previous.unread);
        upsertBotGroupInCache(queryClient, previous);
        toast.error(describeError(error).text);
      }
    },
    [queryClient, setManuallyUnread, shell],
  );

  // --- Manual 排序（Pointer Events 拖拽 + ⌥↑/⌥↓） ---

  const commitContainerOrder = useCallback(
    (containerKey: string, nextIds: string[]) => {
      if (containerKey.startsWith('folder:')) {
        const groupId = containerKey.slice('folder:'.length);
        const existing = botGroups.find((g) => g.id === groupId);
        if (!existing || !shell) return;
        upsertBotGroupInCache(queryClient, {
          ...existing,
          member_bot_ids: nextIds,
        });
        void shell.api
          .updateBotGroup(groupId, { member_bot_ids: nextIds })
          .then((updated) => {
            upsertBotGroupInCache(queryClient, updated);
          })
          .catch((error: unknown) => {
            upsertBotGroupInCache(queryClient, existing);
            toast.error(describeError(error).text);
          });
        return;
      }
      // 更新全局 manualBotOrder：保留其他未在当前容器的 id，替换同级顺序
      const inContainer = new Set(nextIds);
      const others = manualBotOrder.filter((id) => !inContainer.has(id));
      setManualBotOrder([...nextIds, ...others]);
    },
    [botGroups, manualBotOrder, queryClient, setManualBotOrder, shell],
  );

  const handleBotPointerDown = useCallback(
    (
      containerKey: string,
      botId: string,
      siblingIds: string[],
      event: ReactPointerEvent<HTMLDivElement>,
    ) => {
      if (sidebarSort !== 'manual') return;
      if (event.button !== 0) return;
      const target = event.target as HTMLElement;
      if (target.closest('a, input, [role="menuitem"], [data-no-drag]')) return;

      activeDragCleanupRef.current?.();

      const startY = event.clientY;
      let started = false;
      dragOrderRef.current = siblingIds;

      const handleMove = (moveEvent: PointerEvent) => {
        if (!started && Math.abs(moveEvent.clientY - startY) < 4) return;
        started = true;
        const hovered =
          typeof document.elementFromPoint === 'function'
            ? document
                .elementFromPoint(moveEvent.clientX, moveEvent.clientY)
                ?.closest<HTMLElement>('[data-bot-id]')
            : null;
        const hoveredId = hovered?.dataset.botId ?? null;
        const nextDrag: DragState =
          hovered && hoveredId && siblingIds.includes(hoveredId)
            ? {
                containerKey,
                draggedBotId: botId,
                targetBotId: hoveredId,
                position:
                  moveEvent.clientY <
                  hovered.getBoundingClientRect().top +
                    hovered.getBoundingClientRect().height / 2
                    ? 'before'
                    : 'after',
              }
            : {
                containerKey,
                draggedBotId: botId,
                targetBotId: null,
                position: 'after',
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
      };

      const handleUp = () => {
        cleanupListeners();
        activeDragCleanupRef.current = null;
        const finalDrag = dragStateRef.current;
        dragStateRef.current = null;
        setDragState(null);

        if (started) {
          // 抑止松手后紧随的一次 click，防止拖拽误触发打开 Home Chat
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
          }, 200);
          activeDragCleanupRef.current = () => {
            window.clearTimeout(timer);
            window.removeEventListener('click', suppressClick, true);
          };
        }

        if (
          finalDrag &&
          finalDrag.targetBotId &&
          finalDrag.targetBotId !== finalDrag.draggedBotId
        ) {
          const reordered = reorderIds(
            dragOrderRef.current,
            finalDrag.draggedBotId,
            finalDrag.targetBotId,
            finalDrag.position,
          );
          commitContainerOrder(finalDrag.containerKey, reordered);
        }
      };

      activeDragCleanupRef.current = cleanupListeners;
      window.addEventListener('pointermove', handleMove);
      window.addEventListener('pointerup', handleUp);
      window.addEventListener('pointercancel', handleCancel);
    },
    [commitContainerOrder, sidebarSort],
  );

  // --- 会话操作 ---

  const handlePatchSession = useCallback(
    async (session: Session, patch: SessionRowPatch) => {
      if (!shell) return;
      await shell.api.patchSession(session.id, {
        ...patch,
        expected_revision: session.revision,
      });
      await queryClient.invalidateQueries({ queryKey: queryKeys.sessions() });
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
    async (targetBotId: string, instruction: string) => {
      if (!shell || !handoffTarget) return;
      const targetBot = bots.find((b) => b.id === targetBotId);
      const targetLabel =
        handoffTarget.kind === 'session'
          ? handoffTarget.session.title || t('nav.newChat')
          : botDisplayName(handoffTarget.bot);
      if (handoffTarget.kind === 'session') {
        await shell.api.handoverSession(handoffTarget.session.id, {
          target_bot_id: targetBotId,
          handoff_strategy: 'recent_turns',
          harness_policy: 'keep_current',
          instruction: instruction.trim() || null,
          expected_revision: handoffTarget.session.revision,
        });
      }
      await refreshAfterMutation();
      if (targetBot) {
        toast(
          t('bot.handToBotDone', {
            name: targetBot.name,
          }),
        );
      }
      setHandoffTarget(null);
    },
    [bots, handoffTarget, refreshAfterMutation, shell, t],
  );

  const teardownBotSpaceResources = useCallback(
    (botId: string) => {
      const space = getWorkbenchState().spacesByKey[botSpaceKey(botId)];
      if (space) {
        const allTabs = [
          ...space.primary.tabs,
          ...(space.secondary?.tabs ?? []),
        ];
        for (const tab of allTabs) {
          if (tab.kind === 'terminal') {
            const tid = tab.terminalId ?? tab.id;
            destroyPtyEntriesByPrefix(tid, (backendId) => {
              if (!shell) return;
              void shell.api.deleteTerminal(backendId).catch(() => undefined);
            });
            usePtyStore.getState().closeSession(tid);
          } else if (tab.kind === 'browser' && isElectronDesktop()) {
            const btabId = tab.browserTabId ?? tab.id;
            void closeDesktopBrowserTab(btabId).catch(() => undefined);
          }
        }
      }
      getWorkbenchActions().removeBotSpace(botId);
    },
    [shell],
  );

  const handleArchiveBot = useCallback(
    async (botId: string) => {
      if (!shell) return;
      const target = bots.find((b) => b.id === botId);
      await shell.api.deleteBot(botId, { mode: 'archive' });
      teardownBotSpaceResources(botId);
      await refreshAfterMutation();
      if (target) {
        toast(t('bot.archivedToast', { id: target.name }));
      }
      setDeleteBotTarget(null);
    },
    [bots, refreshAfterMutation, shell, t, teardownBotSpaceResources],
  );

  const handleHardDeleteBot = useCallback(
    async (botId: string, reassignToBotId: string) => {
      if (!shell) return;
      const target = bots.find((b) => b.id === botId);
      await shell.api.deleteBot(botId, {
        mode: 'hard',
        reassign_to_bot_id: reassignToBotId,
      });
      teardownBotSpaceResources(botId);
      await refreshAfterMutation();
      if (target) {
        const reassignTarget = bots.find((b) => b.id === reassignToBotId);
        toast(
          t('bot.hardDeletedToast', {
            id: target.name,
            target: reassignTarget?.name ?? reassignToBotId,
          }),
        );
      }
      setDeleteBotTarget(null);
    },
    [bots, refreshAfterMutation, shell, t, teardownBotSpaceResources],
  );

  // 渲染单个 Bot 及其显式 Home 首行与紧凑 Side Chat 列表（100% Bot-First，零 WorktreeRow）
  const renderBotBlock = (
    bot: Bot,
    containerKey: string,
    siblingIds: string[],
    currentFolderId: string | null,
  ) => {
    const inFolder = currentFolderId !== null;
    const homeSession = findBotHomeSession(bot, sessions);

    const botSessionsAll = sessionsByBot.get(bot.id) ?? [];
    const matchedSessionIds = searchMatch.matchedSessionIdsByBot.get(bot.id);
    const botSessionsFiltered = (
      searchMatch.active && matchedSessionIds && matchedSessionIds.size > 0
        ? botSessionsAll.filter((s) => matchedSessionIds.has(s.id))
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
      partitionBotSessions(botSessionsFiltered, activeSessionId);

    const childCount = (showHomeRow ? 1 : 0) + botSessionsFiltered.length;
    const isExpanded =
      searchMatch.forceExpandedBotIds.has(bot.id) ||
      Boolean(expandedBots[bot.id]);
    const showOlder =
      searchMatch.forceExpandedOlderBotIds.has(bot.id) ||
      Boolean(expandedOlderByBot[bot.id]);

    // 选中态去重：展开且 Home 行可见时仅高亮首行 Home，父 BotRow 保持透明底面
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
      dragState &&
      dragState.containerKey === containerKey &&
      dragState.targetBotId === bot.id &&
      dragState.draggedBotId !== bot.id
        ? dragState.position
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
          folders={groupFolders}
          currentFolderId={currentFolderId}
          inFolder={inFolder}
          manualSortable={sidebarSort === 'manual'}
          isDragging={dragState?.draggedBotId === bot.id}
          dropIndicator={dropIndicator}
          onDragPointerDown={(event) => {
            handleBotPointerDown(containerKey, bot.id, siblingIds, event);
          }}
          onMoveByKeyboard={(delta) => {
            const next = moveIdByDelta(siblingIds, bot.id, delta);
            commitContainerOrder(containerKey, next);
          }}
          onToggle={() => {
            setExpandedBots((prev) => ({
              ...prev,
              [bot.id]: !prev[bot.id],
            }));
          }}
          onOpenHome={() => {
            handleOpenBotHome(bot);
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
            void handleMoveBotToFolder(bot.id, folderId);
          }}
          onOpenSettings={() => {
            handleOpenBotSettings(bot);
          }}
          onTogglePause={() => {
            void handleTogglePauseBot(bot);
          }}
          onToggleMute={() => {
            void handleToggleMuteBot(bot);
          }}
          onHandToBot={() => {
            setHandoffTarget({ kind: 'bot', bot });
          }}
          onDeleteBot={() => {
            setDeleteBotTarget(bot);
          }}
        />

        {isExpanded && childCount > 0 ? (
          <div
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
                onPatchSession={handlePatchSession}
                onDelete={handleDeleteSession}
                onStartFreshHomeChat={() => {
                  void handleStartFreshHomeChat(bot);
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
                onPatchSession={handlePatchSession}
                onDelete={handleDeleteSession}
                onHandToBot={(targetSession) => {
                  setHandoffTarget({ kind: 'session', session: targetSession });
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
    botGroups.some((group) =>
      group.member_bot_ids.some(
        (id) =>
          !pinnedSet.has(id) &&
          botsById.has(id) &&
          searchMatch.matchedBotIds.has(id),
      ),
    );

  return (
    <nav
      aria-label={t('nav.bots')}
      data-slot="sidebar"
      className="flex h-full min-h-0 flex-col bg-sidebar text-sidebar-foreground select-none"
    >
      {/* C09：顶部 Search 触发条（唤起 C28 0ms ⌘K） */}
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

      {/* C09：Bots 分区头 + 3 枚 icon-xs 微钮 */}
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
            modal={false}
            open={addMenuOpen}
            onOpenChange={setAddMenuOpen}
          >
            <Tooltip open={addMenuOpen ? false : undefined}>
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
            <DropdownMenuContent align="end" className="w-44">
              <DropdownMenuItem
                data-testid="sidebar-menu-new-bot"
                onSelect={() => {
                  openDialog('new-bot');
                }}
              >
                <BotIcon aria-hidden="true" className="size-4" />
                {t('nav.newBot')}
              </DropdownMenuItem>
              <DropdownMenuItem
                data-testid="sidebar-menu-new-group"
                onSelect={handleOpenCreateGroup}
              >
                <Users aria-hidden="true" className="size-4" />
                {t('group.newGroup')}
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

      {/* 主滚动列表区：统一 px-1.5，群聊区与底部未入群独立 Bot 区之间零割裂横线 */}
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
            {/* 独立 Pinned 置顶区（去重防双行） */}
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
                  className="mx-1.5 my-1.5 h-px bg-border/70"
                />
              </section>
            ) : null}

            {/* R3.5 方案 A：可折叠群聊容器（零割裂横线 + 双热区 + 0.0px 竖线引导线） */}
            {botGroups.map((group) => {
              const allGroupMembers = group.member_bot_ids
                .map((id) => botsById.get(id))
                .filter((b): b is Bot => b !== undefined);

              const folderBotsRaw = group.member_bot_ids
                .filter((id) => !pinnedSet.has(id))
                .map((id) => botsById.get(id))
                .filter(
                  (b): b is Bot =>
                    b !== undefined && searchMatch.matchedBotIds.has(b.id),
                );
              const folderBots =
                sidebarSort === 'manual'
                  ? folderBotsRaw
                  : sortBots(
                      folderBotsRaw,
                      sidebarSort,
                      manualBotOrder,
                      attentionByBot,
                    );

              if (
                searchMatch.active &&
                !searchMatch.forceExpandedFolderIds.has(group.id) &&
                folderBots.length === 0
              ) {
                return null;
              }

              const isCollapsed = collapsedGroupSet.has(group.id);
              const isExpanded = searchMatch.active
                ? searchMatch.forceExpandedFolderIds.has(group.id) ||
                  !isCollapsed
                : !isCollapsed;

              const isFolderMuted = group.muted;
              const isGroupCurrent =
                route?.kind === 'group' && route.groupId === group.id;
              // 当前已打开群收到后台 Bot 回复 SSE 时不闪现未读红点；仅用户主动标记未读时保留显示
              const isGroupUnread = isGroupCurrent
                ? group.unread && Boolean(manuallyUnreadByGroupId[group.id])
                : group.unread;
              const unpinnedFolder: TeamFolder = {
                id: group.id,
                name: group.name,
                collapsed: isCollapsed,
                botIds: group.member_bot_ids.filter((id) => !pinnedSet.has(id)),
              };
              const rollup = computeFolderRollup(
                unpinnedFolder,
                botsById,
                attentionByBot,
                isFolderMuted,
                dnd,
              );
              const preview = toGroupRoomPreview(group.last_message);

              return (
                <div key={group.id}>
                  <BotGroupRow
                    group={group}
                    members={allGroupMembers}
                    expanded={isExpanded}
                    current={isGroupCurrent}
                    muted={isFolderMuted}
                    unread={isGroupUnread}
                    rollup={rollup}
                    preview={preview}
                    onOpenGroup={() => {
                      handleOpenGroupRoom(group);
                    }}
                    onToggleExpand={() => {
                      handleToggleFolderCollapsed(group.id);
                    }}
                    onRename={(name) => {
                      void handleRenameFolder(group, name);
                    }}
                    onManageMembers={() => {
                      setGroupModal({ mode: 'edit', groupId: group.id });
                    }}
                    onToggleUnread={() => {
                      void handleToggleUnreadGroup(group);
                    }}
                    onToggleMute={() => {
                      void handleToggleMuteGroup(group);
                    }}
                    onDeleteGroup={() => {
                      setDeleteGroupTarget(group);
                    }}
                  />
                  {isExpanded ? (
                    <div
                      data-slot="bot-group-children"
                      className="mt-0.5 mb-1 ml-[9.5px] space-y-0.5 border-l border-border pl-[6px]"
                    >
                      {folderBots.map((bot) =>
                        renderBotBlock(
                          bot,
                          `folder:${group.id}`,
                          folderBots.map((b) => b.id),
                          group.id,
                        ),
                      )}
                    </div>
                  ) : null}
                </div>
              );
            })}

            {/* 未加入任何群聊的独立 Bot 列表（与群聊行共享 10.0px 垂直轴线，零横线割裂） */}
            {ungroupedBots.map((bot) =>
              renderBotBlock(
                bot,
                'ungrouped',
                ungroupedBots.map((b) => b.id),
                null,
              ),
            )}

            {searchMatch.active && !hasVisibleMatches ? (
              <div className="px-3 py-6 text-center text-xs text-muted-foreground">
                {t('sidebar.noFilterMatch')}
              </div>
            ) : visibleBots.length === 0 && !searchMatch.active ? (
              <div
                data-testid="sidebar-empty-bots"
                className="flex items-center justify-between px-3 py-3 text-xs text-muted-foreground"
              >
                <span>{t('sidebar.emptyBotsHint')}</span>
                <button
                  type="button"
                  onClick={() => {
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

      {/* 弹窗组 */}
      <HandToBotDialog
        open={handoffTarget !== null}
        onOpenChange={(open) => {
          if (!open) setHandoffTarget(null);
        }}
        targetName={
          handoffTarget?.kind === 'session'
            ? handoffTarget.session.title || t('nav.newChat')
            : handoffTarget?.kind === 'bot'
              ? botDisplayName(handoffTarget.bot)
              : ''
        }
        currentBotId={
          handoffTarget?.kind === 'session'
            ? handoffTarget.session.bot_id
            : handoffTarget?.kind === 'bot'
              ? handoffTarget.bot.id
              : null
        }
        bots={bots}
        onHandOver={handleConfirmHandoff}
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
        onArchive={handleArchiveBot}
        onHardDelete={handleHardDeleteBot}
      />

      <ResetHomeChatDialog
        open={busyReset !== null}
        botHandle={busyReset ? botDisplayName(busyReset.bot) : ''}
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

      {(() => {
        const editingGroup =
          groupModal?.mode === 'edit'
            ? (botGroups.find((g) => g.id === groupModal.groupId) ?? null)
            : null;
        return (
          <BotGroupMembersDialog
            open={groupModal !== null}
            mode={groupModal?.mode ?? 'create'}
            initialName={editingGroup?.name ?? ''}
            initialMemberIds={editingGroup?.member_bot_ids ?? []}
            allBots={visibleBots}
            onOpenChange={(open) => {
              if (!open) setGroupModal(null);
            }}
            onSave={(payload) => {
              void handleSaveGroupModal(payload);
            }}
            onRequestDelete={
              editingGroup
                ? () => {
                    setGroupModal(null);
                    setDeleteGroupTarget(editingGroup);
                  }
                : undefined
            }
          />
        );
      })()}

      <DeleteGroupDialog
        open={deleteGroupTarget !== null}
        groupName={deleteGroupTarget?.name ?? ''}
        onCancel={() => {
          setDeleteGroupTarget(null);
        }}
        onConfirm={() => {
          void handleConfirmDeleteGroup();
        }}
      />
    </nav>
  );
}
