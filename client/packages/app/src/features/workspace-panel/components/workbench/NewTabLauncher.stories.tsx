import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState, type CSSProperties } from 'react';

import type {
  LauncherRecentSession,
  LauncherWorkspaceFile,
} from './new-tab-launcher-helpers';
import { NewTabLauncher } from './NewTabLauncher';
import type { SplitWorkbenchTab } from './split-workbench-types';
import { SplitWorkbenchCanvas } from './SplitWorkbenchCanvas';

import { useI18n } from '@/hooks/use-i18n';
import type { LayoutNode } from '@/store/workbench-layout';

const STORY_FLOOR_STYLE = {
  '--bot-hue': '262',
  '--bot-chroma': '1',
} as CSSProperties;

const SAMPLE_RECENTS: readonly LauncherRecentSession[] = [
  {
    id: 'sess-1',
    title: 'OneBot Connector Split',
    status: 'needs_you',
    ageLabel: '2m',
  },
  {
    id: 'sess-2',
    title: 'Desktop Sidebar Alignment',
    status: 'running',
    ageLabel: '8m',
  },
  {
    id: 'sess-3',
    title: 'SQLite WAL Write Contention',
    status: 'idle',
    ageLabel: '1h',
  },
  {
    id: 'sess-4',
    title: 'Release Checklist Audit',
    status: 'idle',
    ageLabel: '3h',
  },
];

const SAMPLE_FILES: readonly LauncherWorkspaceFile[] = [
  {
    path: 'client/packages/app/src/components/layouts/chrome/AppSidebar.tsx',
    fileName: 'AppSidebar.tsx',
    dirTail: 'chrome',
    flag: 'M',
  },
  {
    path: 'client/packages/app/src/components/layouts/chrome/TopBar.tsx',
    fileName: 'TopBar.tsx',
    dirTail: 'chrome',
    flag: 'M',
  },
  {
    path: 'client/packages/app/src/features/workspace-panel/components/workbench/NewTabLauncher.tsx',
    fileName: 'NewTabLauncher.tsx',
    dirTail: 'workbench',
    flag: 'A',
  },
  {
    path: 'client/packages/app/src/store/workbench.ts',
    fileName: 'workbench.ts',
    dirTail: 'store',
    flag: 'M',
  },
];

function InteractiveLauncherFrame({
  width,
  compactOverride,
}: {
  width: number;
  compactOverride: boolean;
}) {
  const { pick } = useI18n();
  const [lastEvent, setLastEvent] = useState<string>('');

  return (
    <div
      data-bot-floor=""
      style={{ ...STORY_FLOOR_STYLE, width: `${width}px`, height: '660px' }}
      className="flex max-w-full flex-col overflow-hidden rounded-[var(--radius-paper)] border border-border bg-floor p-[10px] text-foreground shadow-lg"
    >
      <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-paper bg-paper shadow-paper-lift">
        <NewTabLauncher
          botName={pick({ zh: '后端', en: 'Backend' })}
          defaultModel="claude-opus-4-6"
          worktreePath="/Users/alice/Documents/Code/ello"
          branch="feat/sidebar-active-summary-and-launcher"
          detectedPortLabel="localhost:5173"
          recentSessions={SAMPLE_RECENTS}
          totalRecentCount={14}
          changedFiles={SAMPLE_FILES}
          totalChangedCount={4}
          isActive
          compactOverride={compactOverride}
          isMac
          onNewChat={({ openInRightSplit }) => {
            setLastEvent(
              openInRightSplit
                ? 'New Chat (Right Split)'
                : 'New Chat (In-Place)',
            );
          }}
          onOpenTerminal={({ openInRightSplit }) => {
            setLastEvent(
              openInRightSplit
                ? 'Terminal (Right Split)'
                : 'Terminal (In-Place)',
            );
          }}
          onOpenBrowser={({ url, openInRightSplit }) => {
            setLastEvent(
              `Browser ${url ?? 'home'} (${openInRightSplit ? 'Right Split' : 'In-Place'})`,
            );
          }}
          onOpenCode={({ filePath, openInRightSplit }) => {
            setLastEvent(
              `Code ${filePath ?? 'changes'} (${openInRightSplit ? 'Right Split' : 'In-Place'})`,
            );
          }}
          onOpenRecentSession={(session, { openInRightSplit }) => {
            setLastEvent(
              `Session ${session.title} (${openInRightSplit ? 'Right Split' : 'In-Place'})`,
            );
          }}
          onViewAllChats={() => {
            setLastEvent('Navigate to /b/bot-backend');
          }}
          onDismiss={() => {
            setLastEvent('Dismissed transient tab');
          }}
        />
        {lastEvent ? (
          <div className="shrink-0 border-t border-border-subtle px-4 py-2 font-mono text-2xs text-muted-foreground">
            {lastEvent}
          </div>
        ) : null}
      </div>
    </div>
  );
}

