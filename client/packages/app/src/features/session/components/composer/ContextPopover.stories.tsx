import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { ContextPopover } from './ContextPopover';

const meta = {
  title: 'Session/ContextPopover',
  component: ContextPopover,
  args: {
    ctxTokens: 69.2,
    ctxPrevTokens: 61.4,
    running: false,
    exactBreakdown: {
      maxTokens: 1_000_000,
      totalTokens: 69_200,
      prevTotalTokens: 61_400,
      systemPromptTokens: 12_400,
      systemToolsTokens: 31_200,
      skillsTokens: 5_100,
      memoryFilesTokens: 1_500,
      messagesTokens: 19_000,
      autocompactBufferTokens: 33_000,
      freeSpaceTokens: 897_800,
    },
    onCompact: fn(),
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
    ctxTokens: 48.0,
    ctxPrevTokens: 48.0,
    exactBreakdown: {
      maxTokens: 1_000_000,
      totalTokens: 48_000,
      prevTotalTokens: 48_000,
      systemPromptTokens: 12_000,
      systemToolsTokens: 31_000,
      skillsTokens: 5_000,
      memoryFilesTokens: 0,
      messagesTokens: 0,
      autocompactBufferTokens: 33_000,
      freeSpaceTokens: 919_000,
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
    ctxTokens: 684.2,
    ctxPrevTokens: 640.0,
    running: false,
    exactBreakdown: {
      maxTokens: 1_000_000,
      totalTokens: 684_200,
      prevTotalTokens: 640_000,
      systemPromptTokens: 14_200,
      systemToolsTokens: 31_000,
      skillsTokens: 8_000,
      memoryFilesTokens: 11_000,
      messagesTokens: 620_000,
      autocompactBufferTokens: 33_000,
      freeSpaceTokens: 282_800,
    },
  },
};

/** Overflow / Compacting（极限满载 96.7% + 压缩中防重入禁用态）。 */
export const OverflowCompacting: Story = {
  args: {
    ctxTokens: 967.0,
    ctxPrevTokens: 950.0,
    compacting: true,
    exactBreakdown: {
      maxTokens: 1_000_000,
      totalTokens: 967_000,
      prevTotalTokens: 950_000,
      systemPromptTokens: 14_000,
      systemToolsTokens: 31_000,
      skillsTokens: 12_000,
      memoryFilesTokens: 10_000,
      messagesTokens: 900_000,
      autocompactBufferTokens: 33_000,
      freeSpaceTokens: 0,
    },
  },
};
