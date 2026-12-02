import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect } from 'react';

import { usePtyStore } from '../model/pty-store';

import { TerminalTab } from './TerminalTab';

function SeedTerminalState({
  mode,
}: {
  mode: 'default' | 'empty' | 'overflow';
}) {
  useEffect(() => {
    const store = usePtyStore.getState();
    store.reset();
    if (mode === 'empty') {
      store.closeSession('term-1');
    } else if (mode === 'overflow') {
      store.addSession();
      store.addSession();
      store.addSession();
      store.addSession();
      store.splitActiveSession('horizontal');
    }
    return () => {
      usePtyStore.getState().reset();
    };
  }, [mode]);
  return null;
}

const meta: Meta<typeof TerminalTab> = {
  title: 'WorkspacePanel/TerminalTab',
  component: TerminalTab,
  decorators: [
    (Story) => (
      <div className="h-[460px] w-[560px] overflow-hidden rounded-lg border border-border bg-background">
        <Story />
      </div>
    ),
  ],
  args: {
    sessionId: 's-acl',
  },
};

export default meta;
type Story = StoryObj<typeof TerminalTab>;

export const Default: Story = {
  render: (args) => (
    <>
      <SeedTerminalState mode="default" />
      <TerminalTab {...args} />
    </>
  ),
};

export const Empty: Story = {
  render: (args) => (
    <>
      <SeedTerminalState mode="empty" />
      <TerminalTab {...args} />
    </>
  ),
};

export const Loading: Story = {
  args: {
    loadingOverride: true,
  },
};

export const Error: Story = {
  args: {
    errorOverride:
      'WebSocket PTY 通道已断开（1006），请确认后端 ello-pty 守护进程运行中。',
  },
};

export const Overflow: Story = {
  render: (args) => (
    <>
      <SeedTerminalState mode="overflow" />
      <TerminalTab {...args} />
    </>
  ),
};
