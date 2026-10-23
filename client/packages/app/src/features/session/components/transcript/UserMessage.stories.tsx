import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { UserMessage } from './UserMessage';

const entry = (content: string) => ({
  kind: 'input' as const,
  key: '1',
  seq: 1,
  source: 'user' as const,
  inputId: 'i',
  content,
  at: '2026-01-01T00:00:00Z',
});

const meta = {
  title: 'Session/UserMessage',
  component: UserMessage,
  args: { entry: entry('把 greeting.py 里的拼写错误修好'), onRewind: fn() },
  decorators: [(Story) => <div className="w-[720px]">{Story()}</div>],
} satisfies Meta<typeof UserMessage>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Short: Story = {};

/** 超过 12 行折叠，底部“展开全部”。 */
export const LongPaste: Story = {
  args: {
    entry: entry(
      Array.from(
        { length: 30 },
        (_, index) => `ERROR line ${index + 1}: connection reset by peer`,
      ).join('\n'),
    ),
  },
};
