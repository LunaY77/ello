import type { Meta, StoryObj } from '@storybook/react-vite';

import { ApprovalsView } from './ApprovalsView';
import { StoryShell } from './StoryShell';

const meta = {
  title: 'Approvals/ApprovalsView',
  component: ApprovalsView,
  parameters: { layout: 'fullscreen' },
  decorators: [
    (Story) => (
      <div className="flex h-[680px] flex-col">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof ApprovalsView>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 默认：包含待回答审批与已回答历史。 */
export const Default: Story = {
  decorators: [
    (Story) => (
      <StoryShell
        setup={(backend) => {
          const s1 = backend.createSession({ title: '整理仓库' });
          const s2 = backend.createSession({ title: '修改配置' });
          backend.approvals.add({
            sessionId: s1.id,
            tool: 'bash',
            arguments: { command: 'git push origin main', timeout: 120 },
          });
          backend.approvals.add({
            sessionId: s2.id,
            tool: 'edit',
            arguments: {
              file_path: 'config.toml',
              old_string: 'mode = "ask"',
              new_string: 'mode = "auto"',
            },
          });
          const a3 = backend.approvals.add({
            sessionId: s1.id,
            tool: 'write',
            arguments: { file_path: 'notes.md', content: '# 待办\n- 核对版本' },
          });
          backend.approvals.answer(a3.id, true, 'app');
          backend.approvals.startExecuting(a3.id);
          backend.approvals.finish(a3.id, '已写入 14 字节');

          const a4 = backend.approvals.add({
            sessionId: s2.id,
            tool: 'bash',
            arguments: { command: 'rm -rf dist' },
          });
          backend.approvals.answer(a4.id, false, 'feishu');
        }}
      >
        <Story />
      </StoryShell>
    ),
  ],
};

/** 空态：没有待回答和历史审批。 */
export const Empty: Story = {
  decorators: [
    (Story) => (
      <StoryShell>
        <Story />
      </StoryShell>
    ),
  ],
};

/** 加载态：待回答与历史区域显示骨架屏。 */
export const Loading: Story = {
  decorators: [
    (Story) => (
      <StoryShell hangPath="/v1/approvals">
        <Story />
      </StoryShell>
    ),
  ],
};

/** 异常态：读取审批列表失败并展示重试按钮。 */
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

/** 溢出态：大量待回答与分页历史，包含“加载更多”和超长命令折叠。 */
export const Overflow: Story = {
  decorators: [
    (Story) => (
      <StoryShell
        setup={(backend) => {
          const longSession = backend.createSession({
            title:
              '超长会话标题：季度财务核对与自动化脚本归档检查任务（2026-Q4）',
          });
          for (let i = 0; i < 4; i += 1) {
            backend.approvals.add({
              sessionId: longSession.id,
              tool: 'bash',
              arguments: {
                command: Array.from(
                  { length: 12 },
                  (_, line) =>
                    `echo "batch_${i + 1}_line_${line + 1}: verifying long command line wrapping in approvals view"`,
                ).join('\n'),
                run_in_background: i % 2 === 0,
              },
            });
          }
          for (let i = 0; i < 24; i += 1) {
            const item = backend.approvals.add({
              sessionId: longSession.id,
              tool: 'bash',
              arguments: { command: `ls -la ./archive/part-${i + 1}` },
            });
            backend.approvals.answer(item.id, true, 'app');
            backend.approvals.startExecuting(item.id);
            if (i % 5 === 0) {
              backend.approvals.fail(item.id, 'exit code 1: permission denied');
            } else {
              backend.approvals.finish(item.id, `ok #${i + 1}`);
            }
          }
        }}
      >
        <Story />
      </StoryShell>
    ),
  ],
};
