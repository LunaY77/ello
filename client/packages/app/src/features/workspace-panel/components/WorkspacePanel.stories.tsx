import type { Meta, StoryObj } from '@storybook/react-vite';
import { useLayoutEffect } from 'react';

import { WorkspacePanel, type WorkspacePanelProps } from './WorkspacePanel';

import {
  type BotDrillSection,
  type InspectorTab,
  patchWorkbenchState,
} from '@/store/workbench';

interface StoryWrapperProps extends WorkspacePanelProps {
  inspectorTab?: InspectorTab;
  botDrill?: BotDrillSection;
  widthClass?: string;
}

function WorkspacePanelStoryHost({
  inspectorTab = 'home',
  botDrill = null,
  widthClass = 'w-[380px]',
  ...panelProps
}: StoryWrapperProps) {
  useLayoutEffect(() => {
    patchWorkbenchState({
      inspectorTab,
      botDrill,
      soulMode: 'read',
    });
  }, [inspectorTab, botDrill]);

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

export const BotHomeDefault: Story = {
  args: {
    botId: 'dev-lead',
    inspectorTab: 'home',
  },
};

export const BotMemoryView: Story = {
  args: {
    botId: 'dev-lead',
    inspectorTab: 'memory',
  },
};

export const BotSettingsView: Story = {
  args: {
    botId: 'dev-lead',
    inspectorTab: 'settings',
  },
};

export const BotAgentPickerDrill: Story = {
  args: {
    botId: 'dev-lead',
    inspectorTab: 'settings',
    botDrill: 'agent',
  },
};

export const EmptyNoBotSelected: Story = {
  args: {
    botId: null,
    inspectorTab: 'home',
  },
};
