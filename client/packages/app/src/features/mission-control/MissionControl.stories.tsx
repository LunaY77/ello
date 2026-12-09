import type { Meta, StoryObj } from '@storybook/react-vite';
import { useQueryClient } from '@tanstack/react-query';
import { useEffect, useState } from 'react';

import { storyShell } from '../../../.storybook/preview';

import { MissionControlPage } from './components/MissionControlPage';

import type { Bot, WorkItemView } from '@/lib/api';
import type { FakeBackend } from '@/testing/fake-backend';

interface StoryConfig {
  width?: number;
  height?: number;
  initialOpenDetailItemId?: string | null;
  initialSelectedBotIds?: string[];
  setup: (backend: FakeBackend) => void;
}

const NINE_ROSTER_HANDLES = [
  'lead',
  'designer',
  'frontend-dev',
  'backend-dev',
  'acceptance',
  'frontend-reviewer',
  'backend-reviewer',
  'researcher',
  'ops',
] as const;

function seedNineRosterBots(backend: FakeBackend): Record<string, Bot> {
  const base = backend.bots[0];
  if (!base) return {};
  const map: Record<string, Bot> = {};
  const list: Bot[] = NINE_ROSTER_HANDLES.map((handle, idx) => {
    const bot: Bot = {
      ...base,
      id: `bot_story_${String(idx + 1)}`,
      handle,
    };
    map[handle] = bot;
    return bot;
  });
  backend.bots = list;
  return map;
}

function makeItem(
  overrides: Partial<WorkItemView> & { id: string; title: string },
): WorkItemView {
  return {
    parent_item_id: null,
    depth: 1,
    owner_bot_id: 'bot_story_1',
    owner_bot_handle: 'lead',
    origin_bot_id: null,
    origin_bot_handle: null,
    project_id: 'proj_ello',
    worktree_id: null,
    worktree_branch: null,
    session_id: null,
    swarm_task_id: null,
    description: '',
    done_means: '三门禁全绿',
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
    revision: 1,
    created_at: '2026-12-09T00:00:00.000Z',
    updated_at: '2026-12-09T00:00:00.000Z',
    closed_at: null,
    ...overrides,
  };
}

