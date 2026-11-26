import type { Meta, StoryObj } from '@storybook/react-vite';

import { StoryShell } from './StoryShell';
import { TimersPanel } from './TimersPanel';

const meta = {
  title: 'Activity/TimersPanel',
  component: TimersPanel,
  decorators: [
    (Story) => (
      <div className="flex w-[680px] flex-col gap-6">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof TimersPanel>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 默认：包含一次性跟进与重复日程（含系统日程与暂停态）。 */
export const Default: Story = {
  decorators: [
    (Story) => (
      <StoryShell
        setup={(backend) => {
          backend.createTimer({
            kind: 'followup',
            name: null,
            prompt: '明早提醒我给王磊回邮件',
            status: 'active',
          });
          backend.createTimer({
            kind: 'schedule',
            name: '每日简报',
            prompt: '看看今天的日程，给主人发一份简报。',
            cron: '0 9 * * 1-5',
            status: 'active',
            skipped: 1,
          });
          backend.createTimer({
            kind: 'schedule',
            name: '记忆整理',
            prompt: '整理近期对话中的长期偏好。',
            cron: '0 3 * * *',
            status: 'paused',
            created_by: 'system',
          });
        }}
      >
        <Story />
      </StoryShell>
    ),
  ],
};

/** 空态：没有生效中的定时器。 */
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
      <StoryShell hangPath="/v1/timers">
        <Story />
      </StoryShell>
    ),
  ],
};

/** 异常态：读取定时器失败与重试按钮。 */
export const Error: Story = {
  decorators: [
    (Story) => (
      <StoryShell
        setup={(backend) => {
          backend.failNext((req) => req.path === '/v1/timers', {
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

/** 溢出态：窄容器下超长定时器名称、多行提示词与多条记录。 */
export const Overflow: Story = {
  decorators: [
    (Story) => (
      <div className="flex w-[440px] flex-col gap-6">
        <StoryShell
          setup={(backend) => {
            for (let i = 0; i < 4; i += 1) {
              backend.createTimer({
                kind: 'followup',
                name: null,
                prompt: `超长跟进提醒 #${i + 1}：检查所有待审批的发布单、确认测试环境的构建产物并通知相关负责人进行验收确认`,
                status: 'active',
              });
            }
            for (let i = 0; i < 4; i += 1) {
              backend.createTimer({
                kind: 'schedule',
                name: `超长日程名称 #${i + 1}：每周五晚间自动化巡检与健康度汇总`,
                prompt:
                  '第一行：拉取本周变更。\n第二行：检查所有异常日志。\n第三行：汇总成简报发到飞书群里并抄送相关同学。',
                cron: '0 18 * * 5',
                status: i % 2 === 0 ? 'active' : 'paused',
                skipped: i * 3,
              });
            }
          }}
        >
          <Story />
        </StoryShell>
      </div>
    ),
  ],
};
