import type { Meta, StoryObj } from '@storybook/react-vite';

import { InlineChoiceCard } from './InlineChoiceCard';
import { StoryShell } from './StoryShell';

import type { InboxItem } from '@/lib/api';
import { SEED_BOT_IDS } from '@/testing/fake-backend';

const SINGLE_CHOICE_APPROVAL: InboxItem = {
  id: 'inb_01MA5RWV20ASRMCJQMX2WFPDW3',
  kind: 'choice',
  state: 'pending',
  bot_id: SEED_BOT_IDS.devLead,
  session_id: 's-demo',
  run_id: 'run-demo-1',
  title: '演示前 3 项已跑通。接下来想体验哪个功能？',
  summary: '独立 ello ask 就地决策卡',
  payload: {
    question: '演示前 3 项已跑通。接下来想体验哪个功能？',
    options: [
      { id: 'terminal', label: '内置终端', recommended: false },
      { id: 'browser', label: '受管浏览器', recommended: true },
      { id: 'mail', label: '跨 Bot 邮件协作', recommended: false },
    ],
  },
  resolution: null,
  args_hash: null,
  revision: 1,
  created_at: '2026-12-19T08:00:00.000Z',
  resolved_at: null,
  expires_at: null,
};

const MULTI_CHOICE_APPROVAL: InboxItem = {
  ...SINGLE_CHOICE_APPROVAL,
  id: 'inb_01MA5MULTISELECT0000000001',
  title: '本次回归验收需要同步开启哪些检查项？',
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

const meta = {
  title: 'Approvals/InlineChoiceCard',
  component: InlineChoiceCard,
  args: {
    approval: SINGLE_CHOICE_APPROVAL,
    title: SINGLE_CHOICE_APPROVAL.title,
  },
  decorators: [
    (Story) => (
      <div className="w-full max-w-[640px]">
        <StoryShell
          setup={(backend) => {
            backend.inbox.unshift(
              { ...SINGLE_CHOICE_APPROVAL },
              { ...MULTI_CHOICE_APPROVAL },
            );
          }}
        >
          <Story />
        </StoryShell>
      </div>
    ),
  ],
} satisfies Meta<typeof InlineChoiceCard>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 单选待决态：单色 .security-surface + 7px 琥珀圆点 + 推荐标 + 可选备注输入。 */
export const Default: Story = {};

/** 多选待决态：支持多选项切换与补充说明提交。 */
export const MultiSelect: Story = {
  args: {
    approval: MULTI_CHOICE_APPROVAL,
    title: MULTI_CHOICE_APPROVAL.title,
  },
};

/** 已答复态：原位收敛为安静单行（无无效 Open / View 按钮）。 */
export const ResolvedInline: Story = {
  args: {
    approval: {
      ...SINGLE_CHOICE_APPROVAL,
      state: 'resolved',
      resolution: {
        kind: 'choice',
        decision: 'selected',
        selected_option_ids: ['browser'],
        note: '先演示截图与批注',
      },
      resolved_at: '2026-12-19T08:02:00.000Z',
    },
    resolvedAnswer: '受管浏览器 · 先演示截图与批注',
  },
};

/** 360px 窄宽 + 真实 30 字符 ULID 极端态：ID 徽标截断/换行不挤压标题成竖排。 */
export const Narrow360pxLongUlid: Story = {
  args: {
    approval: {
      ...SINGLE_CHOICE_APPROVAL,
      id: 'inb_01MA5WQPWR7RW9HCXZ9YYB7YJF',
    },
    title: '演示前 3 项已跑通。接下来想体验哪个功能？请确认后续联调顺序',
  },
  decorators: [
    (Story) => (
      <div className="w-full max-w-[360px] rounded-lg bg-background p-3">
        <Story />
      </div>
    ),
  ],
};
