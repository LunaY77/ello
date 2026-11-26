import type { Meta, StoryObj } from '@storybook/react-vite';

import { RunsPanel } from './RunsPanel';
import { StoryShell } from './StoryShell';

const meta = {
  title: 'Activity/RunsPanel',
  component: RunsPanel,
  decorators: [
    (Story) => (
      <div className="flex w-[680px] flex-col gap-6">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof RunsPanel>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 默认：运行中、委派子会话、已完成与失败的运行。 */
export const Default: Story = {
  decorators: [
    (Story) => (
      <StoryShell
        setup={(backend) => {
          const busy = backend.createSession({ title: '整理待办' });
          const done = backend.createSession({ title: '核对报销单' });
          const broken = backend.createSession({ title: '写周报' });
          backend.startRun(busy.id);
          backend.deliverEvent(busy.id, 'owner.message', '整理一下');
          backend.startRun(done.id);
          backend.deliverEvent(done.id, 'feishu.message', '核对报销');
          backend.endRun(done.id, 'completed');
          backend.startRun(broken.id);
          backend.deliverEvent(broken.id, 'timer.due', '生成周报');
          backend.endRun(broken.id, 'failed', {
            code: 'M1001',
            message: '模型来源不可用',
          });
        }}
      >
        <Story />
      </StoryShell>
    ),
  ],
};

/** 空态：没有正在运行和最近的运行。 */
export const Empty: Story = {
  decorators: [
    (Story) => (
      <StoryShell>
        <Story />
      </StoryShell>
    ),
  ],
};

/** 加载态：骨架占位。 */
export const Loading: Story = {
  decorators: [
    (Story) => (
      <StoryShell hangPath="/v1/runs">
        <Story />
      </StoryShell>
    ),
  ],
};

/** 异常态：读取运行失败与重试。 */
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

/** 溢出态：窄容器下超长标题、多触发源、超长错误与加载更多。 */
export const Overflow: Story = {
  decorators: [
    (Story) => (
      <div className="flex w-[440px] flex-col gap-6">
        <StoryShell
          setup={(backend) => {
            for (let i = 0; i < 24; i += 1) {
              const s = backend.createSession({
                title: `超长运行任务标题 #${i + 1}：跨模块依赖分析与自动化测试报告生成任务`,
              });
              backend.startRun(s.id);
              backend.deliverEvent(s.id, 'owner.message', 'a');
              backend.deliverEvent(s.id, 'feishu.message', 'b');
              if (i >= 2) {
                backend.endRun(
                  s.id,
                  i % 3 === 0 ? 'failed' : 'completed',
                  i % 3 === 0
                    ? {
                        code: 'C1003',
                        message:
                          'Rate limited by upstream provider (429): retry-after=30s; please check quota.',
                      }
                    : undefined,
                );
              }
            }
          }}
        >
          <Story />
        </StoryShell>
      </div>
    ),
  ],
};
