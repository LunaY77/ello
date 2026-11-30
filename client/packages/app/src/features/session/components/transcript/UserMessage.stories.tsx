import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { UserMessage } from './UserMessage';

const meta = {
  title: 'Session/UserMessage',
  component: UserMessage,
  args: {
    text: '明早 9 点提醒我给王磊回邮件',
    at: '2026-11-23T14:59:00.000Z',
    onRewind: fn(),
  },
  decorators: [(Story) => <div className="w-[720px]">{Story()}</div>],
} satisfies Meta<typeof UserMessage>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Short: Story = {};

/** 从飞书来，带文件和一条被回复的消息。 */
export const FromFeishu: Story = {
  args: {
    channel: 'feishu',
    files: ['报价.pdf'],
    carried: [
      { sentAt: '2026-11-23 09:00 +08:00', text: '早上好，今天有三件事…' },
    ],
  },
};

/** 超过 12 行折叠，底部“展开全部”。 */
export const LongPaste: Story = {
  args: {
    text: Array.from(
      { length: 30 },
      (_, index) => `ERROR line ${index + 1}: connection reset by peer`,
    ).join('\n'),
  },
};

/** 待发送状态：气泡半透明，不显示回退操作条。 */
export const Pending: Story = {
  args: {
    pending: true,
    onRewind: undefined,
    at: undefined,
  },
};
