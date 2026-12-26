import { useQueryClient } from '@tanstack/react-query';
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type ReactNode,
} from 'react';
import {
  NavigationType,
  useLocation,
  useNavigate,
  useNavigationType,
  useOutlet,
} from 'react-router';
import { toast } from 'sonner';

import {
  resolveCurrentContextBotId,
  syncRouteToTab,
  useGlobalShortcuts,
} from '../use-global-shortcuts';

import {
  PendingCloseTerminalDialog,
  SessionActionDialogs,
  SessionTopBarActions,
  SessionTopBarMenuItems,
  type BackgroundProcessItem,
  type NewSpaceTabAction,
  type PendingCloseTerminalTarget,
} from './SessionTopBarActions';
import { SessionWorkbench } from './SessionWorkbench';
import { resolveSessionRouteOwnership } from './space-route-helpers';
import {
  buildTerminalRuntimeIndex,
  reconcileBackgroundProcesses,
  resolveActiveSpaceWorktreeId,
  resolveTerminalRuntimeInfo,
  type ActiveOpenTerminalTabInput,
} from './terminal-reconciliation';

import {
  getAvatarHueSync,
  NEUTRAL_AVATAR_HUE,
  resolveAvatarHue,
} from '@/components/bot-avatar';
import { PaneActiveContext } from '@/components/layouts';
import {
  ChromeLiveApiContext,
  LiveAppSidebar,
  LiveTopBar,
} from '@/components/layouts/chrome';
import {
  LiveProviderQuota,
  ProviderQuotaApiProvider,
} from '@/components/provider-quota';
import { isBotsWorkspaceRoute, paths } from '@/config/paths';
import { LiveDeckOverlay, useAttention } from '@/features/approvals';
import { NewAutomationDialog } from '@/features/automations';
import {
  queryKeys,
  useBootstrap,
  useBootstrapWorktrees,
  useBotDetail,
  useBots,
  useConnection,
  useSession,
  useSessions,
  useShell,
  useWorktreePorts,
  useWorktreeTerminals,
} from '@/features/connection';
import {
  AddProjectDialog,
  CommandPaletteDialog,
  NewBotDialog,
} from '@/features/home';
import { NotificationHost } from '@/features/notifications';
import { ShortcutsDialog } from '@/features/settings';
import {
  destroyAllPtyEntries,
  destroyPtyEntriesByPrefix,
  getPtyBackendTerminalIdByPrefix,
  getPtyRunningProcessLabelByPrefix,
  hasPtyActiveProcessByPrefix,
  resolveAttachedBackendTerminalId,
  StageReadyBanner,
  subscribePtyPool,
  usePtyStore,
} from '@/features/workspace-panel';
import { useI18n } from '@/hooks/use-i18n';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import {
  desktopOnQuitHoldPrompt,
  desktopSetKeepAwake,
  desktopSetQuitHold,
  desktopSetUnreadBadge,
  isElectronDesktop,
  closeDesktopBrowserTab,
} from '@/lib/desktop';
import { describeError } from '@/lib/errors';
import {
  navigateTo,
  navigateWithViewTransition,
  useRoute,
} from '@/lib/navigation';
import { isMac } from '@/lib/platform';
import {
  createNavHistoryTriggerGuard,
  formatNavLocation,
  getNavHistoryActions,
  getNavHistoryState,
  isLiveNavPath,
  isTerminalNavShortcutTarget,
  matchNavHistoryShortcut,
  matchNavMouseButton,
  registerPrimaryNavHistoryBridge,
  type NavTraversalPlan,
  type NavTriggerSource,
} from '@/store/nav-history';
import {
  getOverlaysActions,
  getOverlaysState,
  useCloseActiveTabRequestSeq,
  useFocusComposerRequestSeq,
  useOpenWorktreePickerRequestSeq,
} from '@/store/overlays';
import {
  getPrefsActions,
  useBotFloorPrefs,
  useDndPrefs,
  useIsDndActive,
} from '@/store/prefs';
import {
  botSpaceKey,
  createDefaultBotSpaceLayout,
  flushWorkbenchSpacesPersist,
  getWorkbenchActions,
  getWorkbenchState,
  parseSpaceKey,
  registerSpaceTabCloseBridge,
  usePendingItemDetailId,
  useSelectedItemId,
  useSpacesByKey,
  type SpaceKey,
  type SpacePaneKey,
  type SpaceTab,
} from '@/store/workbench';
import { cn } from '@/utils/cn';

interface PendingCloseSpaceTerminal {
  spaceKey: SpaceKey;
  pane: SpacePaneKey;
  tab: SpaceTab;
  commandLabel: string;
  backendTerminalId: string | null;
  pid?: number | null;
  ports?: readonly number[];
}

function readBrowserHistoryIndex(): number | null {
  if (typeof window === 'undefined') return null;
  const idx = (window.history.state as { idx?: unknown } | null)?.idx;
  return typeof idx === 'number' && Number.isFinite(idx) ? idx : null;
}

/**
 * 根壳常驻路由历史与导航快捷键桥接器：
 * - 跨越全路由（含卸载 `LiveTopBar` 的 `/settings`）持续记录路由历史栈并在 `POP` 命中已删实体时自动跳过；
 * - 统一监听全平台前进/后退快捷键（macOS `⌘[`/`⌘]`、Win/Linux `Ctrl+[`/`Ctrl+]` 与 `Alt+←`/`Alt+→`）、
 *   鼠标前进/后退侧键，以及 Electron 桌面主进程经原生 `History` 菜单与嵌套 `WebContentsView` 转发的导航 IPC；
 * - 内置跨来源防重入守卫，确保单次按键不会因原生菜单 IPC 与渲染层 `keydown` 并行到达而连跳两步。
 */
function NavHistoryShortcutBridge() {
  const location = useLocation();
  const navigationType = useNavigationType();
  const routerNavigate = useNavigate();
  const triggerGuardRef = useRef(createNavHistoryTriggerGuard());

  useLayoutEffect(() => registerPrimaryNavHistoryBridge(), []);

  const executeTraversal = useCallback(
    (plan: NavTraversalPlan) => {
      if (!plan.target) return;
      const currentIdx = readBrowserHistoryIndex();
      if (currentIdx !== null && plan.targetHistoryIdx !== null) {
        const delta = plan.targetHistoryIdx - currentIdx;
        if (delta !== 0) {
          void routerNavigate(delta);
          return;
        }
      }
      void routerNavigate(plan.target, { replace: true });
    },
    [routerNavigate],
  );

  const triggerDirection = useCallback(
    (
      direction: 'back' | 'forward',
      source: NavTriggerSource,
      options?: { fromBrowserView?: boolean },
    ) => {
      const overlays = getOverlaysState();
      if (overlays.dialog !== null) return;

      if (
        source === 'ipc' &&
        !options?.fromBrowserView &&
        typeof document !== 'undefined' &&
        document.hasFocus() &&
        isTerminalNavShortcutTarget(document.activeElement)
      ) {
        return;
      }

      if (!triggerGuardRef.current.shouldAllow(direction, source)) {
        return;
      }

      if (overlays.deck !== null) {
        if (direction === 'back') {
          getOverlaysActions().goBackOrCloseDeck(source);
        }
        return;
      }

      const plan =
        direction === 'back'
          ? getNavHistoryActions().stepBackPlan()
          : getNavHistoryActions().stepForwardPlan();
      executeTraversal(plan);
    },
    [executeTraversal],
  );

  const currentPath = formatNavLocation(location);
  useEffect(() => {
    const prevIndex = getNavHistoryState().index;
    getNavHistoryActions().record(
      currentPath,
      navigationType,
      readBrowserHistoryIndex(),
    );
    if (navigationType === NavigationType.Pop) {
      const snap = getNavHistoryState();
      if (!isLiveNavPath(currentPath, snap.liveCatalog)) {
        const movedForward = snap.index > prevIndex;
        const skipPlan = movedForward
          ? getNavHistoryActions().stepForwardPlan()
          : getNavHistoryActions().stepBackPlan();
        if (skipPlan.target) {
          executeTraversal(skipPlan);
        }
      }
    }
  }, [currentPath, executeTraversal, navigationType]);

  useEffect(() => {
    const handleKeyDown = (event: KeyboardEvent) => {
      const overlays = getOverlaysState();
      if (overlays.dialog !== null) return;
      const direction = matchNavHistoryShortcut(event, { mac: isMac() });
      if (!direction) return;
      if (overlays.deck !== null) {
        if (direction === 'back') {
          event.preventDefault();
          triggerDirection('back', 'keydown');
        }
        return;
      }
      event.preventDefault();
      triggerDirection(direction, 'keydown');
    };

    const handleMouseSideButton = (event: MouseEvent) => {
      const overlays = getOverlaysState();
      if (overlays.dialog !== null) return;
      const direction = matchNavMouseButton(event);
      if (!direction) return;
      if (overlays.deck !== null) {
        if (direction === 'back') {
          event.preventDefault();
          triggerDirection('back', 'mouse');
        }
        return;
      }
      event.preventDefault();
      triggerDirection(direction, 'mouse');
    };

    window.addEventListener('keydown', handleKeyDown);
    window.addEventListener('mouseup', handleMouseSideButton);

    const desktopBridge =
      typeof window !== 'undefined' ? window.elloDesktop : undefined;
    const unsubDesktopNav =
      desktopBridge?.isElectron &&
      typeof desktopBridge.onNavHistory === 'function'
        ? desktopBridge.onNavHistory((payload) => {
            triggerDirection(payload.direction, 'ipc', {
              fromBrowserView: payload.fromBrowserView,
            });
          })
        : undefined;

    return () => {
      window.removeEventListener('keydown', handleKeyDown);
      window.removeEventListener('mouseup', handleMouseSideButton);
      unsubDesktopNav?.();
    };
  }, [triggerDirection]);

  return null;
}

