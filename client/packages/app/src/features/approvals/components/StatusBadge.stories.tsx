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

/** 全状态矩阵：窄容器下全部 5 种审批状态换行展示。 */
export const AllStatuses: Story = {
  render: () => (
    <div className="flex w-[220px] flex-wrap items-center gap-3 rounded-md border border-border p-3">
      {ALL_STATUSES.map((status) => (
        <StatusBadge key={status} status={status} />
      ))}
    </div>
  ),
};
