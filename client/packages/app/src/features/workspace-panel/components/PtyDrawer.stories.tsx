import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect } from 'react';

import { usePtyStore } from '../model/pty-store';

import { PtyDrawer } from './PtyDrawer';

import { getUiState } from '@/store/ui';

function PtyDrawerHarness({
  empty = false,
  split = false,
  activeProcess = false,
  loadingOverride = false,
  errorOverride = null,
}: {
  empty?: boolean;
  split?: boolean;
  activeProcess?: boolean;
  loadingOverride?: boolean;
  errorOverride?: string | null;
}) {
  useEffect(() => {
    getUiState().setPtyDrawerOpen(true);
    getUiState().setPtyDrawerHeight(300);
    usePtyStore.getState().reset({ empty, activeProcess });
    if (split && !empty) {
      usePtyStore.getState().splitActiveSession('horizontal');
      usePtyStore.getState().addSession();
      usePtyStore.getState().selectSession('term-1');
    }
  }, [empty, split, activeProcess]);

  return (
    <div className="flex h-[360px] w-full flex-col justify-end border border-border bg-background">
      <PtyDrawer
        sessionId="s-acl"
        openOverride
        loadingOverride={loadingOverride}
        errorOverride={errorOverride}
      />
    </div>
  );
}

const meta = {
  title: 'WorkspacePanel/PtyDrawer',
  component: PtyDrawerHarness,
  parameters: { layout: 'fullscreen' },
} satisfies Meta<typeof PtyDrawerHarness>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {};

export const Empty: Story = {
  args: { empty: true },
};

export const Loading: Story = {
  args: { loadingOverride: true },
};

export const Error: Story = {
  args: {
    errorOverride:
      'WS /v1/terminals/term-1/ws connection refused (ECONNREFUSED)',
  },
};

export const Overflow: Story = {
  args: {
    split: true,
    activeProcess: true,
  },
  decorators: [
    (Story) => (
      <div className="w-[520px]">
        <Story />
      </div>
    ),
  ],
};
