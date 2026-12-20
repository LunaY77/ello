import { AlertTriangle } from 'lucide-react';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { useLocation, useOutlet } from 'react-router';

import { syncRouteToTab, useGlobalShortcuts } from '../use-global-shortcuts';

import { BotSpaceWorkspace } from './BotSpaceWorkspace';
import { resolveSessionRouteOwnership } from './space-route-helpers';

import {
  AppRail,
  AppShell,
  SpaceTabBar,
  type NewSpaceTabAction,
  type SpaceBotMeta,
  type SpaceTabDragPayload,
} from '@/components/layouts';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { isBotsWorkspaceRoute, paths } from '@/config/paths';
import {
  ShellStatus,
  useBootstrap,
  useBotDetail,
  useBots,
  useInbox,
  useSession,
  useSessions,
  useShell,
} from '@/features/connection';
import {
  AddProjectDialog,
  CommandPaletteDialog,
  NewBotDialog,
} from '@/features/home';
import { useWorkItems } from '@/features/mission-control';
import { NotificationHost } from '@/features/notifications';
import { Sidebar } from '@/features/sessions';
import { ShortcutsDialog } from '@/features/settings';
import { UsageDialog } from '@/features/usage';
import { NewWorkflowDialog } from '@/features/workflows';
import {
  destroyAllPtyEntries,
  destroyPtyEntriesByPrefix,
  getPtyRunningProcessLabelByPrefix,
  hasPtyActiveProcessByPrefix,
  resolveAttachedBackendTerminalId,
  StageReadyBanner,
  usePtyStore,
  WorkspacePanel,
} from '@/features/workspace-panel';
import { useI18n } from '@/hooks/use-i18n';
import {
  closeDesktopBrowserTab,
  desktopSetKeepAwake,
  desktopSetQuitHold,
  isElectronDesktop,
} from '@/lib/desktop';
import { useRoute } from '@/lib/navigation';
import { getNavHistoryActions } from '@/store/nav-history';
import { getOverlaysActions } from '@/store/overlays';
import { getPrefsActions, useRightPanelPrefs } from '@/store/prefs';
import {
  botSpaceKey,
  createDefaultBotSpaceLayout,
  flushWorkbenchSpacesPersist,
  getWorkbenchActions,
  getWorkbenchState,
  parseSpaceKey,
  useActiveSpaceKey,
  useSpacesByKey,
  type SpaceKey,
  type SpacePaneKey,
  type SpaceTab,
} from '@/store/workbench';

interface PendingCloseSpaceTerminal {
  spaceKey: SpaceKey;
  pane: SpacePaneKey;
  tab: SpaceTab;
  label: string;
}

