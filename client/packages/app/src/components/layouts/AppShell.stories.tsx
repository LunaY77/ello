import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect, type ReactNode } from 'react';

import { AppRail } from './AppRail';
import { AppShell } from './AppShell';
import { PageHeader } from './PageHeader';
import { WorkbenchTopBar as SpaceTabBar } from './WorkbenchTopBar';

import { getPrefsActions } from '@/store/prefs';
import type { BotSpaceLayout } from '@/store/workbench';

const DEMO_SPACE_LAYOUT: BotSpaceLayout = {
  splitRatio: 0.52,
  focusedPane: 'primary',
  primary: {
    tabs: [
      { id: 'session:1', kind: 'session', sessionId: '1', title: 'dev-lead' },
      {
        id: 'session:2',
        kind: 'session',
        sessionId: '2',
        title: 'Batch 2 壳层',
      },
    ],
    activeTabId: 'session:2',
  },
  secondary: null,
};

function ShellPrefsSeed({
  collapsed = false,
  rightOpen = true,
  children,
}: {
  collapsed?: boolean;
  rightOpen?: boolean;
  children: ReactNode;
}) {
  useEffect(() => {
    getPrefsActions().setSidebarCollapsed(collapsed);
    getPrefsActions().setRightPanelOpen(rightOpen);
    return () => {
      getPrefsActions().setSidebarCollapsed(false);
      getPrefsActions().setRightPanelOpen(true);
    };
  }, [collapsed, rightOpen]);
  return children;
}

const meta = {
  title: 'Layouts/AppShell',
  component: AppShell,
  parameters: { layout: 'fullscreen' },
} satisfies Meta<typeof AppShell>;

export default meta;
type Story = StoryObj<typeof meta>;

const baseShell = (width: number, macLights: boolean, isBots = true) => (
  <div
    style={{ width: `${width}px`, height: '640px' }}
    className="overflow-hidden border border-border"
  >
    <AppShell
      isBotsRoute={isBots}
      simulateMacTrafficLights={macLights}
      viewportWidthOverride={width}
      appRail={
        <AppRail
          route={{
            kind: isBots ? 'session' : 'mission-control',
            sessionId: isBots ? '2' : null,
            botId: null,
          }}
          pendingNeedsYouCount={3}
        />
      }
      tabBar={
        <SpaceTabBar
          spaceKind="bot"
          layout={DEMO_SPACE_LAYOUT}
          onSelectTab={() => {}}
          onCloseTab={() => {}}
          onCreateTab={() => {}}
          onReorderTab={() => {}}
          onMoveTabAcrossPanes={() => {}}
          onToggleSplit={() => {}}
          onFocusPane={() => {}}
        />
      }
      sidebar={() => (
        <div className="flex h-full flex-col gap-2 p-3 text-xs text-muted-foreground">
          <div className="font-medium text-foreground">Bots &amp; Projects</div>
          <div>dev-lead</div>
          <div>researcher</div>
        </div>
      )}
      rightPanel={
        <div className="flex h-full flex-col p-3 text-xs text-muted-foreground">
          Right Panel (bg-card)
        </div>
      }
      statusBar={
        <div className="flex h-6 shrink-0 items-center justify-between border-t border-border bg-sidebar px-2.5 text-[11px] text-muted-foreground">
          <span>Used 4%</span>
          <span>Online</span>
        </div>
      }
      nonBotsContent={
        <div className="flex h-full flex-col">
          <PageHeader>
            <h1 className="text-[13px] font-medium text-foreground">
              Tasks · Needs you
            </h1>
          </PageHeader>
          <div className="p-6 text-xs text-muted-foreground">
            Single 36px Top Chrome (zero 72px double header)
          </div>
        </div>
      }
    >
      <div className="flex h-full items-center justify-center text-xs text-muted-foreground">
        Main Canvas (Composer &gt;= 320px)
      </div>
    </AppShell>
  </div>
);

export const Wide1280MacExpanded: Story = {
  args: { sidebar: () => null, children: null },
  render: () => (
    <ShellPrefsSeed collapsed={false} rightOpen>
      {baseShell(1280, true)}
    </ShellPrefsSeed>
  ),
};

export const Wide1280MacCollapsed: Story = {
  args: { sidebar: () => null, children: null },
  render: () => (
    <ShellPrefsSeed collapsed rightOpen>
      {baseShell(1280, true)}
    </ShellPrefsSeed>
  ),
};

export const Medium1024Web: Story = {
  args: { sidebar: () => null, children: null },
  render: () => (
    <ShellPrefsSeed collapsed={false} rightOpen>
      {baseShell(1024, false)}
    </ShellPrefsSeed>
  ),
};

export const Compact768MutualExclusion: Story = {
  args: { sidebar: () => null, children: null },
  render: () => (
    <ShellPrefsSeed collapsed={false} rightOpen>
      {baseShell(768, false)}
    </ShellPrefsSeed>
  ),
};

export const Narrow720Sheets: Story = {
  args: { sidebar: () => null, children: null },
  render: () => (
    <ShellPrefsSeed collapsed={false} rightOpen>
      {baseShell(720, false)}
    </ShellPrefsSeed>
  ),
};

export const NonBotsSingleHeader: Story = {
  args: { sidebar: () => null, children: null },
  render: () => (
    <ShellPrefsSeed collapsed={false} rightOpen>
      {baseShell(1280, true, false)}
    </ShellPrefsSeed>
  ),
};
