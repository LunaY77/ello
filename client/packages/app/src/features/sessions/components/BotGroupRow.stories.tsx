import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect, useState } from 'react';
import { fn } from 'storybook/test';

import { useBotGroupsStore } from '../model/bot-groups';

import { BotGroupMembersDialog } from './BotGroupMembersDialog';
import { BotGroupRoomView } from './BotGroupRoomView';
import { BotGroupRow } from './BotGroupRow';

import { TooltipProvider } from '@/components/ui/tooltip';
import { ConnectionProvider } from '@/features/connection';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import { createDefaultBots, SEED_BOT_IDS } from '@/testing/fake-seed';
import { createTestShell, TEST_BASE_URL } from '@/testing/RenderWithProviders';

const now = Date.parse('2026-11-23T10:00:00.000Z');
const allSeedBots = createDefaultBots('2026-11-23T08:00:00.000Z');
const [devLead, dailyBrief, researcher, qaWatch] = allSeedBots;
if (!devLead || !dailyBrief || !researcher || !qaWatch) {
  throw new Error('Missing seed bots for BotGroupRow stories');
}

const meta = {
  title: 'Sessions/BotGroupRow',
  component: BotGroupRow,
  args: {
    group: {
      id: 'group-core',
      name: 'Engineering Core',
    },
    members: [devLead, dailyBrief, researcher, qaWatch],
    expanded: false,
    current: false,
    muted: false,
    unread: true,
    rollup: { kind: 'unread', count: 3, quiet: false },
    preview: {
      senderName: 'Dev Lead',
      content: '方案 A 双热区与 0px 引导线已通过验收',
      createdAt: '2026-11-23T09:56:00.000Z',
    },
    now,
    onOpenGroup: fn(),
    onToggleExpand: fn(),
    onRename: fn(),
    onManageMembers: fn(),
    onToggleUnread: fn(),
    onToggleMute: fn(),
    onDeleteGroup: fn(),
  },
  decorators: [
    (Story, context) => {
      if (context.parameters.layout === 'fullscreen') {
        return (
          <div className="min-h-screen w-full bg-background">
            <Story />
          </div>
        );
      }
      return (
        <div
          className={
            context.parameters.narrow === true
              ? 'w-[216px] bg-sidebar px-1.5 py-2'
              : 'w-[262px] bg-sidebar px-1.5 py-2'
          }
        >
          <Story />
        </div>
      );
    },
  ],
} satisfies Meta<typeof BotGroupRow>;

export default meta;
type Story = StoryObj<typeof meta>;

export const FourPlusMembersWithOverflowBadge: Story = {};

export const TwoMembersExpandedCurrent: Story = {
  args: {
    group: {
      id: 'group-two',
      name: 'Frontend Duo',
    },
    members: [devLead, researcher],
    expanded: true,
    current: true,
    unread: false,
    rollup: { kind: 'idle', count: 2 },
  },
};

export const ThreeMembersNeedsYouCollapsed: Story = {
  args: {
    group: {
      id: 'group-three',
      name: 'Release Triage',
    },
    members: [devLead, dailyBrief, qaWatch],
    expanded: false,
    unread: false,
    rollup: { kind: 'needs_you', count: 2 },
  },
};

export const Narrow216pxMutedOverflow: Story = {
  args: {
    group: {
      id: 'group-long',
      name: 'Platform Architecture & Incident Response Squad',
    },
    muted: true,
    unread: false,
    rollup: { kind: 'muted', count: 0 },
  },
  parameters: { narrow: true },
};

export const ManageMembersModal: Story = {
  parameters: { layout: 'fullscreen' },
  decorators: [(Story) => <div>{Story()}</div>],
  render: () => (
    <BotGroupMembersDialog
      open
      mode="edit"
      initialName="Engineering Core"
      initialMemberIds={[devLead.id, dailyBrief.id, researcher.id, qaWatch.id]}
      allBots={allSeedBots}
      onOpenChange={fn()}
      onSave={fn()}
      onRequestDelete={fn()}
    />
  ),
};

