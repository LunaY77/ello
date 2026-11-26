import type { Meta, StoryObj } from '@storybook/react-vite';

import { ApprovalItem } from './ApprovalItem';

import type { Approval } from '@/lib/api';

const NOW = Date.parse('2026-11-26T08:00:00.000Z');

function makeApproval(overrides: Partial<Approval> = {}): Approval {
  return {
    id: 12,
    session_id: 's-repo-cleanup',
    session_title: '整理仓库',
    call_id: 'call_12',
    tool: 'bash',
    summary: 'git status --short',
    arguments: JSON.stringify({
      command: 'git status --short',
      timeout: 120,
    }),
    status: 'pending',
    decided_via: null,
    result: null,
    created_at: '2026-11-26T07:57:00.000Z',
    updated_at: '2026-11-26T07:57:00.000Z',
    ...overrides,
  };
}

const meta = {
  title: 'Approvals/ApprovalItem',
  component: ApprovalItem,
  args: {
    approval: makeApproval(),
    now: NOW,
  },
  decorators: [
    (Story) => (
      <div className="w-[680px]">
        <ul className="list-none p-0">
          <Story />
        </ul>
      </div>
    ),
  ],
} satisfies Meta<typeof ApprovalItem>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 默认：待审批的审批卡片。 */
export const Default: Story = {};

/** 空输出态：已执行且无输出、未命名会话。 */
export const Empty: Story = {
  args: {
    approval: makeApproval({
      id: 11,
      session_title: null,
      status: 'executed',
      decided_via: 'app',
      updated_at: '2026-11-26T07:58:00.000Z',
      result: '',
    }),
  },
};

/** 执行中态：已同意并正在执行。 */
export const Loading: Story = {
  args: {
    approval: makeApproval({
      id: 13,
      status: 'executing',
      decided_via: 'feishu',
      updated_at: '2026-11-26T07:59:00.000Z',
    }),
  },
};

/** 异常态：执行失败带错误边框与原因。 */
export const Error: Story = {
  args: {
    approval: makeApproval({
      id: 14,
      tool: 'edit',
      arguments: JSON.stringify({
        file_path: '/etc/hosts',
        old_string: '127.0.0.1 localhost',
        new_string: '127.0.0.1 localhost app.local',
      }),
      status: 'failed',
      decided_via: 'app',
      updated_at: '2026-11-26T07:56:00.000Z',
      result: 'PermissionError: [Errno 13] Permission denied: /etc/hosts',
    }),
  },
};

/** 溢出态：超长会话标题、超长多行命令与窄容器。 */
export const Overflow: Story = {
  args: {
    approval: makeApproval({
      id: 1024,
      session_title:
        '这是一个非常长的会话标题用来验证顶部元信息栏和标题截断行为是否正常不会撑破卡片布局',
      arguments: JSON.stringify({
        command: Array.from(
          { length: 14 },
          (_, index) =>
            `find ./packages -name "*.ts" -exec echo "checking_${index}_with_very_long_argument_segment" {} +`,
        ).join('\n'),
        run_in_background: true,
      }),
      decided_via: null,
    }),
  },
};
