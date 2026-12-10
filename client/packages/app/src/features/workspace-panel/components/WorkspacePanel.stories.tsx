import type { Meta, StoryObj } from '@storybook/react-vite';
import { useLayoutEffect } from 'react';

import { WorkspacePanel, type WorkspacePanelProps } from './WorkspacePanel';

import {
  type BotDrillSection,
  DEFAULT_RP_TABS,
  type PanelTab,
  patchWorkbenchState,
} from '@/store/workbench';

interface StoryWrapperProps extends WorkspacePanelProps {
  tabs?: PanelTab[];
  activeTab?: string;
  botDrill?: BotDrillSection;
  widthClass?: string;
}

function WorkspacePanelStoryHost({
  tabs = DEFAULT_RP_TABS,
  activeTab = 'info',
  botDrill = null,
  widthClass = 'w-[440px]',
  ...panelProps
}: StoryWrapperProps) {
  useLayoutEffect(() => {
    patchWorkbenchState({
      rpTabs: tabs,
      activeTab,
      botDrill,
      soulMode: 'read',
      launcherQuery: '',
    });
  }, [tabs, activeTab, botDrill]);

  return (
    <div
      className={`h-[680px] max-w-full overflow-hidden rounded-lg border border-border ${widthClass}`}
    >
      <WorkspacePanel {...panelProps} />
    </div>
  );
}

const meta: Meta<typeof WorkspacePanelStoryHost> = {
  title: 'Features/WorkspacePanel/WorkspacePanel',
  component: WorkspacePanelStoryHost,
  parameters: { layout: 'centered' },
};

export default meta;
type Story = StoryObj<typeof WorkspacePanelStoryHost>;

export const BotInfoDefault: Story = {
  args: {
    botId: 'dev-lead',
    sessionId: 'home-dev-lead',
    activeTab: 'info',
  },
};

export const BotAgentPickerDrill: Story = {
  args: {
    botId: 'dev-lead',
    sessionId: 'home-dev-lead',
    activeTab: 'info',
    botDrill: 'agent',
  },
};

export const LauncherView: Story = {
  args: {
    botId: 'dev-lead',
    sessionId: 'home-dev-lead',
    activeTab: 'launcher',
  },
};

export const TerminalView: Story = {
  args: {
    botId: 'dev-lead',
    sessionId: 'home-dev-lead',
    tabs: [...DEFAULT_RP_TABS, { id: 'terminal', kind: 'terminal' }],
    activeTab: 'terminal',
  },
};

export const PullRequestView: Story = {
  args: {
    botId: 'dev-lead',
    sessionId: 'home-dev-lead',
    tabs: [...DEFAULT_RP_TABS, { id: 'pr:128', kind: 'pr', pr: '128' }],
    activeTab: 'pr:128',
  },
};

export const BrowserView: Story = {
  args: {
    botId: 'dev-lead',
    sessionId: 'home-dev-lead',
    activeTab: 'browser',
  },
};

export const OverflowManyTabs: Story = {
  args: {
    botId: 'dev-lead',
    sessionId: 'home-dev-lead',
    widthClass: 'w-[380px]',
    tabs: [
      {
        id: 'file:python/ello/agents/__init__.py',
        kind: 'code',
        file: 'python/ello/agents/__init__.py',
      },
      {
        id: 'file:python/ello/agents/permissions.py',
        kind: 'code',
        file: 'python/ello/agents/permissions.py',
      },
      {
        id: 'file:python/ello/connectors/onebot.py',
        kind: 'code',
        file: 'python/ello/connectors/onebot.py',
      },
      { id: 'terminal', kind: 'terminal' },
      { id: 'pr:128', kind: 'pr', pr: '128' },
      { id: 'soul:dev-lead', kind: 'soul', botId: 'dev-lead' },
      { id: 'browser', kind: 'browser' },
    ],
    activeTab: 'soul:dev-lead',
  },
};

export const WithoutPinnedBot: Story = {
  args: {
    botId: null,
    sessionId: null,
    tabs: [],
    activeTab: 'launcher',
  },
};

export const DarkMode: Story = {
  globals: { theme: 'dark' },
  args: {
    botId: 'dev-lead',
    sessionId: 'home-dev-lead',
    activeTab: 'info',
  },
};

const TWELVE_OVERFLOW_TABS: PanelTab[] = [
  {
    id: 'file:python/ello/agents/__init__.py',
    kind: 'code',
    file: 'python/ello/agents/__init__.py',
  },
  {
    id: 'file:python/ello/agents/permissions.py',
    kind: 'code',
    file: 'python/ello/agents/permissions.py',
  },
  {
    id: 'file:python/ello/connectors/onebot.py',
    kind: 'code',
    file: 'python/ello/connectors/onebot.py',
  },
  { id: 'terminal:1', kind: 'terminal', title: 'Terminal 1' },
  { id: 'terminal:2', kind: 'terminal', title: 'Terminal 2' },
  { id: 'pr:128', kind: 'pr', pr: '128' },
  { id: 'soul:dev-lead', kind: 'soul', botId: 'dev-lead' },
  { id: 'browser', kind: 'browser' },
  { id: 'fork:audit', kind: 'fork', title: 'Security Audit Fork' },
  { id: 'artifacts:deck', kind: 'artifacts', title: 'Design Deck' },
  { id: 'artifacts:spec', kind: 'artifacts', title: 'Batch 7B Spec' },
  {
    id: 'file:client/packages/app/src/features/workspace-panel/components/WorkspaceTabBar.tsx',
    kind: 'code',
    file: 'client/packages/app/src/features/workspace-panel/components/WorkspaceTabBar.tsx',
  },
];

export const WorstCase12TabsNarrow320px: Story = {
  args: {
    botId: 'dev-lead',
    sessionId: 'home-dev-lead',
    widthClass: 'w-[320px]',
    tabs: TWELVE_OVERFLOW_TABS,
    activeTab:
      'file:client/packages/app/src/features/workspace-panel/components/WorkspaceTabBar.tsx',
  },
};

export const WorstCase12TabsNarrow320pxDark: Story = {
  globals: { theme: 'dark' },
  args: {
    botId: 'dev-lead',
    sessionId: 'home-dev-lead',
    widthClass: 'w-[320px]',
    tabs: TWELVE_OVERFLOW_TABS,
    activeTab:
      'file:client/packages/app/src/features/workspace-panel/components/WorkspaceTabBar.tsx',
  },
};
