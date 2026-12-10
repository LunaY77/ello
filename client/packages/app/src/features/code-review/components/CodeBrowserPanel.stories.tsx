import type { Meta, StoryObj } from '@storybook/react-vite';
import { useLayoutEffect, useMemo } from 'react';

import { CodeBrowserPanel } from './CodeBrowserPanel';

import { ConnectionProvider } from '@/features/connection';
import { getWorkbenchActions } from '@/store/workbench';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_WORKTREE_IDS } from '@/testing/fake-seed';
import { createTestShell } from '@/testing/RenderWithProviders';

function WithTreeState({
  open,
  children,
}: {
  open: boolean;
  children: React.ReactNode;
}) {
  useLayoutEffect(() => {
    getWorkbenchActions().setCodeTreeOpen(open);
    return () => {
      getWorkbenchActions().setCodeTreeOpen(false);
    };
  }, [open]);
  return children;
}

const LONG_FILE_PATH = 'python/ello/runtime/generated/large_dispatch_table.py';

function TenThousandLinesHost() {
  const customShell = useMemo(() => {
    const backend = new FakeBackend();
    const content = Array.from(
      { length: 10000 },
      (_, idx) =>
        `def handler_${String(idx + 1).padStart(5, '0')}(ctx): return ctx.dispatch(${idx + 1})  # very_long_unwrapped_segment_for_horizontal_scroll_check`,
    ).join('\n');
    backend.files[LONG_FILE_PATH] = {
      path: LONG_FILE_PATH,
      content,
      language: 'python',
      etag: 'etag-10000-lines',
    };
    return createTestShell(backend);
  }, []);

  return (
    <ConnectionProvider
      credentials={customShell.credentials}
      shellOptions={customShell.shellOptions}
    >
      <div className="h-[560px] w-full border border-border bg-card">
        <CodeBrowserPanel
          file={LONG_FILE_PATH}
          sessionId="s-acl"
          worktreeId={SEED_WORKTREE_IDS.elloMain}
        />
      </div>
    </ConnectionProvider>
  );
}

const meta = {
  title: 'CodeReview/CodeBrowserPanel',
  component: CodeBrowserPanel,
  parameters: { layout: 'fullscreen' },
  args: {
    file: 'python/ello/agents/__init__.py',
    sessionId: 's-acl',
    worktreeId: SEED_WORKTREE_IDS.elloMain,
  },
  decorators: [
    (Story) => (
      <div className="h-[560px] w-full border border-border bg-card">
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

export const DarkMode: Story = {
  globals: { theme: 'dark' },
  decorators: [
    (Story) => (
      <WithTreeState open>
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
    worktreeId: SEED_WORKTREE_IDS.elloMain,
  },
};

export const UnboundWorktreeEmpty: Story = {
  args: {
    file: 'python/ello/agents/__init__.py',
    sessionId: null,
    worktreeId: null,
  },
};

export const UnboundWorktreeEmptyDark: Story = {
  globals: { theme: 'dark' },
  args: {
    file: 'python/ello/agents/__init__.py',
    sessionId: null,
    worktreeId: null,
  },
};

export const Narrow320pxOverlayDrawer: Story = {
  decorators: [
    (Story) => (
      <WithTreeState open>
        <div className="h-[520px] w-[320px] border border-border">
          <Story />
        </div>
      </WithTreeState>
    ),
  ],
};

export const WorstCaseTenThousandLines: Story = {
  render: () => <TenThousandLinesHost />,
};
