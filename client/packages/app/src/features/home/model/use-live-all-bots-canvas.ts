import { useQueryClient, type InfiniteData } from '@tanstack/react-query';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import type {
  AllBotsAttentionShortcut,
  AllBotsConnectionState,
  AllBotsFolderGroup,
  AllBotsFolderOption,
} from '../components/all-bots-types';

import {
  buildAllBotsFolderGroups,
  collectVisibleOrderedBotIds,
  filterAllBotsCanvasData,
  isDeckWorkItemId,
  mapAttentionToShortcuts,
  mapBotFoldersToOptions,
  mapConnectionPhaseToCanvasState,
  stepFocusedBotId,
  validateBotFolderName,
} from './all-bots-canvas-mappers';

import { paths } from '@/config/paths';
import { useAttention } from '@/features/approvals';
import {
  invalidateWorkItemQueries,
  queryKeys,
  useBotFolders,
  useBots,
  useSessions,
  useShell,
  useWorkItemRealtimeSync,
  type ConnectionSession,
} from '@/features/connection';
import { formatPureBotName } from '@/features/sessions';
import { useI18n } from '@/hooks/use-i18n';
import type {
  Bot,
  BotFolderListResponse,
  BotFolderView,
  BotPage,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import { navigate, navigateBot, navigateTo } from '@/lib/navigation';
import { useConnectionView } from '@/store/connection';
import { useOverlaysActions } from '@/store/overlays';
import {
  getPrefsState,
  useCollapsedFolderIds,
  usePrefsActions,
} from '@/store/prefs';

/** `useLiveAllBotsCanvas` 可选回调与受控覆写项。 */
export interface UseLiveAllBotsCanvasOptions {
  /** 点击 Bot 卡片或泳道头回调（缺省导航至 `/b/:botId`）。 */
  readonly onOpenBot?: (botId: string) => void;
  /** 点击会话缩略图回调（缺省导航至 `/s/:sessionId`）。 */
  readonly onOpenSession?: (sessionId: string, botId: string) => void;
  /** 点击 0 会话 Bot 占位区「开始新对话」回调（缺省导航至 `/b/:botId`）。 */
  readonly onStartNewChat?: (botId: string) => void;
  /** 点击顶部待处理区「查看全部 N 项」回调（缺省导航至 `/mission-control`）。 */
  readonly onOpenAllTasks?: () => void;
  /** 点击「新建 Bot」或 0-Bot 空态 CTA 回调（缺省打开全局新建 Bot 弹窗）。 */
  readonly onCreateBot?: () => void;
  /** 点击顶部「等你处理」工作项快捷卡回调（缺省调用全局 `openDeckItem(itemId, queueOrder)`）。 */
  readonly onOpenDeckItem?: (
    itemId: string,
    queueOrder: readonly string[],
  ) => void;
  /** 可选受控折叠文件夹 ID 集合（缺省持久化读取 `store/prefs` 的 `collapsedFolderIds`）。 */
  readonly collapsedFolderIds?: ReadonlySet<string> | readonly string[];
  /** 可选受控文件夹折叠切换回调（缺省持久化写入 `store/prefs`）。 */
  readonly onToggleFolderCollapse?: (
    folderId: string,
    collapsed: boolean,
  ) => void;
}

/** `useLiveAllBotsCanvas` 返回的完整状态、过滤视图模型与真实后端写入句柄。 */
export interface UseLiveAllBotsCanvasResult {
  readonly status: 'loading' | 'error' | 'ready';
  readonly errorMessage: string | null;
  readonly retry: () => void;
  readonly connectionState: AllBotsConnectionState;
  readonly reconnect: () => void;
  readonly totalBotCount: number;
  readonly matchedBotCount: number;
  readonly groups: readonly AllBotsFolderGroup[];
  readonly attentionItems: readonly AllBotsAttentionShortcut[];
  readonly totalAttentionCount: number;
  readonly deckQueueOrder: readonly string[];
  readonly folders: readonly BotFolderView[];
  readonly folderOptions: readonly AllBotsFolderOption[];
  readonly collapsedFolderIds: ReadonlySet<string>;
  readonly toggleFolderCollapse: (folderId: string, collapsed: boolean) => void;
  readonly searchQuery: string;
  readonly setSearchQuery: (query: string) => void;
  readonly hasSearchQuery: boolean;
  readonly visibleOrderedBotIds: readonly string[];
  readonly focusedBotId: string | null;
  readonly focusedBotName: string | null;
  readonly setFocusedBotId: (botId: string | null) => void;
  readonly stepFocus: (direction: 'next' | 'prev') => void;
  readonly openFocusedBot: () => boolean;
  readonly openAttentionItem: (itemId: string) => void;
  readonly openAllTasks: () => void;
  readonly openBot: (botId: string) => void;
  readonly openSession: (sessionId: string, botId: string) => void;
  readonly startNewChat: (botId: string) => void;
  readonly openCreateBot: () => void;
  readonly createFolder: (rawName: string) => Promise<BotFolderView | null>;
  readonly renameFolder: (
    folderId: string,
    rawName: string,
  ) => Promise<BotFolderView | null>;
  readonly deleteFolder: (folderId: string) => Promise<void>;
  readonly moveBotToFolder: (
    botId: string,
    targetFolderId: string | null,
  ) => Promise<void>;
}

const EMPTY_STRING_SET: ReadonlySet<string> = new Set();

function upsertFolderInCache(
  queryClient: ReturnType<typeof useQueryClient>,
  folder: BotFolderView,
): BotFolderListResponse | undefined {
  const prev = queryClient.getQueryData<BotFolderListResponse>(
    queryKeys.botFolders(),
  );
  queryClient.setQueryData<BotFolderListResponse>(
    queryKeys.botFolders(),
    (cur) => {
      const items = cur?.items ?? [];
      const exists = items.some((entry) => entry.id === folder.id);
      const nextItems = exists
        ? items.map((entry) => (entry.id === folder.id ? folder : entry))
        : [...items, folder];
      return { items: nextItems };
    },
  );
  return prev;
}

function patchBotInAllCaches(
  queryClient: ReturnType<typeof useQueryClient>,
  botId: string,
  updater: (bot: Bot) => Bot,
): void {
  queryClient.setQueriesData<InfiniteData<BotPage>>(
    { queryKey: queryKeys.botsRoot() },
    (old) => {
      if (!old) return old;
      const hasAny = old.pages.some((page) =>
        page.items.some((entry) => entry.id === botId),
      );
      if (!hasAny) return old;
      const pages = old.pages.map((page) => {
        if (!page.items.some((entry) => entry.id === botId)) return page;
        return {
          ...page,
          items: page.items.map((entry) =>
            entry.id === botId ? updater(entry) : entry,
          ),
        };
      });
      return { ...old, pages };
    },
  );
}

/**
 * 「所有 Bot」画布真实后端数据与交互 Hook：
 * - 统一接入 `useBots({ include_paused: true })`、`useBotFolders()`、`GET /v1/sessions`（含主对话）、
 *   `useAttention()`（完整拉取 `GET /v1/items?status=needs_you` 与 `GET /v1/inbox?state=pending`）与实时 SSE 同步；
 * - 顶部「等你处理」点击直调全局 `openDeckItem(itemId, deckQueueOrder)` 携带完整待决队列；
 * - 完整承接文件夹新建 / 重命名 / 解散、Bot 分组归类、折叠状态持久化、搜索过滤与键盘焦点漫游；
 * - 所有写操作均带同步 `useRef` 互斥锁、完整失败回滚与跨主机 `shellRef` / `signal.aborted` 门控。
 */
export function useLiveAllBotsCanvas(
  options: UseLiveAllBotsCanvasOptions = {},
): UseLiveAllBotsCanvasResult {
  const {
    onOpenBot,
    onOpenSession,
    onStartNewChat,
    onOpenAllTasks,
    onCreateBot,
    onOpenDeckItem,
    collapsedFolderIds: controlledCollapsedFolderIds,
    onToggleFolderCollapse,
  } = options;

  const { locale, pick } = useI18n();
  const queryClient = useQueryClient();
  const shell = useShell();
  const connection = useConnectionView();
  const overlayActions = useOverlaysActions();
  const persistedCollapsedIds = useCollapsedFolderIds();
  const { setFolderCollapsed } = usePrefsActions();

  useWorkItemRealtimeSync();

  const botsQuery = useBots({ include_paused: true });
  const botFoldersQuery = useBotFolders();
  const sessionsQuery = useSessions({
    include_home: true,
    limit: 100,
  });
  const attention = useAttention();

  const [trackedShell, setTrackedShell] = useState<ConnectionSession | null>(
    shell,
  );
  const [searchQuery, setSearchQuery] = useState('');
  const [focusedBotId, setFocusedBotId] = useState<string | null>(null);

  // 跨主机切换时同步复位搜索词与焦点 Bot，避免残留旧主机筛选条件与焦点
  if (shell !== trackedShell) {
    setTrackedShell(shell);
    if (searchQuery !== '') setSearchQuery('');
    if (focusedBotId !== null) setFocusedBotId(null);
  }

  // 跟踪最新有效 shell 与 4 项写操作同步互斥锁，跨主机切换时立即清空在途锁
  const shellRef = useRef<ConnectionSession | null>(shell);
  const creatingFolderRef = useRef(false);
  const folderMutationIdsRef = useRef<Set<string>>(new Set());
  const movingBotIdsRef = useRef<Set<string>>(new Set());

  useEffect(() => {
    const prevShell = shellRef.current;
    shellRef.current = shell;
    creatingFolderRef.current = false;
    folderMutationIdsRef.current.clear();
    movingBotIdsRef.current.clear();
    if (prevShell !== null && shell !== null && prevShell !== shell) {
      const targetRoots = new Set([
        'bots',
        'bot-folders',
        'sessions',
        'work-items',
        'inbox',
      ]);
      void queryClient
        .cancelQueries({
          predicate: (query) =>
            typeof query.queryKey[0] === 'string' &&
            targetRoots.has(query.queryKey[0]),
        })
        .then(() => {
          if (shellRef.current !== shell || shell.signal.aborted) return;
          void queryClient.invalidateQueries({
            queryKey: queryKeys.botsRoot(),
          });
          void queryClient.invalidateQueries({
            queryKey: queryKeys.botFolders(),
          });
          void queryClient.invalidateQueries({
            queryKey: queryKeys.sessionsRoot(),
          });
          void queryClient.invalidateQueries({ queryKey: ['inbox'] });
          invalidateWorkItemQueries(queryClient);
        });
    }
  }, [queryClient, shell]);

  useEffect(() => {
    const folderMutations = folderMutationIdsRef.current;
    const movingBots = movingBotIdsRef.current;
    return () => {
      shellRef.current = null;
      creatingFolderRef.current = false;
      folderMutations.clear();
      movingBots.clear();
    };
  }, []);

  const isShellActive = useCallback(
    (activeShell: ConnectionSession): boolean =>
      shellRef.current === activeShell && !activeShell.signal.aborted,
    [],
  );

  const bots = botsQuery.bots;
  const folders = botFoldersQuery.folders;
  const sessions = sessionsQuery.sessions;

  const botsById = useMemo(() => {
    const map = new Map<string, Bot>();
    for (const bot of bots) {
      map.set(bot.id, bot);
    }
    return map;
  }, [bots]);

  const sessionsById = useMemo(() => {
    const map = new Map<string, (typeof sessions)[number]>();
    for (const session of sessions) {
      map.set(session.id, session);
    }
    return map;
  }, [sessions]);

  const homeSessionLabel = pick({ zh: '主对话', en: 'Home' });

  const mappedAttention = useMemo(
    () =>
      mapAttentionToShortcuts({
        attentionItems: attention.items,
        botsById,
        sessionsById,
        homeSessionLabel,
      }),
    [attention.items, botsById, homeSessionLabel, sessionsById],
  );

  const builtGroups = useMemo(
    () =>
      buildAllBotsFolderGroups({
        bots,
        folders,
        sessions,
        attentionItems: attention.items,
        attentionLoaded: attention.isLoaded,
      }),
    [attention.isLoaded, attention.items, bots, folders, sessions],
  );

  const folderOptions = useMemo(
    () => mapBotFoldersToOptions(folders),
    [folders],
  );

  const filtered = useMemo(
    () =>
      filterAllBotsCanvasData({
        groups: builtGroups.groups,
        attentionItems: mappedAttention.shortcuts,
        query: searchQuery,
      }),
    [builtGroups.groups, mappedAttention.shortcuts, searchQuery],
  );

  const baseCollapsedSet = useMemo<ReadonlySet<string>>(() => {
    if (controlledCollapsedFolderIds !== undefined) {
      return controlledCollapsedFolderIds instanceof Set
        ? controlledCollapsedFolderIds
        : new Set(controlledCollapsedFolderIds);
    }
    return new Set(persistedCollapsedIds);
  }, [controlledCollapsedFolderIds, persistedCollapsedIds]);

  // 搜索态临时展开命中分组，清空搜索后自动恢复持久化折叠态
  const effectiveCollapsedSet = filtered.hasQuery
    ? EMPTY_STRING_SET
    : baseCollapsedSet;

  const visibleOrderedBotIds = useMemo(
    () => collectVisibleOrderedBotIds(filtered.groups, effectiveCollapsedSet),
    [effectiveCollapsedSet, filtered.groups],
  );

  const effectiveFocusedBotId = useMemo(() => {
    if (!focusedBotId) return null;
    return visibleOrderedBotIds.includes(focusedBotId) ? focusedBotId : null;
  }, [focusedBotId, visibleOrderedBotIds]);

  const focusedBotName = useMemo(() => {
    if (!effectiveFocusedBotId) return null;
    const bot = botsById.get(effectiveFocusedBotId);
    return bot ? formatPureBotName(bot.name, bot.id) : effectiveFocusedBotId;
  }, [botsById, effectiveFocusedBotId]);

  const handleToggleFolderCollapse = useCallback(
    (folderId: string, collapsed: boolean) => {
      if (onToggleFolderCollapse) {
        onToggleFolderCollapse(folderId, collapsed);
        return;
      }
      setFolderCollapsed(folderId, collapsed);
    },
    [onToggleFolderCollapse, setFolderCollapsed],
  );

  const openBot = useCallback(
    (botId: string) => {
      if (onOpenBot) {
        onOpenBot(botId);
        return;
      }
      navigateBot(botId);
    },
    [onOpenBot],
  );

  const openSession = useCallback(
    (sessionId: string, botId: string) => {
      if (onOpenSession) {
        onOpenSession(sessionId, botId);
        return;
      }
      navigate(sessionId);
    },
    [onOpenSession],
  );

  const startNewChat = useCallback(
    (botId: string) => {
      if (onStartNewChat) {
        onStartNewChat(botId);
        return;
      }
      navigateBot(botId);
    },
    [onStartNewChat],
  );

  const openAllTasks = useCallback(() => {
    if (onOpenAllTasks) {
      onOpenAllTasks();
      return;
    }
    navigateTo(paths.missionControl.getHref());
  }, [onOpenAllTasks]);

  const openCreateBot = useCallback(() => {
    if (onCreateBot) {
      onCreateBot();
      return;
    }
    overlayActions.openDialog('new-bot');
  }, [onCreateBot, overlayActions]);

  const openAttentionItem = useCallback(
    (itemId: string) => {
      const target = mappedAttention.targetByShortcutId.get(itemId);
      if (target?.kind === 'deck') {
        const queueOrder = mappedAttention.deckQueueOrder;
        if (onOpenDeckItem) {
          onOpenDeckItem(target.workItemId, queueOrder);
        } else {
          overlayActions.openDeckItem(target.workItemId, queueOrder);
        }
        return;
      }
      if (target?.kind === 'session') {
        const matched = mappedAttention.shortcuts.find(
          (entry) => entry.itemId === itemId,
        );
        openSession(target.sessionId, matched?.botId ?? '');
        return;
      }
      if (target?.kind === 'mission-control') {
        openAllTasks();
        return;
      }
      if (isDeckWorkItemId(itemId)) {
        const queueOrder = mappedAttention.deckQueueOrder;
        if (onOpenDeckItem) {
          onOpenDeckItem(itemId, queueOrder);
        } else {
          overlayActions.openDeckItem(itemId, queueOrder);
        }
      }
    },
    [
      mappedAttention.deckQueueOrder,
      mappedAttention.shortcuts,
      mappedAttention.targetByShortcutId,
      onOpenDeckItem,
      openAllTasks,
      openSession,
      overlayActions,
    ],
  );

  const stepFocus = useCallback(
    (direction: 'next' | 'prev') => {
      setFocusedBotId((prev) => {
        const activePrev =
          prev && visibleOrderedBotIds.includes(prev) ? prev : null;
        return stepFocusedBotId(visibleOrderedBotIds, activePrev, direction);
      });
    },
    [visibleOrderedBotIds],
  );

  const openFocusedBot = useCallback((): boolean => {
    if (!effectiveFocusedBotId) return false;
    openBot(effectiveFocusedBotId);
    return true;
  }, [effectiveFocusedBotId, openBot]);

  const retry = useCallback(() => {
    void botsQuery.refetch();
    void botFoldersQuery.refetch();
    void sessionsQuery.refetch();
    invalidateWorkItemQueries(queryClient);
    void queryClient.invalidateQueries({ queryKey: ['inbox'] });
  }, [botFoldersQuery, botsQuery, queryClient, sessionsQuery]);

  const reconnect = useCallback(() => {
    shell?.retryNow();
  }, [shell]);

  const createFolder = useCallback(
    async (rawName: string): Promise<BotFolderView | null> => {
      const activeShell = shellRef.current;
      if (!activeShell || activeShell.signal.aborted) return null;
      if (creatingFolderRef.current) return null;

      const checked = validateBotFolderName(rawName);
      if (!checked.ok) {
        const msg =
          checked.reason === 'empty'
            ? pick({
                zh: '请输入文件夹名称',
                en: 'Folder name is required',
              })
            : pick({
                zh: '文件夹名称最多 64 个字符',
                en: 'Folder name must be 64 characters or fewer',
              });
        throw new Error(msg);
      }

      creatingFolderRef.current = true;
      try {
        const created = await activeShell.api.createBotFolder(
          {
            name: checked.name,
            position: folders.length,
            bot_ids: [],
          },
          activeShell.signal,
        );
        if (!isShellActive(activeShell)) return null;
        upsertFolderInCache(queryClient, created);
        setFolderCollapsed(created.id, false);
        void queryClient.invalidateQueries({
          queryKey: queryKeys.botFolders(),
        });
        toast(
          pick({
            zh: `已新建文件夹「${created.name}」`,
            en: `Created folder "${created.name}"`,
          }),
        );
        return created;
      } catch (err: unknown) {
        if (!isShellActive(activeShell)) return null;
        throw err;
      } finally {
        if (shellRef.current === activeShell) {
          creatingFolderRef.current = false;
        }
      }
    },
    [folders.length, isShellActive, pick, queryClient, setFolderCollapsed],
  );

  const renameFolder = useCallback(
    async (
      folderId: string,
      rawName: string,
    ): Promise<BotFolderView | null> => {
      const activeShell = shellRef.current;
      if (!activeShell || activeShell.signal.aborted) return null;
      if (folderMutationIdsRef.current.has(folderId)) return null;

      const target = folders.find((entry) => entry.id === folderId);
      if (!target) return null;

      const checked = validateBotFolderName(rawName);
      if (!checked.ok) {
        const msg =
          checked.reason === 'empty'
            ? pick({
                zh: '请输入文件夹名称',
                en: 'Folder name is required',
              })
            : pick({
                zh: '文件夹名称最多 64 个字符',
                en: 'Folder name must be 64 characters or fewer',
              });
        throw new Error(msg);
      }
      if (checked.name === target.name) {
        return target;
      }

      folderMutationIdsRef.current.add(folderId);
      const prevCache = upsertFolderInCache(queryClient, {
        ...target,
        name: checked.name,
      });
      try {
        const updated = await activeShell.api.updateBotFolder(
          target.id,
          {
            name: checked.name,
            expected_revision: target.revision,
          },
          activeShell.signal,
        );
        if (!isShellActive(activeShell)) return null;
        upsertFolderInCache(queryClient, updated);
        void queryClient.invalidateQueries({
          queryKey: queryKeys.botFolders(),
        });
        toast(
          pick({
            zh: `已重命名为「${updated.name}」`,
            en: `Renamed folder to "${updated.name}"`,
          }),
        );
        return updated;
      } catch (err: unknown) {
        if (!isShellActive(activeShell)) return null;
        if (prevCache) {
          queryClient.setQueryData(queryKeys.botFolders(), prevCache);
        } else {
          void queryClient.invalidateQueries({
            queryKey: queryKeys.botFolders(),
          });
        }
        throw err;
      } finally {
        if (shellRef.current === activeShell) {
          folderMutationIdsRef.current.delete(folderId);
        }
      }
    },
    [folders, isShellActive, pick, queryClient],
  );

  const deleteFolder = useCallback(
    async (folderId: string): Promise<void> => {
      const activeShell = shellRef.current;
      if (!activeShell || activeShell.signal.aborted) return;
      if (folderMutationIdsRef.current.has(folderId)) return;

      const target = folders.find((entry) => entry.id === folderId);
      if (!target) return;

      const memberSnapshots = bots
        .filter((bot) => !bot.archived_at && bot.folder_id === folderId)
        .map((bot) => ({
          id: bot.id,
          folder_id: bot.folder_id ?? null,
          folder_position: bot.folder_position,
        }));
      const prevFoldersCache = queryClient.getQueryData<BotFolderListResponse>(
        queryKeys.botFolders(),
      );
      const wasCollapsed =
        getPrefsState().collapsedFolderIds.includes(folderId);

      folderMutationIdsRef.current.add(folderId);
      queryClient.setQueryData<BotFolderListResponse>(
        queryKeys.botFolders(),
        (cur) =>
          cur
            ? { items: cur.items.filter((entry) => entry.id !== folderId) }
            : cur,
      );
      for (const member of memberSnapshots) {
        patchBotInAllCaches(queryClient, member.id, (prev) => ({
          ...prev,
          folder_id: null,
          folder_position: 0,
        }));
      }
      setFolderCollapsed(folderId, false);

      try {
        await activeShell.api.deleteBotFolder(folderId, activeShell.signal);
        if (!isShellActive(activeShell)) return;
        void Promise.all([
          queryClient.invalidateQueries({ queryKey: queryKeys.botFolders() }),
          queryClient.invalidateQueries({ queryKey: queryKeys.botsRoot() }),
          queryClient.invalidateQueries({ queryKey: queryKeys.bootstrap() }),
        ]);
        toast(
          pick({
            zh: `已解散文件夹「${target.name}」`,
            en: `Ungrouped folder "${target.name}"`,
          }),
        );
      } catch (err: unknown) {
        if (!isShellActive(activeShell)) return;
        if (prevFoldersCache) {
          queryClient.setQueryData(queryKeys.botFolders(), prevFoldersCache);
        }
        for (const member of memberSnapshots) {
          patchBotInAllCaches(queryClient, member.id, (prev) => ({
            ...prev,
            folder_id: member.folder_id,
            folder_position: member.folder_position,
          }));
        }
        if (wasCollapsed) {
          setFolderCollapsed(folderId, true);
        }
        void Promise.all([
          queryClient.invalidateQueries({ queryKey: queryKeys.botFolders() }),
          queryClient.invalidateQueries({ queryKey: queryKeys.botsRoot() }),
        ]);
        toast.error(describeError(err, locale).text);
      } finally {
        if (shellRef.current === activeShell) {
          folderMutationIdsRef.current.delete(folderId);
        }
      }
    },
    [
      bots,
      folders,
      isShellActive,
      locale,
      pick,
      queryClient,
      setFolderCollapsed,
    ],
  );

  const moveBotToFolder = useCallback(
    async (botId: string, targetFolderId: string | null): Promise<void> => {
      const activeShell = shellRef.current;
      if (!activeShell || activeShell.signal.aborted) return;
      if (movingBotIdsRef.current.has(botId)) return;

      const bot = botsById.get(botId);
      if (!bot) return;

      const currentFolderId = bot.folder_id ?? null;
      if (currentFolderId === targetFolderId) return;

      const prevFolderPosition = bot.folder_position;
      const nextPosition = targetFolderId
        ? bots.filter(
            (entry) => !entry.archived_at && entry.folder_id === targetFolderId,
          ).length
        : 0;
      const wasTargetCollapsed =
        targetFolderId !== null &&
        getPrefsState().collapsedFolderIds.includes(targetFolderId);

      movingBotIdsRef.current.add(botId);
      patchBotInAllCaches(queryClient, bot.id, (prev) => ({
        ...prev,
        folder_id: targetFolderId,
        folder_position: nextPosition,
      }));
      if (targetFolderId) {
        setFolderCollapsed(targetFolderId, false);
      }

      try {
        const updated = await activeShell.api.updateBot(
          bot.id,
          {
            expected_revision: bot.revision,
            folder_id: targetFolderId,
            folder_position: nextPosition,
          },
          activeShell.signal,
        );
        if (!isShellActive(activeShell)) return;
        patchBotInAllCaches(queryClient, bot.id, () => updated);
        void queryClient.invalidateQueries({ queryKey: queryKeys.bootstrap() });
        const pureBotName = formatPureBotName(bot.name, bot.id);
        if (targetFolderId) {
          const targetFolder = folders.find(
            (entry) => entry.id === targetFolderId,
          );
          if (targetFolder) {
            toast(
              pick({
                zh: `已将 ${pureBotName} 移入「${targetFolder.name}」`,
                en: `Moved ${pureBotName} to "${targetFolder.name}"`,
              }),
            );
          }
        } else {
          toast(
            pick({
              zh: `已将 ${pureBotName} 移回未分组`,
              en: `Moved ${pureBotName} to Ungrouped`,
            }),
          );
        }
      } catch (err: unknown) {
        if (!isShellActive(activeShell)) return;
        patchBotInAllCaches(queryClient, bot.id, (prev) => ({
          ...prev,
          folder_id: currentFolderId,
          folder_position: prevFolderPosition,
        }));
        if (targetFolderId && wasTargetCollapsed) {
          setFolderCollapsed(targetFolderId, true);
        }
        void queryClient.invalidateQueries({ queryKey: queryKeys.botsRoot() });
        toast.error(describeError(err, locale).text);
      } finally {
        if (shellRef.current === activeShell) {
          movingBotIdsRef.current.delete(botId);
        }
      }
    },
    [
      bots,
      botsById,
      folders,
      isShellActive,
      locale,
      pick,
      queryClient,
      setFolderCollapsed,
    ],
  );

  const isInitialLoading =
    shell === null || (botsQuery.isLoading && bots.length === 0);
  const fatalError =
    botsQuery.isError && bots.length === 0 ? botsQuery.error : null;
  const status: 'loading' | 'error' | 'ready' = isInitialLoading
    ? 'loading'
    : fatalError
      ? 'error'
      : 'ready';
  const errorMessage = fatalError
    ? describeError(fatalError, locale).text
    : null;

  const connectionState = mapConnectionPhaseToCanvasState(
    connection.phase,
    connection.everLive,
  );

  return {
    status,
    errorMessage,
    retry,
    connectionState,
    reconnect,
    totalBotCount: builtGroups.totalBotCount,
    matchedBotCount: filtered.matchedBotCount,
    groups: filtered.groups,
    attentionItems: filtered.attentionItems,
    totalAttentionCount: filtered.attentionItems.length,
    deckQueueOrder: mappedAttention.deckQueueOrder,
    folders,
    folderOptions,
    collapsedFolderIds: effectiveCollapsedSet,
    toggleFolderCollapse: handleToggleFolderCollapse,
    searchQuery,
    setSearchQuery,
    hasSearchQuery: filtered.hasQuery,
    visibleOrderedBotIds,
    focusedBotId: effectiveFocusedBotId,
    focusedBotName,
    setFocusedBotId,
    stepFocus,
    openFocusedBot,
    openAttentionItem,
    openAllTasks,
    openBot,
    openSession,
    startNewChat,
    openCreateBot,
    createFolder,
    renameFolder,
    deleteFolder,
    moveBotToFolder,
  };
}
