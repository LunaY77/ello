import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { ContextPopover } from './ContextPopover';

const meta = {
  title: 'Session/ContextPopover',
  component: ContextPopover,
  args: {
    ctxTokens: 52.8,
    ctxPrevTokens: 47.5,
    running: false,
    onCompact: fn(),
    defaultOpen: true,
  },
  decorators: [
    (Story) => (
      <div className="flex h-[320px] w-[360px] items-end justify-end p-4">
        {Story()}
      </div>
    ),
  ],
} satisfies Meta<typeof ContextPopover>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 空闲态：展示 7 行上下文构成明细与「压缩历史」按钮。 */
export const Idle: Story = {};

/** 运行 / 流式态：展示上一条估算值与简洁说明，无 7 行明细。 */
export const Running: Story = {
  args: {
    running: true,
  },
};

/** 高水位态（>= 60%）：进度环与进度条切换为警示色。 */
export const HotUsage: Story = {
  args: {
    ctxTokens: 684.2,
    ctxPrevTokens: 640.0,
    running: false,
  },
};

/** 压缩进行中：按钮禁用防重复提交。 */
export const Compacting: Story = {
  args: {
    compacting: true,
  },
};