function SplitWithLauncherShowcase() {
  const { pick } = useI18n();
  const mainId = 'session:main';
  const launcherId = 'launcher:g-2';
  const termId = 'term:dev';
  const [layout, setLayout] = useState<LayoutNode>({
    type: 'split',
    id: 's-1',
    dir: 'row',
    ratio: 0.52,
    a: {
      type: 'group',
      id: 'g-1',
      tabs: [mainId],
      active: mainId,
    },
    b: {
      type: 'group',
      id: 'g-2',
      tabs: [termId, launcherId],
      active: launcherId,
    },
  });

  const tabs: Record<string, SplitWorkbenchTab> = {
    [mainId]: {
      id: mainId,
      kind: 'session',
      title: { zh: 'OneBot 连接器拆分', en: 'OneBot Connector Split' },
    },
    [termId]: {
      id: termId,
      kind: 'terminal',
      title: 'go test',
      running: true,
    },
    [launcherId]: {
      id: launcherId,
      kind: 'launcher',
      title: { zh: '新标签页', en: 'New Tab' },
    },
  };

  return (
    <div
      data-bot-floor=""
      style={{ ...STORY_FLOOR_STYLE, width: '1080px', height: '660px' }}
      className="flex max-w-full overflow-hidden rounded-[var(--radius-paper)] border border-border bg-floor p-[10px] text-foreground shadow-lg"
    >
      <SplitWorkbenchCanvas
        layout={layout}
        onLayoutChange={setLayout}
        tabs={tabs}
        protectedSessionTabId={mainId}
        viewportOverride={{ width: 1060, height: 640 }}
        onOpenNewTab={() => undefined}
        renderTabContent={(tab, ctx) => {
          if (tab.kind === 'launcher') {
            return (
              <NewTabLauncher
                botName={pick({ zh: '后端', en: 'Backend' })}
                defaultModel="claude-opus-4-6"
                worktreePath="/Users/alice/Documents/Code/ello"
                branch="feat/sidebar-active-summary-and-launcher"
                detectedPortLabel="localhost:5173"
                recentSessions={SAMPLE_RECENTS}
                totalRecentCount={14}
                changedFiles={SAMPLE_FILES}
                totalChangedCount={4}
                isActive={ctx.isActive}
                compactOverride
                isMac
                onNewChat={() => undefined}
                onOpenTerminal={() => undefined}
                onOpenBrowser={() => undefined}
                onOpenCode={() => undefined}
                onOpenRecentSession={() => undefined}
                onViewAllChats={() => undefined}
                onDismiss={ctx.closeSelf}
              />
            );
          }
          if (tab.kind === 'terminal') {
            return (
              <div className="flex h-full bg-term-bg p-4 font-mono text-xs text-term-fg">
                $ go test -race ./...
              </div>
            );
          }
          return (
            <div className="flex h-full flex-col gap-3 bg-paper p-6 text-sm text-foreground">
              <div className="font-semibold">
                {pick({
                  zh: 'OneBot 连接器拆分',
                  en: 'OneBot Connector Split',
                })}
              </div>
              <p className="text-muted-foreground">
                {pick({
                  zh: '左侧保留受保护主会话，右侧分屏内打开新标签页启动器。',
                  en: 'Protected main session stays on the left while the split pane hosts the New Tab launcher.',
                })}
              </p>
            </div>
          );
        }}
      />
    </div>
  );
}

const meta = {
  title: 'Workbench/NewTabLauncher',
  component: NewTabLauncher,
  parameters: {
    layout: 'padded',
  },
} satisfies Meta<typeof NewTabLauncher>;

export default meta;
type Story = StoryObj<typeof meta>;

export const SinglePaneFullWidth: Story = {
  args: {
    botName: 'Backend',
    onNewChat: () => undefined,
    onOpenTerminal: () => undefined,
    onOpenBrowser: () => undefined,
    onOpenCode: () => undefined,
    onOpenRecentSession: () => undefined,
    onDismiss: () => undefined,
  },
  render: () => (
    <InteractiveLauncherFrame width={920} compactOverride={false} />
  ),
};

export const SplitPaneCompact: Story = {
  args: {
    botName: 'Backend',
    onNewChat: () => undefined,
    onOpenTerminal: () => undefined,
    onOpenBrowser: () => undefined,
    onOpenCode: () => undefined,
    onOpenRecentSession: () => undefined,
    onDismiss: () => undefined,
  },
  render: () => <InteractiveLauncherFrame width={480} compactOverride />,
};

export const SplitWorkbenchWithLauncher: Story = {
  args: {
    botName: 'Backend',
    onNewChat: () => undefined,
    onOpenTerminal: () => undefined,
    onOpenBrowser: () => undefined,
    onOpenCode: () => undefined,
    onOpenRecentSession: () => undefined,
    onDismiss: () => undefined,
  },
  render: () => <SplitWithLauncherShowcase />,
};
