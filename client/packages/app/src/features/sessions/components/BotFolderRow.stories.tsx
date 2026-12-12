import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { BotFolderRow, InlineFolderCreateRow } from './BotFolderRow';

import { TooltipProvider } from '@/components/ui/tooltip';

const baseFolder = {
  id: 'bfld_core',
  name: '研发主力',
  position: 0,
  revision: 1,
  created_at: '2026-12-12T08:00:00.000Z',
  updated_at: '2026-12-12T08:00:00.000Z',
};

const meta = {
  title: 'Sessions/BotFolderRow',
  component: BotFolderRow,
  args: {
    folder: baseFolder,
    expanded: true,
    rollup: {
      memberCount: 2,
      runningCount: 0,
      needsYouTotal: 0,
      unmutedUnreadTotal: 0,
      mutedUnreadTotal: 0,
      hasActive: false,
    },
    totalMemberCount: 2,
    visibleMemberCount: 2,
    editing: false,
    isDropTarget: false,
    isDragging: false,
    dropIndicator: null,
    onToggleExpand: fn(),
    onStartRename: fn(),
    onCommitRename: fn(),
    onCancelRename: fn(),
    onNewBotHere: fn(),
    onMarkAllRead: fn(),
    onUngroup: fn(),
    children: (
      <div className="flex h-[38px] items-center rounded-[6px] px-2 text-[12.5px] font-medium text-foreground">
        lead
      </div>
    ),
  },
  decorators: [
    (Story, context) => (
      <TooltipProvider>
        <div
          className={
            context.parameters.narrow === true
              ? 'w-[216px] bg-sidebar px-1.5 py-2'
              : 'w-[252px] bg-sidebar px-1.5 py-2'
          }
        >
          {Story()}
        </div>
      </TooltipProvider>
    ),
  ],
} satisfies Meta<typeof BotFolderRow>;

export default meta;
type Story = StoryObj<typeof meta>;

export const DefaultExpanded: Story = {};

export const CollapsedRunningNeedsYou: Story = {
  args: {
    folder: { ...baseFolder, id: 'bfld_course', name: '课程助教与学术评审组' },
    expanded: false,
    rollup: {
      memberCount: 3,
      runningCount: 1,
      needsYouTotal: 2,
      unmutedUnreadTotal: 4,
      mutedUnreadTotal: 0,
      hasActive: false,
    },
  },
};

export const CollapsedUnread: Story = {
  args: {
    folder: { ...baseFolder, id: 'bfld_ops', name: '运维巡检' },
    expanded: false,
    rollup: {
      memberCount: 2,
      runningCount: 0,
      needsYouTotal: 0,
      unmutedUnreadTotal: 7,
      mutedUnreadTotal: 0,
      hasActive: false,
    },
  },
};

export const CollapsedMuted: Story = {
  args: {
    folder: { ...baseFolder, id: 'bfld_muted', name: '静默日报组' },
    expanded: false,
    rollup: {
      memberCount: 2,
      runningCount: 0,
      needsYouTotal: 0,
      unmutedUnreadTotal: 0,
      mutedUnreadTotal: 5,
      hasActive: false,
    },
  },
};

export const EmptyExpanded: Story = {
  args: {
    expanded: true,
    totalMemberCount: 0,
    visibleMemberCount: 0,
    rollup: {
      memberCount: 0,
      runningCount: 0,
      needsYouTotal: 0,
      unmutedUnreadTotal: 0,
      mutedUnreadTotal: 0,
      hasActive: false,
    },
    children: null,
  },
};

export const AllMembersPinnedHint: Story = {
  args: {
    expanded: true,
    totalMemberCount: 2,
    visibleMemberCount: 0,
    rollup: {
      memberCount: 0,
      runningCount: 0,
      needsYouTotal: 0,
      unmutedUnreadTotal: 0,
      mutedUnreadTotal: 0,
      hasActive: false,
    },
    children: null,
  },
};

export const InlineRename: Story = {
  args: {
    editing: true,
    expanded: false,
  },
};

export const DropTargetHighlight: Story = {
  args: {
    expanded: false,
    isDropTarget: true,
    rollup: {
      memberCount: 2,
      runningCount: 0,
      needsYouTotal: 0,
      unmutedUnreadTotal: 0,
      mutedUnreadTotal: 0,
      hasActive: false,
    },
  },
};

export const Narrow216pxOverflow: Story = {
  parameters: { narrow: true },
  args: {
    folder: {
      ...baseFolder,
      name: '跨区域多仓库自动化审查与生产发布值守协作组',
    },
    expanded: false,
    rollup: {
      memberCount: 4,
      runningCount: 1,
      needsYouTotal: 3,
      unmutedUnreadTotal: 12,
      mutedUnreadTotal: 0,
      hasActive: true,
    },
  },
};

export const InlineCreateNarrow216px: Story = {
  parameters: { narrow: true },
  render: () => (
    <InlineFolderCreateRow
      defaultName="未命名文件夹"
      onCommit={fn()}
      onCancel={fn()}
    />
  ),
};
