import type { Meta, StoryObj } from '@storybook/react-vite';

import { ActivityView } from './ActivityView';
import { StoryShell } from './StoryShell';

const meta = {
  title: 'Activity/ActivityView',
  component: ActivityView,
  args: {
    tab: 'runs',
  },
  parameters: { layout: 'fullscreen' },
  decorators: [
    (Story) => (
      <div className="flex h-[680px] flex-col">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof ActivityView>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 默认：任务页签，包含进行中的任务与最近完成的任务。 */
export const Default: Story = {
  decorators: [
    (Story) => (
      <StoryShell
        setup={(backend) => {
          const s1 = backend.createSession({ title: '整理待办' });
          const s2 = backend.createSession({ title: '写周报' });
          backend.startRun(s1.id);
          backend.deliverEvent(s1.id, 'owner.message', '整理一下今天的工作');
          backend.startRun(s2.id);
          backend.endRun(s2.id, 'completed');
        }}
      >
        <Story />
      </StoryShell>
    ),
  ],
};

/** 空态：当前页签没有任何记录。 */
export const Empty: Story = {
  decorators: [
    (Story) => (
      <StoryShell>
        <Story />
      </StoryShell>
    ),
  ],
};

/** 加载态：显示骨架占位。 */
export const Loading: Story = {
  decorators: [
    (Story) => (
      <StoryShell hangPath="/v1/runs">
        <Story />
      </StoryShell>
    ),
  ],
};

/** 异常态：读取失败提示与重试按钮。 */
export const Error: Story = {
  decorators: [
    (Story) => (
      <StoryShell
        setup={(backend) => {
          backend.failNext((req) => req.path === '/v1/runs', {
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

/** 溢出态：大量运行记录、超长会话名与分页加载更多。 */
export const Overflow: Story = {
  decorators: [
    (Story) => (
      <StoryShell
        setup={(backend) => {
          for (let i = 0; i < 24; i += 1) {
            const s = backend.createSession({
              title: `超长会话标题示例 #${i + 1}：自动化构建与回归检查流水线汇总报告`,
            });
            backend.startRun(s.id);
            backend.deliverEvent(s.id, 'owner.message', `task ${i + 1}`);
            if (i > 1) {
              backend.endRun(
                s.id,
                i % 4 === 0 ? 'failed' : 'completed',
                i % 4 === 0
                  ? {
                      code: 'M1001',
                      message:
                        '上游模型网关超时：连续三次重试后仍未收到完整响应体，请稍后再试',
                    }
                  : undefined,
              );
            }
          }
        }}
      >
        <Story />
      </StoryShell>
    ),
  ],
};