function seedStandardNineBotWorkspace(backend: FakeBackend): void {
  const bots = seedNineRosterBots(backend);
  const lead = bots.lead;
  const designer = bots.designer;
  const fe = bots['frontend-dev'];
  const be = bots['backend-dev'];
  const acceptance = bots.acceptance;
  if (!lead || !designer || !fe || !be || !acceptance) return;
  const firstInbox = backend.inbox[0];

  backend.workItems = [
    makeItem({
      id: 'witem_180',
      owner_bot_id: lead.id,
      owner_bot_handle: lead.handle,
      session_id: 'sess_story_lead_mc',
      title: 'Ello Mission Control v3 Phase 1 全量落地',
      description: '统筹 9+ Bot 多选筛选条、共享方案 A+ 抽屉与跨界面轻联动。',
      status: 'in_progress',
      progress: {
        total: 3,
        done: 1,
        in_progress: 1,
        needs_you: 1,
        waiting: 0,
        cancelled: 0,
      },
      links: [
        {
          id: 'link_sess_180',
          item_id: 'witem_180',
          link_kind: 'session',
          target_ref: 'sess_story_lead_mc',
          inbox_item_id: null,
          label: 'Batch 8 Mission Control v3 统筹会话',
          created_at: '2026-12-09T00:00:00.000Z',
        },
      ],
    }),
    makeItem({
      id: 'witem_183',
      parent_item_id: 'witem_180',
      depth: 2,
      owner_bot_id: designer.id,
      owner_bot_handle: designer.handle,
      origin_bot_id: lead.id,
      origin_bot_handle: lead.handle,
      session_id: 'sess_story_designer_183',
      title: '方案 A+ 是否按终版冻结施工？',
      description:
        '已完成 Light/Dark 双主题原型核验。\n- [x] 完成 9+ Bot 多选 Popover 交互规格\n- [x] 核验无全屏黑罩推挤抽屉\n- [ ] 等待 Owner 最终拍板',
      status: 'needs_you',
      pending_inbox_count: firstInbox ? 1 : 0,
      pending_inbox_ids: firstInbox ? [firstInbox.id] : [],
      links: [
        {
          id: 'link_sess_183',
          item_id: 'witem_183',
          link_kind: 'session',
          target_ref: 'sess_story_designer_183',
          inbox_item_id: null,
          label: '方案 B 父项溯源与 Chat 行视觉定稿',
          created_at: '2026-12-09T00:00:00.000Z',
        },
      ],
    }),
    makeItem({
      id: 'witem_185',
      parent_item_id: 'witem_180',
      depth: 2,
      owner_bot_id: fe.id,
      owner_bot_handle: fe.handle,
      origin_bot_id: lead.id,
      origin_bot_handle: lead.handle,
      title: '实现 9+ Bot 零横滑多选筛选与只读 Checklist',
      description:
        '复用 Batch 7B ItemDetailView 内核（无绑定会话态，验证 Chat 行自动隐藏）。\n- [x] 删除 CreateWorkItemDialog 表单\n- [x] 落地 BotMultiSelectBar\n- [ ] 跑通 Storybook 巡检与 E2E',
      status: 'in_progress',
    }),
    makeItem({
      id: 'witem_186',
      parent_item_id: 'witem_180',
      depth: 2,
      owner_bot_id: acceptance.id,
      owner_bot_handle: acceptance.handle,
      origin_bot_id: lead.id,
      origin_bot_handle: lead.handle,
      title: '双主题实机验收与键盘 Triage 核验',
      status: 'done',
    }),
    makeItem({
      id: 'witem_188',
      owner_bot_id: be.id,
      owner_bot_handle: be.handle,
      origin_bot_id: lead.id,
      origin_bot_handle: lead.handle,
      title: '同步 OpenAPI 键集游标与审批投影字段',
      status: 'waiting',
      waiting_note: '等待 PR #93 合并后回归联调',
    }),
    makeItem({
      id: 'witem_189',
      owner_bot_id: acceptance.id,
      owner_bot_handle: acceptance.handle,
      title: 'Wave A 三层正交拓扑画布预研',
      status: 'planned',
    }),
  ];
}

function SeededMissionControl({
  width = 1280,
  height = 760,
  initialOpenDetailItemId,
  initialSelectedBotIds,
  setup,
}: StoryConfig) {
  const queryClient = useQueryClient();
  const [ready, setReady] = useState(false);

  useEffect(() => {
    const backend = storyShell.backend;
    setup(backend);
    void queryClient.invalidateQueries();
    setReady(true);
  }, [queryClient, setup]);

  return (
    <div
      style={{ width, height }}
      className="overflow-hidden border border-border bg-background"
    >
      {ready ? (
        <MissionControlPage
          initialOpenDetailItemId={initialOpenDetailItemId}
          initialSelectedBotIds={initialSelectedBotIds}
        />
      ) : null}
    </div>
  );
}

const meta: Meta<typeof SeededMissionControl> = {
  title: 'Features/MissionControl',
  component: SeededMissionControl,
  parameters: {
    layout: 'fullscreen',
  },
};

export default meta;
type Story = StoryObj<typeof SeededMissionControl>;

export const DefaultOperateDesk: Story = {
  args: {
    width: 1280,
    height: 760,
    setup: seedStandardNineBotWorkspace,
  },
};

export const Compact1024WithDrawer: Story = {
  args: {
    width: 1024,
    height: 760,
    initialOpenDetailItemId: 'witem_183',
    setup: seedStandardNineBotWorkspace,
  },
};

export const ChildDetailWithReadOnlyChecklist: Story = {
  args: {
    width: 1280,
    height: 760,
    initialOpenDetailItemId: 'witem_185',
    setup: seedStandardNineBotWorkspace,
  },
};

export const ParentDetailWithDelegatedChildren: Story = {
  args: {
    width: 1280,
    height: 760,
    initialOpenDetailItemId: 'witem_180',
    setup: seedStandardNineBotWorkspace,
  },
};

