import type { Meta, StoryObj } from '@storybook/react-vite';

import { StatusBadge } from './StatusBadge';

import type { ApprovalStatus } from '@/lib/api';

const ALL_STATUSES: readonly ApprovalStatus[] = [
  'pending',
  'allowed',
  'executing',
  'executed',
  'denied',
  'failed',
  'uncertain',
];

const meta = {
  title: 'Approvals/StatusBadge',
  component: StatusBadge,
  args: {
    status: 'pending',
  },
} satisfies Meta<typeof StatusBadge>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 默认：等你回答。 */
export const Default: Story = {};

/** 空/未执行态：已拒绝。 */
export const Empty: Story = {
  args: {
    status: 'denied',
  },
};

/** 进行中：执行中带呼吸点。 */
export const Loading: Story = {
  args: {
    status: 'executing',
  },
};

/** 异常态：执行失败。 */
export const Error: Story = {
  args: {
    status: 'failed',
  },
};

/** 边界与全状态矩阵：窄容器下全部 7 种审批状态换行展示。 */
export const Overflow: Story = {
  render: () => (
    <div className="flex w-[220px] flex-wrap items-center gap-3 rounded-md border border-border p-3">
      {ALL_STATUSES.map((status) => (
        <StatusBadge key={status} status={status} />
      ))}
    </div>
  ),
};
