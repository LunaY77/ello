import { useQueryClient } from '@tanstack/react-query';
import { Check, ChevronsUpDown, Plus } from 'lucide-react';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type SyntheticEvent,
} from 'react';
import { useInRouterContext, useNavigate } from 'react-router';

import { AppSidebar } from './AppSidebar';
import { useChromeI18n } from './chrome-i18n';
import {
  mapConnectionPhaseToHostStatus,
  projectChromeAttention,
  projectSidebarWorkspace,
} from './chrome-live-mappers';
import {
  useChromeAttentionData,
  useChromeBotFolders,
  useChromeBots,
  useChromeLiveApi,
  useChromeSessions,
  type ChromeLiveApi,
} from './chrome-live-queries';
import { setChromeHoverPeek, useChromeHoverPeek } from './chrome-shell-state';
import {
  classifySidebarBreakpoint,
  cycleThemeMode,
  deriveSidebarVisualState,
  shouldAutoCollapseSidebar,
  type AppSidebarProps,
  type HostStatus,
  type NeedsYouItem,
  type QuotaSlotContext,
  type SidebarBot,
  type SidebarBotSession,
  type SidebarBreakpointBand,
  type SidebarNavItemId,
  type SidebarVisualState,
} from './chrome-types';

import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import { paths, type Route } from '@/config/paths';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import { useNow } from '@/hooks/use-now';
import type {
  Bot,
  BotFolderView,
  InboxItem,
  Session,
  WorkItemView,
} from '@/lib/api';
import {
  HOST_HEALTHZ_TIMEOUT_MS,
  probeHostHealthz,
} from '@/lib/api/domains/system';
import { describeError } from '@/lib/errors';
import { navigateTo, useRoute } from '@/lib/navigation';
import { useConnectionPhase } from '@/store/connection';
import {
  getOverlaysState,
  useDeckOverlay,
  useOverlaysActions,
} from '@/store/overlays';
import {
  deriveDefaultHostName,
  getPrefsState,
  HOST_PROFILE_ID_LOCAL,
  useActiveHostProfile,
  useCollapsedFolderIds,
  useHostProfiles,
  useIsDndActive,
  usePrefsActions,
  useSidebarCollapsedBotIds,
  useSidebarPrefs,
  useTheme,
  type SavedHostProfile,
} from '@/store/prefs';
import { cn } from '@/utils/cn';

export interface LiveAppSidebarProps {
  /** 可选控制面 API 客户端（默认读取 `ChromeLiveApiContext`）。 */
  api?: ChromeLiveApi | null;
  /** 可选由外层注入的实时 Bots 列表（传入时跳过重复查询）。 */
  bots?: readonly Bot[];
  /** 可选由外层注入的实时 Bot 文件夹列表（传入时跳过重复查询）。 */
  folders?: readonly BotFolderView[];
  /** 可选由外层注入的实时会话列表（传入时跳过重复查询）。 */
  sessions?: readonly Session[];
  /** 会话列表是否已全量加载完毕（影响未读会话精确归零计算）。 */
  allSessionsLoaded?: boolean;
  /** 可选由外层注入的 `status=needs_you` 工作项列表。 */
  needsYouWorkItems?: readonly WorkItemView[];
  /** 可选由外层注入的 `state=pending` Inbox 列表。 */
  pendingInbox?: readonly InboxItem[];
  /** 待办数据源是否已完成首屏加载。 */
  attentionLoaded?: boolean;
  /** 左下角通用额度插槽（与多供应商额度组件解耦，支持静态节点或自适应渲染函数）。 */
  quotaSlot?: AppSidebarProps['quotaSlot'];
  /** 受控固定展开态；未传时自动绑定并持久化至 `prefs.sidebar.collapsed`。 */
  pinned?: boolean;
  onPinnedChange?: (pinned: boolean) => void;
  /** 可选受控悬停临时展开态。 */
  hoverPeek?: boolean;
  onHoverPeekChange?: (hoverPeek: boolean) => void;
  onVisualStateChange?: (state: SidebarVisualState) => void;
  lockExpanded?: boolean;
  onAnimationTransition?: (phase: 'start' | 'end') => void;
  onSelectNav?: (id: SidebarNavItemId) => void;
  onSelectBot?: (bot: SidebarBot) => void;
  onCreateBotSession?: (bot: SidebarBot) => void;
  onOpenBotProfile?: (bot: SidebarBot) => void;
  onSelectSession?: (session: SidebarBotSession, bot: SidebarBot) => void;
  onSelectNeedsYou?: (item: NeedsYouItem) => void;
  onViewAllNeedsYou?: () => void;
  onOpenDeck?: () => void;
  onCreateBot?: () => void;
  onOpenSettings?: () => void;
  /** 当前工作台分屏面板数（用于 `< 1440px && paneCount >= 3` 自动收起为 `56px` 窄轨）。 */
  paneCount?: number;
  /** 显式关闭视口断点自动收起（默认 `false` 开启）。 */
  disableResponsiveAutoCollapse?: boolean;
  /** 切换已保存主机书签的回调（支持同步或异步 Promise，由连接层注入）。 */
  onSwitchHostProfile?: (profile: SavedHostProfile) => void | Promise<void>;
  /** 打开添加主机流程的回调。 */
  onAddHost?: () => void;
  /** 仅用于测试注入 `/healthz` 探测函数。 */
  probeFetchOverride?: typeof fetch;
  simulateMacTrafficLights?: boolean;
  isMac?: boolean;
  ariaLabel?: string;
  testIdPrefix?: string;
  className?: string;
}

