import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState, type ReactNode } from 'react';

import { WorkspaceDiffPanel } from './WorkspaceDiffPanel';

import { ConnectionProvider } from '@/features/connection';
import { FakeBackend } from '@/testing/fake-backend';
import { createTestShell } from '@/testing/RenderWithProviders';

function EmptyDiffBoundary({ children }: { children: ReactNode }) {
  const [shell] = useState(() => {
    const backend = new FakeBackend();
    backend.workbench.diffs = [];
    return createTestShell(backend);
  });
  return (
    <ConnectionProvider
      credentials={shell.credentials}
      shellOptions={shell.shellOptions}
    >
      {children}
    </ConnectionProvider>
  );
}

const meta = {
  title: 'CodeReview/WorkspaceDiffPanel',
  component: WorkspaceDiffPanel,
  parameters: { layout: 'fullscreen' },
  args: {
    sessionId: 's-acl',
  },
  decorators: [
    (Story) => (
      <div className="h-[560px] w-full border border-border bg-background">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof WorkspaceDiffPanel>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {};

export const Empty: Story = {
  decorators: [
    (Story) => (
      <EmptyDiffBoundary>
        <Story />
      </EmptyDiffBoundary>
    ),
  ],
};

export const NarrowOverflow: Story = {
  decorators: [
    (Story) => (
      <div className="h-[520px] w-[380px] border border-border">
        <Story />
      </div>
    ),
  ],
};
