import { useCallback, useEffect, useMemo, useRef, type ReactNode } from 'react';
import { useLocation, useOutlet } from 'react-router';

import { useGlobalShortcuts } from '../use-global-shortcuts';

import { AppRail, AppShell, TabBar } from '@/components/layouts';
import { isBotsWorkspaceRoute, paths } from '@/config/paths';
import { CodeBrowserPanel } from '@/features/code-review';
import {
  ShellStatus,
  useBootstrap,
  useBotDetail,
  useBotGroups,
  useInbox,
  useSession,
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
import { WorkspacePanel } from '@/features/workspace-panel';
import { useI18n } from '@/hooks/use-i18n';
import {
  navigate,
  navigateBot,
  navigateGroup,
  navigateTo,
  useRoute,
} from '@/lib/navigation';
import { getOverlaysActions } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import {
  getWorkbenchActions,
  getWorkbenchState,
  type MainTab,
  useActiveMainTabId,
  useActiveTab,
  useMainTabs,
} from '@/store/workbench';

/** 主界面：四象限安静壳层（40px AppRail + 36px Top Chrome + 24px StatusBar）、全局快捷键与弹窗。 */
export default function RootRoute() {
  useGlobalShortcuts();
  const { pick } = useI18n();
  const location = useLocation();
  const outlet = useOutlet();
  const route = useRoute();
  const isBotsRoute = isBotsWorkspaceRoute(route?.kind);

  const { data: bootstrap } = useBootstrap();
  const inboxQuery = useInbox({ state: 'pending', limit: 100 });
  const needsYouItemsQuery = useWorkItems({ status: 'needs_you', limit: 50 });
  const pendingNeedsYouCount = useMemo(() => {
    const pendingInbox = inboxQuery.items.filter(
      (item) => item.state === 'pending',
    ).length;
    const needsItems = needsYouItemsQuery.items.length;
    return Math.max(pendingInbox, needsItems);
  }, [inboxQuery.items, needsYouItemsQuery.items.length]);

  const activeTab = useActiveTab();
  const mainTabs = useMainTabs();
  const activeMainTabId = useActiveMainTabId();

  // w-0 inert 保活：离开 Bots 工作区切至 Tasks/Automations/Connectors 时保留上次对话子树
  const lastBotsOutletRef = useRef<ReactNode>(null);
  if (isBotsRoute) {
    lastBotsOutletRef.current = outlet;
  }

  const hasRightPanel =
    route?.kind === 'bot' ||
    route?.kind === 'session' ||
    activeTab === 'terminal';
  const routeBotId = route?.kind === 'bot' ? route.botId : null;
  const { data: routeBotDetail } = useBotDetail(routeBotId);
  const activeSessionId =
    route?.kind === 'bot'
      ? (routeBotDetail?.home_session_id ?? null)
      : (route?.sessionId ?? null);
  const { data: activeSession } = useSession(activeSessionId);
  const activeBotId =
    route?.kind === 'bot'
      ? route.botId
      : (activeSession?.bot_id ?? bootstrap?.bots[0]?.id ?? null);

  const routeKind = route?.kind;
  const routeSessionId = route?.sessionId ?? null;
  const routeGroupId = route?.kind === 'group' ? (route.groupId ?? null) : null;
  const { groups: botGroups } = useBotGroups();

  // 同步当前路由至 lastActiveRoute 与 mainTabs
  useEffect(() => {
    if (!routeKind) return;
    const wb = getWorkbenchState();
    const wbActions = getWorkbenchActions();
    wbActions.setBotDrill(null);

    if (routeKind !== 'settings') {
      getOverlaysActions().setPreviousWorkspaceRoute(location.pathname);
    }

    if (routeKind === 'bot' && routeBotId) {
      wbActions.setActiveTab('info');
      const matchedBot =
        routeBotDetail ?? bootstrap?.bots.find((b) => b.id === routeBotId);
      const botLabel =
        matchedBot?.display_name.trim() || matchedBot?.handle || routeBotId;
      wbActions.openMainTab({
        id: `bot:${routeBotId}`,
        kind: 'bot',
        botId: routeBotId,
        title: botLabel,
      });
      getPrefsActions().setLastActiveRoute(paths.bot.getHref(routeBotId));
    } else if (routeKind === 'group' && routeGroupId) {
      const groupName =
        botGroups.find((g) => g.id === routeGroupId)?.name ??
        pick({ zh: '群聊', en: 'Group' });
      wbActions.openMainTab({
        id: `group:${routeGroupId}`,
        kind: 'group',
        groupId: routeGroupId,
        title: groupName,
      });
      getPrefsActions().setLastActiveRoute(paths.group.getHref(routeGroupId));
    } else if (routeKind === 'session' && routeSessionId) {
      const firstCode = wb.rpTabs.find((tab) => tab.kind === 'code');
      if (wb.activeTab === 'info' && firstCode && !wb.pendingItemDetailId) {
        wbActions.setActiveTab(firstCode.id);
      }
      const title =
        activeSession?.title.trim() ||
        pick({ zh: '新会话', en: 'New session' });
      wbActions.openMainTab({
        id: `session:${routeSessionId}`,
        kind: 'session',
        sessionId: routeSessionId,
        title,
      });
      getPrefsActions().setLastActiveRoute(
        paths.session.getHref(routeSessionId),
      );
    } else if (routeKind === 'new') {
      wbActions.openMainTab({
        id: 'new',
        kind: 'new',
        title: pick({ zh: '新对话', en: 'New chat' }),
      });
    } else if (
      routeKind !== 'settings' &&
      location.pathname !== paths.root.getHref()
    ) {
      getPrefsActions().setLastActiveRoute(location.pathname);
    }
  }, [
    activeSession?.title,
    bootstrap?.bots,
    botGroups,
    location.pathname,
    pick,
    routeBotDetail,
    routeBotId,
    routeGroupId,
    routeKind,
    routeSessionId,
  ]);

  const handleSelectMainTab = useCallback((tab: MainTab) => {
    getWorkbenchActions().setActiveMainTab(tab.id);
    if (tab.kind === 'bot' && tab.botId) {
      navigateBot(tab.botId);
    } else if (tab.kind === 'group' && tab.groupId) {
      navigateGroup(tab.groupId);
    } else if (tab.kind === 'session' && tab.sessionId) {
      navigate(tab.sessionId);
    } else {
      navigateTo(paths.newChat.getHref());
    }
  }, []);

  const handleCloseMainTab = useCallback((tabId: string) => {
    const wasActive = getWorkbenchState().activeMainTabId === tabId;
    getWorkbenchActions().closeMainTab(tabId);
    if (!wasActive) return;
    const nextId = getWorkbenchState().activeMainTabId;
    const nextTab = getWorkbenchState().mainTabs.find(
      (item) => item.id === nextId,
    );
    if (!nextTab) {
      navigateTo(paths.newChat.getHref());
    } else if (nextTab.kind === 'bot' && nextTab.botId) {
      navigateBot(nextTab.botId);
    } else if (nextTab.kind === 'group' && nextTab.groupId) {
      navigateGroup(nextTab.groupId);
    } else if (nextTab.kind === 'session' && nextTab.sessionId) {
      navigate(nextTab.sessionId);
    } else {
      navigateTo(paths.newChat.getHref());
    }
  }, []);

  const handleNewMainTab = useCallback(() => {
    getWorkbenchActions().openMainTab({
      id: 'new',
      kind: 'new',
      title: pick({ zh: '新对话', en: 'New chat' }),
    });
    navigateTo(paths.newChat.getHref(), false, { explicitNew: true });
  }, [pick]);

  return (
    <>
      <AppShell
        isBotsRoute={isBotsRoute}
        appRail={
          <AppRail route={route} pendingNeedsYouCount={pendingNeedsYouCount} />
        }
        tabBar={
          <TabBar
            tabs={mainTabs}
            activeTabId={activeMainTabId}
            onSelectTab={handleSelectMainTab}
            onCloseTab={handleCloseMainTab}
            onNewTab={handleNewMainTab}
          />
        }
        sidebar={(props) => <Sidebar {...props} />}
        rightPanel={
          hasRightPanel ? (
            <WorkspacePanel
              botId={activeBotId}
              sessionId={activeSessionId}
              renderCodeTab={(file) => (
                <CodeBrowserPanel file={file} sessionId={activeSessionId} />
              )}
            />
          ) : undefined
        }
        statusBar={<ShellStatus />}
        nonBotsContent={isBotsRoute ? null : outlet}
      >
        {isBotsRoute ? outlet : lastBotsOutletRef.current}
      </AppShell>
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
