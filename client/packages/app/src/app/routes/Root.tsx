import { useEffect } from 'react';
import { Outlet } from 'react-router';

import { useGlobalShortcuts } from '../use-global-shortcuts';

import { AppShell } from '@/components/layouts';
import { CodeBrowserPanel, WorkspaceDiffPanel } from '@/features/code-review';
import { ShellStatus, useWorkbench } from '@/features/connection';
import {
  AddProjectDialog,
  CommandPaletteDialog,
  NewBotDialog,
} from '@/features/home';
import { NotificationHost } from '@/features/notifications';
import { Sidebar } from '@/features/sessions';
import { SettingsDialog, ShortcutsDialog } from '@/features/settings';
import { UsageDialog } from '@/features/usage';
import { NewWorkflowDialog } from '@/features/workflows';
import { WorkspacePanel } from '@/features/workspace-panel';
import { useRoute } from '@/lib/navigation';
import { getUiState, useUiStore } from '@/store/ui';

/** 主界面：三栏工作台壳、全局快捷键、右侧混合标签面板与全部全局弹窗。 */
export default function RootRoute() {
  useGlobalShortcuts();
  const route = useRoute();
  const { data: workbench } = useWorkbench();
  const activeTab = useUiStore((s) => s.activeTab);

  const hasRightPanel =
    route?.kind === 'bot' ||
    route?.kind === 'session' ||
    activeTab === 'terminal';
  const activeSessionId = route?.sessionId ?? null;
  const sessionMeta =
    activeSessionId && workbench
      ? workbench.sessionMeta[activeSessionId]
      : undefined;
  const activeBotId =
    route?.kind === 'bot'
      ? route.botId
      : (sessionMeta?.botId ?? workbench?.bots[0]?.id ?? null);

  useEffect(() => {
    const ui = getUiState();
    ui.setBotDrill(null);
    if (route?.kind === 'bot') {
      ui.setActiveTab('info');
    } else if (route?.kind === 'session') {
      const firstCode = ui.rpTabs.find((tab) => tab.kind === 'code');
      if (ui.activeTab === 'info' && firstCode) {
        ui.setActiveTab(firstCode.id);
      }
    }
  }, [route?.kind, route?.botId, route?.sessionId]);

  return (
    <>
      <AppShell
        sidebar={(props) => <Sidebar footer={<ShellStatus />} {...props} />}
        rightPanel={
          hasRightPanel ? (
            <WorkspacePanel
              botId={activeBotId}
              sessionId={activeSessionId}
              renderCodeTab={(file) => (
                <CodeBrowserPanel file={file} sessionId={activeSessionId} />
              )}
              renderDiffTab={() => (
                <WorkspaceDiffPanel sessionId={activeSessionId} />
              )}
            />
          ) : undefined
        }
      >
        <Outlet />
      </AppShell>
      <CommandPaletteDialog />
      <NewBotDialog />
      <AddProjectDialog />
      <NewWorkflowDialog />
      <SettingsDialog />
      <ShortcutsDialog />
      <UsageDialog />
      <NotificationHost />
    </>
  );
}
