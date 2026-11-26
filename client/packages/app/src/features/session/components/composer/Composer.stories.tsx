import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { Composer } from './Composer';

const meta = {
  title: 'Session/Composer',
  component: Composer,
  args: {
    sessionId: 's-demo',
    history: ['把 notes.md 里本周的待办整理成清单'],
    onSubmit: fn(),
  },
  decorators: [(Story) => <div className="w-[720px] pt-8">{Story()}</div>],
} satisfies Meta<typeof Composer>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Idle: Story = {};

/** 任务执行中：输入框照常可用，新消息将并入当前任务。 */
export const Running: Story = { args: { running: true } };

/** 新会话的第一句还没有结果：发送按钮不可用。 */
export const Busy: Story = { args: { sessionId: null, busy: true } };