function MockGroupRoomHarness({
  defaultRepliesOpen = false,
  width,
  locale = 'zh-CN',
  waitingBotIds,
  includeFailedReply = false,
}: {
  defaultRepliesOpen?: boolean;
  width?: number;
  locale?: 'zh-CN' | 'en';
  waitingBotIds?: readonly string[];
  includeFailedReply?: boolean;
}) {
  const [shell] = useState(() => {
    const backend = new FakeBackend({
      now: () => new Date('2026-11-23T10:00:00.000Z'),
    });
    backend.seedBotGroup({
      id: 'group-core',
      name: 'Engineering Core',
      member_bot_ids: [
        SEED_BOT_IDS.devLead,
        SEED_BOT_IDS.dailyBrief,
        SEED_BOT_IDS.researcher,
        SEED_BOT_IDS.qaWatch,
      ],
    });
    const baseMessages = [
      {
        id: 'gm-1',
        group_id: 'group-core',
        sender_kind: 'user' as const,
        sender_bot_id: null,
        sender_name: locale === 'en' ? 'You' : '我',
        content: '同步一下多 Bot 并发响应与单条失败容错状态。',
        reply_policy: { kind: 'all' as const },
        mentioned_bot_ids: [],
        status: 'completed' as const,
        error_message: null,
        created_at: '2026-11-23T09:50:00.000Z',
      },
      {
        id: 'gm-2',
        group_id: 'group-core',
        sender_kind: 'bot' as const,
        sender_bot_id: SEED_BOT_IDS.devLead,
        sender_name: 'Dev Lead',
        content:
          '左侧栏已升级为方案 A 可折叠群聊容器，大家直接在本房间同步进度。',
        reply_policy: null,
        mentioned_bot_ids: [],
        status: 'completed' as const,
        error_message: null,
        created_at: '2026-11-23T09:52:00.000Z',
      },
      ...(includeFailedReply
        ? [
            {
              id: 'gm-3-failed',
              group_id: 'group-core',
              sender_kind: 'bot' as const,
              sender_bot_id: SEED_BOT_IDS.researcher,
              sender_name: 'Researcher',
              content: '',
              reply_policy: null,
              mentioned_bot_ids: [],
              status: 'failed' as const,
              error_message:
                'UpstreamProviderTimeoutError:https://api.example.invalid/v1/runs/01JFK9X8Z2Q7M4N6P8R0T2V4W6?reason=gateway_deadline_exceeded_without_retry',
              created_at: '2026-11-23T09:54:00.000Z',
            },
          ]
        : [
            {
              id: 'gm-3',
              group_id: 'group-core',
              sender_kind: 'bot' as const,
              sender_bot_id: SEED_BOT_IDS.researcher,
              sender_name: 'Researcher',
              content: '216px 窄侧栏三层展开零溢出验证通过。',
              reply_policy: null,
              mentioned_bot_ids: [],
              status: 'completed' as const,
              error_message: null,
              created_at: '2026-11-23T09:55:00.000Z',
            },
          ]),
    ];
    backend.seedBotGroupMessages('group-core', baseMessages);
    return createTestShell(backend);
  });

  useEffect(() => {
    const prefs = getPrefsActions();
    prefs.saveConnection({ source: 'local', baseUrl: TEST_BASE_URL });
    prefs.setLocale(locale);
    const store = useBotGroupsStore.getState();
    store.reset();
    if (waitingBotIds && waitingBotIds.length > 0) {
      store.setPendingBatch('group-core', 'gm-3', waitingBotIds);
    }
    return () => {
      useBotGroupsStore.getState().clearPending('group-core');
    };
  }, [locale, waitingBotIds]);

  return (
    <TooltipProvider>
      <ConnectionProvider
        credentials={shell.credentials}
        shellOptions={shell.shellOptions}
      >
        <div
          className="h-[560px] bg-background"
          style={{ width: width ? `${width}px` : '100%' }}
        >
          <BotGroupRoomView
            groupId="group-core"
            defaultRepliesOpen={defaultRepliesOpen}
          />
        </div>
      </ConnectionProvider>
    </TooltipProvider>
  );
}

export const LocalMockGroupRoom: Story = {
  parameters: { layout: 'fullscreen' },
  decorators: [(Story) => <div>{Story()}</div>],
  render: () => <MockGroupRoomHarness />,
};

export const GroupRoomWithRepliesOpen: Story = {
  parameters: { layout: 'fullscreen' },
  decorators: [(Story) => <div>{Story()}</div>],
  render: () => <MockGroupRoomHarness defaultRepliesOpen />,
};

export const GroupRoomNarrow360px: Story = {
  parameters: { layout: 'fullscreen' },
  decorators: [(Story) => <div>{Story()}</div>],
  render: () => <MockGroupRoomHarness width={360} />,
};

export const GroupRoomWaitingMultiBotNarrow360px: Story = {
  parameters: { layout: 'fullscreen' },
  decorators: [(Story) => <div>{Story()}</div>],
  render: () => (
    <MockGroupRoomHarness
      width={360}
      waitingBotIds={[
        SEED_BOT_IDS.devLead,
        SEED_BOT_IDS.dailyBrief,
        SEED_BOT_IDS.researcher,
        SEED_BOT_IDS.qaWatch,
      ]}
    />
  ),
};

export const GroupRoomFailedReplyNarrow360px: Story = {
  parameters: { layout: 'fullscreen' },
  decorators: [(Story) => <div>{Story()}</div>],
  render: () => <MockGroupRoomHarness width={360} includeFailedReply />,
};