export const MultiSelectedBotsUnionTree: Story = {
  args: {
    width: 1280,
    height: 760,
    initialOpenDetailItemId: null,
    initialSelectedBotIds: ['bot_story_2', 'bot_story_3'],
    setup: seedStandardNineBotWorkspace,
  },
};

export const InboxZeroAllClear: Story = {
  args: {
    width: 1280,
    height: 760,
    initialOpenDetailItemId: null,
    setup: (backend) => {
      const bots = seedNineRosterBots(backend);
      const fe = bots['frontend-dev'];
      const be = bots['backend-dev'];
      if (!fe || !be) return;
      backend.workItems = [
        makeItem({
          id: 'witem_201',
          owner_bot_id: fe.id,
          owner_bot_handle: 'frontend-dev',
          title: 'Storybook 双主题巡检运行中',
          status: 'in_progress',
        }),
        makeItem({
          id: 'witem_202',
          owner_bot_id: be.id,
          owner_bot_handle: 'backend-dev',
          title: '等待 GitHub Actions 绿色门禁',
          status: 'waiting',
          waiting_note: '等待 CI 队列完成',
        }),
      ];
    },
  },
};

export const IdleBotFilteredEmpty: Story = {
  args: {
    width: 1280,
    height: 760,
    initialOpenDetailItemId: null,
    initialSelectedBotIds: ['bot_story_9'],
    setup: seedStandardNineBotWorkspace,
  },
};

export const QuietEmptyState: Story = {
  args: {
    width: 1280,
    height: 760,
    initialOpenDetailItemId: null,
    setup: (backend) => {
      seedNineRosterBots(backend);
      backend.workItems = [];
    },
  },
};

export const Pagination50PlusItems: Story = {
  args: {
    width: 1280,
    height: 760,
    initialOpenDetailItemId: null,
    setup: (backend) => {
      const bots = seedNineRosterBots(backend);
      const lead = bots.lead;
      if (!lead) return;
      backend.workItems = Array.from({ length: 56 }, (_, idx) =>
        makeItem({
          id: `witem_${String(300 + idx)}`,
          owner_bot_id: lead.id,
          owner_bot_handle: lead.handle,
          title: `批处理工作项 #${String(300 + idx)} · 键集游标分页验证`,
          status: idx % 3 === 0 ? 'waiting' : 'in_progress',
          updated_at: new Date(
            Date.parse('2026-12-09T00:00:00.000Z') - idx * 60_000,
          ).toISOString(),
        }),
      );
    },
  },
};

export const WorstCase: Story = {
  args: {
    width: 1024,
    height: 760,
    initialOpenDetailItemId: 'witem_worst_blocked',
    setup: (backend) => {
      const bots = seedNineRosterBots(backend);
      const fe = bots['frontend-dev'];
      const be = bots['backend-dev'];
      if (!fe || !be) return;
      backend.workItems = [
        makeItem({
          id: 'witem_worst_cancelled',
          owner_bot_id: fe.id,
          owner_bot_handle: fe.handle,
          title: '全 cancelled 子项 0/0 进度环边界验证与超长标题截断检查',
          status: 'in_progress',
          progress: {
            total: 3,
            done: 0,
            in_progress: 0,
            needs_you: 0,
            waiting: 0,
            cancelled: 3,
          },
        }),
        makeItem({
          id: 'witem_worst_blocked',
          owner_bot_id: be.id,
          owner_bot_handle: be.handle,
          origin_bot_id: fe.id,
          origin_bot_handle: fe.handle,
          title: '被 5 项前置依赖阻塞且含超额钳制进度环的极值测试工作项',
          status: 'waiting',
          waiting_note:
            '等待 5 个前置分支合入并完成跨平台 Electron 冒烟测试后自动解除阻塞',
          blocked_by_item_ids: [
            'witem_dep_1',
            'witem_dep_2',
            'witem_dep_3',
            'witem_dep_4',
            'witem_dep_5',
          ],
          progress: {
            total: 4,
            done: 6,
            in_progress: 0,
            needs_you: 0,
            waiting: 0,
            cancelled: 1,
          },
        }),
      ];
    },
  },
};
