import type { Meta, StoryObj } from '@storybook/react-vite';

import { ApprovalCallCard } from './ApprovalCallCard';
import { StoryShell } from './StoryShell';

const DEFAULT_ARGS = JSON.stringify({
  command: 'git push origin main',
  timeout: 120,
});

const meta = {
  title: 'Approvals/ApprovalCallCard',
  component: ApprovalCallCard,
  args: {
    approvalId: 1,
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
          const session = backend.createSession({ title: '发布检查' });
          backend.approvals.add({
            sessionId: session.id,
            tool: 'bash',
            arguments: JSON.parse(DEFAULT_ARGS) as Record<string, unknown>,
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
    approvalId: 999,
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
      <StoryShell hangPath="/v1/approvals">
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
          backend.failNext((req) => req.path === '/v1/approvals', {
            status: 500,
            code: 'A0001',
          });
          backend.failNext((req) => req.path === '/v1/approvals', {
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
            const session = backend.createSession({ title: '长命令测试' });
            backend.approvals.add({
              sessionId: session.id,
              tool: 'bash',
              arguments: {
                command: Array.from(
                  { length: 14 },
                  (_, index) =>
                    `curl -sS https://api.example.com/v1/items/${index} | jq '.data.records[].summary'`,
                ).join('\n'),
                run_in_background: true,
              },
            });
          }}
        >
          <Story />
        </StoryShell>
      </div>
    ),
  ],
};
