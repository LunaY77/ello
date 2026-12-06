import type { Meta, StoryObj } from '@storybook/react-vite';

import { ItemsPanel } from './ItemsPanel';

import type { InboxItem, WorkItemComment, WorkItemView } from '@/lib/api';
import {
  SEED_BOT_IDS,
  SEED_PROJECT_IDS,
  SEED_WORKTREE_IDS,
} from '@/testing/fake-seed';

const NOW = '2026-12-06T08:55:00.000Z';

const SAMPLE_INBOX_ITEMS: InboxItem[] = [
  {
    id: 'inb_story_1',
    bot_id: SEED_BOT_IDS.devLead,
    session_id: 's-story-1',
    run_id: null,
    kind: 'cmd',
    state: 'pending',
    title: '允许在 worktree 内执行端到端冒烟验证脚本',
    summary: './scripts/run-smoke.sh --headless',
    payload: {
      command: './scripts/run-smoke.sh --headless',
    },
    resolution: null,
    args_hash: 'sha256:smoke',
    revision: 1,
    outcome: null,
    created_at: NOW,
    resolved_at: null,
  },
];

const SAMPLE_ITEMS: WorkItemView[] = [
  {
    id: 'witem_story_1',
    parent_item_id: null,
    parent_title: null,
    depth: 1,
    owner_bot_id: SEED_BOT_IDS.devLead,
    owner_bot_handle: 'frontend-dev',
    origin_bot_id: 'bot_lead',
    origin_bot_handle: 'lead',
    project_id: SEED_PROJECT_IDS.ello,
    worktree_id: SEED_WORKTREE_IDS.elloMain,
    worktree_branch: 'feat/89-ui-ux-batch7b-c25-c26',
    session_id: 's-story-1',
    swarm_task_id: null,
    title: '审批 C25 Changes Diff 端到端冒烟脚本执行',
    description: '验证真实 Worktree 下 Diff、Stage、Discard 与 Commit 流程。',
    done_means: '三门禁全绿且无控制台报错',
    status: 'needs_you',
    waiting_note: null,
    priority: 'p1',
    pending_inbox_count: 1,
    pending_inbox_ids: ['inb_story_1'],
    blocked_by_item_ids: [],
    progress: {
      total: 2,
      done: 1,
      in_progress: 0,
      needs_you: 1,
      waiting: 0,
      cancelled: 0,
    },
    links: [
      {
        id: 'lnk_1',
        item_id: 'witem_story_1',
        link_kind: 'github_pr',
        target_ref: '89',
        inbox_item_id: null,
        label: 'PR #89',
        created_at: NOW,
      },
      {
        id: 'lnk_2',
        item_id: 'witem_story_1',
        link_kind: 'worktree',
        target_ref: SEED_WORKTREE_IDS.elloMain,
        inbox_item_id: null,
        label: '89-ui-ux-batch7b',
        created_at: NOW,
      },
    ],
    revision: 2,
    created_at: NOW,
    updated_at: NOW,
    closed_at: null,
  },
  {
    id: 'witem_story_2',
    parent_item_id: 'witem_story_1',
    parent_title: '审批 C25 Changes Diff 端到端冒烟脚本执行',
    depth: 2,
    owner_bot_id: SEED_BOT_IDS.devLead,
    owner_bot_handle: 'frontend-dev',
    origin_bot_id: null,
    origin_bot_handle: null,
    project_id: SEED_PROJECT_IDS.ello,
    worktree_id: null,
    worktree_branch: null,
    session_id: null,
    swarm_task_id: null,
    title: '落地 C26 无框分组 Items 列表与原地钻取',
    description: '无阴影极简分组行，支持键集游标分页与局部 [ / ] 步进。',
    done_means: '单测与 Storybook 全绿',
    status: 'in_progress',
    waiting_note: null,
    priority: 'p1',
    pending_inbox_count: 0,
    pending_inbox_ids: [],
    blocked_by_item_ids: [],
    progress: {
      total: 0,
      done: 0,
      in_progress: 0,
      needs_you: 0,
      waiting: 0,
      cancelled: 0,
    },
    links: [],
    revision: 1,
    created_at: NOW,
    updated_at: NOW,
    closed_at: null,
  },
  {
    id: 'witem_story_3',
    parent_item_id: null,
    parent_title: null,
    depth: 1,
    owner_bot_id: SEED_BOT_IDS.devLead,
    owner_bot_handle: 'frontend-dev',
    origin_bot_id: 'bot_lead',
    origin_bot_handle: 'lead',
    project_id: SEED_PROJECT_IDS.ello,
    worktree_id: null,
    worktree_branch: null,
    session_id: null,
    swarm_task_id: null,
    title: '等待 BE-Wave 2 OpenAPI 正式合入',
    description: '',
    done_means: '后端合入后跑通 gen:api',
    status: 'waiting',
    waiting_note: '等待 PR #79 合并',
    priority: 'p2',
    pending_inbox_count: 0,
    pending_inbox_ids: [],
    blocked_by_item_ids: [],
    progress: {
      total: 0,
      done: 0,
      in_progress: 0,
      needs_you: 0,
      waiting: 0,
      cancelled: 0,
    },
    links: [],
    revision: 1,
    created_at: NOW,
    updated_at: NOW,
    closed_at: null,
  },
  {
    id: 'witem_story_4',
    parent_item_id: null,
    parent_title: null,
    depth: 1,
    owner_bot_id: SEED_BOT_IDS.devLead,
    owner_bot_handle: 'frontend-dev',
    origin_bot_id: null,
    origin_bot_handle: null,
    project_id: SEED_PROJECT_IDS.ello,
    worktree_id: null,
    worktree_branch: null,
    session_id: null,
    swarm_task_id: null,
    title: '完成 Batch 7A C24 终端主题同步',
    description: '',
    done_means: '三门禁全绿',
    status: 'done',
    waiting_note: null,
    priority: 'p2',
    pending_inbox_count: 0,
    pending_inbox_ids: [],
    blocked_by_item_ids: [],
    progress: {
      total: 0,
      done: 0,
      in_progress: 0,
      needs_you: 0,
      waiting: 0,
      cancelled: 0,
    },
    links: [],
    revision: 3,
    created_at: NOW,
    updated_at: NOW,
    closed_at: NOW,
  },
];

