import type { Meta, StoryObj } from '@storybook/react-vite';

import { ApprovalCallCard } from './ApprovalCallCard';
import { StoryShell } from './StoryShell';

import { SEED_BOT_IDS } from '@/testing/fake-backend';

const DEFAULT_ARGS = JSON.stringify({
  command: 'git push origin main',
  timeout: 120,
});

const meta = {
  title: 'Approvals/ApprovalCallCard',
  component: ApprovalCallCard,
  args: {
    approvalId: 'in-story-1',
    tool: 'bash',
    args: DEFAULT_ARGS,
  },
  decorators: [(Story) => <div className="w-[640px]">{Story()}</div>],
} satisfies Meta<typeof ApprovalCallCard>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 默认：对话中等待批准的工具调用卡片。 */
export const Default: Story = {
  decorators: [
    (Story) => (
      <StoryShell
        setup={(backend) => {
          const session = backend.addSession({ title: '发布检查' });
          backend.inbox.unshift({
            id: 'in-story-1',
            kind: 'cmd',
            bot_id: SEED_BOT_IDS.devLead,
            session_id: session.id,
            run_id: null,
            state: 'pending',
            outcome: null,
            title: '推送 main 分支',
            summary: 'git push origin main',
            payload: { tool: 'bash', command: 'git push origin main' },
            resolution: null,
            args_hash: null,
            revision: 1,
            created_at: backend.stamp(),
            resolved_at: null,
          });
        }}
      >
        <Story />
      </StoryShell>
    ),
  ],
};

/** 空/已归档态：未在已加载审批列表里找到，提示已处理并链接到审批页。 */
export const Empty: Story = {
  args: {
    approvalId: 'in-missing-999',
  },
  decorators: [
    (Story) => (
      <StoryShell>
        <Story />
      </StoryShell>
    ),
  ],
};

/** 加载态：正在读取审批状态。 */
export const Loading: Story = {
  decorators: [
    (Story) => (
      <StoryShell hangPath="/v1/inbox">
        <Story />
      </StoryShell>
    ),
  ],
};

/** 异常态：读取审批状态失败并显示重试按钮。 */
export const Error: Story = {
  decorators: [
    (Story) => (
      <StoryShell
        setup={(backend) => {
          backend.failNext((req) => req.path.startsWith('/v1/inbox'), {
            status: 500,
            code: 'A0001',
          });
          backend.failNext((req) => req.path.startsWith('/v1/inbox'), {
            status: 500,
            code: 'A0001',
          });
        }}
      >
        <Story />
      </StoryShell>
    ),
  ],
};

/** 溢出态：窄容器 + 超长多行命令折叠。 */
export const Overflow: Story = {
  decorators: [
    (Story) => (
      <div className="w-[420px]">
        <StoryShell
          setup={(backend) => {
            const session = backend.addSession({ title: '长命令测试' });
            const longCmd = Array.from(
              { length: 14 },
              (_, index) =>
                `curl -sS https://api.example.com/v1/items/${index} | jq '.data.records[].summary'`,
            ).join('\n');
            backend.inbox.unshift({
              id: 'in-story-1',
              kind: 'cmd',
              bot_id: SEED_BOT_IDS.devLead,
              session_id: session.id,
              run_id: null,
              state: 'pending',
              outcome: null,
              title: '批量拉取 API 摘要',
              summary: longCmd.slice(0, 120),
              payload: { tool: 'bash', command: longCmd },
              resolution: null,
              args_hash: null,
              revision: 1,
              created_at: backend.stamp(),
              resolved_at: null,
            });
          }}
        >
          <Story />
        </StoryShell>
      </div>
    ),
  ],
};