type ProbedHostStatus = HostStatus | 'probing';

function hostStatusDotClass(status: ProbedHostStatus): string {
  if (status === 'online') return 'bg-success';
  if (status === 'reconnecting' || status === 'probing') {
    return 'bg-warning-dot';
  }
  return 'bg-destructive';
}

function resolveActiveNavFromRoute(
  route: Route | null,
): SidebarNavItemId | null {
  if (!route) return null;
  switch (route.kind) {
    case 'home':
    case 'mission-control':
      return 'tasks';
    case 'automations':
      return 'automations';
    case 'connectors':
      return 'connectors';
    default:
      return null;
  }
}

function LiveAppSidebarInner({
  route,
  navigateHref,
  api: apiOverride,
  bots: botsOverride,
  folders: foldersOverride,
  sessions: sessionsOverride,
  allSessionsLoaded: allSessionsLoadedOverride,
  needsYouWorkItems: needsYouWorkItemsOverride,
  pendingInbox: pendingInboxOverride,
  attentionLoaded: attentionLoadedOverride,
  quotaSlot,
  pinned: controlledPinned,
  onPinnedChange,
  hoverPeek: controlledHoverPeek,
  onHoverPeekChange,
  onVisualStateChange,
  lockExpanded = false,
  onAnimationTransition,
  onSelectNav,
  onSelectBot,
  onCreateBotSession,
  onOpenBotProfile,
  onSelectSession,
  onSelectNeedsYou,
  onViewAllNeedsYou,
  onOpenDeck,
  onCreateBot,
  onOpenSettings,
  paneCount = 1,
  disableResponsiveAutoCollapse = false,
  onSwitchHostProfile,
  onAddHost,
  probeFetchOverride,
  simulateMacTrafficLights,
  isMac,
  ariaLabel,
  testIdPrefix = 'chrome',
  className,
}: LiveAppSidebarProps & {
  route: Route | null;
  navigateHref: (href: string) => void;
}) {
  const { locale, pick } = useChromeI18n();
  const queryClient = useQueryClient();
  const api = useChromeLiveApi(apiOverride);
  const [createFolderOpen, setCreateFolderOpen] = useState(false);
  const [folderDraft, setFolderDraft] = useState('');
  const [creatingFolder, setCreatingFolder] = useState(false);
  const [folderError, setFolderError] = useState<string | null>(null);
  const nowMs = useNow(true, 30_000);

  const sidebarPrefs = useSidebarPrefs();
  const collapsedFolderIds = useCollapsedFolderIds();
  const collapsedBotIds = useSidebarCollapsedBotIds();
  const dndActive = useIsDndActive();
  const themeMode = useTheme();
  const hostProfiles = useHostProfiles();
  const activeHostProfile = useActiveHostProfile();
  const prefsActions = usePrefsActions();

  const connectionPhase = useConnectionPhase();
  const deckOverlay = useDeckOverlay();
  const overlaysActions = useOverlaysActions();

  const [viewportWidth, setViewportWidth] = useState<number>(() =>
    typeof window !== 'undefined' ? window.innerWidth : 1440,
  );
  useEffect(() => {
    if (typeof window === 'undefined') return;
    const handleResize = () => {
      setViewportWidth(window.innerWidth);
    };
    window.addEventListener('resize', handleResize);
    return () => {
      window.removeEventListener('resize', handleResize);
    };
  }, []);

  const breakpointBand: SidebarBreakpointBand = classifySidebarBreakpoint(
    viewportWidth,
    paneCount,
  );
  const autoCollapseActive =
    !disableResponsiveAutoCollapse &&
    shouldAutoCollapseSidebar(viewportWidth, paneCount);

  // 首帧挂载若已处于窄/拥挤断点且 store 尚未写入 collapsed=true，先以 collapsed 态渲染，
  // 避免冷启动首帧 260px -> 56px 闪烁与误触发 190ms 动画遮挡；mount effect 立刻将 store 落盘并永久交还单一真相源。
  const [hasSyncedInitialBand, setHasSyncedInitialBand] = useState<boolean>(
    () =>
      controlledPinned !== undefined ||
      disableResponsiveAutoCollapse ||
      !autoCollapseActive ||
      sidebarPrefs.collapsed,
  );

  // 单一原子响应式断点同步：
  // 1. 以全局 `prefs.sidebar.collapsed` 为唯一真相源，杜绝与组件局部 state 撕裂（TopBar / ⌘B / Sonner / WebContentsView 严格同态）。
  // 2. 仅在首帧挂起评估与跨越断点（`prev.band !== breakpointBand`）时同步收起/恢复；
  //    同断点区间内的任何手动展开/收起（来自 Sidebar 按钮、TopBar 按钮或 ⌘B）绝不被反向覆写。
  const responsiveSyncRef = useRef<{
    initialized: boolean;
    band: SidebarBreakpointBand;
  }>({
    initialized: false,
    band: breakpointBand,
  });

  useEffect(() => {
    if (controlledPinned !== undefined || disableResponsiveAutoCollapse) {
      responsiveSyncRef.current = { initialized: false, band: breakpointBand };
      return;
    }

    const prev = responsiveSyncRef.current;
    if (!prev.initialized) {
      responsiveSyncRef.current = { initialized: true, band: breakpointBand };
      if (autoCollapseActive && !getPrefsState().sidebar.collapsed) {
        prefsActions.setSidebarCollapsed(true);
      }
      setHasSyncedInitialBand(true);
      return;
    }

    if (prev.band !== breakpointBand) {
      responsiveSyncRef.current = { initialized: true, band: breakpointBand };
      const targetCollapsed = breakpointBand !== 'wide';
      if (getPrefsState().sidebar.collapsed !== targetCollapsed) {
        prefsActions.setSidebarCollapsed(targetCollapsed);
      }
    }
  }, [
    autoCollapseActive,
    breakpointBand,
    controlledPinned,
    disableResponsiveAutoCollapse,
    prefsActions,
  ]);

  const sharedHoverPeek = useChromeHoverPeek();
  const effectiveCollapsed =
    !hasSyncedInitialBand && autoCollapseActive ? true : sidebarPrefs.collapsed;
  const pinned = controlledPinned ?? !effectiveCollapsed;
  const hoverPeek = controlledHoverPeek ?? sharedHoverPeek;

  const [hostMenuOpen, setHostMenuOpen] = useState(false);
  const [hostSwitching, setHostSwitching] = useState(false);
  const [hostSwitchError, setHostSwitchError] = useState<string | null>(null);
  const [probedStatusById, setProbedStatusById] = useState<
    ReadonlyMap<string, ProbedHostStatus>
  >(() => new Map());

  const hostSwitchInFlightRef = useRef(false);
  const hostSwitchReqSeqRef = useRef(0);
  const creatingFolderRef = useRef(false);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      hostSwitchInFlightRef.current = false;
      creatingFolderRef.current = false;
      setChromeHoverPeek(false);
    };
  }, []);

  // 严格对称避让 Electron 原生浏览器：非固定悬停展开期间持有避让计数（主机弹层由共享 Popover 原语内置遮挡托管）。
  useNativeBrowserOcclusion(!pinned && hoverPeek);

  const botsData = useChromeBots(api, botsOverride);
  const foldersData = useChromeBotFolders(api, foldersOverride);
  const sessionsData = useChromeSessions(api, sessionsOverride);
  const attentionData = useChromeAttentionData(api, {
    needsYouWorkItems: needsYouWorkItemsOverride,
    pendingInbox: pendingInboxOverride,
    attentionLoaded: attentionLoadedOverride,
  });

  const botsById = useMemo(
    () => new Map(botsData.bots.map((bot) => [bot.id, bot])),
    [botsData.bots],
  );

  const attention = useMemo(
    () =>
      projectChromeAttention({
        needsYouWorkItems: attentionData.needsYouWorkItems,
        pendingInbox: attentionData.pendingInbox,
        botsById,
        nowMs,
        locale,
        activeWorkItemId: deckOverlay?.itemId ?? null,
      }),
    [
      attentionData.needsYouWorkItems,
      attentionData.pendingInbox,
      botsById,
      deckOverlay?.itemId,
      locale,
      nowMs,
    ],
  );

  const activeSessionId = route?.kind === 'session' ? route.sessionId : null;
  const activeBotId = useMemo(() => {
    if (route?.kind === 'bot' && route.botId) return route.botId;
    if (route?.kind === 'session' && route.sessionId) {
      const matchedSession = sessionsData.sessions.find(
        (s) => s.id === route.sessionId,
      );
      if (matchedSession?.bot_id) return matchedSession.bot_id;
      const homeOwner = botsData.bots.find(
        (b) => b.home_session_id === route.sessionId,
      );
      return homeOwner?.id ?? null;
    }
    return null;
  }, [botsData.bots, route, sessionsData.sessions]);

  const workspace = useMemo(
    () =>
      projectSidebarWorkspace({
        bots: botsData.bots,
        folders: foldersData.folders,
        sessions: sessionsData.sessions,
        attention,
        collapsedFolderIds,
        activeSessionId,
        nowMs,
        locale,
        allSessionsLoaded:
          allSessionsLoadedOverride ?? sessionsData.allSessionsLoaded,
        attentionLoaded: attentionData.isLoaded,
      }),
    [
      activeSessionId,
      allSessionsLoadedOverride,
      attention,
      attentionData.isLoaded,
      botsData.bots,
      collapsedFolderIds,
      foldersData.folders,
      locale,
      nowMs,
      sessionsData.allSessionsLoaded,
      sessionsData.sessions,
    ],
  );

  const effectiveProfiles = useMemo<readonly SavedHostProfile[]>(() => {
    if (hostProfiles.length > 0) return hostProfiles;
    return [
      {
        id: HOST_PROFILE_ID_LOCAL,
        name: deriveDefaultHostName('local', 'http://127.0.0.1:18421', locale),
        source: 'local',
        baseUrl: 'http://127.0.0.1:18421',
      },
    ];
  }, [hostProfiles, locale]);

  const resolvedHostProfile = activeHostProfile ?? effectiveProfiles[0] ?? null;
  const activeHostStatus: HostStatus =
    mapConnectionPhaseToHostStatus(connectionPhase);

  // 打开主机菜单时轻探非当前主机的 /healthz 状态，关闭时立即中止请求。
  useEffect(() => {
    if (!hostMenuOpen || !resolvedHostProfile) return;
    const targets = effectiveProfiles.filter(
      (profile) => profile.id !== resolvedHostProfile.id,
    );
    if (targets.length === 0) return;

    const controller = new AbortController();
    setProbedStatusById((prev) => {
      const next = new Map(prev);
      for (const target of targets) {
        next.set(target.id, 'probing');
      }
      return next;
    });

    for (const target of targets) {
      void probeHostHealthz(target.baseUrl, {
        timeoutMs: HOST_HEALTHZ_TIMEOUT_MS,
        signal: controller.signal,
        fetchFn: probeFetchOverride,
      }).then((ok) => {
        if (controller.signal.aborted || !mountedRef.current) return;
        setProbedStatusById((prev) => {
          const next = new Map(prev);
          next.set(target.id, ok ? 'online' : 'offline');
          return next;
        });
      });
    }

    return () => {
      controller.abort();
    };
  }, [
    effectiveProfiles,
    hostMenuOpen,
    probeFetchOverride,
    resolvedHostProfile,
  ]);

  const handlePinnedChange = useCallback(
    (nextPinned: boolean) => {
      setChromeHoverPeek(false);
      if (controlledPinned === undefined) {
        prefsActions.setSidebarCollapsed(!nextPinned);
      }
      onPinnedChange?.(nextPinned);
    },
    [controlledPinned, onPinnedChange, prefsActions],
  );

  const handleHoverPeekChange = useCallback(
    (nextHoverPeek: boolean) => {
      setChromeHoverPeek(nextHoverPeek);
      onHoverPeekChange?.(nextHoverPeek);
    },
    [onHoverPeekChange],
  );

  const handleSelectNav = useCallback(
    (id: SidebarNavItemId) => {
      if (onSelectNav) {
        onSelectNav(id);
        return;
      }
      switch (id) {
        case 'search':
          overlaysActions.openDialog('palette');
          break;
        case 'tasks':
          navigateHref(paths.missionControl.getHref());
          break;
        case 'automations':
          navigateHref(paths.automations.getHref());
          break;
        case 'connectors':
          navigateHref(paths.connectors.getHref());
          break;
      }
    },
    [navigateHref, onSelectNav, overlaysActions],
  );

  const handleSelectBot = useCallback(
    (bot: SidebarBot) => {
      if (onSelectBot) {
        onSelectBot(bot);
        return;
      }
      const targetSessionId = bot.latestSessionId ?? bot.homeSessionId ?? null;
      if (targetSessionId) {
        navigateHref(paths.session.getHref(targetSessionId));
        return;
      }
      navigateHref(paths.newChat.getHref(bot.id));
    },
    [navigateHref, onSelectBot],
  );

  const handleCreateBotSession = useCallback(
    (bot: SidebarBot) => {
      if (onCreateBotSession) {
        onCreateBotSession(bot);
        return;
      }
      navigateHref(paths.newChat.getHref(bot.id));
    },
    [navigateHref, onCreateBotSession],
  );

  const handleOpenBotProfile = useCallback(
    (bot: SidebarBot) => {
      if (onOpenBotProfile) {
        onOpenBotProfile(bot);
        return;
      }
      navigateHref(paths.bot.getHref(bot.id));
    },
    [navigateHref, onOpenBotProfile],
  );

  const handleSelectSession = useCallback(
    (session: SidebarBotSession, bot: SidebarBot) => {
      if (onSelectSession) {
        onSelectSession(session, bot);
        return;
      }
      navigateHref(paths.session.getHref(session.id));
    },
    [navigateHref, onSelectSession],
  );

  const handleSelectNeedsYou = useCallback(
    (item: NeedsYouItem) => {
      if (onSelectNeedsYou) {
        onSelectNeedsYou(item);
        return;
      }
      const targetId = item.id.startsWith('inbox:')
        ? item.id
        : item.workItemId || (item.inboxId ? `inbox:${item.inboxId}` : null);
      if (targetId) {
        overlaysActions.openDeckItem(targetId, attention.workItemQueueOrder);
        return;
      }
      if (item.sessionId) {
        navigateHref(paths.session.getHref(item.sessionId));
        return;
      }
      navigateHref(paths.bot.getHref(item.botId));
    },
    [
      attention.workItemQueueOrder,
      navigateHref,
      onSelectNeedsYou,
      overlaysActions,
    ],
  );

  const handleOpenDeck = useCallback(() => {
    if (onOpenDeck) {
      onOpenDeck();
      return;
    }
    const firstTargetId = attention.workItemQueueOrder[0];
    if (firstTargetId) {
      overlaysActions.openDeckItem(firstTargetId, attention.workItemQueueOrder);
      return;
    }
    const firstItem = attention.items[0];
    if (firstItem?.sessionId) {
      navigateHref(paths.session.getHref(firstItem.sessionId));
      return;
    }
    if (onViewAllNeedsYou) {
      onViewAllNeedsYou();
      return;
    }
    navigateHref(paths.root.getHref());
  }, [
    attention.items,
    attention.workItemQueueOrder,
    navigateHref,
    onOpenDeck,
    onViewAllNeedsYou,
    overlaysActions,
  ]);

  const handleViewAllNeedsYou = useCallback(() => {
    if (onViewAllNeedsYou) {
      onViewAllNeedsYou();
      return;
    }
    navigateHref(paths.missionControl.getHref());
  }, [navigateHref, onViewAllNeedsYou]);

  const handleToggleGroup = useCallback(
    (groupId: string) => {
      prefsActions.toggleFolderCollapsed(groupId);
    },
    [prefsActions],
  );

  const handleToggleBotCollapsed = useCallback(
    (botId: string) => {
      prefsActions.toggleBotSessionsCollapsed(botId);
    },
    [prefsActions],
  );

  const handleCreateBot = useCallback(() => {
    if (onCreateBot) {
      onCreateBot();
      return;
    }
    overlaysActions.openDialog('new-bot');
  }, [onCreateBot, overlaysActions]);

  const handleOpenCreateFolder = useCallback(() => {
    setFolderDraft('');
    setFolderError(null);
    setCreateFolderOpen(true);
  }, []);

  const handleCreateFolderOpenChange = useCallback((nextOpen: boolean) => {
    if (!nextOpen && creatingFolderRef.current) return;
    setCreateFolderOpen(nextOpen);
    if (!nextOpen) {
      setFolderError(null);
    }
  }, []);

  const handleSubmitCreateFolder = useCallback(
    async (event: SyntheticEvent<HTMLFormElement>) => {
      event.preventDefault();
      const trimmed = folderDraft.trim();
      if (!trimmed) {
        setFolderError(
          pick({ zh: '请输入分组名称', en: 'Folder name is required' }),
        );
        return;
      }
      const duplicate = foldersData.folders.some(
        (folder) => folder.name.trim().toLowerCase() === trimmed.toLowerCase(),
      );
      if (duplicate) {
        setFolderError(
          pick({
            zh: '已存在同名分组',
            en: 'A folder with this name already exists',
          }),
        );
        return;
      }
      if (!api || creatingFolderRef.current) return;
      creatingFolderRef.current = true;
      setCreatingFolder(true);
      setFolderError(null);
      try {
        await api.createBotFolder({ name: trimmed });
        await queryClient.invalidateQueries({ queryKey: ['bot-folders'] });
        if (mountedRef.current) {
          setCreateFolderOpen(false);
          setFolderDraft('');
        }
      } catch (err: unknown) {
        if (mountedRef.current) {
          setFolderError(describeError(err, locale).text);
        }
      } finally {
        creatingFolderRef.current = false;
        if (mountedRef.current) {
          setCreatingFolder(false);
        }
      }
    },
    [api, folderDraft, foldersData.folders, locale, pick, queryClient],
  );

  const handleHostMenuOpenChange = useCallback((nextOpen: boolean) => {
    if (!nextOpen && hostSwitchInFlightRef.current) return;
    hostSwitchReqSeqRef.current += 1;
    setHostSwitchError(null);
    setHostMenuOpen(nextOpen);
  }, []);

  const handleSelectHostProfile = useCallback(
    async (profile: SavedHostProfile, isActive: boolean) => {
      if (isActive) {
        if (!hostSwitchInFlightRef.current) {
          setHostSwitchError(null);
          setHostMenuOpen(false);
        }
        return;
      }
      if (hostSwitchInFlightRef.current) return;
      hostSwitchInFlightRef.current = true;
      const reqSeq = ++hostSwitchReqSeqRef.current;
      setHostSwitching(true);
      setHostSwitchError(null);
      try {
        if (onSwitchHostProfile) {
          await onSwitchHostProfile(profile);
        } else {
          prefsActions.setActiveHostProfile(profile.id);
        }
        if (mountedRef.current && hostSwitchReqSeqRef.current === reqSeq) {
          setHostMenuOpen(false);
        }
      } catch (err: unknown) {
        if (mountedRef.current && hostSwitchReqSeqRef.current === reqSeq) {
          const message =
            err instanceof Error && err.message.trim()
              ? err.message
              : pick({
                  zh: '切换主机失败，请重试',
                  en: 'Failed to switch host, please retry',
                });
          setHostSwitchError(message);
        }
      } finally {
        if (hostSwitchReqSeqRef.current === reqSeq) {
          hostSwitchInFlightRef.current = false;
        }
        if (mountedRef.current && hostSwitchReqSeqRef.current === reqSeq) {
          setHostSwitching(false);
        }
      }
    },
    [onSwitchHostProfile, pick, prefsActions],
  );

  const handleToggleDnd = useCallback(() => {
    prefsActions.setDnd({
      enabled: !dndActive,
      untilIso: null,
    });
  }, [dndActive, prefsActions]);

  const handleToggleTheme = useCallback(() => {
    prefsActions.setTheme(cycleThemeMode(themeMode));
  }, [prefsActions, themeMode]);

  const handleOpenSettings = useCallback(() => {
    if (onOpenSettings) {
      onOpenSettings();
      return;
    }
    overlaysActions.openSettings();
    const targetTab = getOverlaysState().settingsTab;
    navigateHref(paths.settings.getHref(targetTab));
  }, [navigateHref, onOpenSettings, overlaysActions]);

  const statusTextOf = (status: ProbedHostStatus): string => {
    if (status === 'online') return pick({ zh: '在线', en: 'Online' });
    if (status === 'probing') return pick({ zh: '探测中', en: 'Probing' });
    if (status === 'reconnecting') {
      return pick({ zh: '重连中', en: 'Reconnecting' });
    }
    return pick({ zh: '离线', en: 'Offline' });
  };

  const renderHostSlot = useCallback(
    (ctx: QuotaSlotContext) => {
      const hostLabel =
        resolvedHostProfile?.name ?? pick({ zh: '本机', en: 'This Mac' });
      const activeStatusText = statusTextOf(activeHostStatus);
      const isExpanded = !ctx.collapsed;
      return (
        <Popover open={hostMenuOpen} onOpenChange={handleHostMenuOpenChange}>
          <PopoverTrigger asChild>
            <button
              type="button"
              data-testid={`${testIdPrefix}-host-switcher`}
              aria-label={
                !isExpanded
                  ? `${hostLabel} (${activeStatusText})`
                  : pick({
                      zh: `切换主机，当前 ${hostLabel}`,
                      en: `Switch host, active ${hostLabel}`,
                    })
              }
              aria-haspopup="listbox"
              aria-expanded={hostMenuOpen}
              className={cn(
                'ello-press-subtle flex items-center rounded-[var(--radius-sm)] text-xs font-medium text-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.05]',
                isExpanded
                  ? 'h-[30px] min-w-0 flex-1 gap-[7px] px-[8px]'
                  : 'size-[32px] shrink-0 justify-center p-0',
              )}
            >
              <span
                aria-hidden="true"
                className={cn(
                  'size-[7px] shrink-0 rounded-full',
                  hostStatusDotClass(activeHostStatus),
                )}
              />
              {isExpanded ? (
                <>
                  <span className="min-w-0 flex-1 truncate text-left">
                    {hostLabel}
                  </span>
                  <ChevronsUpDown
                    aria-hidden="true"
                    className="size-[12px] shrink-0 text-muted-foreground"
                  />
                </>
              ) : null}
            </button>
          </PopoverTrigger>
          <PopoverContent
            side="top"
            align="start"
            sideOffset={6}
            data-testid={`${testIdPrefix}-host-switcher-popover`}
            onEscapeKeyDown={(event) => {
              if (hostSwitchInFlightRef.current) event.preventDefault();
            }}
            onPointerDownOutside={(event) => {
              if (hostSwitchInFlightRef.current) event.preventDefault();
            }}
            className="w-[244px] rounded-[var(--radius-lg)] border border-border bg-popover p-1 shadow-md"
          >
            <div
              role="listbox"
              aria-label={pick({ zh: '已保存主机', en: 'Saved hosts' })}
              className="flex flex-col gap-0.5"
            >
              {effectiveProfiles.map((profile) => {
                const isActive = profile.id === resolvedHostProfile?.id;
                const rowStatus: ProbedHostStatus = isActive
                  ? activeHostStatus
                  : (probedStatusById.get(profile.id) ?? 'probing');
                return (
                  <button
                    key={profile.id}
                    type="button"
                    role="option"
                    aria-selected={isActive}
                    disabled={hostSwitching}
                    data-testid={`${testIdPrefix}-host-option-${profile.id}`}
                    onClick={() => {
                      void handleSelectHostProfile(profile, isActive);
                    }}
                    className={cn(
                      'flex h-8 w-full items-center justify-between gap-2 rounded-[var(--radius-sm)] px-2 text-left text-xs transition-colors disabled:opacity-60',
                      isActive
                        ? 'bg-accent font-medium text-foreground'
                        : 'text-foreground hover:bg-accent/60',
                    )}
                  >
                    <span className="flex min-w-0 flex-1 items-center gap-2">
                      <span
                        aria-hidden="true"
                        className={cn(
                          'size-[7px] shrink-0 rounded-full',
                          hostStatusDotClass(rowStatus),
                        )}
                      />
                      <span className="truncate">{profile.name}</span>
                    </span>
                    <span className="flex shrink-0 items-center gap-1.5">
                      <span
                        className={cn(
                          'text-2xs',
                          rowStatus === 'offline'
                            ? 'text-destructive'
                            : 'text-muted-foreground',
                        )}
                      >
                        {statusTextOf(rowStatus)}
                      </span>
                      <span className="inline-flex w-3.5 items-center justify-center">
                        {isActive ? (
                          <Check
                            aria-hidden="true"
                            className="size-3.5 text-foreground"
                          />
                        ) : null}
                      </span>
                    </span>
                  </button>
                );
              })}
            </div>
            {hostSwitchError ? (
              <p
                role="alert"
                data-testid={`${testIdPrefix}-host-switch-error`}
                className="px-2 pt-1.5 pb-1 text-2xs text-destructive"
              >
                {hostSwitchError}
              </p>
            ) : null}
            {onAddHost ? (
              <>
                <div className="my-1 border-t border-border" />
                <button
                  type="button"
                  disabled={hostSwitching}
                  data-testid={`${testIdPrefix}-host-add-btn`}
                  onClick={() => {
                    if (hostSwitchInFlightRef.current) return;
                    setHostMenuOpen(false);
                    onAddHost();
                  }}
                  className="flex h-[30px] w-full items-center gap-2 rounded-[var(--radius-sm)] px-2 text-left text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-foreground disabled:opacity-60"
                >
                  <Plus aria-hidden="true" className="size-3.5 shrink-0" />
                  <span>{pick({ zh: '添加主机', en: 'Add host' })}</span>
                </button>
              </>
            ) : null}
          </PopoverContent>
        </Popover>
      );
    },
    // eslint-disable-next-line react-hooks/exhaustive-deps -- statusTextOf 仅依赖 pick
    [
      activeHostStatus,
      effectiveProfiles,
      handleHostMenuOpenChange,
      handleSelectHostProfile,
      hostMenuOpen,
      hostSwitchError,
      hostSwitching,
      onAddHost,
      pick,
      probedStatusById,
      resolvedHostProfile,
      testIdPrefix,
    ],
  );

  const activeNavId = resolveActiveNavFromRoute(route);

  return (
    <>
      <AppSidebar
        pinned={pinned}
        onPinnedChange={handlePinnedChange}
        hoverPeek={hoverPeek}
        onHoverPeekChange={handleHoverPeekChange}
        onVisualStateChange={(state) => {
          onVisualStateChange?.(
            deriveSidebarVisualState(
              state === 'pinned',
              state === 'hover-peek',
            ),
          );
        }}
        lockExpanded={lockExpanded || hostMenuOpen || createFolderOpen}
        onAnimationTransition={onAnimationTransition}
        activeNavId={activeNavId}
        onSelectNav={handleSelectNav}
        needsYouItems={attention.items}
        onSelectNeedsYou={handleSelectNeedsYou}
        onViewAllNeedsYou={handleViewAllNeedsYou}
        onOpenDeck={handleOpenDeck}
        ungroupedBots={workspace.ungroupedBots}
        groups={workspace.groups}
        activeBotId={activeBotId}
        onSelectBot={handleSelectBot}
        onCreateBotSession={handleCreateBotSession}
        onOpenBotProfile={handleOpenBotProfile}
        onSelectSession={handleSelectSession}
        collapsedBotIds={collapsedBotIds}
        onToggleBotCollapsed={handleToggleBotCollapsed}
        onToggleGroup={handleToggleGroup}
        onCreateBot={handleCreateBot}
        onCreateGroup={api ? handleOpenCreateFolder : undefined}
        quotaSlot={quotaSlot}
        host={{
          id: resolvedHostProfile?.id ?? HOST_PROFILE_ID_LOCAL,
          label:
            resolvedHostProfile?.name ??
            pick({ zh: '本机服务', en: 'Local service' }),
          status: activeHostStatus,
        }}
        hostMenuOpen={hostMenuOpen}
        hostSlot={renderHostSlot}
        dndEnabled={dndActive}
        onToggleDnd={handleToggleDnd}
        themeMode={themeMode}
        onToggleTheme={handleToggleTheme}
        onOpenSettings={handleOpenSettings}
        simulateMacTrafficLights={simulateMacTrafficLights}
        isMac={isMac}
        ariaLabel={ariaLabel}
        testIdPrefix={testIdPrefix}
        className={className}
      />
      <Dialog
        open={createFolderOpen}
        onOpenChange={handleCreateFolderOpenChange}
      >
        <DialogContent
          data-testid={`${testIdPrefix}-create-folder-dialog`}
          className="sm:max-w-[380px]"
        >
          <DialogHeader>
            <DialogTitle className="text-base font-semibold">
              {pick({ zh: '新建分组', en: 'New folder' })}
            </DialogTitle>
            <DialogDescription className="sr-only">
              {pick({
                zh: '输入新建 Bot 分组名称',
                en: 'Enter a name for the new bot folder',
              })}
            </DialogDescription>
          </DialogHeader>
          <form
            onSubmit={(event) => {
              void handleSubmitCreateFolder(event);
            }}
            className="grid gap-3"
          >
            <input
              type="text"
              autoFocus
              maxLength={64}
              data-testid={`${testIdPrefix}-folder-name-input`}
              aria-label={pick({ zh: '分组名称', en: 'Folder name' })}
              placeholder={pick({
                zh: '例如：工程研发',
                en: 'e.g. Engineering',
              })}
              value={folderDraft}
              disabled={creatingFolder}
              onChange={(event) => {
                setFolderDraft(event.target.value);
                if (folderError) setFolderError(null);
              }}
              className="h-9 w-full rounded-[var(--radius-sm)] border border-border bg-paper px-3 text-sm text-foreground focus:border-ring focus:outline-none"
            />
            {folderError ? (
              <p role="alert" className="text-xs text-destructive">
                {folderError}
              </p>
            ) : null}
            <DialogFooter className="gap-2">
              <Button
                type="button"
                variant="ghost"
                size="sm"
                disabled={creatingFolder}
                onClick={() => {
                  if (creatingFolderRef.current) return;
                  setCreateFolderOpen(false);
                }}
              >
                {pick({ zh: '取消', en: 'Cancel' })}
              </Button>
              <Button
                type="submit"
                size="sm"
                data-testid={`${testIdPrefix}-folder-name-submit`}
                disabled={!folderDraft.trim() || creatingFolder}
              >
                {pick({ zh: '创建', en: 'Create' })}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </>
  );
}

