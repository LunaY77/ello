import { useQueryClient } from '@tanstack/react-query';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { useLocation, useOutlet } from 'react-router';
import { toast } from 'sonner';

import { syncRouteToTab, useGlobalShortcuts } from '../use-global-shortcuts';

import { BotSpaceWorkspace } from './BotSpaceWorkspace';
import { resolveSessionRouteOwnership } from './space-route-helpers';
import {
  buildTerminalRuntimeIndex,
  reconcileBackgroundProcesses,
  resolveActiveSpaceWorktreeId,
  resolveTerminalRuntimeInfo,
  type ActiveOpenTerminalTabInput,
} from './terminal-reconciliation';

import {
  AppRail,
  AppShell,
  SpaceTabBar,
  type BackgroundProcessItem,
  type NewSpaceTabAction,
  type PendingCloseTerminalTarget,
  type SpaceBotMeta,
  type SpaceTabDragPayload,
} from '@/components/layouts';
import { isBotsWorkspaceRoute, paths } from '@/config/paths';
import { LiveDeckOverlay, useAttention } from '@/features/approvals';
import {
  queryKeys,
  ShellStatus,
  useBootstrap,
  useBootstrapWorktrees,
  useBotDetail,
  useBots,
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
import { Sidebar } from '@/features/sessions';
import { ShortcutsDialog } from '@/features/settings';
import { UsageDialog } from '@/features/usage';
import { NewWorkflowDialog } from '@/features/workflows';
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
  WorkspacePanel,
} from '@/features/workspace-panel';
import { useI18n } from '@/hooks/use-i18n';
import {
  closeDesktopBrowserTab,
  desktopOnQuitHoldPrompt,
  desktopSetKeepAwake,
  desktopSetQuitHold,
  desktopSetUnreadBadge,
  isElectronDesktop,
} from '@/lib/desktop';
import { useRoute } from '@/lib/navigation';
import { isMac } from '@/lib/platform';
import { getNavHistoryActions } from '@/store/nav-history';
import {
  getOverlaysActions,
  useCloseActiveTabRequestSeq,
  useOpenWorktreePickerRequestSeq,
} from '@/store/overlays';
import {
  getPrefsActions,
  useDndPrefs,
  useIsDndActive,
  useRightPanelPrefs,
} from '@/store/prefs';
import {
  botSpaceKey,
  createDefaultBotSpaceLayout,
  flushWorkbenchSpacesPersist,
  getWorkbenchActions,
  getWorkbenchState,
  parseSpaceKey,
  useActiveSpaceKey,
  usePendingItemDetailId,
  useSelectedItemId,
  useSpacesByKey,
  type SpaceKey,
  type SpacePaneKey,
  type SpaceTab,
} from '@/store/workbench';

interface PendingCloseSpaceTerminal {
  spaceKey: SpaceKey;
  pane: SpacePaneKey;
  tab: SpaceTab;
  commandLabel: string;
  backendTerminalId: string | null;
  pid?: number | null;
  ports?: readonly number[];
}

