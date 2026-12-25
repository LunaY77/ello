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

function LargeFileLinesHost() {
  const customShell = useMemo(() => {
    const backend = new FakeBackend();
    const content = Array.from(
      { length: 650 },
      (_, idx) =>
        `def handler_${String(idx + 1).padStart(5, '0')}(ctx): return ctx.dispatch(${idx + 1})  # very_long_unwrapped_segment_for_horizontal_scroll_check`,
    ).join('\n');
    backend.files[LONG_FILE_PATH] = {
      path: LONG_FILE_PATH,
      content,
      language: 'python',
      etag: 'etag-650-lines',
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
  render: () => <LargeFileLinesHost />,
};

const MULTI_HUNK_FILE_PATH = 'python/ello/runtime/multi_hunk_sample.py';

function MultiHunkDiffHost() {
  const customShell = useMemo(() => {
    const backend = new FakeBackend();
    const lines = Array.from(
      { length: 120 },
      (_, idx) =>
        `def step_${idx + 1}(value: int) -> int: return value + ${idx + 1}`,
    );
    backend.files[MULTI_HUNK_FILE_PATH] = {
      path: MULTI_HUNK_FILE_PATH,
      content: lines.join('\n'),
      language: 'python',
      etag: 'etag-multi-hunk',
    };
    backend.diffs.push({
      path: MULTI_HUNK_FILE_PATH,
      old_path: null,
      status: 'modified',
      is_binary: false,
      truncated: false,
      added: 4,
      deleted: 3,
      hunks: [
        {
          header: '@@ -1,3 +1,3 @@ def step_1(value: int) -> int:',
          old_start: 1,
          old_count: 3,
          new_start: 1,
          new_count: 3,
          lines: [
            {
              kind: 'del',
              old_line: 1,
              new_line: null,
              text: 'def step_1(value: int) -> int: return value + 1',
            },
            {
              kind: 'add',
              old_line: null,
              new_line: 1,
              text: 'def step_1(value: int) -> int: return value + 10',
            },
            {
              kind: 'context',
              old_line: 2,
              new_line: 2,
              text: 'def step_2(value: int) -> int: return value + 2',
            },
            {
              kind: 'context',
              old_line: 3,
              new_line: 3,
              text: 'def step_3(value: int) -> int: return value + 3',
            },
          ],
        },
        {
          header: '@@ -42,3 +42,4 @@ def step_42(value: int) -> int:',
          old_start: 42,
          old_count: 3,
          new_start: 42,
          new_count: 4,
          lines: [
            {
              kind: 'context',
              old_line: 42,
              new_line: 42,
              text: 'def step_42(value: int) -> int: return value + 42',
            },
            {
              kind: 'del',
              old_line: 43,
              new_line: null,
              text: 'def step_43(value: int) -> int: return value + 43',
            },
            {
              kind: 'add',
              old_line: null,
              new_line: 43,
              text: 'def step_43(value: int) -> int: return value + 430',
            },
            {
              kind: 'add',
              old_line: null,
              new_line: 44,
              text: 'def step_43_extra(value: int) -> int: return value * 2',
            },
            {
              kind: 'context',
              old_line: 44,
              new_line: 45,
              text: 'def step_44(value: int) -> int: return value + 44',
            },
          ],
        },
        {
          header: '@@ -95,3 +96,3 @@ def step_95(value: int) -> int:',
          old_start: 95,
          old_count: 3,
          new_start: 96,
          new_count: 3,
          lines: [
            {
              kind: 'context',
              old_line: 95,
              new_line: 96,
              text: 'def step_95(value: int) -> int: return value + 95',
            },
            {
              kind: 'del',
              old_line: 96,
              new_line: null,
              text: 'def step_96(value: int) -> int: return value + 96',
            },
            {
              kind: 'add',
              old_line: null,
              new_line: 97,
              text: 'def step_96(value: int) -> int: return value + 960',
            },
            {
              kind: 'context',
              old_line: 97,
              new_line: 98,
              text: 'def step_97(value: int) -> int: return value + 97',
            },
          ],
        },
      ],
    });
    return createTestShell(backend);
  }, []);

  return (
    <ConnectionProvider
      credentials={customShell.credentials}
      shellOptions={customShell.shellOptions}
    >
      <WithTreeState open={false}>
        <div className="h-[560px] w-[1040px] border border-border bg-card">
          <CodeBrowserPanel
            file={MULTI_HUNK_FILE_PATH}
            sessionId="s-acl"
            worktreeId={SEED_WORKTREE_IDS.elloMain}
            defaultViewMode="diff"
          />
        </div>
      </WithTreeState>
    </ConnectionProvider>
  );
}

export const DiffReviewMode: Story = {
  args: {
    defaultViewMode: 'diff',
  },
  decorators: [
    (Story) => (
      <WithTreeState open={false}>
        <Story />
      </WithTreeState>
    ),
  ],
};

export const MultiHunkDiffReview: Story = {
  render: () => <MultiHunkDiffHost />,
};
