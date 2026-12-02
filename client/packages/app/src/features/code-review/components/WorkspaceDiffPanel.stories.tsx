import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState, type ReactNode } from 'react';

import { WorkspaceDiffPanel } from './WorkspaceDiffPanel';

import { ConnectionProvider } from '@/features/connection';
import type { WorkspaceDiffFile } from '@/lib/api';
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

const OVERFLOW_DIFFS: WorkspaceDiffFile[] = Array.from(
  { length: 6 },
  (_, idx) => ({
    file: `python/packages/ello/src/ello/workspace/nested_multi_repo_diff_service_${idx + 1}.py`,
    added: 14 + idx * 3,
    deleted: 4 + idx,
    lines: [
      {
        kind: 'hunk',
        text: `@@ -10,6 +10,9 @@ def resolve_multi_repo_scope_${idx + 1}(worktree_id: str):`,
      },
      {
        kind: 'ctx',
        oldLine: 10,
        newLine: 10,
        text: '    entries = discover_nested_repositories(root_path, max_depth=3)',
      },
      {
        kind: 'del',
        oldLine: 11,
        text: '    return [entry for entry in entries if not entry.is_bare]',
      },
      {
        kind: 'add',
        newLine: 11,
        text: '    return [entry for entry in entries if not entry.is_bare and entry.branch != "HEAD"]',
      },
      {
        kind: 'add',
        newLine: 12,
        text: '    # Strip AI co-author trailers automatically when merging branch commits',
      },
    ],
  }),
);

const meta = {
  title: 'CodeReview/WorkspaceDiffPanel',
  component: WorkspaceDiffPanel,
  parameters: { layout: 'fullscreen' },
  args: {
    sessionId: 's-acl',
  },
  decorators: [
    (Story) => (
      <div className="h-[580px] w-full border border-border bg-background">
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

export const Loading: Story = {
  args: {
    loadingOverride: true,
  },
};

export const Error: Story = {
  args: {
    errorOverride: 'git diff exited with status 128: unable to read tree HEAD',
  },
};

export const Overflow: Story = {
  args: {
    initialViewMode: 'split',
    diffsOverride: OVERFLOW_DIFFS,
  },
  decorators: [
    (Story) => (
      <div className="h-[540px] w-[420px] border border-border">
        <Story />
      </div>
    ),
  ],
};
