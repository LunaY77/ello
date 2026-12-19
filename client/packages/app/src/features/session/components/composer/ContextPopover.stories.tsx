import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { ContextPopover } from './ContextPopover';

const meta = {
  title: 'Session/ContextPopover',
  component: ContextPopover,
  args: {
    ctxTokens: 69_200,
    ctxPrevTokens: 61_400,
    ctxWindow: 1_000_000,
    running: false,
    breakdown: {
      system_prompt: 12_400,
      system_tools: 31_200,
      skills: 5_100,
      memory_files: 1_500,
      messages: 19_000,
      autocompact_buffer: 33_000,
      free_space: 897_800,
      precision: 'exact',
    },
    onCompact: fn(),
    onOpenInspector: fn(),
    defaultOpen: true,
  },
  decorators: [
    (Story) => (
      <div className="flex h-[340px] w-[360px] items-end justify-end p-4">
        {Story()}
      </div>
    ),
  ],
} satisfies Meta<typeof ContextPopover>;

export default meta;
type Story = StoryObj<typeof meta>;

/** Default（空闲精确整型 7 行明细 + 内嵌 Compact 按钮）。 */
export const Default: Story = {};

/** Empty（全新空会话：0 对话消息与充裕可用空间）。 */
export const Empty: Story = {
  args: {
    ctxTokens: 48_000,
    ctxPrevTokens: 48_000,
    ctxWindow: 1_000_000,
    breakdown: {
      system_prompt: 12_000,
      system_tools: 31_000,
      skills: 5_000,
      memory_files: 0,
      messages: 0,
      autocompact_buffer: 33_000,
      free_space: 919_000,
      precision: 'exact',
    },
  },
};

/** Loading / Streaming（流式态：保留上一轮非零精确快照，绝不归零）。 */
export const LoadingStreaming: Story = {
  args: {
    running: true,
  },
};

/** Error / Hot Threshold（高水位 >= 60% 警示色 + Compact 可操作恢复）。 */
export const ErrorHotUsage: Story = {
  args: {
    ctxTokens: 684_200,
    ctxPrevTokens: 640_000,
    ctxWindow: 1_000_000,
    running: false,
    breakdown: {
      system_prompt: 14_200,
      system_tools: 31_000,
      skills: 8_000,
      memory_files: 11_000,
      messages: 620_000,
      autocompact_buffer: 33_000,
      free_space: 282_800,
      precision: 'exact',
    },
  },
};

/** Warning 92%（C16 90%–94% 琥珀警告环 `--warning-dot` + `--warning` 文字）。 */
export const Warning92Percent: Story = {
  args: {
    ctxTokens: 920_000,
    ctxPrevTokens: 905_000,
    ctxWindow: 1_000_000,
    running: false,
    breakdown: {
      system_prompt: 14_000,
      system_tools: 31_000,
      skills: 10_000,
      memory_files: 12_000,
      messages: 853_000,
      autocompact_buffer: 33_000,
      free_space: 47_000,
      precision: 'exact',
    },
  },
};

/** Overflow / Compacting（极限满载 96.7% `--destructive` + 压缩中防重入禁用态）。 */
export const OverflowCompacting: Story = {
  args: {
    ctxTokens: 967_000,
    ctxPrevTokens: 950_000,
    ctxWindow: 1_000_000,
    compacting: true,
    breakdown: {
      system_prompt: 14_000,
      system_tools: 31_000,
      skills: 12_000,
      memory_files: 10_000,
      messages: 900_000,
      autocompact_buffer: 33_000,
      free_space: 0,
      precision: 'exact',
    },
  },
};
