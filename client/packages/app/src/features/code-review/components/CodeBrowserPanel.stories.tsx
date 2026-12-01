import type { Meta, StoryObj } from '@storybook/react-vite';
import { useLayoutEffect } from 'react';

import { CodeBrowserPanel } from './CodeBrowserPanel';

import { getUiState } from '@/store/ui';

function WithTreeState({
  open,
  children,
}: {
  open: boolean;
  children: React.ReactNode;
}) {
  useLayoutEffect(() => {
    getUiState().setCodeTreeOpen(open);
    return () => {
      getUiState().setCodeTreeOpen(false);
    };
  }, [open]);
  return children;
}

const meta = {
  title: 'CodeReview/CodeBrowserPanel',
  component: CodeBrowserPanel,
  parameters: { layout: 'fullscreen' },
  args: {
    file: 'python/ello/agents/__init__.py',
    sessionId: 's-acl',
  },
  decorators: [
    (Story) => (
      <div className="h-[560px] w-full border border-border bg-background">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof CodeBrowserPanel>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {
  decorators: [
    (Story) => (
      <WithTreeState open={false}>
        <Story />
      </WithTreeState>
    ),
  ],
};

export const TreeOpen: Story = {
  decorators: [
    (Story) => (
      <WithTreeState open>
        <Story />
      </WithTreeState>
    ),
  ],
};

export const EmptyFile: Story = {
  args: {
    file: 'python/ello/missing.py',
    sessionId: 's-acl',
  },
};

export const NarrowOverflow: Story = {
  decorators: [
    (Story) => (
      <WithTreeState open>
        <div className="h-[520px] w-[420px] border border-border">
          <Story />
        </div>
      </WithTreeState>
    ),
  ],
};