const SAMPLE_COMMENTS: WorkItemComment[] = [
  {
    id: 'wicmt_story_1',
    item_id: 'witem_story_1',
    author_kind: 'bot',
    author_bot_id: SEED_BOT_IDS.devLead,
    author_handle: 'frontend-dev',
    body: '已准备好冒烟测试参数，请审批后继续。',
    created_at: NOW,
  },
];

const BASE_BULK_TEMPLATE = SAMPLE_ITEMS[1] as WorkItemView;

const NINETY_NINE_PLUS_ITEMS: WorkItemView[] = Array.from(
  { length: 105 },
  (_, idx) => ({
    ...BASE_BULK_TEMPLATE,
    id: `witem_bulk_${idx + 1}`,
    owner_bot_handle: 'super-long-frontend-engineering-bot-handle-v2',
    origin_bot_id: idx % 2 === 0 ? 'bot_origin' : null,
    origin_bot_handle:
      idx % 2 === 0
        ? 'cross-organization-release-coordinator-orchestrator'
        : null,
    parent_title:
      idx % 3 === 0
        ? 'Ello Desktop UI/UX Batch 7B Milestone Super Long Parent Title'
        : null,
    title: `[#${idx + 1}] 超长工作项标题回归验证：确认无框列表在 320px 窄栏与 99+ 条目游标分页下不发生横向溢出或遮挡`,
    status:
      idx < 2
        ? 'needs_you'
        : idx < 50
          ? 'in_progress'
          : idx < 65
            ? 'waiting'
            : 'done',
    pending_inbox_count: idx === 0 ? 3 : 0,
  }),
);

const meta = {
  title: 'Features/WorkspacePanel/ItemsPanel',
  component: ItemsPanel,
  parameters: { layout: 'centered' },
  args: {
    botId: SEED_BOT_IDS.devLead,
    itemsOverride: SAMPLE_ITEMS,
    commentsOverride: SAMPLE_COMMENTS,
    inboxItemsOverride: SAMPLE_INBOX_ITEMS,
  },
  decorators: [
    (Story) => (
      <div className="h-[580px] w-[400px] border border-border bg-card">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof ItemsPanel>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {};

export const Dark: Story = {
  globals: { theme: 'dark' },
};

export const ItemDetailWithInboxProjection: Story = {
  args: {
    initialSelectedId: 'witem_story_1',
  },
};

export const ItemDetailRevisionConflict: Story = {
  args: {
    initialSelectedId: 'witem_story_1',
    conflictNoticeOverride:
      '工作项已被其他端更新（409 REVISION_CONFLICT），已自动刷新最新状态。',
  },
};

export const WorstCase99PlusCursorPagination: Story = {
  args: {
    itemsOverride: NINETY_NINE_PLUS_ITEMS,
    hasMoreOverride: true,
  },
};

export const WorstCaseNarrow320px: Story = {
  args: {
    itemsOverride: NINETY_NINE_PLUS_ITEMS.slice(0, 12),
    hasMoreOverride: true,
  },
  decorators: [
    (Story) => (
      <div className="h-[580px] w-[320px] border border-border bg-card">
        <Story />
      </div>
    ),
  ],
};
