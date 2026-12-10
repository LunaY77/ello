import type { Meta, StoryObj } from '@storybook/react-vite';
import { useQueryClient } from '@tanstack/react-query';
import { useEffect, useState, type ReactNode } from 'react';

import { storyShell } from '../../../../.storybook/preview';

import { BotInfoPanel } from './BotInfoPanel';
import { ItemsPanel, type ItemsPanelProps } from './ItemsPanel';

import type { InboxItem, WorkItemComment, WorkItemView } from '@/lib/api';
import type { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS } from '@/testing/fake-seed';

const NOW = '2026-12-08T10:15:00.000Z';

function makeItem(overrides: Partial<WorkItemView> = {}): WorkItemView {
  return {
    id: 'wi_183',
    parent_item_id: null,
    parent_title: null,
    depth: 0,
    owner_bot_id: SEED_BOT_IDS.devLead,
    owner_bot_handle: 'designer',
    origin_bot_id: 'bot_lead',
    origin_bot_handle: 'lead',
    project_id: 'proj_ello',
    worktree_id: 'wt_ello',
    worktree_branch: 'feat/89-ui-ux-batch7b-c25-c26',
    session_id: 'sess_lead_183',
    swarm_task_id: null,
    title: '共创定稿：Ello 特色 Bot Home & ItemDetail 方案',
    description:
      '承接 lead 交接的右栏工作台 UAT 共创任务：修复 ItemDetail 状态下拉图标与 Bot Settings 钻取结构，并基于 Ello 多 Bot 协作与原生父子工作项打磨方案 A+。',
    done_means:
      'Owner 拍板方案 A+，冻结 ello-batch7b-spec.md 并回传 lead 派发 frontend-dev 落地',
    status: 'needs_you',
    waiting_note: null,
    priority: 'p1',
    pending_inbox_count: 0,
    pending_inbox_ids: [],
    blocked_by_item_ids: [],
    progress: {
      total: 3,
      done: 2,
      in_progress: 1,
      needs_you: 0,
      waiting: 0,
      cancelled: 0,
    },
    links: [
      {
        id: 'lnk_pr',
        item_id: 'wi_183',
        link_kind: 'github_pr',
        target_ref: '93',
        inbox_item_id: null,
        label: 'PR #93',
        created_at: NOW,
      },
      {
        id: 'lnk_wt',
        item_id: 'wi_183',
        link_kind: 'worktree',
        target_ref: 'wt_ello',
        inbox_item_id: null,
        label: 'worktree',
        created_at: NOW,
      },
      {
        id: 'lnk_sess',
        item_id: 'wi_183',
        link_kind: 'session',
        target_ref: 'sess_lead_183',
        inbox_item_id: null,
        label: 'lead: Owner 反馈与共创交接',
        created_at: NOW,
      },
    ],
    revision: 3,
    created_at: NOW,
    updated_at: NOW,
    closed_at: null,
    ...overrides,
  };
}

const SUB_ITEMS_NO_NEXT: WorkItemView[] = [
  makeItem({
    id: 'wi_184',
    parent_item_id: 'wi_183',
    owner_bot_id: SEED_BOT_IDS.devLead,
    owner_bot_handle: 'designer',
    origin_bot_id: null,
    origin_bot_handle: null,
    title: '修复 ItemDetail 6 态几何图标下拉',
    status: 'done',
    progress: {
      total: 0,
      done: 0,
      in_progress: 0,
      needs_you: 0,
      waiting: 0,
      cancelled: 0,
    },
  }),
  makeItem({
    id: 'wi_185',
    parent_item_id: 'wi_183',
    owner_bot_id: SEED_BOT_IDS.devLead,
    owner_bot_handle: 'designer',
    origin_bot_id: null,
    origin_bot_handle: null,
    title: '1:1 对标 Orca 重构 Bot Settings 结构',
    status: 'done',
    progress: {
      total: 0,
      done: 0,
      in_progress: 0,
      needs_you: 0,
      waiting: 0,
      cancelled: 0,
    },
  }),
  makeItem({
    id: 'wi_186',
    parent_item_id: 'wi_183',
    owner_bot_id: 'bot_fe',
    owner_bot_handle: 'frontend-dev',
    origin_bot_id: null,
    origin_bot_handle: null,
    title: '确认方案 A+ 并交 frontend-dev 落地',
    status: 'in_progress',
    progress: {
      total: 0,
      done: 0,
      in_progress: 0,
      needs_you: 0,
      waiting: 0,
      cancelled: 0,
    },
  }),
];

