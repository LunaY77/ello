import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { NeedsYouInlinePrompt } from './NeedsYouInlinePrompt';

const meta = {
  title: 'Approvals/NeedsYouInlinePrompt',
  component: NeedsYouInlinePrompt,
  args: {
    itemId: 'item-188',
    title: '请确认 PR #96 核心对话全链路第 2 轮重做方案是否直接合入 dev？',
    onOpen: fn(),
  },
  decorators: [
    (Story) => <div className="w-full max-w-[640px]">{Story()}</div>,
  ],
} satisfies Meta<typeof NeedsYouInlinePrompt>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 待决态：对话流极简单行 [Needs you] <标题> [Open]。 */
export const Default: Story = {};

/** 右栏已打开并聚焦当前决策项。 */
export const ActiveInRightPanel: Story = {
  args: {
    active: true,
  },
};

/** 已答复态：永久内联收敛为安静单行记录 + View 回查钮。 */
export const ResolvedInline: Story = {
  args: {
    resolvedAnswer: '确认方案 A，直接基于当前分支推进并提交复审',
  },
};

/** 360px 窄宽超长标题截断与零溢出（Light/Dark 自动巡检）。 */
export const WorstCase360px: Story = {
  args: {
    title:
      '当多个并行执行器同时触发 NeedsYou 且存在超长标识 CONFLICT_RESOLUTION_POLICY_2026_BATCH5 时，请确认是否统一收归右栏 ItemDetail 决策',
  },
  decorators: [
    (Story) => (
      <div className="w-full max-w-[360px] rounded-lg bg-background p-3">
        <Story />
      </div>
    ),
  ],
};
