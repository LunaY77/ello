import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState, type ReactNode } from 'react';

import { WorkspaceDiffPanel } from './WorkspaceDiffPanel';

import { ConnectionProvider } from '@/features/connection';
import type { DiffFileEntry } from '@/lib/api';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_WORKTREE_IDS } from '@/testing/fake-seed';
import { createTestShell } from '@/testing/RenderWithProviders';

function EmptyDiffBoundary({ children }: { children: ReactNode }) {
  const [shell] = useState(() => {
    const backend = new FakeBackend();
    backend.diffs = [];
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

const TEN_THOUSAND_LINE_DIFFS: DiffFileEntry[] = [
  {
    path: 'client/packages/app/src/features/code-review/components/WorkspaceDiffPanel.tsx',
    old_path: null,
    status: 'modified',
    is_binary: false,
    truncated: false,
    added: 42,
    deleted: 18,
    hunks: [
      {
        header:
          '@@ -10240,6 +10240,9 @@ export function renderLargeDiffMatrix(): void {',
        old_start: 10240,
        old_count: 6,
        new_start: 10240,
        new_count: 9,
        lines: [
          {
            kind: 'ctx',
            old_line: 10240,
            new_line: 10240,
            text: '  const gutterWidthCh = Math.max(3, String(maxLineNumber).length); // ensures 5-digit line numbers never wrap or collide',
          },
          {
            kind: 'del',
            old_line: 10241,
            new_line: null,
            text: '  const fallbackWorktree = session?.worktree_id ?? bootstrapWorktrees[0]?.id ?? null;',
          },
          {
            kind: 'add',
            old_line: null,
            new_line: 10241,
            text: '  const effectiveWorktreeId = worktreeIdProp ?? session?.worktree_id ?? null;',
          },
          {
            kind: 'add',
            old_line: null,
            new_line: 10242,
            text: '  // Long horizontal scrollable code line: verify whitespace-pre preserves indentation without clipping tokens across split panes',
          },
        ],
      },
      {
        header:
          '@@ -12890,4 +12893,5 @@ export function handleKeyboardHunkJump(): void {',
        old_start: 12890,
        old_count: 4,
        new_start: 12893,
        new_count: 5,
        lines: [
          {
            kind: 'ctx',
            old_line: 12890,
            new_line: 12893,
            text: '  if (isEditableElement(event.target)) return;',
          },
          {
            kind: 'add',
            old_line: null,
            new_line: 12894,
            text: '  if (event.key === "n") jumpHunk(1); else if (event.key === "p") jumpHunk(-1);',
          },
        ],
      },
    ],
  },
  {
    path: 'client/packages/app/src/features/code-review/components/untracked_notes.md',
    old_path: null,
    status: 'untracked',
    is_binary: false,
    truncated: false,
    added: 3,
    deleted: 0,
    hunks: [
      {
        header: '@@ -0,0 +1,3 @@',
        old_start: 0,
        old_count: 0,
        new_start: 1,
        new_count: 3,
        lines: [
          {
            kind: 'add',
            old_line: null,
            new_line: 1,
            text: '# Untracked checklist',
          },
        ],
      },
    ],
  },
];

const meta = {
  title: 'CodeReview/WorkspaceDiffPanel',
  component: WorkspaceDiffPanel,
  parameters: { layout: 'fullscreen' },
  args: {
    sessionId: 's-acl',
    worktreeId: SEED_WORKTREE_IDS.elloMain,
  },
  decorators: [
    (Story) => (
      <div className="h-[600px] w-full border border-border bg-background">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof WorkspaceDiffPanel>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {
  args: {
    initialTreeOpen: true,
    branchOverride: 'feat/89-ui-ux-batch7b-c25-c26',
  },
};

export const Dark: Story = {
  globals: { theme: 'dark' },
  args: {
    initialTreeOpen: true,
    diffsOverride: TEN_THOUSAND_LINE_DIFFS,
    stagedPathsOverride: [TEN_THOUSAND_LINE_DIFFS[0]?.path ?? ''],
    branchOverride: 'feat/89-ui-ux-batch7b-c25-c26',
  },
};

export const UnboundWorktree: Story = {
  args: {
    sessionId: null,
    worktreeId: null,
  },
};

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

export const WorstCaseTenThousandLinesSplit: Story = {
  args: {
    initialViewMode: 'split',
    initialTreeOpen: true,
    diffsOverride: TEN_THOUSAND_LINE_DIFFS,
    stagedPathsOverride: [TEN_THOUSAND_LINE_DIFFS[0]?.path ?? ''],
    branchOverride: 'feat/89-ui-ux-batch7b-c25-c26',
  },
};

export const WorstCaseMergeConflictDraftPreserved: Story = {
  args: {
    diffsOverride: TEN_THOUSAND_LINE_DIFFS,
    stagedPathsOverride: [TEN_THOUSAND_LINE_DIFFS[0]?.path ?? ''],
    branchOverride: 'feat/89-ui-ux-batch7b-c25-c26',
    initialCommitDraft:
      'feat(diff): preserve draft when merge conflict or 409 RUN_ACTIVE happens',
    commitErrorOverride:
      '409 RUN_ACTIVE: 检测到合并冲突且当前 Worktree 存在运行中的会话，已保留你的提交草稿。',
  },
};

export const WorstCaseNarrow320px: Story = {
  args: {
    initialViewMode: 'split',
    diffsOverride: TEN_THOUSAND_LINE_DIFFS,
    stagedPathsOverride: [TEN_THOUSAND_LINE_DIFFS[0]?.path ?? ''],
    branchOverride: 'feat/89-ui-ux-batch7b-c25-c26',
  },
  decorators: [
    (Story) => (
      <div className="h-[580px] w-[320px] border border-border bg-background">
        <Story />
      </div>
    ),
  ],
};