/** 主界面：四象限安静壳层（40px AppRail + 36px Top Chrome + 24px StatusBar）、Bot Spaces v2 多空间分屏、全局快捷键与弹窗。 */
export default function RootRoute() {
  useGlobalShortcuts();
  const { pick } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();
  const location = useLocation();
  const outlet = useOutlet();
  const route = useRoute();
  const isBotsRoute = isBotsWorkspaceRoute(route?.kind);

  const { data: bootstrap } = useBootstrap();
  const bootstrapWorktrees = useBootstrapWorktrees();
  const { bots: allBots } = useBots({ include_paused: true });

  // 桌面端连上控制面后即时将 keep_awake（防休眠）与 quit_hold（长按 ⌘Q 退出）同步至 Electron 主进程
  useEffect(() => {
    if (!bootstrap?.settings || !isElectronDesktop()) return;
    void desktopSetKeepAwake(bootstrap.settings.keep_awake).catch(
      () => undefined,
    );
    void desktopSetQuitHold(bootstrap.settings.quit_hold).catch(
      () => undefined,
    );
  }, [bootstrap?.settings]);

  // 订阅 Electron 主进程 Quit: Hold 退出拦截提示，避免静默丢弃主进程事件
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
  const attention = useAttention();
  const pendingNeedsYouCount = attention.count;

  // 汇总全站「未静音的未读会话数」与 P0 Needs you 态，仅在值变化时同步至 Electron Dock/任务栏角标与窗口标题，卸载归零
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

  const activeSpaceKey = useActiveSpaceKey();
  const spaces = useSpacesByKey();
  const rightPanelOpen = useRightPanelPrefs().open;

  const [draggingTab, setDraggingTab] = useState<SpaceTabDragPayload | null>(
    null,
  );
  const clearDraggingTab = useCallback(() => {
    setDraggingTab(null);
  }, []);

  // 跨分屏拖拽时源标签可能在 onDrop 期间被卸载导致 onDragEnd 不触发，挂载 window 级兜底清理避免残影
  useEffect(() => {
    if (!draggingTab) return;
    const handleClear = () => {
      setDraggingTab(null);
    };
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setDraggingTab(null);
      }
    };
    window.addEventListener('dragend', handleClear, true);
    window.addEventListener('drop', handleClear, true);
    window.addEventListener('blur', handleClear);
    window.addEventListener('keydown', handleKeyDown);
    return () => {
      window.removeEventListener('dragend', handleClear, true);
      window.removeEventListener('drop', handleClear, true);
      window.removeEventListener('blur', handleClear);
      window.removeEventListener('keydown', handleKeyDown);
    };
  }, [draggingTab]);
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

  // 应用卸载前立刻落盘持久化快照并销毁常驻后端终端，杜绝孤儿 zsh 进程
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

  // 冷启动数据就绪后清理已删除 Bot / Session 的持久化脏标签，并实时同步历史导航存活实体目录（自动跳过已删 Bot / 会话）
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
    getNavHistoryActions().setLiveCatalog({ validBotIds, validSessionIds });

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

  const { data: routeBotDetail } = useBotDetail(routeBotId);
  const { data: routeSession } = useSession(routeSessionId);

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

  // 路由 -> Bot Spaces v2 同步（严格仅在路由或目标会话归属就绪时触发；绝不在首帧未解析归属时误回退 bots[0] 污染其他 Bot Space）
  const lastSyncedNavSigRef = useRef<string | null>(null);
  useEffect(() => {
    if (!routeKind) return;
    const wbActions = getWorkbenchActions();

    if (routeKind !== 'settings') {
      getOverlaysActions().setPreviousWorkspaceRoute(location.pathname);
    }

    if (routeKind === 'bot' && routeBotId) {
      const sig = `bot:${routeBotId}`;
      if (lastSyncedNavSigRef.current !== sig) {
        lastSyncedNavSigRef.current = sig;
        wbActions.setBotDrill(null);
        wbActions.openHomeTab(routeBotId);
        getPrefsActions().setLastActiveRoute(paths.bot.getHref(routeBotId));
      }
    } else if (routeKind === 'session' && routeSessionId) {
      if (resolvedRouteSessionBotId) {
        const title =
          routeSessionTitle || pick({ zh: '新会话', en: 'New session' });
        const navKey = `session:${routeSessionId}:${resolvedRouteSessionBotId}:${String(isRouteSessionHome)}`;
        if (lastSyncedNavSigRef.current !== navKey) {
          lastSyncedNavSigRef.current = navKey;
          wbActions.setBotDrill(null);
          wbActions.openSessionTab({
            botId: resolvedRouteSessionBotId,
            sessionId: routeSessionId,
            title,
            isHome: isRouteSessionHome,
          });
        } else if (!isRouteSessionHome && routeSessionTitle) {
          // 仅静默刷新标题，绝不抢回已切至 Terminal / Browser / Draft 的焦点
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
    // 仅 Bots 工作区路由（/b/*、/s/*）允许写入 lastActiveRoute，严禁将 /connectors、/workflows、/settings/* 写入导致切回 Bots 死锁
  }, [
    isRouteSessionHome,
    location.pathname,
    pick,
    resolvedRouteSessionBotId,
    routeBotId,
    routeKind,
    routeSessionId,
    routeSessionTitle,
  ]);

  // 解析当前应展示的 Space（/b/*、/s/* 渲染 BotSpaceWorkspace；/new 保留 HomeView / NewSessionView）
  const resolvedSpaceKey = useMemo<SpaceKey | null>(() => {
    if (routeKind === 'bot' && routeBotId) {
      return botSpaceKey(routeBotId);
    }
    if (routeKind === 'session') {
      if (resolvedRouteSessionBotId) {
        return botSpaceKey(resolvedRouteSessionBotId);
      }
      return activeSpaceKey;
    }
    return null;
  }, [activeSpaceKey, resolvedRouteSessionBotId, routeBotId, routeKind]);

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
      // 首次直达 /s/:sessionId 且归属已明确匹配时直接以目标会话为激活标签，避免先闪挂 Home 会话 1 帧白开 SSE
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

  const activeBotId =
    parsedSpace?.id ??
    routeBotId ??
    routeSession?.bot_id ??
    bootstrap?.bots[0]?.id ??
    null;

  const activeBotMeta = useMemo<SpaceBotMeta | null>(() => {
    if (!parsedSpace) return null;
    const matched =
      (routeBotDetail?.id === parsedSpace.id ? routeBotDetail : null) ??
      allBots.find((b) => b.id === parsedSpace.id) ??
      null;
    const fallbackSummary = bootstrap?.bots.find(
      (b) => b.id === parsedSpace.id,
    );
    if (!matched) {
      return {
        id: parsedSpace.id,
        name: fallbackSummary?.name || parsedSpace.id,
        icon: fallbackSummary?.icon,
        color: fallbackSummary?.color,
      };
    }
    return {
      id: matched.id,
      name: matched.name,
      icon: matched.icon,
      color: matched.color,
      avatarRef: matched.avatar_ref,
    };
  }, [allBots, bootstrap?.bots, parsedSpace, routeBotDetail]);

  const activeSessionId =
    routeKind === 'bot'
      ? (routeBotDetail?.home_session_id ?? null)
      : (routeSessionId ?? null);

  const [lastBotsSpaceKey, setLastBotsSpaceKey] = useState<SpaceKey | null>(
    resolvedSpaceKey,
  );
  const [lastBotsSessionId, setLastBotsSessionId] = useState<string | null>(
    activeSessionId,
  );
  useEffect(() => {
    if (resolvedSpaceKey) {
      setLastBotsSpaceKey(resolvedSpaceKey);
    }
  }, [resolvedSpaceKey]);
  useEffect(() => {
    if (resolvedSpaceKey) {
      setLastBotsSessionId(activeSessionId);
    }
  }, [activeSessionId, resolvedSpaceKey]);

  const keptSpaceKey = resolvedSpaceKey ?? lastBotsSpaceKey;
  const keptParsedSpace = useMemo(
    () => (keptSpaceKey ? parseSpaceKey(keptSpaceKey) : null),
    [keptSpaceKey],
  );

  // 保活上下文：切往 /mission-control、/workflows、/connectors、/settings 时使用 keptParsedSpace 保持右侧栏常驻不卸载；
  // 仅在 / 或 /new 等显式无 Bot Space 的前台页面隐藏右侧栏。
  const hasRightPanel = isBotsRoute
    ? parsedSpace !== null
    : keptParsedSpace !== null;
  const rightPanelBotId = parsedSpace?.id ?? keptParsedSpace?.id ?? activeBotId;
  const rightPanelSessionId = resolvedSpaceKey
    ? activeSessionId
    : lastBotsSessionId;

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
          // 仅关标签或附着态保活语义：释放本地前端视图，保留后台运行中的 PTY 进程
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

  // 当后端终端列表已对账且确认某些「仅关标签」终端自然退出时，同步清理内存态避免过期条目滞留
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
        // 非活跃附着态 Agent PTY：仅关本地视图，不误发 DELETE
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
      // 对「仅关标签」或刷新恢复的后端终端显式发送 DELETE 并刷新工作树终端/端口缓存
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

  // 桥接历史会话流遗留的 selectedItemId / pendingItemDetailId 写入，统一归口至全局唯一 LiveDeckOverlay
  const legacySelectedItemId = useSelectedItemId();
  const legacyPendingItemId = usePendingItemDetailId();
  useEffect(() => {
    const targetId = legacyPendingItemId || legacySelectedItemId;
    if (!targetId) return;
    getOverlaysActions().openDeckItem(targetId);
    const wbActions = getWorkbenchActions();
    if (legacySelectedItemId) wbActions.selectItem(null);
    if (legacyPendingItemId) wbActions.setPendingItemDetailId(null);
  }, [legacyPendingItemId, legacySelectedItemId]);

  // 消费 store/overlays.ts 的强类型关闭当前焦点分屏激活非钉死标签请求（⌘W）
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

  // 消费 store/overlays.ts 的打开工作目录选择器请求（空态绑定目录兜底）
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

  const handleReorderSpaceTab = useCallback(
    (pane: SpacePaneKey, fromIndex: number, toIndex: number) => {
      setDraggingTab(null);
      if (!resolvedSpaceKey) return;
      getWorkbenchActions().reorderSpaceTab(
        resolvedSpaceKey,
        pane,
        fromIndex,
        toIndex,
      );
    },
    [resolvedSpaceKey],
  );

  const handleMoveTabAcrossPanes = useCallback(
    (
      fromPane: SpacePaneKey,
      tabId: string,
      toPane: SpacePaneKey,
      toIndex?: number,
    ) => {
      setDraggingTab(null);
      if (!resolvedSpaceKey) return;
      getWorkbenchActions().moveTabAcrossPanes(
        resolvedSpaceKey,
        fromPane,
        tabId,
        toPane,
        toIndex,
      );
    },
    [resolvedSpaceKey],
  );

  const handleToggleSplit = useCallback(() => {
    if (!resolvedSpaceKey) return;
    getWorkbenchActions().toggleSplit(resolvedSpaceKey);
  }, [resolvedSpaceKey]);

  const handleFocusPane = useCallback(
    (pane: SpacePaneKey) => {
      if (!resolvedSpaceKey) return;
      getWorkbenchActions().setFocusedPane(resolvedSpaceKey, pane);
    },
    [resolvedSpaceKey],
  );

  const handleSetSplitRatio = useCallback(
    (ratio: number) => {
      if (!resolvedSpaceKey) return;
      getWorkbenchActions().setSplitRatio(resolvedSpaceKey, ratio);
    },
    [resolvedSpaceKey],
  );

  const handleResetSplitRatio = useCallback(() => {
    if (!resolvedSpaceKey) return;
    getWorkbenchActions().resetSplitRatio(resolvedSpaceKey);
  }, [resolvedSpaceKey]);

  const keptSpaceLayout = useMemo(() => {
    if (!keptSpaceKey || !keptParsedSpace) return null;
    if (keptSpaceKey === resolvedSpaceKey && activeSpaceLayout) {
      return activeSpaceLayout;
    }
    return (
      spaces[keptSpaceKey] ?? createDefaultBotSpaceLayout(keptParsedSpace.id)
    );
  }, [
    activeSpaceLayout,
    keptParsedSpace,
    keptSpaceKey,
    resolvedSpaceKey,
    spaces,
  ]);

  // w-0 inert 保活：离开 Bots 工作区切至全页路由，或按 ⌘N 进入 /new 时，保留已挂载的 Bot Space 子树不销毁
  const showingForegroundSpace = Boolean(isBotsRoute && resolvedSpaceKey);
  const keptWorkspaceTree: ReactNode =
    keptSpaceKey && keptParsedSpace && keptSpaceLayout ? (
      <BotSpaceWorkspace
        spaceKey={keptSpaceKey}
        spaceKind={keptParsedSpace.kind}
        botId={keptParsedSpace.id}
        layout={keptSpaceLayout}
        draggingTab={draggingTab}
        onClearDraggingTab={clearDraggingTab}
        onFocusPane={handleFocusPane}
        onMoveTabAcrossPanes={handleMoveTabAcrossPanes}
        onCreateTab={handleCreateSpaceTab}
        onSetSplitRatio={handleSetSplitRatio}
        onResetSplitRatio={handleResetSplitRatio}
      />
    ) : null;

  const botsWorkspaceNode: ReactNode = showingForegroundSpace ? (
    keptWorkspaceTree
  ) : isBotsRoute ? (
    <div className="relative flex h-full min-h-0 flex-1 flex-col">
      {keptWorkspaceTree ? (
        <div
          aria-hidden="true"
          inert
          className="pointer-events-none h-0 w-0 overflow-hidden opacity-0"
        >
          {keptWorkspaceTree}
        </div>
      ) : null}
      <div className="flex min-h-0 flex-1 flex-col">{outlet}</div>
    </div>
  ) : (
    keptWorkspaceTree
  );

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

  const spaceTabBarNode =
    resolvedSpaceKey && parsedSpace && activeSpaceLayout ? (
      <SpaceTabBar
        spaceKind={parsedSpace.kind}
        layout={activeSpaceLayout}
        botMeta={activeBotMeta}
        showExpandRightPanel={hasRightPanel && !rightPanelOpen}
        onExpandRightPanel={() => {
          getPrefsActions().setRightPanelOpen(true);
        }}
        pendingCloseTerminal={pendingCloseTerminalProp}
        onDismissCloseTerminal={() => {
          setPendingCloseTerminal(null);
        }}
        onCloseTerminalViewOnly={handleCloseTerminalViewOnly}
        onTerminateAndCloseTerminal={handleTerminateAndCloseTerminal}
        backgroundProcesses={activeSpaceBackgroundProcesses}
        onFocusBackgroundProcess={handleFocusBackgroundProcess}
        onStopBackgroundProcess={handleStopBackgroundProcess}
        onStopAllBackgroundProcesses={handleStopAllBackgroundProcesses}
        onSelectTab={handleSelectSpaceTab}
        onCloseTab={handleRequestCloseSpaceTab}
        onCreateTab={handleCreateSpaceTab}
        onReorderTab={handleReorderSpaceTab}
        onMoveTabAcrossPanes={handleMoveTabAcrossPanes}
        onToggleSplit={handleToggleSplit}
        onFocusPane={handleFocusPane}
        onTabDragStateChange={setDraggingTab}
      />
    ) : undefined;

  return (
    <>
      <AppShell
        isBotsRoute={isBotsRoute}
        appRail={
          <AppRail route={route} pendingNeedsYouCount={pendingNeedsYouCount} />
        }
        tabBar={spaceTabBarNode}
        sidebar={(props) => <Sidebar {...props} />}
        rightPanel={
          hasRightPanel ? (
            <WorkspacePanel
              botId={rightPanelBotId}
              sessionId={rightPanelSessionId}
            />
          ) : undefined
        }
        statusBar={<ShellStatus sessionId={activeSessionId} />}
        nonBotsContent={
          isBotsRoute ? null : (
            <div className="flex h-full min-h-0 flex-col">
              <StageReadyBanner />
              <div className="min-h-0 flex-1">{outlet}</div>
            </div>
          )
        }
      >
        <div className="flex h-full min-h-0 flex-col">
          <StageReadyBanner />
          <div className="min-h-0 flex-1">{botsWorkspaceNode}</div>
        </div>
      </AppShell>

      <CommandPaletteDialog />
      <NewBotDialog />
      <AddProjectDialog />
      <NewWorkflowDialog />
      <ShortcutsDialog />
      <UsageDialog />
      <LiveDeckOverlay />
      <NotificationHost />
    </>
  );
}