function LiveAppSidebarWithRouter(props: LiveAppSidebarProps) {
  const route = useRoute();
  const routerNavigate = useNavigate();
  const navigateHref = useCallback(
    (href: string) => {
      void routerNavigate(href);
    },
    [routerNavigate],
  );
  return (
    <LiveAppSidebarInner {...props} route={route} navigateHref={navigateHref} />
  );
}

/**
 * 真实数据接入的桌面主左侧栏容器：
 * - 实时消费 `GET /v1/bots`、`GET /v1/bot-folders`、`GET /v1/sessions`（各 Bot 活跃/未关闭与跨 Bot 投递会话）
 *   及去重 `Needs you` / `Pending Inbox` 待办队列；
 * - 暴露 `quotaSlot` 与左下角多供应商额度组件彻底解耦；
 * - 统一接入新建 Bot、全局 Mission Control、设置目录、侧栏折叠持久化偏好、键盘焦点导航，
 *   并对悬停展开与全部内置弹层对称维护 `useNativeBrowserOcclusion`。
 */
export function LiveAppSidebar(props: LiveAppSidebarProps) {
  const inRouter = useInRouterContext();
  if (inRouter) {
    return <LiveAppSidebarWithRouter {...props} />;
  }
  return (
    <LiveAppSidebarInner
      {...props}
      route={null}
      navigateHref={(href) => {
        navigateTo(href);
      }}
    />
  );
}
