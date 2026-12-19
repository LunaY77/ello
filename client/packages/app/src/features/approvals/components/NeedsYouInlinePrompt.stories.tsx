import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { NeedsYouInlinePrompt } from './NeedsYouInlinePrompt';

const meta = {
  title: 'Approvals/NeedsYouInlinePrompt',
  component: NeedsYouInlinePrompt,
  args: {
    inboxId: 'inb_01R5NEEDS_YOU_DEMO',
    title: '五轮增量快验已全绿（热环境已保留），是否确认终验通过并放行发布？',
    onOpen: fn(),
  },
  decorators: [
    (Story) => <div className="w-full max-w-[640px]">{Story()}</div>,
  ],
} satisfies Meta<typeof NeedsYouInlinePrompt>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 待决态：1:1 复原图 9 极简单行（7px 暖琥珀圆点 + 无胶囊 Needs you + 单行截断标题 + ↗）。 */
export const Default: Story = {};

/** 关联工作项待决态：点击打开右栏 ItemDetailView。 */
export const LinkedWorkItem: Story = {
  args: {
    itemId: 'witem_188',
    inboxId: 'inb_01LINKED_WORK_ITEM',
    title: '请确认核心对话全链路第 2 轮重做方案是否直接合入 dev？',
  },
};

/** 右栏已打开并聚焦当前决策项。 */
export const ActiveInRightPanel: Story = {
  args: {
    active: true,
  },
};

/** 已答复态：永久原位收敛为安静单行记录（✓ 已答复 · <标题> → <答案> ↗）。 */
export const ResolvedInline: Story = {
  args: {
    title: '确认本次发版目标产物',
    resolvedAnswer: '仅 Mac ARM64 DMG',
  },
};

/** 360px 窄宽超长标题截断与零溢出（Light/Dark 自动巡检）。 */
export const WorstCase360px: Story = {
  args: {
    title:
      '当多个并行执行器同时触发 NeedsYou 且存在超长标识 CONFLICT_RESOLUTION_POLICY_2026_BATCH5 时，请确认是否统一收归右栏决策详情',
  },
  decorators: [
    (Story) => (
      <div className="w-full max-w-[360px] rounded-lg bg-background p-3">
        <Story />
      </div>
    ),
  ],
};