/**
 * 桌面主界面壳层：
 * - 以 `--floor` 底板（支持 `[data-bot-floor]` Bot 环境底色微光）承载推开式 `LiveAppSidebar`、`LiveTopBar`、
 *   左下角 `LiveProviderQuota` 与圆角 `--paper` 主纸面；
 * - 统一承载三层变焦路由：`/`（所有 Bot 画布）↔ `/b/:botId`（单 Bot 三页签概览）↔ `/s/:sessionId`（单会话二叉树分屏工作台）；
 * - 切往全局页（`/mission-control`、`/automations`、`/connectors`、`/settings`）时对活跃会话工作台保持恒定树位置 `w-0 h-0 inert` 零销毁保活；
 * - 挂接全局唯一 `LiveDeckOverlay`、全局快捷键、命令面板、侧栏动效冻结帧避让、系统托盘未读角标与后台终端回收。
 */
export default function RootRoute() {
  useGlobalShortcuts();
  const { locale, pick, t } = useI18n();
  const { switchProfile, openAddHost } = useConnection();
  const shell = useShell();
  const queryClient = useQueryClient();
  const location = useLocation();
  const outlet = useOutlet();
  const route = useRoute();
  const isBotsRoute = isBotsWorkspaceRoute(route?.kind);
  const isSettingsRoute = route?.kind === 'settings';

  const { data: bootstrap } = useBootstrap();
  const bootstrapWorktrees = useBootstrapWorktrees();
  const { bots: allBots, isPending: botsPending } = useBots({
    include_paused: true,
  });

  useEffect(() => {
    if (!bootstrap?.settings || !isElectronDesktop()) return;
    void desktopSetKeepAwake(bootstrap.settings.keep_awake).catch(
      () => undefined,
    );
    void desktopSetQuitHold(bootstrap.settings.quit_hold).catch(
      () => undefined,
    );
  }, [bootstrap?.settings]);

  useEffect(() => {
    return desktopOnQuitHoldPrompt(({ remainingMs }) => {
      const shortcut = isMac() ? '⌘Q' : 'Ctrl+Q';
      const duration = Math.max(
        1200,
        Math.min(5000, Math.round(remainingMs) + 400),
      );
      toast.info(
        pick({
          zh: `再按一次 ${shortcut} 以退出 Ello`,
          en: `Press ${shortcut} again to quit Ello`,
        }),
        {
          id: 'desktop-quit-hold-prompt',
          duration,
        },
      );
    });
  }, [pick]);

  const { sessions: allSessions, isPending: sessionsPending } = useSessions({
    include_home: true,
    include_archived: true,
    limit: 200,
  });
  const dnd = useDndPrefs();
  const dndActive = useIsDndActive();
  const botFloorPrefs = useBotFloorPrefs();
  const attention = useAttention();
  const pendingNeedsYouCount = attention.count;

  const [quotaPopoverOpen, setQuotaPopoverOpen] = useState(false);
  const [sidebarAnimating, setSidebarAnimating] = useState(false);
  const [renameSessionOpen, setRenameSessionOpen] = useState(false);
  const [handoverSessionOpen, setHandoverSessionOpen] = useState(false);
  const [stopChildSessionOpen, setStopChildSessionOpen] = useState(false);

  // 侧栏推开动画期间对称避让原生浏览器视口，驱动 BrowserTab 捕获静态冻结帧防闪烁穿模
  useNativeBrowserOcclusion(sidebarAnimating);

  useEffect(() => {
    if (isSettingsRoute) {
      setSidebarAnimating(false);
      setQuotaPopoverOpen(false);
    }
  }, [isSettingsRoute]);

  const unmutedUnreadSessionCount = useMemo(() => {
    const mutedOrArchivedBotIds = new Set<string>();
    for (const bot of allBots) {
      if (bot.archived_at || bot.muted) {
        mutedOrArchivedBotIds.add(bot.id);
      }
    }
    if (sessionsPending) {
      let summaryTotal = 0;
      for (const bot of allBots) {
        if (!bot.archived_at && !bot.muted) {
          summaryTotal += Math.max(0, bot.runtime_summary.unread_session_count);
        }
      }
      return summaryTotal;
    }
    let count = 0;
    for (const s of allSessions) {
      if (s.archived_at || s.ephemeral || s.muted || s.unread_count <= 0) {
        continue;
      }
      if (s.bot_id && mutedOrArchivedBotIds.has(s.bot_id)) continue;
      count += 1;
    }
    return count;
  }, [allBots, allSessions, sessionsPending]);

  const effectiveHasNeedsYou =
    pendingNeedsYouCount > 0 && (!dndActive || dnd.allowP0Bypass);
  const lastSentBadgeRef = useRef<{
    count: number;
    hasNeedsYou: boolean;
  } | null>(null);

  useEffect(() => {
    const prev = lastSentBadgeRef.current;
    if (
      prev &&
      prev.count === unmutedUnreadSessionCount &&
      prev.hasNeedsYou === effectiveHasNeedsYou
    ) {
      return;
    }
    lastSentBadgeRef.current = {
      count: unmutedUnreadSessionCount,
      hasNeedsYou: effectiveHasNeedsYou,
    };
    void desktopSetUnreadBadge({
      count: unmutedUnreadSessionCount,
      hasNeedsYou: effectiveHasNeedsYou,
    });
  }, [effectiveHasNeedsYou, unmutedUnreadSessionCount]);

  useEffect(() => {
    return () => {
      const prev = lastSentBadgeRef.current;
      if (prev && (prev.count !== 0 || prev.hasNeedsYou)) {
        lastSentBadgeRef.current = { count: 0, hasNeedsYou: false };
        void desktopSetUnreadBadge({ count: 0, hasNeedsYou: false });
      }
    };
  }, []);

  const spaces = useSpacesByKey();

  const [pendingCloseTerminal, setPendingCloseTerminal] =
    useState<PendingCloseSpaceTerminal | null>(null);
  const [detachedBgBySpace, setDetachedBgBySpace] = useState<
    Record<string, BackgroundProcessItem[]>
  >({});
  const [ptyPoolVersion, setPtyPoolVersion] = useState(0);
  const ptyStoreSessions = usePtyStore((state) => state.sessions);

  useEffect(() => {
    return subscribePtyPool(() => {
      setPtyPoolVersion((v) => v + 1);
    });
  }, []);

  useEffect(() => {
    const onBeforeUnload = () => {
      flushWorkbenchSpacesPersist();
      destroyAllPtyEntries((tid) => {
        if (!shell) return;
        void shell.api.deleteTerminal(tid).catch(() => undefined);
      });
    };
    window.addEventListener('beforeunload', onBeforeUnload);
    return () => {
      window.removeEventListener('beforeunload', onBeforeUnload);
    };
  }, [shell]);

  const prunedOnceRef = useRef(false);
  useEffect(() => {
    if (!bootstrap || sessionsPending) return;
    const validBotIds = new Set<string>(bootstrap.bots.map((b) => b.id));
    for (const bot of allBots) {
      if (!bot.archived_at) validBotIds.add(bot.id);
    }
    const validSessionIds = new Set<string>();
    for (const bot of allBots) {
      if (bot.home_session_id) validSessionIds.add(bot.home_session_id);
    }
    for (const s of allSessions) {
      validSessionIds.add(s.id);
    }

    if (!prunedOnceRef.current) {
      prunedOnceRef.current = true;
      getWorkbenchActions().pruneDeletedEntities({
        validBotIds,
        validSessionIds,
      });
    }
  }, [allBots, allSessions, bootstrap, sessionsPending]);

  const routeKind = route?.kind;
  const routeBotId = route?.kind === 'bot' ? route.botId : null;
  const routeSessionId = route?.sessionId ?? null;

  const { data: routeBotDetail, isPending: routeBotDetailPending } =
    useBotDetail(routeBotId);
  const { data: routeSession, isPending: routeSessionPending } =
    useSession(routeSessionId);

  const sessionOwnership = useMemo(
    () =>
      resolveSessionRouteOwnership({
        routeSessionId,
        routeSession,
        cachedSessions: allSessions,
        bots: allBots,
      }),
    [allBots, allSessions, routeSession, routeSessionId],
  );
  const resolvedRouteSessionBotId = sessionOwnership.botId;
  const isRouteSessionHome = sessionOwnership.isHome;
  const routeSessionTitle = sessionOwnership.title;

  // 解析当前处于单 Bot 上下文时的活跃 Bot，用于驱动 [data-bot-floor] 环境底色微光与持久化首帧恢复
  const activeFloorBot = useMemo(() => {
    if (routeKind === 'bot' && routeBotId) {
      return (
        (routeBotDetail?.id === routeBotId ? routeBotDetail : null) ??
        allBots.find((b) => b.id === routeBotId) ??
        null
      );
    }
    if (routeKind === 'session' && resolvedRouteSessionBotId) {
      return allBots.find((b) => b.id === resolvedRouteSessionBotId) ?? null;
    }
    return null;
  }, [
    allBots,
    resolvedRouteSessionBotId,
    routeBotDetail,
    routeBotId,
    routeKind,
  ]);

  // 冷启动直达 `/b/:botId` 或 `/s/:sessionId` 时，在关联查询尚处 pending 期间保留 `theme-boot.js`
  // 首帧恢复的持久化底色微光，避免首帧闪回中性灰并覆写 localStorage。
  const isFloorBotResolving =
    !routeKind ||
    (routeKind === 'bot' &&
      Boolean(routeBotId) &&
      (shell === null || botsPending || routeBotDetailPending)) ||
    (routeKind === 'session' &&
      Boolean(routeSessionId) &&
      (shell === null ||
        botsPending ||
        sessionsPending ||
        routeSessionPending));

  useEffect(() => {
    if (!activeFloorBot) {
      if (isFloorBotResolving) {
        return;
      }
      getPrefsActions().setBotFloorHue(
        NEUTRAL_AVATAR_HUE.hue,
        NEUTRAL_AVATAR_HUE.chroma,
      );
      return;
    }
    const syncHue = getAvatarHueSync(
      activeFloorBot.avatar_ref,
      activeFloorBot.id,
    );
    if (syncHue) {
      getPrefsActions().setBotFloorHue(syncHue.hue, syncHue.chroma);
      return;
    }
    let cancelled = false;
    void resolveAvatarHue(activeFloorBot.avatar_ref, activeFloorBot.id).then(
      (nextHue) => {
        if (!cancelled) {
          getPrefsActions().setBotFloorHue(nextHue.hue, nextHue.chroma);
        }
      },
    );
    return () => {
      cancelled = true;
    };
  }, [activeFloorBot, isFloorBotResolving]);

  const floorStyle = useMemo<CSSProperties>(
    () =>
      ({
        '--bot-hue': String(botFloorPrefs.hue),
        '--bot-chroma': String(
          botFloorPrefs.enabled ? botFloorPrefs.chroma : 0,
        ),
      }) as CSSProperties,
    [botFloorPrefs.chroma, botFloorPrefs.enabled, botFloorPrefs.hue],
  );

  // 同步当前路由上下文至工作台状态（支持三层变焦快捷键精确解析当前 Bot 与会话）
  const lastSyncedNavSigRef = useRef<string | null>(null);
  useEffect(() => {
    if (!routeKind) return;
    const wbActions = getWorkbenchActions();

    if (routeKind !== 'settings') {
      getOverlaysActions().setPreviousWorkspaceRoute(
        `${location.pathname}${location.search}`,
      );
    }

    if (routeKind === 'bot' && routeBotId) {
      const sig = `bot:${routeBotId}`;
      if (lastSyncedNavSigRef.current !== sig) {
        lastSyncedNavSigRef.current = sig;
        wbActions.activateBotSpace(routeBotId);
        getPrefsActions().setLastActiveRoute(paths.bot.getHref(routeBotId));
      }
      const homeSid =
        routeBotDetail?.home_session_id ??
        allBots.find((b) => b.id === routeBotId)?.home_session_id ??
        null;
      if (homeSid) {
        wbActions.bindBotHomeSession(routeBotId, homeSid);
      }
    } else if (routeKind === 'session' && routeSessionId) {
      if (resolvedRouteSessionBotId) {
        const title =
          routeSessionTitle || pick({ zh: '新会话', en: 'New session' });
        const navKey = `session:${routeSessionId}:${resolvedRouteSessionBotId}:${String(isRouteSessionHome)}`;
        if (lastSyncedNavSigRef.current !== navKey) {
          lastSyncedNavSigRef.current = navKey;
          if (isRouteSessionHome) {
            wbActions.bindBotHomeSession(
              resolvedRouteSessionBotId,
              routeSessionId,
            );
          }
          wbActions.openSessionTab({
            botId: resolvedRouteSessionBotId,
            sessionId: routeSessionId,
            title,
            isHome: isRouteSessionHome,
          });
        } else if (!isRouteSessionHome && routeSessionTitle) {
          wbActions.updateSpaceTab(
            botSpaceKey(resolvedRouteSessionBotId),
            `session:${routeSessionId}`,
            { title: routeSessionTitle },
          );
        }
      }
      getPrefsActions().setLastActiveRoute(
        paths.session.getHref(routeSessionId),
      );
    } else {
      lastSyncedNavSigRef.current = `${routeKind}:${location.pathname}`;
    }
  }, [
    allBots,
    isRouteSessionHome,
    location.pathname,
    location.search,
    pick,
    resolvedRouteSessionBotId,
    routeBotDetail?.home_session_id,
    routeBotId,
    routeKind,
    routeSessionId,
    routeSessionTitle,
  ]);

  // 仅 `/s/:sessionId` 挂载会话分屏工作台与顶部会话工具条；`/` 与 `/b/:botId` 交由 Outlet 渲染全览画布与 Bot 概览页
  const resolvedSpaceKey = useMemo<SpaceKey | null>(() => {
    if (routeKind === 'session' && resolvedRouteSessionBotId) {
      return botSpaceKey(resolvedRouteSessionBotId);
    }
    return null;
  }, [resolvedRouteSessionBotId, routeKind]);

  const parsedSpace = useMemo(
    () => (resolvedSpaceKey ? parseSpaceKey(resolvedSpaceKey) : null),
    [resolvedSpaceKey],
  );
  const activeSpaceLayout = useMemo(() => {
    if (!resolvedSpaceKey || !parsedSpace) return null;
    const existing = spaces[resolvedSpaceKey];
    if (existing) return existing;
    const base = createDefaultBotSpaceLayout(parsedSpace.id);
    if (
      routeKind === 'session' &&
      routeSessionId &&
      resolvedRouteSessionBotId === parsedSpace.id &&
      !isRouteSessionHome
    ) {
      const targetTab: SpaceTab = {
        id: `session:${routeSessionId}`,
        kind: 'session',
        title: routeSessionTitle || pick({ zh: '新会话', en: 'New session' }),
        botId: parsedSpace.id,
        sessionId: routeSessionId,
      };
      return {
        ...base,
        primary: {
          tabs: [...base.primary.tabs, targetTab],
          activeTabId: targetTab.id,
        },
      };
    }
    return base;
  }, [
    isRouteSessionHome,
    parsedSpace,
    pick,
    resolvedRouteSessionBotId,
    resolvedSpaceKey,
    routeKind,
    routeSessionId,
    routeSessionTitle,
    spaces,
  ]);

  const [keptSessionContext, setKeptSessionContext] = useState<{
    spaceKey: SpaceKey;
    sessionId: string;
  } | null>(null);

  useEffect(() => {
    if (routeKind === 'session' && resolvedSpaceKey && routeSessionId) {
      setKeptSessionContext({
        spaceKey: resolvedSpaceKey,
        sessionId: routeSessionId,
      });
    }
  }, [resolvedSpaceKey, routeKind, routeSessionId]);

  const showingForegroundSession = Boolean(
    routeKind === 'session' && resolvedSpaceKey && routeSessionId,
  );

  const resolvedForegroundSession = useMemo(() => {
    if (!showingForegroundSession || !routeSessionId) return null;
    return (
      routeSession ?? allSessions.find((s) => s.id === routeSessionId) ?? null
    );
  }, [allSessions, routeSession, routeSessionId, showingForegroundSession]);

  // 切换会话路由时重置会话操作弹窗，防止跨会话误操作
  useEffect(() => {
    setRenameSessionOpen(false);
    setHandoverSessionOpen(false);
    setStopChildSessionOpen(false);
  }, [routeSessionId]);

  // 删除 Bot、清空空间或删除当前保活会话时，同步清空 keptSessionContext，防止切往全局页时在 w-0 inert 内复活已删工作台
  useEffect(() => {
    if (!keptSessionContext) return;
    const keptBotId = parseSpaceKey(keptSessionContext.spaceKey).id;
    const botDeleted =
      !botsPending &&
      !allBots.some((bot) => bot.id === keptBotId && !bot.archived_at);
    const spaceRemoved =
      !showingForegroundSession &&
      !Object.hasOwn(spaces, keptSessionContext.spaceKey);
    const sessionDeleted =
      !sessionsPending &&
      !allSessions.some((s) => s.id === keptSessionContext.sessionId) &&
      !allBots.some(
        (bot) => bot.home_session_id === keptSessionContext.sessionId,
      );
    if (botDeleted || spaceRemoved || sessionDeleted) {
      setKeptSessionContext(null);
    }
  }, [
    allBots,
    allSessions,
    botsPending,
    keptSessionContext,
    sessionsPending,
    showingForegroundSession,
    spaces,
  ]);

  const keptSessionHostRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const el = keptSessionHostRef.current;
    if (!el) return;
    el.inert = !showingForegroundSession;
  }, [showingForegroundSession]);

  const focusComposerRequestSeq = useFocusComposerRequestSeq();
  const lastHandledFocusComposerSeqRef = useRef(focusComposerRequestSeq);
  useEffect(() => {
    if (focusComposerRequestSeq === lastHandledFocusComposerSeqRef.current) {
      return;
    }
    lastHandledFocusComposerSeqRef.current = focusComposerRequestSeq;
    if (focusComposerRequestSeq <= 0 || !showingForegroundSession) return;
    document.getElementById('composer')?.focus();
  }, [focusComposerRequestSeq, showingForegroundSession]);

  const destroyTabResources = useCallback(
    (
      tab: SpaceTab,
      options?: {
        forceStopBackend?: boolean;
        preserveBackend?: boolean;
        spaceBotId?: string | null;
      },
    ) => {
      if (tab.kind === 'terminal') {
        const tid = tab.terminalId ?? tab.id;
        const effectiveBotId = tab.botId ?? options?.spaceBotId ?? null;
        const attachedTid = resolveAttachedBackendTerminalId(
          tab.terminalId,
          effectiveBotId,
        );
        const shouldPreserveBackend =
          options?.preserveBackend === true ||
          (Boolean(attachedTid) && !options?.forceStopBackend);

        if (shouldPreserveBackend) {
          destroyPtyEntriesByPrefix(tid, undefined, { preserveBackend: true });
        } else {
          const deletedIds = new Set<string>();
          destroyPtyEntriesByPrefix(
            tid,
            (backendId) => {
              deletedIds.add(backendId);
              if (!shell) return;
              void shell.api.deleteTerminal(backendId).catch(() => undefined);
            },
            { preserveBackend: false },
          );
          if (
            options?.forceStopBackend &&
            attachedTid &&
            !deletedIds.has(attachedTid) &&
            shell
          ) {
            void shell.api.deleteTerminal(attachedTid).catch(() => undefined);
          }
        }
        usePtyStore.getState().closeSession(tid);
      } else if (tab.kind === 'browser' && isElectronDesktop()) {
        const btabId = tab.browserTabId ?? tab.id;
        void closeDesktopBrowserTab(btabId).catch(() => undefined);
      }
    },
    [shell],
  );

  const handleSelectSpaceTab = useCallback(
    (pane: SpacePaneKey, tabId: string) => {
      if (!resolvedSpaceKey) return;
      getWorkbenchActions().selectSpaceTab(resolvedSpaceKey, pane, tabId);
      const layout = getWorkbenchState().spacesByKey[resolvedSpaceKey];
      const paneState =
        pane === 'primary' ? layout?.primary : layout?.secondary;
      const target = paneState?.tabs.find((item) => item.id === tabId);
      if (pane === 'primary' && target) {
        syncRouteToTab(resolvedSpaceKey, target);
      }
    },
    [resolvedSpaceKey],
  );

  const finalizeCloseSpaceTab = useCallback(
    (
      spaceKey: SpaceKey,
      pane: SpacePaneKey,
      tab: SpaceTab,
      options?: { forceStopBackend?: boolean; preserveBackend?: boolean },
    ) => {
      const spaceBotId = parseSpaceKey(spaceKey).id;
      destroyTabResources(tab, {
        forceStopBackend: options?.forceStopBackend,
        preserveBackend: options?.preserveBackend,
        spaceBotId,
      });
      getWorkbenchActions().closeSpaceTab(spaceKey, pane, tab.id);
      if (pane === 'primary') {
        const layout = getWorkbenchState().spacesByKey[spaceKey];
        const nextId = layout?.primary.activeTabId;
        const nextTab = layout?.primary.tabs.find((item) => item.id === nextId);
        if (nextTab) {
          syncRouteToTab(spaceKey, nextTab);
        }
      }
    },
    [destroyTabResources],
  );

  const activeSpaceBotEntity = useMemo(() => {
    if (!parsedSpace) return null;
    return (
      (routeBotDetail?.id === parsedSpace.id ? routeBotDetail : null) ??
      allBots.find((b) => b.id === parsedSpace.id) ??
      null
    );
  }, [allBots, parsedSpace, routeBotDetail]);

  const activeSpaceWorktreeId = useMemo(
    () =>
      resolveActiveSpaceWorktreeId({
        layout: activeSpaceLayout,
        routeSessionWorktreeId: routeSession?.worktree_id ?? null,
        bot: activeSpaceBotEntity,
        bootstrapWorktrees,
      }),
    [
      activeSpaceBotEntity,
      activeSpaceLayout,
      bootstrapWorktrees,
      routeSession?.worktree_id,
    ],
  );

  const hasTrackedSpaceTerminal = useMemo(() => {
    if (pendingCloseTerminal) return true;
    if (
      resolvedSpaceKey &&
      (detachedBgBySpace[resolvedSpaceKey]?.length ?? 0) > 0
    ) {
      return true;
    }
    if (!activeSpaceLayout) return false;
    const allTabs = [
      ...activeSpaceLayout.primary.tabs,
      ...(activeSpaceLayout.secondary?.tabs ?? []),
    ];
    return allTabs.some((tab) => tab.kind === 'terminal');
  }, [
    activeSpaceLayout,
    detachedBgBySpace,
    pendingCloseTerminal,
    resolvedSpaceKey,
  ]);

  const worktreeTerminalsQuery = useWorktreeTerminals(
    activeSpaceWorktreeId,
    isBotsRoute && Boolean(activeSpaceWorktreeId),
    { refetchInterval: hasTrackedSpaceTerminal ? 5_000 : false },
  );
  const worktreePortsQuery = useWorktreePorts(
    activeSpaceWorktreeId,
    isBotsRoute && Boolean(activeSpaceWorktreeId),
    { refetchInterval: hasTrackedSpaceTerminal ? 5_000 : false },
  );

  const terminalRuntimeIndex = useMemo(
    () =>
      buildTerminalRuntimeIndex(
        worktreeTerminalsQuery.terminals,
        worktreePortsQuery.ports,
      ),
    [worktreePortsQuery.ports, worktreeTerminalsQuery.terminals],
  );

  const invalidateActiveWorktreeRuntime = useCallback(() => {
    if (!activeSpaceWorktreeId) return;
    void queryClient.invalidateQueries({
      queryKey: queryKeys.worktreeTerminals(activeSpaceWorktreeId),
    });
    void queryClient.invalidateQueries({
      queryKey: queryKeys.worktreePorts(activeSpaceWorktreeId),
    });
  }, [activeSpaceWorktreeId, queryClient]);

  useEffect(() => {
    if (!resolvedSpaceKey || !worktreeTerminalsQuery.isFetched) return;
    setDetachedBgBySpace((prev) => {
      const current = prev[resolvedSpaceKey];
      if (!current || current.length === 0) return prev;
      const alive = current.filter((item) => {
        const meta = resolveTerminalRuntimeInfo(
          terminalRuntimeIndex,
          item.terminalId,
        );
        return Boolean(meta.snapshot && meta.isRunning !== false);
      });
      if (alive.length === current.length) return prev;
      return { ...prev, [resolvedSpaceKey]: alive };
    });
  }, [
    resolvedSpaceKey,
    terminalRuntimeIndex,
    worktreeTerminalsQuery.isFetched,
  ]);

  const handleRequestCloseSpaceTab = useCallback(
    (pane: SpacePaneKey, tabId: string, spaceKeyOverride?: SpaceKey) => {
      const targetSpaceKey = spaceKeyOverride ?? resolvedSpaceKey;
      if (!targetSpaceKey) return;
      const layout = getWorkbenchState().spacesByKey[targetSpaceKey];
      const paneState =
        pane === 'primary' ? layout?.primary : layout?.secondary;
      const target = paneState?.tabs.find((item) => item.id === tabId);
      if (!target || target.pinned) return;

      if (target.kind === 'terminal') {
        const tid = target.terminalId ?? target.id;
        const spaceBotId = parseSpaceKey(targetSpaceKey).id;
        const attachedTid = resolveAttachedBackendTerminalId(
          target.terminalId,
          target.botId ?? spaceBotId,
        );
        const backendTerminalId =
          attachedTid ?? getPtyBackendTerminalIdByPrefix(tid);
        const runtimeMeta = resolveTerminalRuntimeInfo(
          terminalRuntimeIndex,
          backendTerminalId ?? tid,
        );
        const ptySession = usePtyStore
          .getState()
          .sessions.find((s) => s.id === tid);
        const runningInStore = ptySession?.panes.find(
          (p) => p.hasActiveProcess,
        );
        const hasPoolActive = hasPtyActiveProcessByPrefix(tid);
        const hasBackendActive = Boolean(
          runtimeMeta.isRunning &&
          (runtimeMeta.snapshot?.has_active_foreground_process ||
            (runtimeMeta.snapshot?.active_process_count ?? 0) > 0 ||
            runtimeMeta.ports.length > 0),
        );
        const hasLiveLease = Boolean(target.leaseId);
        if (
          runningInStore ||
          hasPoolActive ||
          hasBackendActive ||
          target.hasActiveProcess ||
          hasLiveLease
        ) {
          const procLabel =
            runningInStore?.processLabel ??
            getPtyRunningProcessLabelByPrefix(tid) ??
            runtimeMeta.commandLabel ??
            target.title;
          setPendingCloseTerminal({
            spaceKey: targetSpaceKey,
            pane,
            tab: target,
            commandLabel: procLabel,
            backendTerminalId:
              backendTerminalId ?? runtimeMeta.snapshot?.id ?? null,
            pid: runtimeMeta.pid,
            ports: runtimeMeta.ports,
          });
          return;
        }
        if (attachedTid) {
          finalizeCloseSpaceTab(targetSpaceKey, pane, target, {
            preserveBackend: true,
          });
          return;
        }
      }

      finalizeCloseSpaceTab(targetSpaceKey, pane, target);
    },
    [finalizeCloseSpaceTab, resolvedSpaceKey, terminalRuntimeIndex],
  );

  // 将统一终端关闭确认链注册至当前空间桥接表，供分屏 × 与 ⌘W 复用
  useEffect(() => {
    if (!resolvedSpaceKey) return;
    return registerSpaceTabCloseBridge(
      resolvedSpaceKey,
      handleRequestCloseSpaceTab,
    );
  }, [handleRequestCloseSpaceTab, resolvedSpaceKey]);

  const handleCloseTerminalViewOnly = useCallback(() => {
    if (!pendingCloseTerminal) return;
    const { spaceKey, pane, tab, commandLabel, backendTerminalId, pid, ports } =
      pendingCloseTerminal;
    const tid = backendTerminalId ?? tab.terminalId ?? tab.id;
    finalizeCloseSpaceTab(spaceKey, pane, tab, { preserveBackend: true });
    setDetachedBgBySpace((prev) => {
      const current = prev[spaceKey] ?? [];
      if (current.some((item) => item.terminalId === tid)) return prev;
      const nextItem: BackgroundProcessItem = {
        id: tid,
        terminalId: tid,
        label: commandLabel || tab.title,
        pid,
        ports,
        hasOpenTab: false,
      };
      return {
        ...prev,
        [spaceKey]: [...current, nextItem],
      };
    });
    setPendingCloseTerminal(null);
  }, [finalizeCloseSpaceTab, pendingCloseTerminal]);

  const handleTerminateAndCloseTerminal = useCallback(() => {
    if (!pendingCloseTerminal) return;
    const { spaceKey, pane, tab, backendTerminalId } = pendingCloseTerminal;
    const tid = backendTerminalId ?? tab.terminalId ?? tab.id;
    finalizeCloseSpaceTab(spaceKey, pane, tab, { forceStopBackend: true });
    if (shell && backendTerminalId) {
      void shell.api
        .deleteTerminal(backendTerminalId)
        .catch(() => undefined)
        .finally(() => {
          invalidateActiveWorktreeRuntime();
        });
    } else {
      invalidateActiveWorktreeRuntime();
    }
    setDetachedBgBySpace((prev) => {
      const current = prev[spaceKey];
      if (!current) return prev;
      return {
        ...prev,
        [spaceKey]: current.filter((item) => item.terminalId !== tid),
      };
    });
    setPendingCloseTerminal(null);
  }, [
    finalizeCloseSpaceTab,
    invalidateActiveWorktreeRuntime,
    pendingCloseTerminal,
    shell,
  ]);

  const activeSpaceBackgroundProcesses = useMemo<
    BackgroundProcessItem[]
  >(() => {
    if (!resolvedSpaceKey || !activeSpaceLayout || ptyPoolVersion < 0) {
      return [];
    }
    const openActiveTabs: ActiveOpenTerminalTabInput[] = [];
    const openTerminalBackendIds = new Set<string>();
    const panes: Array<{ pane: SpacePaneKey; tabs: readonly SpaceTab[] }> = [
      { pane: 'primary', tabs: activeSpaceLayout.primary.tabs },
      ...(activeSpaceLayout.secondary
        ? [
            {
              pane: 'secondary' as const,
              tabs: activeSpaceLayout.secondary.tabs,
            },
          ]
        : []),
    ];
    for (const { pane, tabs } of panes) {
      for (const tab of tabs) {
        if (tab.kind !== 'terminal') continue;
        const tid = tab.terminalId ?? tab.id;
        const backendId =
          resolveAttachedBackendTerminalId(
            tab.terminalId,
            tab.botId ?? parsedSpace?.id ?? null,
          ) ??
          getPtyBackendTerminalIdByPrefix(tid) ??
          (terminalRuntimeIndex.byId.has(tid) ? tid : null);
        if (backendId) {
          openTerminalBackendIds.add(backendId);
        }
        openTerminalBackendIds.add(tid);

        const ptySession = ptyStoreSessions.find((s) => s.id === tid);
        const runningPane = ptySession?.panes.find((p) => p.hasActiveProcess);
        const poolActive = hasPtyActiveProcessByPrefix(tid);
        const runtimeMeta = resolveTerminalRuntimeInfo(
          terminalRuntimeIndex,
          backendId ?? tid,
        );
        const backendActive = Boolean(
          runtimeMeta.isRunning &&
          (runtimeMeta.snapshot?.has_active_foreground_process ||
            (runtimeMeta.snapshot?.active_process_count ?? 0) > 0 ||
            runtimeMeta.ports.length > 0),
        );
        if (
          !runningPane &&
          !poolActive &&
          !backendActive &&
          !tab.hasActiveProcess &&
          !tab.leaseId
        ) {
          continue;
        }
        openActiveTabs.push({
          pane,
          tab,
          localTid: tid,
          backendTerminalId: backendId,
          localLabel:
            runningPane?.processLabel ??
            getPtyRunningProcessLabelByPrefix(tid) ??
            runtimeMeta.commandLabel ??
            tab.title,
        });
      }
    }

    return reconcileBackgroundProcesses({
      openActiveTabs,
      openTerminalBackendIds,
      detachedItems: detachedBgBySpace[resolvedSpaceKey] ?? [],
      backendTerminals: worktreeTerminalsQuery.terminals,
      backendPorts: worktreePortsQuery.ports,
      backendLoaded:
        Boolean(activeSpaceWorktreeId) && worktreeTerminalsQuery.isFetched,
    });
  }, [
    activeSpaceLayout,
    activeSpaceWorktreeId,
    detachedBgBySpace,
    parsedSpace?.id,
    ptyPoolVersion,
    ptyStoreSessions,
    resolvedSpaceKey,
    terminalRuntimeIndex,
    worktreePortsQuery.ports,
    worktreeTerminalsQuery.isFetched,
    worktreeTerminalsQuery.terminals,
  ]);

  const handleFocusBackgroundProcess = useCallback(
    (item: BackgroundProcessItem) => {
      if (!resolvedSpaceKey || !parsedSpace) return;
      if (item.hasOpenTab && item.tabId && item.pane) {
        handleSelectSpaceTab(item.pane, item.tabId);
        return;
      }
      const openedTab = getWorkbenchActions().openToolTab(
        parsedSpace.id,
        {
          kind: 'terminal',
          title: item.label,
          terminalId: item.terminalId,
          worktreeId: activeSpaceWorktreeId ?? undefined,
        },
        'secondary',
      );
      if (openedTab.id) {
        getWorkbenchActions().updateSpaceTab(resolvedSpaceKey, openedTab.id, {
          hasActiveProcess: true,
        });
      }
      setDetachedBgBySpace((prev) => {
        const current = prev[resolvedSpaceKey];
        if (!current) return prev;
        return {
          ...prev,
          [resolvedSpaceKey]: current.filter(
            (entry) => entry.terminalId !== item.terminalId,
          ),
        };
      });
    },
    [
      activeSpaceWorktreeId,
      handleSelectSpaceTab,
      parsedSpace,
      resolvedSpaceKey,
    ],
  );

  const handleStopBackgroundProcess = useCallback(
    (item: BackgroundProcessItem) => {
      if (!resolvedSpaceKey) return;
      const deletedIds = new Set<string>();
      if (item.hasOpenTab && item.tabId && item.pane) {
        const layout = getWorkbenchState().spacesByKey[resolvedSpaceKey];
        const paneState =
          item.pane === 'primary' ? layout?.primary : layout?.secondary;
        const target = paneState?.tabs.find((tab) => tab.id === item.tabId);
        if (target) {
          finalizeCloseSpaceTab(resolvedSpaceKey, item.pane, target, {
            forceStopBackend: true,
          });
        }
      } else {
        destroyPtyEntriesByPrefix(
          item.terminalId,
          (backendId) => {
            deletedIds.add(backendId);
            if (!shell) return;
            void shell.api.deleteTerminal(backendId).catch(() => undefined);
          },
          { preserveBackend: false },
        );
      }
      if (shell && !deletedIds.has(item.terminalId)) {
        void shell.api
          .deleteTerminal(item.terminalId)
          .catch(() => undefined)
          .finally(() => {
            invalidateActiveWorktreeRuntime();
          });
      } else {
        invalidateActiveWorktreeRuntime();
      }
      setDetachedBgBySpace((prev) => {
        const current = prev[resolvedSpaceKey];
        if (!current) return prev;
        return {
          ...prev,
          [resolvedSpaceKey]: current.filter(
            (entry) => entry.terminalId !== item.terminalId,
          ),
        };
      });
    },
    [
      finalizeCloseSpaceTab,
      invalidateActiveWorktreeRuntime,
      resolvedSpaceKey,
      shell,
    ],
  );

  const handleStopAllBackgroundProcesses = useCallback(() => {
    for (const proc of activeSpaceBackgroundProcesses) {
      handleStopBackgroundProcess(proc);
    }
  }, [activeSpaceBackgroundProcesses, handleStopBackgroundProcess]);

  // 同步工作台选中工作项（selectedItemId / pendingItemDetailId）至全局唯一 LiveDeckOverlay
  const workbenchSelectedItemId = useSelectedItemId();
  const pendingItemDetailId = usePendingItemDetailId();
  useEffect(() => {
    const targetId = pendingItemDetailId || workbenchSelectedItemId;
    if (!targetId) return;
    getOverlaysActions().openDeckItem(targetId);
    const wbActions = getWorkbenchActions();
    if (workbenchSelectedItemId) wbActions.selectItem(null);
    if (pendingItemDetailId) wbActions.setPendingItemDetailId(null);
  }, [pendingItemDetailId, workbenchSelectedItemId]);

  const closeActiveTabRequestSeq = useCloseActiveTabRequestSeq();
  const lastHandledCloseTabSeqRef = useRef(closeActiveTabRequestSeq);
  useEffect(() => {
    if (closeActiveTabRequestSeq === lastHandledCloseTabSeqRef.current) return;
    lastHandledCloseTabSeqRef.current = closeActiveTabRequestSeq;
    if (closeActiveTabRequestSeq <= 0 || !isBotsRoute || !resolvedSpaceKey) {
      return;
    }
    const layout = getWorkbenchState().spacesByKey[resolvedSpaceKey];
    if (!layout) return;
    const pane: SpacePaneKey =
      layout.focusedPane === 'secondary' && layout.secondary
        ? 'secondary'
        : 'primary';
    const paneState = pane === 'primary' ? layout.primary : layout.secondary;
    if (!paneState?.activeTabId) return;
    handleRequestCloseSpaceTab(pane, paneState.activeTabId, resolvedSpaceKey);
  }, [
    closeActiveTabRequestSeq,
    handleRequestCloseSpaceTab,
    isBotsRoute,
    resolvedSpaceKey,
  ]);

  const openWorktreePickerRequestSeq = useOpenWorktreePickerRequestSeq();
  const lastHandledWorktreePickerSeqRef = useRef(openWorktreePickerRequestSeq);
  useEffect(() => {
    if (
      openWorktreePickerRequestSeq === lastHandledWorktreePickerSeqRef.current
    ) {
      return;
    }
    lastHandledWorktreePickerSeqRef.current = openWorktreePickerRequestSeq;
    if (openWorktreePickerRequestSeq <= 0 || !isBotsRoute) return;
    const triggers = document.querySelectorAll<HTMLElement>(
      '[data-testid="composer-worktree-trigger"], [data-testid="composer-add-project"], [data-testid="composer-worktree-picker"], [data-composer-worktree-trigger]',
    );
    const activeTrigger = Array.from(triggers).find(
      (el) => !el.closest('[inert]'),
    );
    if (activeTrigger) {
      activeTrigger.click();
      return;
    }
    if ((bootstrap?.projects.length ?? 0) === 0) {
      getOverlaysActions().openDialog('add-project');
    }
  }, [bootstrap?.projects.length, isBotsRoute, openWorktreePickerRequestSeq]);

  const handleCreateSpaceTab = useCallback(
    (action: NewSpaceTabAction, targetPane: SpacePaneKey) => {
      if (!resolvedSpaceKey || parsedSpace?.kind !== 'bot') return;
      const wbActions = getWorkbenchActions();
      if (action === 'draft') {
        wbActions.openDraftTab(
          parsedSpace.id,
          pick({ zh: '新子会话', en: 'New sub-session' }),
          targetPane,
        );
        return;
      }
      if (action === 'terminal') {
        wbActions.openToolTab(
          parsedSpace.id,
          {
            kind: 'terminal',
            title: pick({ zh: '终端', en: 'Terminal' }),
          },
          targetPane,
        );
        return;
      }
      if (action === 'browser') {
        wbActions.openToolTab(
          parsedSpace.id,
          {
            kind: 'browser',
            title: pick({ zh: '浏览器', en: 'Browser' }),
            url: '',
          },
          targetPane,
        );
        return;
      }
      wbActions.openToolTab(
        parsedSpace.id,
        {
          kind: 'file',
          title: 'README.md',
          filePath: 'README.md',
        },
        targetPane,
      );
    },
    [parsedSpace, pick, resolvedSpaceKey],
  );

  const creatingTopBarSessionRef = useRef(false);

  const handleTopBarNewTab = useCallback(() => {
    // 1. `/s/:sessionId` 单栏或分屏态：与 SessionWorkbench 保持一致，优先当前路由 sessionId，再回退活跃会话键
    if (showingForegroundSession && resolvedSpaceKey && parsedSpace) {
      const wb = getWorkbenchState();
      const compat = wb.spacesByKey[resolvedSpaceKey];
      const primaryActive = compat?.primary.tabs.find(
        (tab) => tab.id === compat.primary.activeTabId,
      );
      const spaceV3 = wb.spacesV3ByKey[resolvedSpaceKey];
      const sessionKey =
        primaryActive?.kind === 'draft'
          ? primaryActive.id
          : (routeSessionId ??
            spaceV3?.activeSessionId ??
            activeSpaceBotEntity?.home_session_id ??
            `home:${parsedSpace.id}`);
      getWorkbenchActions().openSessionLauncherTab(parsedSpace.id, sessionKey, {
        title: t('launcher.newTab'),
      });
      return;
    }

    // 2. `/b/:botId`：直接为该 Bot 创建归属新会话并跳转（绝不产生无归属空白会话）
    if (routeKind === 'bot' && routeBotId) {
      if (!shell) {
        navigateTo(paths.newChat.getHref(routeBotId), false, {
          explicitNew: true,
        });
        return;
      }
      if (creatingTopBarSessionRef.current) return;
      creatingTopBarSessionRef.current = true;
      const targetBot =
        (routeBotDetail?.id === routeBotId ? routeBotDetail : null) ??
        allBots.find((b) => b.id === routeBotId) ??
        null;
      const defaultProjectId = targetBot?.project_ids[0] ?? null;
      const defaultWorktreeId = defaultProjectId
        ? (bootstrapWorktrees.find(
            (wt) => wt.project_id === defaultProjectId && wt.is_primary,
          )?.id ??
          bootstrapWorktrees.find((wt) => wt.project_id === defaultProjectId)
            ?.id ??
          null)
        : null;

      void shell.api
        .createSession({
          bot_id: routeBotId,
          project_id: defaultProjectId,
          worktree_id: defaultWorktreeId,
          session_kind: 'project',
          title: '',
        })
        .then(async (created) => {
          await queryClient.invalidateQueries({
            queryKey: queryKeys.sessionsRoot(),
          });
          getWorkbenchActions().openSessionTab({
            botId: routeBotId,
            sessionId: created.id,
            title: created.title.trim() || t('nav.newChat'),
          });
          navigateWithViewTransition(paths.session.getHref(created.id));
        })
        .catch((err: unknown) => {
          toast.error(describeError(err, locale).text);
        })
        .finally(() => {
          creatingTopBarSessionRef.current = false;
        });
      return;
    }

    // 3. `/` 或其他非会话路由：锁定当前活跃/聚焦/首个可用 Bot 进入新建会话
    const targetBotId =
      activeFloorBot?.id ??
      resolveCurrentContextBotId() ??
      allBots.find((b) => !b.archived_at)?.id ??
      null;
    navigateTo(paths.newChat.getHref(targetBotId), false, {
      explicitNew: true,
    });
  }, [
    activeFloorBot?.id,
    activeSpaceBotEntity?.home_session_id,
    allBots,
    bootstrapWorktrees,
    locale,
    parsedSpace,
    queryClient,
    resolvedSpaceKey,
    routeBotDetail,
    routeBotId,
    routeKind,
    routeSessionId,
    shell,
    showingForegroundSession,
    t,
  ]);

  const handleFocusPane = useCallback(
    (pane: SpacePaneKey) => {
      if (!resolvedSpaceKey) return;
      getWorkbenchActions().setFocusedPane(resolvedSpaceKey, pane);
    },
    [resolvedSpaceKey],
  );

  const keptSpaceKey = showingForegroundSession
    ? resolvedSpaceKey
    : (keptSessionContext?.spaceKey ?? null);
  const keptSessionId = showingForegroundSession
    ? routeSessionId
    : (keptSessionContext?.sessionId ?? null);
  const keptParsedSpace = useMemo(
    () => (keptSpaceKey ? parseSpaceKey(keptSpaceKey) : null),
    [keptSpaceKey],
  );
  const keptSpaceLayout = useMemo(() => {
    if (!keptSpaceKey || !keptParsedSpace) return null;
    if (showingForegroundSession) {
      if (keptSpaceKey === resolvedSpaceKey && activeSpaceLayout) {
        return activeSpaceLayout;
      }
      return (
        spaces[keptSpaceKey] ?? createDefaultBotSpaceLayout(keptParsedSpace.id)
      );
    }
    return spaces[keptSpaceKey] ?? null;
  }, [
    activeSpaceLayout,
    keptParsedSpace,
    keptSpaceKey,
    resolvedSpaceKey,
    showingForegroundSession,
    spaces,
  ]);

  const sessionWorkbenchNode: ReactNode =
    keptSpaceKey && keptParsedSpace && keptSpaceLayout && keptSessionId ? (
      <SessionWorkbench
        spaceKey={keptSpaceKey}
        botId={keptParsedSpace.id}
        sessionId={keptSessionId}
        layout={keptSpaceLayout}
        onFocusPane={handleFocusPane}
        onCreateTab={handleCreateSpaceTab}
      />
    ) : null;

  const pendingCloseTerminalProp =
    useMemo<PendingCloseTerminalTarget | null>(() => {
      if (
        !pendingCloseTerminal ||
        pendingCloseTerminal.spaceKey !== resolvedSpaceKey
      ) {
        return null;
      }
      const runtimeMeta = resolveTerminalRuntimeInfo(
        terminalRuntimeIndex,
        pendingCloseTerminal.backendTerminalId ??
          pendingCloseTerminal.tab.terminalId ??
          pendingCloseTerminal.tab.id,
      );
      const mergedPorts =
        runtimeMeta.ports.length > 0
          ? runtimeMeta.ports
          : pendingCloseTerminal.ports;
      return {
        pane: pendingCloseTerminal.pane,
        tabId: pendingCloseTerminal.tab.id,
        commandLabel:
          pendingCloseTerminal.commandLabel ||
          runtimeMeta.commandLabel ||
          pendingCloseTerminal.tab.title,
        pid: runtimeMeta.pid ?? pendingCloseTerminal.pid,
        ports: mergedPorts,
      };
    }, [pendingCloseTerminal, resolvedSpaceKey, terminalRuntimeIndex]);

  const activeProviderId =
    resolvedForegroundSession?.harness_id ??
    activeFloorBot?.default_harness_id ??
    null;

  const topBarActionsSlot =
    showingForegroundSession && activeSpaceBackgroundProcesses.length > 0 ? (
      <SessionTopBarActions
        backgroundProcesses={activeSpaceBackgroundProcesses}
        onFocusBackgroundProcess={handleFocusBackgroundProcess}
        onStopBackgroundProcess={handleStopBackgroundProcess}
        onStopAllBackgroundProcesses={handleStopAllBackgroundProcesses}
      />
    ) : undefined;

  const topBarSessionMenuItems =
    showingForegroundSession && resolvedForegroundSession
      ? ({ close }: { close: () => void }) => (
          <SessionTopBarMenuItems
            session={resolvedForegroundSession}
            onCloseMenu={close}
            onOpenRename={() => {
              setRenameSessionOpen(true);
            }}
            onOpenHandover={() => {
              setHandoverSessionOpen(true);
            }}
            onRequestStopChild={() => {
              setStopChildSessionOpen(true);
            }}
          />
        )
      : undefined;

  return (
    <ChromeLiveApiContext.Provider value={shell?.api ?? null}>
      <ProviderQuotaApiProvider api={shell?.api ?? null}>
        <NavHistoryShortcutBridge />
        <a
          href="#composer"
          onClick={(event) => {
            event.preventDefault();
            getOverlaysActions().requestFocusComposer();
          }}
          className="sr-only z-50 rounded-md bg-primary px-3 py-2 text-primary-foreground focus:not-sr-only focus:fixed focus:top-2 focus:left-2"
        >
          {pick({ zh: '跳到输入框', en: 'Skip to composer' })}
        </a>

        <div
          data-testid="desktop-shell"
          data-bot-floor=""
          style={floorStyle}
          className="flex h-full min-h-0 w-full overflow-hidden bg-floor text-foreground transition-colors duration-[220ms] motion-reduce:transition-none"
        >
          {!isSettingsRoute ? (
            <LiveAppSidebar
              bots={allBots}
              sessions={allSessions}
              allSessionsLoaded={!sessionsPending}
              lockExpanded={quotaPopoverOpen}
              onAnimationTransition={(phase) => {
                setSidebarAnimating(phase === 'start');
              }}
              onSwitchHostProfile={switchProfile}
              onAddHost={
                openAddHost
                  ? () => {
                      openAddHost();
                    }
                  : undefined
              }
              quotaSlot={({ collapsed }) => (
                <LiveProviderQuota
                  collapsed={collapsed}
                  activeProviderId={activeProviderId}
                  onOpenChange={setQuotaPopoverOpen}
                  onOpenSettingsUsage={() => {
                    getOverlaysActions().openSettings('usage');
                  }}
                  onOpenProviderSettings={() => {
                    getOverlaysActions().openSettings('engines');
                  }}
                />
              )}
            />
          ) : null}

          <div
            className={cn(
              'flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden',
              !isSettingsRoute && 'pr-[10px] pb-[10px]',
            )}
          >
            {!isSettingsRoute ? (
              <LiveTopBar
                hasLeadingSidebar
                bots={allBots}
                allBotsLoaded={!botsPending}
                sessions={allSessions}
                allSessionsLoaded={!sessionsPending}
                routeSession={resolvedForegroundSession}
                routeBot={routeBotDetail ?? null}
                actionsSlot={topBarActionsSlot}
                sessionMenuItems={topBarSessionMenuItems}
                onNewTab={handleTopBarNewTab}
              />
            ) : null}

            <main
              data-landmark="main"
              className={cn(
                'relative flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden',
                !isSettingsRoute &&
                  'rounded-[var(--radius-paper)] bg-paper shadow-[var(--paper-lift)]',
              )}
            >
              {!isSettingsRoute ? <StageReadyBanner /> : null}

              {/* 会话分屏工作台恒定树位置保活：离开 /s/:sessionId（含进入 /settings）时置 w-0 h-0 inert 零销毁 */}
              <div
                ref={keptSessionHostRef}
                data-testid="bots-workspace-pane"
                aria-hidden={!showingForegroundSession || undefined}
                className={
                  showingForegroundSession
                    ? 'flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden'
                    : 'pointer-events-none h-0 w-0 overflow-hidden'
                }
              >
                <PaneActiveContext.Provider value={showingForegroundSession}>
                  {sessionWorkbenchNode}
                </PaneActiveContext.Provider>
              </div>

              {!showingForegroundSession ? (
                <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
                  {outlet}
                </div>
              ) : null}
            </main>
          </div>
        </div>

        <SessionActionDialogs
          session={resolvedForegroundSession}
          renameOpen={renameSessionOpen}
          onRenameOpenChange={setRenameSessionOpen}
          handoverOpen={handoverSessionOpen}
          onHandoverOpenChange={setHandoverSessionOpen}
          stopChildOpen={stopChildSessionOpen}
          onStopChildOpenChange={setStopChildSessionOpen}
        />
        <PendingCloseTerminalDialog
          pendingCloseTerminal={pendingCloseTerminalProp}
          onDismiss={() => {
            setPendingCloseTerminal(null);
          }}
          onCloseViewOnly={handleCloseTerminalViewOnly}
          onTerminateAndClose={handleTerminateAndCloseTerminal}
        />

        <CommandPaletteDialog />
        <NewBotDialog />
        <AddProjectDialog />
        <NewAutomationDialog />
        <ShortcutsDialog />
        <LiveDeckOverlay />
        <NotificationHost />
      </ProviderQuotaApiProvider>
    </ChromeLiveApiContext.Provider>
  );
}
