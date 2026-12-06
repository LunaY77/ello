import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { TeamFolderRow } from './TeamFolderRow';

import { createDefaultBots } from '@/testing/fake-seed';

const bots = createDefaultBots('2026-11-23T08:00:00.000Z');

const meta = {
  title: 'Sessions/TeamFolderRow',
  component: TeamFolderRow,
  args: {
    folder: {
      id: 'folder-eng',
      name: 'Engineering Core',
      botIds: bots.map((b) => b.id),
      collapsed: true,
    },
    expanded: false,
    muted: false,
    rollup: { kind: 'needs_you', count: 3 },
    allBots: bots,
    onToggleExpand: fn(),
    onRename: fn(),
    onToggleMember: fn(),
    onToggleMuteFolder: fn(),
    onDissolve: fn(),
  },
  decorators: [
    (Story, context) => (
      <div
        className={
          context.parameters.narrow === true
            ? 'w-[200px] bg-sidebar py-2'
            : 'w-[252px] bg-sidebar py-2'
        }
      >
        {Story()}
      </div>
    ),
  ],
} satisfies Meta<typeof TeamFolderRow>;

export default meta;
type Story = StoryObj<typeof meta>;

export const CollapsedNeedsYou: Story = {};

export const CollapsedUnread: Story = {
  args: {
    rollup: { kind: 'unread', count: 14, quiet: false },
  },
};

export const CollapsedMuted: Story = {
  args: {
    muted: true,
    rollup: { kind: 'muted', count: 7 },
  },
};

export const Expanded: Story = {
  args: {
    expanded: true,
    rollup: { kind: 'idle', count: bots.length },
  },
};

export const WorstCaseOverflow: Story = {
  args: {
    folder: {
      id: 'folder-overflow',
      name: 'Enterprise-Cross-Region-Platform-Reliability-Engineering-Squad-2026',
      botIds: bots.map((b) => b.id),
      collapsed: true,
    },
    rollup: { kind: 'needs_you', count: 128 },
  },
  parameters: { narrow: true },
};
