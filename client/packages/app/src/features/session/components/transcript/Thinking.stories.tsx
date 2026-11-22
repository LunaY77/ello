import type { Meta, StoryObj } from '@storybook/react-vite';

import { Thinking } from './Thinking';

const meta = {
  title: 'Session/Thinking',
  component: Thinking,
  args: {
    sessionId: 's',
    stepKey: 'k',
    text: '主人想知道为什么登录后立即掉线。先看 session.py 的过期判断，再看 refresh 的签名校验。',
  },
  decorators: [(Story) => <div className="w-[720px]">{Story()}</div>],
} satisfies Meta<typeof Thinking>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 折叠：一行预览。 */
export const Collapsed: Story = {};
