import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { BotRow } from './BotRow';
import { ResetHomeChatDialog } from './ResetHomeChatDialog';

import { TooltipProvider } from '@/components/ui/tooltip';
import { createDefaultBots } from '@/testing/fake-seed';

const now = Date.parse('2026-11-23T08:00:00.000Z');
const minutesAgo = (minutes: number) =>
  new Date(now - minutes * 60_000).toISOString();

const [devLeadBot] = createDefaultBots('2026-11-23T08:00:00.000Z');
if (!devLeadBot) {
  throw new Error('Missing seed bot for BotRow stories');
}

const sampleFolders = [
  {
    id: 'bfld_core',
    name: '研发主力',
    position: 0,
    revision: 1,
    created_at: '2026-11-23T08:00:00.000Z',
    updated_at: '2026-11-23T08:00:00.000Z',
  },
  {
    id: 'bfld_ops',
    name: '运维巡检',
    position: 1,
    revision: 1,
    created_at: '2026-11-23T08:00:00.000Z',
    updated_at: '2026-11-23T08:00:00.000Z',
  },
];

const meta = {
  title: 'Sessions/BotRow',
  component: BotRow,
  args: {
    bot: devLeadBot,
    current: false,
    childCount: 4,
    expanded: false,
    pinned: false,
    dndEnabled: false,
    attention: {
      needsYouCount: 0,
      isRunning: true,
      unreadCount: 3,
      lastActiveAt: minutesAgo(2),
      latestPreview: 'Refactor Sidebar to pure Bot-First layout',
      avatarStatus: 'running',
    },
    folders: sampleFolders,
    currentFolderId: 'f2',
    now,
    onToggle: fn(),
    onOpenHome: fn(),
    onNewChat: fn(),
    onStartFreshHomeChat: fn(),
    onTogglePin: fn(),
    onMoveToFolder: fn(),
    onOpenSettings: fn(),
    onMarkAllRead: fn(),
    onTogglePause: fn(),
    onToggleMute: fn(),
    onDeleteBot: fn(),
  },
  decorators: [
    (Story, context) => (
      <TooltipProvider>
        <div
          className={
            context.parameters.narrow === true
              ? 'w-[200px] bg-sidebar py-2'
              : 'w-[252px] bg-sidebar py-2'
          }
        >
          {Story()}
        </div>
      </TooltipProvider>
    ),
  ],
} satisfies Meta<typeof BotRow>;

export default meta;
type Story = StoryObj<typeof meta>;

export const RunningWithUnread: Story = {};

export const NeedsYouSelected: Story = {
  args: {
    current: true,
    attention: {
      needsYouCount: 2,
      isRunning: true,
      unreadCount: 5,
      lastActiveAt: minutesAgo(1),
      latestPreview: 'Waiting for approval',
      avatarStatus: 'needs_you',
    },
  },
};

export const WorstCaseNarrowOverflow: Story = {
  args: {
    bot: {
      ...devLeadBot,
      name: 'enterprise-principal-distributed-systems-architect-bot',
      role: '负责跨区域多仓架构演进、自动化代码审查与生产事故应急响应的常驻专家 Bot',
    },
    attention: {
      needsYouCount: 0,
      isRunning: false,
      unreadCount: 150,
      lastActiveAt: minutesAgo(12),
      latestPreview:
        '超长会话摘要测试：当侧栏缩窄到 200px 且未读超过 99+ 时必须优雅截断不撑破布局',
      avatarStatus: 'none',
    },
  },
  parameters: { narrow: true },
};

export const ResetHomeBusy409Dialog: Story = {
  render: (args) => (
    <div className="min-h-[320px]">
      <BotRow {...args} />
      <ResetHomeChatDialog
        open
        botName={args.bot.name}
        activeRunCount={1}
        pendingInboxCount={2}
        submitting={false}
        onCancel={fn()}
        onForceReset={fn()}
      />
    </div>
  ),
};
