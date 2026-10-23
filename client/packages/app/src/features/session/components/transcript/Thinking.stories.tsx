import type { Meta, StoryObj } from '@storybook/react-vite';

import { Thinking } from './Thinking';

const text =
  '用户想知道为什么登录后立即掉线。先看 session.py 的过期判断，再看 refresh 的签名校验。'.repeat(
    3,
  );

const meta = {
  title: 'Session/Thinking',
  component: Thinking,
  args: {
    sessionId: 's',
    blockKey: 'k',
    text,
    timing: { startedAt: 0, endedAt: 12_000 },
    active: false,
  },
  decorators: [(Story) => <div className="w-[720px]">{Story()}</div>],
} satisfies Meta<typeof Thinking>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 结束后折叠，显示耗时。 */
export const Done: Story = {};

/** 进行中：显示尾部 120 个字符。 */
export const Active: Story = {
  args: {
    active: true,
    timing: { startedAt: Date.now() - 8_000, endedAt: null },
  },
};
