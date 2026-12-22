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
    owner_bot_name: 'designer',
    origin_bot_id: 'bot_lead',
    origin_bot_name: 'lead',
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
    owner_bot_name: 'designer',
    origin_bot_id: null,
    origin_bot_name: null,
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
    owner_bot_name: 'designer',
    origin_bot_id: null,
    origin_bot_name: null,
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
    owner_bot_name: 'frontend-dev',
    origin_bot_id: null,
    origin_bot_name: null,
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
    owner_bot_name: 'acceptance',
    origin_bot_id: null,
    origin_bot_name: null,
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

/** 1. 纯净 Bot Home（自动接受全局 Light/Dark 巡检） */
export const BotHome: Story = {};

/** 2. 纯净 Bot Home（360px 窄右栏压测） */
export const BotHomeNarrow360px: Story = {
  args: { paneWidthClass: 'w-[360px]' },
};

/** 3. 1:1 Orca 结构 Bot Settings */
export const BotSettings: Story = {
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
            origin_bot_name: null,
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

/** 11. 原生结构化提问时间线（含选项副标题、已被取代旧问、已答复折叠与引用回复） */
export const ItemDetailStructuredAskTimeline: Story = {
  args: {
    initialSelectedId: 'wi_324_ask',
    setup: (backend) => {
      seedStoryBackend(backend, {
        items: [
          makeItem({
            id: 'wi_324_ask',
            depth: 2,
            parent_item_id: 'wi_183',
            parent_title: '共创定稿：Ello 特色 Bot Home & ItemDetail 方案',
            blocked_by_item_ids: ['wi_179'],
            status: 'needs_you',
            active_ask: {
              comment_id: 'cmt_ask_open',
              inbox_item_id: 'inb_324_open',
              question: '确认本轮迁移在哪个存储引擎上执行？',
              options: [
                {
                  id: 'opt_1',
                  label: 'SQLite WAL 单写多读',
                  description: '零外部依赖，支持 BEGIN IMMEDIATE 原子 Outbox',
                  recommended: true,
                },
                {
                  id: 'opt_2',
                  label: '内存临时库',
                  description: '仅用于单测沙箱回归',
                  recommended: false,
                },
              ],
              recommended: 'opt_1',
              state: 'open',
              multi_select: false,
              created_at: NOW,
            },
          }),
        ],
        children: [],
        comments: {
          wi_324_ask: [
            {
              id: 'cmt_ask_old',
              item_id: 'wi_324_ask',
              author_kind: 'bot',
              author_bot_id: SEED_BOT_IDS.devLead,
              kind: 'ask',
              body: '',
              ask: {
                comment_id: 'cmt_ask_old',
                inbox_item_id: 'inb_324_old',
                question: '是否先备份旧表快照？',
                options: [{ id: 'opt_1', label: '是', recommended: true }],
                state: 'answered',
                multi_select: false,
                created_at: '2026-12-20T07:50:00.000Z',
              },
              created_at: '2026-12-20T07:50:00.000Z',
            },
            {
              id: 'cmt_ans_old',
              item_id: 'wi_324_ask',
              author_kind: 'user',
              kind: 'answer',
              body: '是 — 已完成快照归档',
              reply_to_comment_id: 'cmt_ask_old',
              reply_to_question: '是否先备份旧表快照？',
              created_at: '2026-12-20T07:52:00.000Z',
            },
            {
              id: 'cmt_ask_superseded',
              item_id: 'wi_324_ask',
              author_kind: 'bot',
              author_bot_id: SEED_BOT_IDS.devLead,
              kind: 'ask',
              body: '',
              ask: {
                comment_id: 'cmt_ask_superseded',
                inbox_item_id: 'inb_324_sup',
                question: '旧版连接池参数确认',
                options: [],
                state: 'superseded',
                multi_select: false,
                created_at: '2026-12-20T07:55:00.000Z',
              },
              created_at: '2026-12-20T07:55:00.000Z',
            },
            {
              id: 'cmt_ask_open',
              item_id: 'wi_324_ask',
              author_kind: 'bot',
              author_bot_id: SEED_BOT_IDS.devLead,
              kind: 'ask',
              body: '已完成迁移脚本干跑验证。',
              ask: {
                comment_id: 'cmt_ask_open',
                inbox_item_id: 'inb_324_open',
                question: '确认本轮迁移在哪个存储引擎上执行？',
                options: [
                  {
                    id: 'opt_1',
                    label: 'SQLite WAL 单写多读',
                    description: '零外部依赖，支持 BEGIN IMMEDIATE 原子 Outbox',
                    recommended: true,
                  },
                  {
                    id: 'opt_2',
                    label: '内存临时库',
                    description: '仅用于单测沙箱回归',
                    recommended: false,
                  },
                ],
                recommended: 'opt_1',
                state: 'open',
                multi_select: false,
                created_at: NOW,
              },
              created_at: NOW,
            },
          ],
        },
      });
    },
  },
};

/** 12. 开放式无预设选项提问（options: []，引导聚焦唯一吸底输入框或附件作答） */
export const ItemDetailOpenEndedAsk: Story = {
  args: {
    initialSelectedId: 'wi_324_open_ended',
    setup: (backend) => {
      seedStoryBackend(backend, {
        items: [
          makeItem({
            id: 'wi_324_open_ended',
            status: 'needs_you',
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
        comments: {
          wi_324_open_ended: [
            {
              id: 'cmt_open_ended',
              item_id: 'wi_324_open_ended',
              author_kind: 'bot',
              author_bot_id: SEED_BOT_IDS.devLead,
              kind: 'ask',
              body: '请提供期望的正式发版版本号或上传验收截图。',
              ask: {
                comment_id: 'cmt_open_ended',
                inbox_item_id: 'inb_open_ended',
                question: '正式版 Release Tag 命名是什么？',
                options: [],
                state: 'open',
                multi_select: false,
                created_at: NOW,
              },
              created_at: NOW,
            },
          ],
        },
      });
    },
  },
};

/** 13. 多选复选框提问 + 超长无空格串防横向撑爆验证（Storybook 双主题 + axe） */
export const ItemDetailMultiSelectAndLongStringAsk: Story = {
  args: {
    initialSelectedId: 'wi_378_multi',
    setup: (backend) => {
      const longToken = 'x'.repeat(210);
      seedStoryBackend(backend, {
        items: [
          makeItem({
            id: 'wi_378_multi',
            title: '多选门禁与超长串折行验收',
            status: 'needs_you',
            pending_inbox_count: 1,
            pending_inbox_ids: ['inb_378_multi'],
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
        comments: {
          wi_378_multi: [
            {
              id: 'cmt_multi_378',
              item_id: 'wi_378_multi',
              author_kind: 'bot',
              author_bot_id: SEED_BOT_IDS.devLead,
              kind: 'ask',
              body: `超长无空格备注验证：${longToken}`,
              ask: {
                comment_id: 'cmt_multi_378',
                inbox_item_id: 'inb_378_multi',
                question: `请选择首批需要启用的验证平台（可多选）_${longToken.slice(0, 80)}`,
                options: [
                  {
                    id: 'opt_1',
                    label: 'macOS Apple Silicon',
                    description: '本地编译 + 真实双二进制探针回归',
                    recommended: true,
                  },
                  {
                    id: 'opt_2',
                    label: 'Windows x64',
                    description: `跨平台安全边界校验_${longToken.slice(0, 72)}`,
                    recommended: false,
                  },
                  {
                    id: 'opt_3',
                    label: 'Linux Headless CI',
                    description: '自动化门禁与并发竞态回归',
                    recommended: false,
                  },
                ],
                recommended: 'opt_1',
                state: 'open',
                multi_select: true,
                created_at: NOW,
              },
              created_at: NOW,
            },
          ],
        },
      });
    },
  },
};
