import type { Meta, StoryObj } from '@storybook/react-vite';

import { CodeTreeDrawer, type FileGitBadge } from './CodeTreeDrawer';

import type { TreeNode } from '@/lib/api';
import { SEED_WORKTREE_IDS } from '@/testing/fake-seed';

const SAMPLE_TREE: TreeNode[] = [
  {
    name: 'python',
    path: 'python',
    kind: 'dir',
    has_children: true,
    ignored: false,
    children: [
      {
        name: 'ello',
        path: 'python/ello',
        kind: 'dir',
        has_children: true,
        ignored: false,
        children: [
          {
            name: 'agents',
            path: 'python/ello/agents',
            kind: 'dir',
            has_children: true,
            ignored: false,
            children: [
              {
                name: '__init__.py',
                path: 'python/ello/agents/__init__.py',
                kind: 'file',
                has_children: false,
                ignored: false,
              },
              {
                name: 'permissions.py',
                path: 'python/ello/agents/permissions.py',
                kind: 'file',
                has_children: false,
                ignored: false,
              },
              {
                name: 'legacy_guard.py',
                path: 'python/ello/agents/legacy_guard.py',
                kind: 'file',
                has_children: false,
                ignored: false,
              },
            ],
          },
        ],
      },
    ],
  },
];

const DEEP_EIGHT_LEVEL_TREE: TreeNode[] = [
  {
    name: 'packages',
    path: 'packages',
    kind: 'dir',
    has_children: true,
    ignored: false,
    children: [
      {
        name: 'app',
        path: 'packages/app',
        kind: 'dir',
        has_children: true,
        ignored: false,
        children: [
          {
            name: 'src',
            path: 'packages/app/src',
            kind: 'dir',
            has_children: true,
            ignored: false,
            children: [
              {
                name: 'features',
                path: 'packages/app/src/features',
                kind: 'dir',
                has_children: true,
                ignored: false,
                children: [
                  {
                    name: 'workspace-panel',
                    path: 'packages/app/src/features/workspace-panel',
                    kind: 'dir',
                    has_children: true,
                    ignored: false,
                    children: [
                      {
                        name: 'components',
                        path: 'packages/app/src/features/workspace-panel/components',
                        kind: 'dir',
                        has_children: true,
                        ignored: false,
                        children: [
                          {
                            name: 'internal',
                            path: 'packages/app/src/features/workspace-panel/components/internal',
                            kind: 'dir',
                            has_children: true,
                            ignored: false,
                            children: [
                              {
                                name: 'deep-nested',
                                path: 'packages/app/src/features/workspace-panel/components/internal/deep-nested',
                                kind: 'dir',
                                has_children: true,
                                ignored: false,
                                children: [
                                  {
                                    name: 'WorkspaceTabBarOverflowMeasurement.tsx',
                                    path: 'packages/app/src/features/workspace-panel/components/internal/deep-nested/WorkspaceTabBarOverflowMeasurement.tsx',
                                    kind: 'file',
                                    has_children: false,
                                    ignored: false,
                                  },
                                  {
                                    name: 'deleted-legacy-tab.tsx',
                                    path: 'packages/app/src/features/workspace-panel/components/internal/deep-nested/deleted-legacy-tab.tsx',
                                    kind: 'file',
                                    has_children: false,
                                    ignored: false,
                                  },
                                ],
                              },
                            ],
                          },
                        ],
                      },
                    ],
                  },
                ],
              },
            ],
          },
        ],
      },
    ],
  },
];

const SAMPLE_STATUSES = new Map<string, FileGitBadge>([
  ['python/ello/agents/__init__.py', 'M'],
  ['python/ello/agents/permissions.py', 'A'],
  ['python/ello/agents/legacy_guard.py', 'D'],
]);

const DEEP_STATUSES = new Map<string, FileGitBadge>([
  [
    'packages/app/src/features/workspace-panel/components/internal/deep-nested/WorkspaceTabBarOverflowMeasurement.tsx',
    'A',
  ],
  [
    'packages/app/src/features/workspace-panel/components/internal/deep-nested/deleted-legacy-tab.tsx',
    'D',
  ],
]);

const meta = {
  title: 'CodeReview/CodeTreeDrawer',
  component: CodeTreeDrawer,
  parameters: { layout: 'centered' },
  args: {
    worktreeId: SEED_WORKTREE_IDS.elloMain,
    tree: SAMPLE_TREE,
    fileStatuses: SAMPLE_STATUSES,
    activeFile: 'python/ello/agents/__init__.py',
    onSelectFile: () => {},
  },
  decorators: [
    (Story) => (
      <div className="relative flex h-[480px] border border-border bg-card">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof CodeTreeDrawer>;

export default meta;
type Story = StoryObj<typeof meta>;

export const DefaultLight: Story = {};

export const DefaultDark: Story = {
  globals: { theme: 'dark' },
};

export const WorstCase8LevelDeepTree: Story = {
  args: {
    tree: DEEP_EIGHT_LEVEL_TREE,
    fileStatuses: DEEP_STATUSES,
    activeFile:
      'packages/app/src/features/workspace-panel/components/internal/deep-nested/WorkspaceTabBarOverflowMeasurement.tsx',
  },
};

export const WorstCase8LevelDeepTreeDark: Story = {
  globals: { theme: 'dark' },
  args: {
    tree: DEEP_EIGHT_LEVEL_TREE,
    fileStatuses: DEEP_STATUSES,
    activeFile:
      'packages/app/src/features/workspace-panel/components/internal/deep-nested/WorkspaceTabBarOverflowMeasurement.tsx',
  },
};

export const OverlayNarrow320px: Story = {
  args: {
    overlay: true,
  },
  decorators: [
    (Story) => (
      <div className="relative h-[420px] w-[320px] overflow-hidden border border-border bg-card">
        <Story />
      </div>
    ),
  ],
};
