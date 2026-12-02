import type { Meta, StoryObj } from '@storybook/react-vite';

import type { ApprovalStatus } from '../model/status';

import { StatusBadge } from './StatusBadge';

const ALL_STATUSES: readonly ApprovalStatus[] = [
  'pending',
  'resolved',
  'rejected',
  'ignored',
  'expired',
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

/** 默认：待审批。 */
export const Default: Story = {};

/** 空/未执行态：已拒绝。 */
export const Empty: Story = {
  args: {
    status: 'rejected',
  },
};

/** 已处理态：已通过。 */
export const Loading: Story = {
  args: {
    status: 'resolved',
  },
};

/** 异常态：已过期。 */
export const Error: Story = {
  args: {
    status: 'expired',
  },
};

/** 边界与全状态矩阵：窄容器下全部 5 种 v2 审批状态换行展示。 */
export const Overflow: Story = {
  render: () => (
    <div className="flex w-[220px] flex-wrap items-center gap-3 rounded-md border border-border p-3">
      {ALL_STATUSES.map((status) => (
        <StatusBadge key={status} status={status} />
      ))}
    </div>
  ),
};
