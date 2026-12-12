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

import { useGlobalShortcuts } from '../use-global-shortcuts';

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
  useBotGroups,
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
  StageReadyBanner,
  usePtyStore,
  WorkspacePanel,
} from '@/features/workspace-panel';
import { useI18n } from '@/hooks/use-i18n';
import { closeDesktopBrowserTab, isElectronDesktop } from '@/lib/desktop';
import {
  navigate,
  navigateBot,
  navigateGroup,
  useRoute,
} from '@/lib/navigation';
import { getOverlaysActions } from '@/store/overlays';
import { getPrefsActions, useRightPanelPrefs } from '@/store/prefs';
import {
  botSpaceKey,
  createDefaultBotSpaceLayout,
  createDefaultGroupSpaceLayout,
  flushWorkbenchSpacesPersist,
  getWorkbenchActions,
  getWorkbenchState,
  groupSpaceKey,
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
  const { sessions: allSessions, isPending: sessionsPending } = useSessions({
    include_home: true,
    include_archived: true,
    limit: 200,
  });
  const { groups: botGroups, isPending: groupsPending } = useBotGroups();
  const inboxQuery = useInbox({ state: 'pending', limit: 100 });
  const needsYouItemsQuery = useWorkItems({ status: 'needs_you', limit: 50 });
  const pendingNeedsYouCount = useMemo(() => {
    const pendingInbox = inboxQuery.items.filter(
      (item) => item.state === 'pending',
    ).length;
    const needsItems = needsYouItemsQuery.items.length;
    return Math.max(pendingInbox, needsItems);
  }, [inboxQuery.items, needsYouItemsQuery.items.length]);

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

  // 冷启动数据就绪后清理已删除 Bot / Session / Group 的持久化脏标签
  const prunedOnceRef = useRef(false);
  useEffect(() => {
    if (prunedOnceRef.current) return;
    if (!bootstrap || sessionsPending || groupsPending) return;
    prunedOnceRef.current = true;
    const validBotIds = new Set(bootstrap.bots.map((b) => b.id));
    const validSessionIds = new Set<string>();
    for (const bot of allBots) {
      if (bot.home_session_id) validSessionIds.add(bot.home_session_id);
    }
    for (const s of allSessions) {
      validSessionIds.add(s.id);
    }
    const validGroupIds = new Set(botGroups.map((g) => g.id));
    getWorkbenchActions().pruneDeletedEntities({
      validBotIds,
      validSessionIds,
      validGroupIds,
    });
  }, [
    allBots,
    allSessions,
    bootstrap,
    botGroups,
    groupsPending,
    sessionsPending,
  ]);

  const routeKind = route?.kind;
  const routeBotId = route?.kind === 'bot' ? route.botId : null;
  const routeSessionId = route?.sessionId ?? null;
  const routeGroupId = route?.kind === 'group' ? (route.groupId ?? null) : null;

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
  const matchedGroupName =
    (routeGroupId
      ? botGroups.find((g) => g.id === routeGroupId)?.name
      : null) ?? null;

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
    } else if (routeKind === 'group' && routeGroupId) {
      const groupName = matchedGroupName ?? pick({ zh: '群聊', en: 'Group' });
      const sig = `group:${routeGroupId}:${groupName}`;
      if (lastSyncedNavSigRef.current !== sig) {
        lastSyncedNavSigRef.current = sig;
        wbActions.setBotDrill(null);
        wbActions.activateGroupSpace(routeGroupId, groupName);
        getPrefsActions().setLastActiveRoute(paths.group.getHref(routeGroupId));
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
    // 仅 Bots 工作区路由（/b/*、/g/*、/s/*）允许写入 lastActiveRoute，严禁将 /connectors、/workflows、/settings/* 写入导致切回 Bots 死锁
  }, [
    isRouteSessionHome,
    location.pathname,
    matchedGroupName,
    pick,
    resolvedRouteSessionBotId,
    routeBotId,
    routeGroupId,
    routeKind,
    routeSessionId,
    routeSessionTitle,
  ]);

  // 解析当前应展示的 Space（/b/*、/s/*、/g/* 渲染 BotSpaceWorkspace；/new 保留 HomeView / NewSessionView）
  const resolvedSpaceKey = useMemo<SpaceKey | null>(() => {
    if (routeKind === 'bot' && routeBotId) {
      return botSpaceKey(routeBotId);
    }
    if (routeKind === 'group' && routeGroupId) {
      return groupSpaceKey(routeGroupId);
    }
    if (routeKind === 'session') {
      if (resolvedRouteSessionBotId) {
        return botSpaceKey(resolvedRouteSessionBotId);
      }
      return activeSpaceKey;
    }
    return null;
  }, [
    activeSpaceKey,
    resolvedRouteSessionBotId,
    routeBotId,
    routeGroupId,
    routeKind,
  ]);

  const parsedSpace = useMemo(
    () => (resolvedSpaceKey ? parseSpaceKey(resolvedSpaceKey) : null),
    [resolvedSpaceKey],
  );
  const activeSpaceLayout = useMemo(() => {
    if (!resolvedSpaceKey || !parsedSpace) return null;
    const existing = spaces[resolvedSpaceKey];
    if (existing) return existing;
    if (parsedSpace.kind === 'bot') {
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
    }
    const gName = matchedGroupName ?? pick({ zh: '群聊', en: 'Group' });
    return createDefaultGroupSpaceLayout(parsedSpace.id, gName);
  }, [
    isRouteSessionHome,
    matchedGroupName,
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
    parsedSpace?.kind === 'bot'
      ? parsedSpace.id
      : (routeBotId ?? routeSession?.bot_id ?? bootstrap?.bots[0]?.id ?? null);

  const activeBotMeta = useMemo<SpaceBotMeta | null>(() => {
    if (parsedSpace?.kind !== 'bot') return null;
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
        name:
          fallbackSummary?.display_name.trim() ||
          fallbackSummary?.handle ||
          parsedSpace.id,
        icon: fallbackSummary?.icon,
        color: fallbackSummary?.color,
      };
    }
    return {
      id: matched.id,
      name: matched.display_name.trim() || matched.handle,
      icon: matched.icon,
      color: matched.color,
      avatarRef: matched.avatar_ref,
    };
  }, [allBots, bootstrap?.bots, parsedSpace, routeBotDetail]);

  const activeGroupTitle = useMemo(() => {
    if (parsedSpace?.kind !== 'group') return undefined;
    return (
      botGroups.find((g) => g.id === parsedSpace.id)?.name ??
      pick({ zh: '群聊', en: 'Group' })
    );
  }, [botGroups, parsedSpace, pick]);

  const activeSessionId =
    routeKind === 'bot'
      ? (routeBotDetail?.home_session_id ?? null)
      : (routeSessionId ?? null);

  // 仅单聊 Bot Space 展示瘦身后的右侧 3 切页 Inspector；群聊空间默认隐藏右侧栏
  const hasRightPanel = parsedSpace?.kind === 'bot';

  const destroyTabResources = useCallback(
    (tab: SpaceTab) => {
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
    },
    [shell],
  );

  const syncRouteToTab = useCallback((spaceKey: SpaceKey, tab: SpaceTab) => {
    const parsed = parseSpaceKey(spaceKey);
    if (tab.kind === 'home' && parsed.kind === 'bot') {
      navigateBot(parsed.id);
    } else if (tab.kind === 'session' && tab.sessionId) {
      navigate(tab.sessionId);
    } else if (tab.kind === 'group' && parsed.kind === 'group') {
      navigateGroup(parsed.id);
    }
  }, []);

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
    [resolvedSpaceKey, syncRouteToTab],
  );

  const finalizeCloseSpaceTab = useCallback(
    (spaceKey: SpaceKey, pane: SpacePaneKey, tab: SpaceTab) => {
      destroyTabResources(tab);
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
    [destroyTabResources, syncRouteToTab],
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

  const activeBotsNode: ReactNode =
    resolvedSpaceKey && parsedSpace && activeSpaceLayout ? (
      <BotSpaceWorkspace
        spaceKey={resolvedSpaceKey}
        spaceKind={parsedSpace.kind}
        botId={parsedSpace.kind === 'bot' ? parsedSpace.id : null}
        groupId={parsedSpace.kind === 'group' ? parsedSpace.id : null}
        layout={activeSpaceLayout}
        draggingTab={draggingTab}
        onClearDraggingTab={clearDraggingTab}
        onFocusPane={handleFocusPane}
        onMoveTabAcrossPanes={handleMoveTabAcrossPanes}
        onCreateTab={handleCreateSpaceTab}
        onSetSplitRatio={handleSetSplitRatio}
        onResetSplitRatio={handleResetSplitRatio}
      />
    ) : (
      outlet
    );

  // w-0 inert 保活：离开 Bots 工作区切至 Mission Control/Automations/Connectors/Settings 时保留全部 Bot Space 子树
  const lastBotsNodeRef = useRef<ReactNode>(null);
  if (isBotsRoute) {
    lastBotsNodeRef.current = activeBotsNode;
  }

  const spaceTabBarNode =
    resolvedSpaceKey && parsedSpace && activeSpaceLayout ? (
      <SpaceTabBar
        spaceKind={parsedSpace.kind}
        layout={activeSpaceLayout}
        botMeta={activeBotMeta}
        groupTitle={activeGroupTitle}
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
            <WorkspacePanel botId={activeBotId} sessionId={activeSessionId} />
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
          <div className="min-h-0 flex-1">
            {isBotsRoute ? activeBotsNode : lastBotsNodeRef.current}
          </div>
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
