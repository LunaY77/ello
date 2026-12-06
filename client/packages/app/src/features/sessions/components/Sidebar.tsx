import { useQueryClient } from '@tanstack/react-query';
import {
  ChevronRight,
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
  computeBotAttention,
  computeFolderRollup,
  filterSidebarByQuery,
  moveIdByDelta,
  partitionBotSessions,
  partitionBotWorktrees,
  reorderIds,
  sortBots,
  type BotAttentionSummary,
} from '../model/sidebar-state';
import { findProject, getBotConversations } from '../model/workbench-sessions';
import {
  getVisibleWorktreesForBot,
  useWorkbenchWorktreesStore,
  type SidebarWorktree,
  type WorktreeDetailsPatch,
} from '../model/workbench-worktrees';

import { BotRow } from './BotRow';
import { DeleteBotDialog } from './DeleteBotDialog';
import { HandToBotDialog } from './HandToBotDialog';
import { ResetHomeChatDialog } from './ResetHomeChatDialog';
import { SessionRow, type SessionRowPatch } from './SessionRow';
import { TeamFolderRow } from './TeamFolderRow';
import { WorktreeDetailsDialog } from './WorktreeDetailsDialog';
import { WorktreeRow } from './WorktreeRow';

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
  useBots,
  useInbox,
  useProjects,
  useSessions,
  useShell,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import {
  ApiError,
  createIdempotencyKey,
  type Bot,
  type HomeSessionBusyDetails,
  type Session,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import { navigate, navigateBot, useRoute } from '@/lib/navigation';
import { getPrefsState, usePrefsStore, type TeamFolder } from '@/store/prefs';
import { getUiState, useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';

type HandoffTarget =
  | { kind: 'worktree'; worktree: SidebarWorktree }
  | { kind: 'session'; session: Session }
  | { kind: 'bot'; bot: Bot };

interface BusyResetState {
  bot: Bot;
  activeRunCount: number;
  pendingInboxCount: number;
  submitting: boolean;
  error: string | null;
}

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

/**
 * C09：纯 Bot-First 左侧栏。
 * - 零 Projects 树、零顶部 Inbox 大卡片、零 SidebarDock、零 border-r；
 * - 顶部 Search 触发条（⌘K）+ Bots 分区头（行内轻搜 / 排序与视图菜单 / 新建 Bot）；
 * - 独立 Pinned 置顶区（去重防双行）+ TeamFolder 本地分组 + 未分组 Bot + 24px 紧凑会话/工作树行。
 */
export function Sidebar({
  footer: _footer,
  onNavigate,
  onCollapse: _onCollapse,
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
  const openDialog = useUiStore((state) => state.openDialog);

  const sidebarSort = usePrefsStore((state) => state.sidebarSort);
  const setSidebarSort = usePrefsStore((state) => state.setSidebarSort);
  const pinnedBotIds = usePrefsStore((state) => state.pinnedBotIds);
  const togglePinnedBot = usePrefsStore((state) => state.togglePinnedBot);
  const manualBotOrder = usePrefsStore((state) => state.manualBotOrder);
  const setManualBotOrder = usePrefsStore((state) => state.setManualBotOrder);
  const teamFolders = usePrefsStore((state) => state.teamFolders);
  const setTeamFolders = usePrefsStore((state) => state.setTeamFolders);
  const dnd = usePrefsStore((state) => state.notifications.dnd);
  const mutedFolderIds = usePrefsStore(
    (state) => state.notifications.mutedFolderIds,
  );
  const setMutedFolderIds = usePrefsStore((state) => state.setMutedFolderIds);

  const wtPrefs = useWorkbenchWorktreesStore((s) => s.prefs);
  const toggleHidePausedBots = useWorkbenchWorktreesStore(
    (s) => s.toggleHidePausedBots,
  );

  const bootstrapQuery = useBootstrap();
  const botsQuery = useBots({ include_paused: true });
  const projectsQuery = useProjects();
  const sessionsQuery = useSessions({
    include_archived: sidebarFilter.showArchived,
    limit: 50,
  });
  const inboxQuery = useInbox({ state: 'pending', limit: 50 });
  const worktrees = useBootstrapWorktrees();

  const [expandedBots, setExpandedBots] = useState<Record<string, boolean>>({});
  const [expandedOlderByBot, setExpandedOlderByBot] = useState<
    Record<string, boolean>
  >({});
  const [expandedFinishedWtByBot, setExpandedFinishedWtByBot] = useState<
    Record<string, boolean>
  >({});
  const [inlineSearchOpen, setInlineSearchOpen] = useState(false);
  const [inlineQuery, setInlineQuery] = useState('');
  const inlineInputRef = useRef<HTMLInputElement>(null);

  // Modal states
  const [handoffTarget, setHandoffTarget] = useState<HandoffTarget | null>(
    null,
  );
  const [deleteBotTarget, setDeleteBotTarget] = useState<Bot | null>(null);
  const [editWtTarget, setEditWtTarget] = useState<SidebarWorktree | null>(
    null,
  );
  const [busyReset, setBusyReset] = useState<BusyResetState | null>(null);

  // Manual pointer-drag state & unmount cleanup
  const [dragState, setDragState] = useState<DragState | null>(null);
  const dragStateRef = useRef<DragState | null>(null);
  const dragOrderRef = useRef<string[]>([]);
  const activeDragCleanupRef = useRef<(() => void) | null>(null);
  const inFlightFolderMuteRef = useRef<Set<string>>(new Set());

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
  const projects = projectsQuery.projects;
  const sessions = sessionsQuery.sessions;
  const pendingInbox = inboxQuery.items;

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
        teamFolders,
        inlineQuery,
        activeSessionId,
      ),
    [activeSessionId, inlineQuery, sessionsByBot, teamFolders, visibleBots],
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

  // 已归入文件夹的 Bot（不含置顶）
  const folderedBotIds = useMemo(() => {
    const set = new Set<string>();
    for (const folder of teamFolders) {
      for (const id of folder.botIds) {
        if (!pinnedSet.has(id) && botsById.has(id)) {
          set.add(id);
        }
      }
    }
    return set;
  }, [botsById, pinnedSet, teamFolders]);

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
      navigateBot(bot.id);
      onNavigate?.();
    },
    [onNavigate],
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
    getUiState().setActiveTab('info');
    getPrefsState().setRightPanelOpen(true);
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
            id: bot.handle,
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

  // --- TeamFolder 操作 ---

  const handleCreateFolder = useCallback(() => {
    const id = `folder_${Date.now().toString(36)}`;
    const nextFolder: TeamFolder = {
      id,
      name: t('sidebar.defaultFolderName'),
      botIds: [],
      collapsed: false,
    };
    setTeamFolders([...teamFolders, nextFolder]);
  }, [setTeamFolders, t, teamFolders]);

  const handleToggleFolderCollapsed = useCallback(
    (folderId: string) => {
      setTeamFolders(
        teamFolders.map((f) =>
          f.id === folderId ? { ...f, collapsed: !f.collapsed } : f,
        ),
      );
    },
    [setTeamFolders, teamFolders],
  );

  const handleRenameFolder = useCallback(
    (folderId: string, name: string) => {
      setTeamFolders(
        teamFolders.map((f) => (f.id === folderId ? { ...f, name } : f)),
      );
    },
    [setTeamFolders, teamFolders],
  );

  const handleMoveBotToFolder = useCallback(
    (botId: string, targetFolderId: string | null) => {
      const next = teamFolders.map((folder) => {
        const without = folder.botIds.filter((id) => id !== botId);
        if (folder.id === targetFolderId) {
          return { ...folder, botIds: [...without, botId] };
        }
        return { ...folder, botIds: without };
      });
      setTeamFolders(next);
    },
    [setTeamFolders, teamFolders],
  );

  const handleToggleFolderMember = useCallback(
    (folderId: string, botId: string) => {
      const target = teamFolders.find((f) => f.id === folderId);
      if (!target) return;
      const inFolder = target.botIds.includes(botId);
      handleMoveBotToFolder(botId, inFolder ? null : folderId);
    },
    [handleMoveBotToFolder, teamFolders],
  );

  const handleDissolveFolder = useCallback(
    (folderId: string) => {
      setTeamFolders(teamFolders.filter((f) => f.id !== folderId));
      setMutedFolderIds(mutedFolderIds.filter((id) => id !== folderId));
      toast(t('folder.dissolved'));
    },
    [mutedFolderIds, setMutedFolderIds, setTeamFolders, t, teamFolders],
  );

  const handleToggleMuteFolder = useCallback(
    async (folder: TeamFolder) => {
      if (inFlightFolderMuteRef.current.has(folder.id)) return;
      inFlightFolderMuteRef.current.add(folder.id);

      const currentMuted = getPrefsState().notifications.mutedFolderIds;
      const currentlyMuted = currentMuted.includes(folder.id);
      const nextMute = !currentlyMuted;

      const applyFolderMuteDelta = (shouldMute: boolean) => {
        const latest = getPrefsState().notifications.mutedFolderIds;
        const next = shouldMute
          ? latest.includes(folder.id)
            ? latest
            : [...latest, folder.id]
          : latest.filter((id) => id !== folder.id);
        setMutedFolderIds(next);
      };

      applyFolderMuteDelta(nextMute);

      try {
        const memberBots = folder.botIds
          .map((id) => botsById.get(id))
          .filter((b): b is Bot => b !== undefined);

        if (!shell || memberBots.length === 0) {
          toast(t(nextMute ? 'folder.mutedDone' : 'folder.unmutedDone'));
          return;
        }

        const settled = await Promise.allSettled(
          memberBots.map((bot) =>
            nextMute
              ? shell.api.muteBot(bot.id, bot.revision)
              : shell.api.unmuteBot(bot.id, bot.revision),
          ),
        );

        const failedHandles: string[] = [];
        settled.forEach((result, idx) => {
          if (result.status === 'rejected') {
            const failedBot = memberBots[idx];
            if (failedBot) failedHandles.push(`@${failedBot.handle}`);
          }
        });

        await refreshAfterMutation();

        if (failedHandles.length > 0) {
          // 部分失败：基于实时最新 prefs 仅增量回滚当前 folder.id，避免覆盖并发的其他文件夹状态
          applyFolderMuteDelta(currentlyMuted);
          toast.error(
            t('folder.mutePartialFail', { bots: failedHandles.join(', ') }),
          );
        } else {
          toast(t(nextMute ? 'folder.mutedDone' : 'folder.unmutedDone'));
        }
      } finally {
        inFlightFolderMuteRef.current.delete(folder.id);
      }
    },
    [botsById, refreshAfterMutation, setMutedFolderIds, shell, t],
  );

  // --- Manual 排序（Pointer Events 拖拽 + ⌥↑/⌥↓） ---

  const commitContainerOrder = useCallback(
    (containerKey: string, nextIds: string[]) => {
      if (containerKey.startsWith('folder:')) {
        const folderId = containerKey.slice('folder:'.length);
        setTeamFolders(
          teamFolders.map((f) =>
            f.id === folderId ? { ...f, botIds: nextIds } : f,
          ),
        );
        return;
      }
      // 更新全局 manualBotOrder：保留其他未在当前容器的 id，替换同级顺序
      const inContainer = new Set(nextIds);
      const others = manualBotOrder.filter((id) => !inContainer.has(id));
      setManualBotOrder([...nextIds, ...others]);
    },
    [manualBotOrder, setManualBotOrder, setTeamFolders, teamFolders],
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

  // --- 会话 & 工作树操作 ---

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

  const handleSaveWorktreeDetails = useCallback(
    async (target: SidebarWorktree, patch: WorktreeDetailsPatch) => {
      if (!shell) return;
      try {
        await shell.api.updateWorktree(target.id, {
          ...patch,
          expected_revision: target.revision,
        });
        await queryClient.invalidateQueries({
          queryKey: queryKeys.bootstrap(),
        });
        toast(t('wt.detailsSaved'));
      } catch (error: unknown) {
        toast.error(describeError(error).text);
      }
    },
    [queryClient, shell, t],
  );

  const handleToggleSleep = useCallback(
    async (wt: SidebarWorktree) => {
      if (!shell) return;
      try {
        if (wt.sleep_state === 'sleeping') {
          await shell.api.wakeWorktree(wt.id);
        } else {
          await shell.api.sleepWorktree(wt.id);
        }
        await queryClient.invalidateQueries({
          queryKey: queryKeys.bootstrap(),
        });
        toast(
          t(wt.sleep_state === 'sleeping' ? 'wt.wokeToast' : 'wt.sleptToast'),
        );
      } catch (error: unknown) {
        toast.error(describeError(error).text);
      }
    },
    [queryClient, shell, t],
  );

  const handleConfirmHandoff = useCallback(
    async (targetBotId: string, instruction: string) => {
      if (!shell || !handoffTarget) return;
      const targetBot = bots.find((b) => b.id === targetBotId);
      const targetLabel =
        handoffTarget.kind === 'worktree'
          ? handoffTarget.worktree.display_name || handoffTarget.worktree.branch
          : handoffTarget.kind === 'session'
            ? handoffTarget.session.title || t('nav.newChat')
            : `@${handoffTarget.bot.handle}`;
      if (handoffTarget.kind === 'worktree') {
        await shell.api.handoverWorktree(handoffTarget.worktree.id, {
          target_bot_id: targetBotId,
          harness_policy: 'keep_current',
          instruction: instruction.trim() || null,
          expected_revision: handoffTarget.worktree.revision,
        });
      } else if (handoffTarget.kind === 'session') {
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
            name: targetLabel,
            bot: targetBot.handle,
          }),
        );
      }
      setHandoffTarget(null);
    },
    [bots, handoffTarget, refreshAfterMutation, shell, t],
  );

  const handleArchiveBot = useCallback(
    async (botId: string) => {
      if (!shell) return;
      const target = bots.find((b) => b.id === botId);
      await shell.api.deleteBot(botId, { mode: 'archive' });
      await refreshAfterMutation();
      if (target) {
        toast(t('bot.archivedToast', { id: target.handle }));
      }
      setDeleteBotTarget(null);
    },
    [bots, refreshAfterMutation, shell, t],
  );

  const handleHardDeleteBot = useCallback(
    async (botId: string, reassignToBotId: string) => {
      if (!shell) return;
      const target = bots.find((b) => b.id === botId);
      await shell.api.deleteBot(botId, {
        mode: 'hard',
        reassign_to_bot_id: reassignToBotId,
      });
      await refreshAfterMutation();
      if (target) {
        toast(t('bot.hardDeletedToast', { id: target.handle }));
      }
      setDeleteBotTarget(null);
    },
    [bots, refreshAfterMutation, shell, t],
  );

  // 渲染单个 Bot 及其紧凑会话/子执行器列表
  const renderBotBlock = (
    bot: Bot,
    containerKey: string,
    siblingIds: string[],
    currentFolderId: string | null,
  ) => {
    const botSessionsAll = sessionsByBot.get(bot.id) ?? [];
    const matchedSessionIds = searchMatch.matchedSessionIdsByBot.get(bot.id);
    const botSessionsFiltered =
      searchMatch.active && matchedSessionIds && matchedSessionIds.size > 0
        ? botSessionsAll.filter((s) => matchedSessionIds.has(s.id))
        : botSessionsAll;

    const { visible: visibleSessions, older: olderSessions } =
      partitionBotSessions(botSessionsFiltered, activeSessionId);

    const botWorktrees = getVisibleWorktreesForBot(bot.id, worktrees, wtPrefs);
    const { active: activeWorktrees, finished: finishedWorktrees } =
      partitionBotWorktrees(botWorktrees);

    const childCount = botSessionsFiltered.length + botWorktrees.length;
    const isExpanded =
      searchMatch.forceExpandedBotIds.has(bot.id) ||
      Boolean(expandedBots[bot.id]);
    const showOlder =
      searchMatch.forceExpandedOlderBotIds.has(bot.id) ||
      Boolean(expandedOlderByBot[bot.id]);
    const showFinishedWt = Boolean(expandedFinishedWtByBot[bot.id]);

    const current =
      route?.kind === 'bot'
        ? route.botId === bot.id
        : Boolean(bot.home_session_id && isSessionCurrent(bot.home_session_id));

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
      <div key={bot.id} className="mb-0.5">
        <BotRow
          bot={bot}
          current={current}
          childCount={childCount}
          expanded={isExpanded}
          pinned={pinnedSet.has(bot.id)}
          dndEnabled={dnd.enabled}
          attention={attention}
          folders={teamFolders}
          currentFolderId={currentFolderId}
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
            handleMoveBotToFolder(bot.id, folderId);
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
          <div className="mt-0.5 space-y-px">
            {sessionsToRender.map((session) => (
              <SessionRow
                key={session.id}
                session={session}
                bot={bot}
                project={findProject(projects, session.project_id)}
                context="bot"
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
                className="mx-1.5 flex h-6 w-[calc(100%-12px)] items-center rounded-[6px] pl-7 text-left text-[11px] text-muted-foreground transition-colors hover:bg-accent/50 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                {showOlder
                  ? t('sidebar.hideOlder')
                  : t('sidebar.showOlder', {
                      count: String(olderSessions.length),
                    })}
              </button>
            ) : null}

            {activeWorktrees.map((wt) => {
              const linked = sessions.find((s) => s.worktree_id === wt.id);
              return (
                <WorktreeRow
                  key={wt.id}
                  worktree={wt}
                  project={findProject(projects, wt.project_id)}
                  linkedSessionId={linked?.id}
                  context="bot"
                  onHandToBot={(target) => {
                    setHandoffTarget({ kind: 'worktree', worktree: target });
                  }}
                  onEditDetails={(target) => {
                    setEditWtTarget(target);
                  }}
                  onToggleSleep={(target) => {
                    void handleToggleSleep(target);
                  }}
                  onNavigate={onNavigate}
                />
              );
            })}

            {finishedWorktrees.length > 0 ? (
              <div>
                <button
                  type="button"
                  aria-expanded={showFinishedWt}
                  onClick={() => {
                    setExpandedFinishedWtByBot((prev) => ({
                      ...prev,
                      [bot.id]: !prev[bot.id],
                    }));
                  }}
                  className="mx-1.5 flex h-6 w-[calc(100%-12px)] items-center gap-1 rounded-[6px] pl-10 text-left text-[11px] text-muted-foreground transition-colors hover:bg-accent/50 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <ChevronRight
                    aria-hidden="true"
                    className={cn(
                      'size-3 shrink-0 transition-transform duration-150 motion-reduce:transition-none',
                      showFinishedWt && 'rotate-90',
                    )}
                  />
                  <span className="truncate">
                    {t('sidebar.finishedWorkers', {
                      count: String(finishedWorktrees.length),
                    })}
                  </span>
                </button>
                {showFinishedWt ? (
                  <div className="space-y-px">
                    {finishedWorktrees.map((wt) => {
                      const linked = sessions.find(
                        (s) => s.worktree_id === wt.id,
                      );
                      return (
                        <WorktreeRow
                          key={wt.id}
                          worktree={wt}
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
                            setEditWtTarget(target);
                          }}
                          onToggleSleep={(target) => {
                            void handleToggleSleep(target);
                          }}
                          onNavigate={onNavigate}
                        />
                      );
                    })}
                  </div>
                ) : null}
              </div>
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
    teamFolders.some((f) =>
      f.botIds.some(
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
              <DropdownMenuSeparator />
              <DropdownMenuItem onSelect={handleCreateFolder}>
                <FolderPlus />
                {t('sidebar.newFolder')}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>

          <Tooltip>
            <TooltipTrigger asChild>
              <button
                type="button"
                aria-label={t('nav.newBot')}
                data-testid="sidebar-new-bot"
                onClick={() => {
                  openDialog('new-bot');
                }}
                className="flex size-6 items-center justify-center rounded-[6px] text-muted-foreground transition-colors hover:bg-accent/70 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                <Plus aria-hidden="true" className="size-3.5" />
              </button>
            </TooltipTrigger>
            <TooltipContent>{t('nav.newBot')}</TooltipContent>
          </Tooltip>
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
        className="min-h-0 flex-1 overflow-y-auto pb-2"
      >
        {isLoading ? (
          <div className="space-y-2 px-2 py-2">
            <Skeleton className="h-10 w-full rounded-[6px]" />
            <Skeleton className="h-10 w-full rounded-[6px]" />
            <Skeleton className="h-10 w-full rounded-[6px]" />
          </div>
        ) : errorMessage ? (
          <div
            role="alert"
            className="mx-2 my-2 rounded-[6px] border border-destructive/30 bg-card px-2.5 py-2 text-xs text-destructive"
          >
            {errorMessage}
          </div>
        ) : (
          <>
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
                  className="mx-2.5 my-1.5 h-px bg-border/70"
                />
              </section>
            ) : null}

            {/* C10：TeamFolder 本地折叠分组 */}
            {teamFolders.map((folder) => {
              const folderBotsRaw = folder.botIds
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
                !searchMatch.forceExpandedFolderIds.has(folder.id) &&
                folderBots.length === 0
              ) {
                return null;
              }

              const isExpanded = searchMatch.active
                ? searchMatch.forceExpandedFolderIds.has(folder.id) ||
                  !folder.collapsed
                : !folder.collapsed;

              const isFolderMuted = mutedFolderIds.includes(folder.id);
              const unpinnedFolder: TeamFolder = {
                ...folder,
                botIds: folder.botIds.filter((id) => !pinnedSet.has(id)),
              };
              const rollup = computeFolderRollup(
                unpinnedFolder,
                botsById,
                attentionByBot,
                isFolderMuted,
                dnd,
              );

              return (
                <div key={folder.id} className="mb-0.5">
                  <TeamFolderRow
                    folder={folder}
                    expanded={isExpanded}
                    muted={isFolderMuted}
                    rollup={rollup}
                    allBots={visibleBots}
                    onToggleExpand={() => {
                      handleToggleFolderCollapsed(folder.id);
                    }}
                    onRename={(name) => {
                      handleRenameFolder(folder.id, name);
                    }}
                    onToggleMember={(botId) => {
                      handleToggleFolderMember(folder.id, botId);
                    }}
                    onToggleMuteFolder={() => {
                      void handleToggleMuteFolder(folder);
                    }}
                    onDissolve={() => {
                      handleDissolveFolder(folder.id);
                    }}
                  />
                  {isExpanded ? (
                    <div className="mt-0.5 pl-1">
                      {folderBots.map((bot) =>
                        renderBotBlock(
                          bot,
                          `folder:${folder.id}`,
                          folderBots.map((b) => b.id),
                          folder.id,
                        ),
                      )}
                    </div>
                  ) : null}
                </div>
              );
            })}

            {/* 未分组 Bot 列表 */}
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
          </>
        )}
      </div>

      {/* 弹窗组 */}
      <HandToBotDialog
        open={handoffTarget !== null}
        onOpenChange={(open) => {
          if (!open) setHandoffTarget(null);
        }}
        targetName={
          handoffTarget?.kind === 'worktree'
            ? handoffTarget.worktree.display_name ||
              handoffTarget.worktree.branch
            : handoffTarget?.kind === 'session'
              ? handoffTarget.session.title || t('nav.newChat')
              : handoffTarget?.kind === 'bot'
                ? `@${handoffTarget.bot.handle}`
                : ''
        }
        currentBotId={
          handoffTarget?.kind === 'worktree'
            ? (handoffTarget.worktree.owner_bot_id ?? null)
            : handoffTarget?.kind === 'session'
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

      <WorktreeDetailsDialog
        open={editWtTarget !== null}
        worktree={editWtTarget}
        onOpenChange={(open) => {
          if (!open) setEditWtTarget(null);
        }}
        onSave={(targetWt, patch) => {
          void handleSaveWorktreeDetails(targetWt, patch);
          setEditWtTarget(null);
        }}
      />

      <ResetHomeChatDialog
        open={busyReset !== null}
        botHandle={busyReset?.bot.handle ?? ''}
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
