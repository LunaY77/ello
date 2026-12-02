import type { Meta, StoryObj } from '@storybook/react-vite';

import { ApprovalItem } from './ApprovalItem';

import type { InboxItem } from '@/lib/api';
import { SEED_BOT_IDS } from '@/testing/fake-v2-seed';

const NOW = Date.parse('2026-11-26T08:00:00.000Z');

function makeInboxItem(overrides: Partial<InboxItem> = {}): InboxItem {
  return {
    id: 'in-12',
    kind: 'cmd',
    bot_id: SEED_BOT_IDS.devLead,
    session_id: 's-repo-cleanup',
    run_id: null,
    call_id: 'call_12',
    title: '整理仓库',
    summary: 'git status --short',
    payload: {
      tool: 'bash',
      arguments: JSON.stringify({
        command: 'git status --short',
        timeout: 120,
      }),
    },
    state: 'pending',
    outcome: null,
    decided_via: null,
    resolution: null,
    args_hash: null,
    revision: 1,
    created_at: '2026-11-26T07:57:00.000Z',
    resolved_at: null,
    ...overrides,
  };
}

const meta = {
  title: 'Approvals/ApprovalItem',
  component: ApprovalItem,
  args: {
    approval: makeInboxItem(),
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

/** 空输出态：已通过且无额外输出。 */
export const Empty: Story = {
  args: {
    approval: makeInboxItem({
      id: 'in-11',
      title: '',
      state: 'resolved',
      outcome: 'approved',
      decided_via: 'app',
      resolved_at: '2026-11-26T07:58:00.000Z',
    }),
  },
};

/** 已忽略态。 */
export const Loading: Story = {
  args: {
    approval: makeInboxItem({
      id: 'in-13',
      state: 'ignored',
      outcome: 'dismissed',
      decided_via: 'feishu',
      resolved_at: '2026-11-26T07:59:00.000Z',
    }),
  },
};

/** 异常/拒绝态：修改受保护文件被拒绝。 */
export const Error: Story = {
  args: {
    approval: makeInboxItem({
      id: 'in-14',
      payload: {
        tool: 'edit',
        arguments: JSON.stringify({
          file_path: '/etc/hosts',
          old_string: '127.0.0.1 localhost',
          new_string: '127.0.0.1 localhost app.local',
        }),
        result: 'PermissionError: [Errno 13] Permission denied: /etc/hosts',
      },
      state: 'rejected',
      outcome: 'denied',
      decided_via: 'app',
      resolved_at: '2026-11-26T07:56:00.000Z',
    }),
  },
};

/** 溢出态：超长会话标题、超长多行命令与窄容器。 */
export const Overflow: Story = {
  args: {
    approval: makeInboxItem({
      id: 'in-1024',
      title:
        '这是一个非常长的会话标题用来验证顶部元信息栏和标题截断行为是否正常不会撑破卡片布局',
      payload: {
        tool: 'bash',
        arguments: JSON.stringify({
          command: Array.from(
            { length: 14 },
            (_, index) =>
              `find ./packages -name "*.ts" -exec echo "checking_${index}_with_very_long_argument_segment" {} +`,
          ).join('\n'),
          run_in_background: true,
        }),
      },
      decided_via: null,
    }),
  },
};