/** 主界面：四象限安静壳层（40px AppRail + 36px Top Chrome + 24px StatusBar）、Bot Spaces v2 多空间分屏、全局快捷键与弹窗。 */
export default function RootRoute() {
  useGlobalShortcuts();
  const { t, pick } = useI18n();
  const shell = useShell();
  const location = useLocation();
  const outlet = useOutlet();
  const route = useRoute();
  const isBotsRoute = isBotsWorkspaceRoute(route?.kind);

  const { data: bootstrap } = useBootstrap();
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
  const { sessions: allSessions, isPending: sessionsPending } = useSessions({
    include_home: true,
    include_archived: true,
    limit: 200,
  });
  const inboxQuery = useInbox({ state: 'pending', limit: 100 });
  const needsYouItemsQuery = useWorkItems({ status: 'needs_you', limit: 50 });
  const pendingNeedsYouCount = useMemo(() => {
    const pendingInboxItems = inboxQuery.items.filter(
      (item) => item.state === 'pending',
    );
    const coveredWorkItemIds = new Set<string>();
    for (const item of pendingInboxItems) {
      const payload = item.payload as Record<string, unknown>;
      const linkedId =
        typeof payload.item_id === 'string' ? payload.item_id.trim() : '';
      if (linkedId) coveredWorkItemIds.add(linkedId);
    }
    const standaloneNeedsItems = needsYouItemsQuery.items.filter(
      (wi) =>
        wi.status === 'needs_you' &&
        wi.pending_inbox_count === 0 &&
        !coveredWorkItemIds.has(wi.id),
    ).length;
    return pendingInboxItems.length + standaloneNeedsItems;
  }, [inboxQuery.items, needsYouItemsQuery.items]);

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
  const cancelCloseTermBtnRef = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    if (pendingCloseTerminal) {
      requestAnimationFrame(() => {
        cancelCloseTermBtnRef.current?.focus();
      });
    }
  }, [pendingCloseTerminal]);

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
      options?: { forceStopBackend?: boolean; spaceBotId?: string | null },
    ) => {
      if (tab.kind === 'terminal') {
        const tid = tab.terminalId ?? tab.id;
        const effectiveBotId = tab.botId ?? options?.spaceBotId ?? null;
        const attachedTid = resolveAttachedBackendTerminalId(
          tab.terminalId,
          effectiveBotId,
        );
        const shouldPreserveBackend =
          Boolean(attachedTid) && !options?.forceStopBackend;

        if (shouldPreserveBackend) {
          // 附着态 Agent PTY 对齐 TerminalTab 保活语义：仅关闭本地前端视图，绝不误发 DELETE 杀掉后台仍在运行的 Agent 终端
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
      options?: { forceStopBackend?: boolean },
    ) => {
      const spaceBotId = parseSpaceKey(spaceKey).id;
      destroyTabResources(tab, {
        forceStopBackend: options?.forceStopBackend,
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
        // 附着态 Agent PTY 外层标签点 × 直接按保活语义仅关视图（preserveBackend: true），不阻断也不误杀后台 Agent 终端
        if (attachedTid) {
          finalizeCloseSpaceTab(targetSpaceKey, pane, target, {
            forceStopBackend: false,
          });
          return;
        }
        const ptySession = usePtyStore
          .getState()
          .sessions.find((s) => s.id === tid);
        const runningInStore = ptySession?.panes.find(
          (p) => p.hasActiveProcess,
        );
        const hasPoolActive = hasPtyActiveProcessByPrefix(tid);
        if (runningInStore || hasPoolActive || target.hasActiveProcess) {
          const procLabel =
            runningInStore?.processLabel ??
            getPtyRunningProcessLabelByPrefix(tid);
          setPendingCloseTerminal({
            spaceKey: targetSpaceKey,
            pane,
            tab: target,
            label: procLabel ? `${target.title} (${procLabel})` : target.title,
          });
          return;
        }
      }

      finalizeCloseSpaceTab(targetSpaceKey, pane, target);
    },
    [finalizeCloseSpaceTab, resolvedSpaceKey],
  );

  // 监听全局快捷键 ⌘W 关闭当前焦点分屏的激活非钉死标签
  useEffect(() => {
    const onCloseActiveTab = () => {
      if (!isBotsRoute || !resolvedSpaceKey) return;
      const layout = getWorkbenchState().spacesByKey[resolvedSpaceKey];
      if (!layout) return;
      const pane: SpacePaneKey =
        layout.focusedPane === 'secondary' && layout.secondary
          ? 'secondary'
          : 'primary';
      const paneState = pane === 'primary' ? layout.primary : layout.secondary;
      if (!paneState?.activeTabId) return;
      handleRequestCloseSpaceTab(pane, paneState.activeTabId, resolvedSpaceKey);
    };
    window.addEventListener('ello:space-close-active-tab', onCloseActiveTab);
    return () => {
      window.removeEventListener(
        'ello:space-close-active-tab',
        onCloseActiveTab,
      );
    };
  }, [handleRequestCloseSpaceTab, isBotsRoute, resolvedSpaceKey]);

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

      {/* 活跃进程终端防误关二次确认弹窗（默认聚焦取消钮） */}
      <Dialog
        open={pendingCloseTerminal !== null}
        onOpenChange={(open) => {
          if (!open) setPendingCloseTerminal(null);
        }}
      >
        <DialogContent
          showCloseButton={false}
          className="grid-cols-[minmax(0,1fr)] overflow-hidden sm:max-w-[420px]"
        >
          <DialogHeader className="min-w-0">
            <DialogTitle className="flex min-w-0 items-center gap-2 text-base">
              <AlertTriangle
                aria-hidden
                className="size-4 shrink-0 text-destructive"
              />
              <span className="min-w-0 flex-1 truncate">
                {t('term.closeActiveTitle')}
              </span>
            </DialogTitle>
            <DialogDescription className="min-w-0 break-words">
              {t('term.closeActiveDesc', {
                name: pendingCloseTerminal?.label ?? '',
              })}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter className="min-w-0">
            <Button
              ref={cancelCloseTermBtnRef}
              type="button"
              variant="outline"
              onClick={() => {
                setPendingCloseTerminal(null);
              }}
            >
              {t('common.cancel')}
            </Button>
            <Button
              type="button"
              variant="destructive"
              onClick={() => {
                if (!pendingCloseTerminal) return;
                finalizeCloseSpaceTab(
                  pendingCloseTerminal.spaceKey,
                  pendingCloseTerminal.pane,
                  pendingCloseTerminal.tab,
                );
                setPendingCloseTerminal(null);
              }}
            >
              {t('term.closeActiveConfirm')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <CommandPaletteDialog />
      <NewBotDialog />
      <AddProjectDialog />
      <NewWorkflowDialog />
      <ShortcutsDialog />
      <UsageDialog />
      <NotificationHost />
    </>
  );
}
