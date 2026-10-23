import type { Meta, StoryObj } from '@storybook/react-vite';

import { Breathing } from './Breathing';
import { STATUS_TEXT, type RunStatus } from './status-text';
import { StatusDot } from './StatusDot';

const meta = {
  title: 'Shared/StatusDot',
  component: StatusDot,
  args: { status: 'running' },
} satisfies Meta<typeof StatusDot>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Running: Story = {};

/** 空闲不显示点：只有例外才占用注意力。 */
export const AllStates: Story = {
  render: () => (
    <ul className="flex flex-col gap-2 text-sm">
      {(Object.keys(STATUS_TEXT) as RunStatus[]).map((status) => (
        <li key={status} className="flex items-center gap-2">
          <StatusDot status={status} />
          <span>{STATUS_TEXT[status] || '空闲（不显示）'}</span>
        </li>
      ))}
      <li className="flex items-center gap-2">
        <Breathing label="正在工作" />
        <span>正在工作的统一符号</span>
      </li>
    </ul>
  ),
};