const SUB_ITEMS_WITH_PLANNED_NEXT: WorkItemView[] = [
  ...SUB_ITEMS_NO_NEXT,
  makeItem({
    id: 'wi_187',
    parent_item_id: 'wi_183',
    owner_bot_id: 'bot_acceptance',
    owner_bot_handle: 'acceptance',
    origin_bot_id: null,
    origin_bot_handle: null,
    title: '双审通过后进入人工验收签收',
    status: 'planned',
    progress: {
      total: 0,
      done: 0,
      in_progress: 0,
      needs_you: 0,
      waiting: 0,
      cancelled: 0,
    },
  }),
];

const SAMPLE_ITEMS: WorkItemView[] = [
  makeItem(),
  makeItem({
    id: 'wi_179',
    title: 'PR #90 极简终端与 Settings 终端配置终审',
    status: 'waiting',
    progress: {
      total: 0,
      done: 0,
      in_progress: 0,
      needs_you: 0,
      waiting: 0,
      cancelled: 0,
    },
  }),
  ...Array.from({ length: 7 }, (_, idx) =>
    makeItem({
      id: `wi_${String(170 - idx)}`,
      title: `已归档评审交付项 #${String(170 - idx)}`,
      status: 'done',
      progress: {
        total: 0,
        done: 0,
        in_progress: 0,
        needs_you: 0,
        waiting: 0,
        cancelled: 0,
      },
    }),
  ),
];

const SAMPLE_COMMENTS: WorkItemComment[] = [
  {
    id: 'cmt_sys_1',
    item_id: 'wi_183',
    author_kind: 'system',
    author_bot_id: 'bot_lead',
    author_handle: 'lead',
    body: 'lead handed off to designer',
    created_at: '2026-12-08T10:10:00.000Z',
  },
  {
    id: 'cmt_ask_1',
    item_id: 'wi_183',
    author_kind: 'bot',
    author_bot_id: SEED_BOT_IDS.devLead,
    author_handle: 'designer',
    body: '已完成方案 A+ 右栏交互稿调整，请确认整体视觉密度与交互细节。',
    attachments_json: JSON.stringify({
      ask: {
        question:
          '按这版方案 A+ 定稿冻结 ello-batch7b-spec.md 并回传 lead 施工吗？',
        options: [
          {
            label: '定稿方案 A+，立即冻结 spec 回传 lead 施工',
            recommended: true,
          },
          { label: '还有细节想微调，我在下方补充' },
        ],
      },
    }),
    created_at: NOW,
  },
];

const SAMPLE_INBOX_ITEMS: InboxItem[] = [
  {
    id: 'inb_183',
    kind: 'cmd',
    state: 'pending',
    bot_id: SEED_BOT_IDS.devLead,
    session_id: 'sess_lead_183',
    title: '执行 pnpm test 校验 C26 回归套件',
    summary: '需要一次性命令执行审批',
    payload: { command: 'pnpm --filter @ello/app test' },
    revision: 1,
    created_at: NOW,
  },
];

function seedStoryBackend(
  backend: FakeBackend,
  options: {
    items?: WorkItemView[];
    children?: WorkItemView[];
    comments?: Record<string, WorkItemComment[]>;
    inbox?: InboxItem[];
  } = {},
): void {
  const rootItems = options.items ?? SAMPLE_ITEMS;
  const subItems = options.children ?? SUB_ITEMS_NO_NEXT;
  const allItems = [...rootItems, ...subItems];
  backend.setWorkItems(allItems, {
    comments: options.comments ?? { wi_183: SAMPLE_COMMENTS },
  });
  if (options.inbox) {
    const existingIds = new Set(options.inbox.map((entry) => entry.id));
    backend.inbox = [
      ...structuredClone(options.inbox),
      ...backend.inbox.filter((entry) => !existingIds.has(entry.id)),
    ];
  }
}

interface SeededStoryProps extends ItemsPanelProps {
  setup?: (backend: FakeBackend) => void;
  paneWidthClass?: string;
  renderContent?: () => ReactNode;
}

