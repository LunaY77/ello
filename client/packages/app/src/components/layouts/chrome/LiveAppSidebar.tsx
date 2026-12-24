import { useQueryClient } from '@tanstack/react-query';
import { Check, ChevronsUpDown, FolderPlus, Plus } from 'lucide-react';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type SyntheticEvent as ReactSyntheticEvent,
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
  CHROME_QUERY_KEYS,
  useChromeAttentionData,
  useChromeBotFolders,
  useChromeBots,
  useChromeLiveApi,
  useChromeSessions,
  type ChromeLiveApi,
} from './chrome-live-queries';
import { setChromeHoverPeek, useChromeHoverPeek } from './chrome-shell-state';
import {
  deriveSidebarVisualState,
  type AppSidebarProps,
  type HostStatus,
  type NeedsYouItem,
  type QuotaSlotContext,
  type SidebarBot,
  type SidebarBotSession,
  type SidebarNavItemId,
  type SidebarVisualState,
  type ThemeMode,
} from './chrome-types';

import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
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
import { desktopSetThemeSource } from '@/lib/desktop';
import { navigateTo, useRoute } from '@/lib/navigation';
import { useConnectionPhase } from '@/store/connection';
import {
  getOverlaysState,
  useDeckOverlay,
  useOverlaysActions,
} from '@/store/overlays';
import {
  deriveDefaultHostName,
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
import { useSpacesByKey } from '@/store/workbench';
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
  onSelectSession?: (session: SidebarBotSession, bot: SidebarBot) => void;
  onSelectNeedsYou?: (item: NeedsYouItem) => void;
  onViewAllNeedsYou?: () => void;
  onCreateBot?: () => void;
  /** 覆盖默认原地新建分组弹层行为。 */
  onCreateGroup?: () => void;
  onOpenSettings?: () => void;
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
    case 'mission-control':
      return 'tasks';
    case 'workflows':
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
  onSelectSession,
  onSelectNeedsYou,
  onViewAllNeedsYou,
  onCreateBot,
  onCreateGroup,
  onOpenSettings,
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
  const nowMs = useNow(true, 30_000);

  const sidebarPrefs = useSidebarPrefs();
  const collapsedFolderIds = useCollapsedFolderIds();
  const collapsedBotIds = useSidebarCollapsedBotIds();
  const theme = useTheme();
  const dndActive = useIsDndActive();
  const hostProfiles = useHostProfiles();
  const activeHostProfile = useActiveHostProfile();
  const prefsActions = usePrefsActions();

  const connectionPhase = useConnectionPhase();
  const deckOverlay = useDeckOverlay();
  const overlaysActions = useOverlaysActions();
  const spacesByKey = useSpacesByKey();

  const sharedHoverPeek = useChromeHoverPeek();
  const pinned = controlledPinned ?? !sidebarPrefs.collapsed;
  const hoverPeek = controlledHoverPeek ?? sharedHoverPeek;

  const [hostMenuOpen, setHostMenuOpen] = useState(false);
  const [hostSwitching, setHostSwitching] = useState(false);
  const [hostSwitchError, setHostSwitchError] = useState<string | null>(null);
  const [createGroupOpen, setCreateGroupOpen] = useState(false);
  const [groupNameDraft, setGroupNameDraft] = useState('');
  const [groupCreating, setGroupCreating] = useState(false);
  const [groupError, setGroupError] = useState<string | null>(null);
  const [probedStatusById, setProbedStatusById] = useState<
    ReadonlyMap<string, ProbedHostStatus>
  >(() => new Map());

  const groupInputRef = useRef<HTMLInputElement | null>(null);
  const hostSwitchInFlightRef = useRef(false);
  const hostSwitchReqSeqRef = useRef(0);
  const createGroupInFlightRef = useRef(false);
  const createGroupReqSeqRef = useRef(0);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      hostSwitchInFlightRef.current = false;
      createGroupInFlightRef.current = false;
      setChromeHoverPeek(false);
    };
  }, []);

  // 严格对称避让 Electron 原生浏览器：仅非固定悬停展开、主机弹层或新建分组弹层激活期间持有避让计数，关闭或卸载归零。
  useNativeBrowserOcclusion(
    (!pinned && hoverPeek) || hostMenuOpen || createGroupOpen,
  );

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
        spacesByKey,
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
      spacesByKey,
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

  useEffect(() => {
    if (createGroupOpen) {
      queueMicrotask(() => {
        groupInputRef.current?.focus();
      });
    }
  }, [createGroupOpen]);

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
          navigateHref(paths.workflows.getHref());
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
      navigateHref(paths.bot.getHref(bot.id));
    },
    [navigateHref, onSelectBot],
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
      if (item.workItemId) {
        overlaysActions.openDeckItem(
          item.workItemId,
          attention.workItemQueueOrder,
        );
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

  const handleCreateGroupOpenChange = useCallback((nextOpen: boolean) => {
    if (!nextOpen && createGroupInFlightRef.current) return;
    createGroupReqSeqRef.current += 1;
    if (nextOpen) {
      setGroupNameDraft('');
      setGroupError(null);
    }
    setCreateGroupOpen(nextOpen);
  }, []);

  const handleSubmitCreateGroup = useCallback(
    async (event: ReactSyntheticEvent<HTMLFormElement>) => {
      event.preventDefault();
      const trimmed = groupNameDraft.trim();
      if (!trimmed || createGroupInFlightRef.current) return;
      if (!api) {
        setGroupError(
          pick({
            zh: '服务尚未连接，暂时无法创建分组',
            en: 'Service is not connected; unable to create group',
          }),
        );
        return;
      }
      createGroupInFlightRef.current = true;
      const reqSeq = ++createGroupReqSeqRef.current;
      setGroupCreating(true);
      setGroupError(null);
      try {
        await api.createBotFolder({ name: trimmed });
        await queryClient.invalidateQueries({
          queryKey: CHROME_QUERY_KEYS.botFolders(),
        });
        if (mountedRef.current && createGroupReqSeqRef.current === reqSeq) {
          setGroupNameDraft('');
          setCreateGroupOpen(false);
        }
      } catch (err: unknown) {
        if (mountedRef.current && createGroupReqSeqRef.current === reqSeq) {
          setGroupError(
            err instanceof Error && err.message.trim()
              ? err.message
              : pick({ zh: '创建分组失败', en: 'Failed to create group' }),
          );
        }
      } finally {
        if (createGroupReqSeqRef.current === reqSeq) {
          createGroupInFlightRef.current = false;
        }
        if (mountedRef.current && createGroupReqSeqRef.current === reqSeq) {
          setGroupCreating(false);
        }
      }
    },
    [api, groupNameDraft, pick, queryClient],
  );

  const handleToggleDnd = useCallback(() => {
    prefsActions.setDnd({
      enabled: !dndActive,
      untilIso: null,
    });
  }, [dndActive, prefsActions]);

  const effectiveThemeMode: ThemeMode = useMemo(() => {
    if (theme === 'dark') return 'dark';
    if (theme === 'light') return 'light';
    if (
      typeof document !== 'undefined' &&
      document.documentElement.classList.contains('dark')
    ) {
      return 'dark';
    }
    return 'light';
  }, [theme]);

  const handleToggleTheme = useCallback(() => {
    const nextTheme: ThemeMode =
      effectiveThemeMode === 'dark' ? 'light' : 'dark';
    prefsActions.setTheme(nextTheme);
    void desktopSetThemeSource(nextTheme);
  }, [effectiveThemeMode, prefsActions]);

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

  const createGroupLabel = pick({ zh: '新建分组', en: 'New group' });

  const builtInCreateGroupSlot = !onCreateGroup ? (
    <Popover open={createGroupOpen} onOpenChange={handleCreateGroupOpenChange}>
      <Tooltip>
        <TooltipTrigger asChild>
          <PopoverTrigger asChild>
            <button
              type="button"
              data-testid={`${testIdPrefix}-create-group`}
              aria-label={createGroupLabel}
              aria-haspopup="dialog"
              aria-expanded={createGroupOpen}
              className="ello-press inline-flex size-[22px] items-center justify-center rounded-[var(--radius-sm)] text-muted-foreground transition-colors hover:bg-foreground/[0.05] hover:text-foreground"
            >
              <FolderPlus aria-hidden="true" className="size-[13px]" />
            </button>
          </PopoverTrigger>
        </TooltipTrigger>
        <TooltipContent side="bottom">{createGroupLabel}</TooltipContent>
      </Tooltip>
      <PopoverContent
        side="bottom"
        align="end"
        sideOffset={6}
        data-testid={`${testIdPrefix}-create-group-popover`}
        aria-label={pick({ zh: '新建 Bot 分组', en: 'New Bot group' })}
        onEscapeKeyDown={(event) => {
          if (createGroupInFlightRef.current) event.preventDefault();
        }}
        onPointerDownOutside={(event) => {
          if (createGroupInFlightRef.current) event.preventDefault();
        }}
        className="w-[248px] rounded-[var(--radius-lg)] border border-border bg-popover p-2.5 shadow-md"
      >
        <form
          onSubmit={(event) => {
            void handleSubmitCreateGroup(event);
          }}
          className="flex flex-col gap-2"
        >
          <label
            htmlFor={`${testIdPrefix}-create-group-input`}
            className="text-2xs font-medium text-muted-foreground"
          >
            {createGroupLabel}
          </label>
          <input
            ref={groupInputRef}
            id={`${testIdPrefix}-create-group-input`}
            type="text"
            data-testid={`${testIdPrefix}-create-group-input`}
            value={groupNameDraft}
            disabled={groupCreating}
            onChange={(event) => {
              setGroupNameDraft(event.target.value);
            }}
            placeholder={pick({ zh: '输入分组名称…', en: 'Group name…' })}
            className="h-8 rounded-[var(--radius-sm)] border border-border bg-paper px-2 text-xs text-foreground placeholder:text-muted-foreground focus:border-ring focus:outline-none disabled:opacity-60"
          />
          {groupError ? (
            <p
              role="alert"
              data-testid={`${testIdPrefix}-create-group-error`}
              className="text-2xs text-destructive"
            >
              {groupError}
            </p>
          ) : null}
          <div className="flex items-center justify-end gap-1.5">
            <button
              type="button"
              data-testid={`${testIdPrefix}-create-group-cancel`}
              disabled={groupCreating}
              onClick={() => {
                handleCreateGroupOpenChange(false);
              }}
              className="ello-press h-7 rounded-[var(--radius-sm)] px-2 text-2xs text-muted-foreground hover:bg-foreground/[0.05] hover:text-foreground disabled:opacity-50"
            >
              {pick({ zh: '取消', en: 'Cancel' })}
            </button>
            <button
              type="submit"
              data-testid={`${testIdPrefix}-create-group-submit`}
              disabled={!groupNameDraft.trim() || groupCreating}
              className="ello-press h-7 rounded-[var(--radius-sm)] bg-primary px-2.5 text-2xs font-medium text-primary-foreground disabled:opacity-50"
            >
              {pick({ zh: '创建', en: 'Create' })}
            </button>
          </div>
        </form>
      </PopoverContent>
    </Popover>
  ) : undefined;

  const activeNavId = resolveActiveNavFromRoute(route);

  return (
    <AppSidebar
      pinned={pinned}
      onPinnedChange={handlePinnedChange}
      hoverPeek={hoverPeek}
      onHoverPeekChange={handleHoverPeekChange}
      onVisualStateChange={(state) => {
        onVisualStateChange?.(
          deriveSidebarVisualState(state === 'pinned', state === 'hover-peek'),
        );
      }}
      lockExpanded={lockExpanded || hostMenuOpen || createGroupOpen}
      onAnimationTransition={onAnimationTransition}
      activeNavId={activeNavId}
      onSelectNav={handleSelectNav}
      needsYouItems={attention.items}
      onSelectNeedsYou={handleSelectNeedsYou}
      onViewAllNeedsYou={handleViewAllNeedsYou}
      ungroupedBots={workspace.ungroupedBots}
      groups={workspace.groups}
      activeBotId={activeBotId}
      onSelectBot={handleSelectBot}
      onSelectSession={handleSelectSession}
      collapsedBotIds={collapsedBotIds}
      onToggleBotCollapsed={handleToggleBotCollapsed}
      onToggleGroup={handleToggleGroup}
      onCreateBot={handleCreateBot}
      onCreateGroup={onCreateGroup}
      createGroupSlot={builtInCreateGroupSlot}
      quotaSlot={quotaSlot}
      host={{
        id: resolvedHostProfile?.id ?? HOST_PROFILE_ID_LOCAL,
        label:
          resolvedHostProfile?.name ?? pick({ zh: '本机', en: 'This Mac' }),
        status: activeHostStatus,
      }}
      hostMenuOpen={hostMenuOpen}
      hostSlot={renderHostSlot}
      dndEnabled={dndActive}
      onToggleDnd={handleToggleDnd}
      themeMode={effectiveThemeMode}
      onToggleTheme={handleToggleTheme}
      onOpenSettings={handleOpenSettings}
      simulateMacTrafficLights={simulateMacTrafficLights}
      isMac={isMac}
      ariaLabel={ariaLabel}
      testIdPrefix={testIdPrefix}
      className={className}
    />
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
