import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { InboxDecisionDetail } from './InboxDecisionDetail';

import type { InboxItem } from '@/lib/api';
import { SEED_BOT_IDS } from '@/testing/fake-seed';

const SINGLE_CHOICE_ITEM: InboxItem = {
  id: 'inb_01MA5RWV20ASRMCJQMX2WFPDW3',
  kind: 'choice',
  state: 'pending',
  bot_id: SEED_BOT_IDS.devLead,
  session_id: 's-demo',
  run_id: 'run-demo-1',
  title: '五轮增量快验已全绿（热环境已保留），是否确认终验通过并放行发布？',
  summary:
    '全部 48 项真机冒烟与视觉回归测试均已通过，Mac ARM64 构建产物与热环境均处于就绪态。',
  payload: {
    question:
      '五轮增量快验已全绿（热环境已保留），是否确认终验通过并放行发布？',
    options: [
      { id: 'ship', label: '确认终验通过并放行发布', recommended: true },
      { id: 'hold', label: '暂缓发布，继续保留热环境复测', recommended: false },
      { id: 'reject', label: '退回修复后再审', recommended: false },
    ],
  },
  resolution: null,
  args_hash: null,
  revision: 1,
  created_at: '2026-12-19T08:00:00.000Z',
  resolved_at: null,
  expires_at: null,
};

const MULTI_CHOICE_ITEM: InboxItem = {
  ...SINGLE_CHOICE_ITEM,
  id: 'inb_01MA5MULTISELECT0000000001',
  title: '本次回归验收需要同步开启哪些检查项？',
  summary: '可多选，系统将在当前工作区依次执行所选检查。',
  payload: {
    question: '本次回归验收需要同步开启哪些检查项？',
    multi_select: true,
    options: [
      { id: 'unit', label: '前端单测与类型检查', recommended: true },
      { id: 'storybook', label: 'Storybook 双主题与 axe', recommended: true },
      { id: 'electron', label: 'Electron 桌面打包联调', recommended: false },
    ],
  },
};

const RESOLVED_CHOICE_ITEM: InboxItem = {
  ...SINGLE_CHOICE_ITEM,
  id: 'inb_01MA5RESOLVED0000000000001',
  state: 'resolved',
  outcome: 'selected',
  resolution: {
    kind: 'choice',
    decision: 'selected',
    selected_option_ids: ['ship'],
    note: '热环境再保留 30 分钟便于抽检',
    decided_via: 'app',
  },
  resolved_at: '2026-12-19T08:02:00.000Z',
  revision: 2,
};

const meta = {
  title: 'WorkspacePanel/InboxDecisionDetail',
  component: InboxDecisionDetail,
  args: {
    inboxId: SINGLE_CHOICE_ITEM.id,
    itemOverride: SINGLE_CHOICE_ITEM,
    onBack: fn(),
  },
  decorators: [
    (Story) => (
      <div className="h-[560px] w-[360px] overflow-hidden rounded-[10px] border border-border bg-card">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof InboxDecisionDetail>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 待决单选态（360px 标准右栏）：无裸 inb_ ID、含推荐微签与可选补充说明框。 */
export const PendingSingleSelect: Story = {};

/** 待决多选态：支持多选项复选与补充说明提交。 */
export const PendingMultiSelect: Story = {
  args: {
    inboxId: MULTI_CHOICE_ITEM.id,
    itemOverride: MULTI_CHOICE_ITEM,
  },
};

/** 已答复只读态：原位收敛为安静单色摘要盒，不保留失效输入框/提交钮。 */
export const ResolvedSummary: Story = {
  args: {
    inboxId: RESOLVED_CHOICE_ITEM.id,
    itemOverride: RESOLVED_CHOICE_ITEM,
  },
};

/** 320px 最小右栏宽度极限测试：超长连续标识符零横向溢出（Light/Dark 自动巡检）。 */
export const Narrow320px: Story = {
  args: {
    inboxId: SINGLE_CHOICE_ITEM.id,
    itemOverride: {
      ...SINGLE_CHOICE_ITEM,
      title:
        '当并行流水线触发 RELEASE_CANDIDATE_2026_ARM64_SIGNING_CHECK 后，是否直接推进放行？',
      payload: {
        question:
          '当并行流水线触发 RELEASE_CANDIDATE_2026_ARM64_SIGNING_CHECK 后，是否直接推进放行？',
        options: [
          {
            id: 'ship',
            label: '立即放行 PRODUCTION_ARM64_DMG_BUILD 并归档热环境',
            recommended: true,
          },
          { id: 'hold', label: '暂缓并保留现场日志复核', recommended: false },
        ],
      },
    },
  },
  decorators: [
    (Story) => (
      <div className="h-[560px] w-[320px] overflow-hidden rounded-[10px] border border-border bg-card">
        <Story />
      </div>
    ),
  ],
};