/** 通过 `FakeBackend` + 共享 `QueryClient` 注入测试数据，零 `xxxOverride` 假 props。 */
function SeededItemsStory({
  setup,
  paneWidthClass = 'w-[400px]',
  renderContent,
  ...panelProps
}: SeededStoryProps) {
  const queryClient = useQueryClient();
  const [ready, setReady] = useState(false);

  useEffect(() => {
    const backend = storyShell.backend;
    if (setup) {
      setup(backend);
    } else {
      seedStoryBackend(backend);
    }
    void queryClient.invalidateQueries();
    setReady(true);
  }, [queryClient, setup]);

  return (
    <div
      className={`h-[640px] ${paneWidthClass} overflow-hidden rounded-[12px] border border-border bg-card`}
    >
      {ready ? (
        renderContent ? (
          renderContent()
        ) : (
          <ItemsPanel {...panelProps} />
        )
      ) : null}
    </div>
  );
}

const meta = {
  title: 'Features/WorkspacePanel/ItemsPanel',
  component: SeededItemsStory,
  parameters: { layout: 'centered' },
  args: {
    botId: SEED_BOT_IDS.devLead,
    botDisplayName: 'designer',
  },
} satisfies Meta<typeof SeededItemsStory>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 1. 纯净 Bot Home（Light） */
export const BotHomeLight: Story = {};

/** 2. 纯净 Bot Home（Dark） */
export const BotHomeDark: Story = {
  globals: { theme: 'dark' },
};

/** 3. 纯净 Bot Home（360px 窄右栏压测） */
export const BotHomeNarrow360px: Story = {
  args: { paneWidthClass: 'w-[360px]' },
};

/** 4. 1:1 Orca 结构 Bot Settings（Light） */
export const BotSettingsLight: Story = {
  args: {
    renderContent: () => (
      <BotInfoPanel botId={SEED_BOT_IDS.devLead} initialSettingsOpen />
    ),
  },
};

/** 5. 1:1 Orca 结构 Bot Settings（Dark） */
export const BotSettingsDark: Story = {
  globals: { theme: 'dark' },
  args: {
    renderContent: () => (
      <BotInfoPanel botId={SEED_BOT_IDS.devLead} initialSettingsOpen />
    ),
  },
};

/** 6. 方案 A+ 场景 1：进行到 designer（诚实协作链无虚构未来节点 + Sub-items 2/3） */
export const ItemDetailMidNoNext: Story = {
  args: {
    initialSelectedId: 'wi_183',
    setup: (backend) => {
      seedStoryBackend(backend, { children: SUB_ITEMS_NO_NEXT });
    },
  },
};

/** 7. 方案 A+ 场景 2：下游已有真实 planned 子项（虚线不可跳 acceptance 待开始） */
export const ItemDetailMidPlannedNext: Story = {
  args: {
    initialSelectedId: 'wi_183',
    setup: (backend) => {
      seedStoryBackend(backend, { children: SUB_ITEMS_WITH_PLANNED_NEXT });
    },
  },
};

/** 8. 方案 A+ 场景 3：单 Bot 单步无子项（自动隐藏协作链与 Sub-items 零占位） */
export const ItemDetailSingleStep: Story = {
  args: {
    initialSelectedId: 'wi_188',
    setup: (backend) => {
      seedStoryBackend(backend, {
        items: [
          makeItem({
            id: 'wi_188',
            origin_bot_id: null,
            origin_bot_handle: null,
            progress: {
              total: 0,
              done: 0,
              in_progress: 0,
              needs_you: 0,
              waiting: 0,
              cancelled: 0,
            },
          }),
        ],
        children: [],
        comments: { wi_188: [] },
      });
    },
  },
};

/** 9. 方案 A+ ItemDetail（Dark 主题） */
export const ItemDetailDark: Story = {
  globals: { theme: 'dark' },
  args: {
    initialSelectedId: 'wi_183',
    setup: (backend) => {
      seedStoryBackend(backend, { children: SUB_ITEMS_WITH_PLANNED_NEXT });
    },
  },
};

/** 10. WorstCase：360px 窄栏 + .security-surface 待审投影 */
export const ItemDetailWorstCaseConflict360px: Story = {
  args: {
    paneWidthClass: 'w-[360px]',
    initialSelectedId: 'wi_183',
    setup: (backend) => {
      seedStoryBackend(backend, {
        items: [
          makeItem({
            pending_inbox_count: 1,
            pending_inbox_ids: ['inb_183'],
          }),
          ...SAMPLE_ITEMS.slice(1),
        ],
        children: SUB_ITEMS_WITH_PLANNED_NEXT,
        inbox: SAMPLE_INBOX_ITEMS,
      });
    },
  },
};
