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
  AppRail,
  AppShell,
  WorkbenchTopBar,
  type BackgroundProcessItem,
  type NewSpaceTabAction,
  type PendingCloseTerminalTarget,
  type SpaceBotMeta,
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
import { getPrefsActions, useDndPrefs, useIsDndActive } from '@/store/prefs';
import {
  botSpaceKey,
  createDefaultBotSpaceLayout,
  flushWorkbenchSpacesPersist,
  getWorkbenchActions,
  getWorkbenchState,
  parseSpaceKey,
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

/**
 * 主界面壳层：
 * - 统一承载三层变焦路由：`/`（所有 Bot 画布）↔ `/b/:botId`（单 Bot 三页签概览）↔ `/s/:sessionId`（单会话二叉树分屏工作台）；
 * - 切往全局页（`/mission-control`、`/workflows`、`/connectors`、`/settings`）时对活跃会话工作台保持 `w-0 inert` 零销毁保活；
 * - 挂接全局唯一 `LiveDeckOverlay`、全局变焦快捷键、命令面板、系统托盘/未读角标与后台终端回收。
 */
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
  const attention = useAttention();
  const pendingNeedsYouCount = attention.count;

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

  const activeSessionId = routeKind === 'session' ? routeSessionId : null;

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

  const handleReorderSpaceTab = useCallback(
    (pane: SpacePaneKey, fromIndex: number, toIndex: number) => {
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

  const botsWorkspaceNode: ReactNode = showingForegroundSession
    ? sessionWorkbenchNode
    : isBotsRoute
      ? outlet
      : sessionWorkbenchNode;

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
    showingForegroundSession && parsedSpace && activeSpaceLayout ? (
      <WorkbenchTopBar
        spaceKind={parsedSpace.kind}
        layout={activeSpaceLayout}
        botMeta={activeBotMeta}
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
