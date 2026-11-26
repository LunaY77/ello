import type { Meta, StoryObj } from '@storybook/react-vite';

import { MessagesPanel } from './MessagesPanel';
import { StoryShell } from './StoryShell';

const meta = {
  title: 'Activity/MessagesPanel',
  component: MessagesPanel,
  decorators: [
    (Story) => (
      <div className="flex w-[680px] flex-col gap-6">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof MessagesPanel>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 默认：包含“需要你看一眼”的不确定/失败消息与正常主动消息。 */
export const Default: Story = {
  decorators: [
    (Story) => (
      <StoryShell
        setup={(backend) => {
          const s1 = backend.createSession({ title: '每日简报' });
          const s2 = backend.createSession({ title: '报销跟进' });
          backend.addOutbox({
            session_id: s1.id,
            channel: 'feishu',
            status: 'uncertain',
            text: '早上好，今天有 3 个会议安排和 2 封待回复邮件。',
          });
          backend.addOutbox({
            session_id: s1.id,
            channel: 'app',
            status: 'sent',
            text: '昨日构建流水线全部通过，没有异常告警。',
          });
          backend.addOutbox({
            session_id: s2.id,
            channel: 'feishu',
            status: 'dead',
            error: '飞书接口返回 429：请求过于频繁，已放弃投递',
            text: '你的差旅报销单已经审批通过。',
          });
        }}
      >
        <Story />
      </StoryShell>
    ),
  ],
};

/** 空态：还没有主动消息。 */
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
      <StoryShell hangPath="/v1/outbox">
        <Story />
      </StoryShell>
    ),
  ],
};

/** 异常态：读取主动消息失败与重试。 */
export const Error: Story = {
  decorators: [
    (Story) => (
      <StoryShell
        setup={(backend) => {
          backend.failNext((req) => req.path === '/v1/outbox', {
            status: 500,
            code: 'A0001',
          });
          backend.failNext((req) => req.path === '/v1/outbox', {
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

/** 溢出态：窄容器下超长会话名、多行正文截断、多条异常与分页加载更多。 */
export const Overflow: Story = {
  decorators: [
    (Story) => (
      <div className="flex w-[440px] flex-col gap-6">
        <StoryShell
          setup={(backend) => {
            const longSession = backend.createSession({
              title: '超长会话标题：跨部门周报汇总与项目里程碑风险同步群消息',
            });
            backend.addOutbox({
              session_id: longSession.id,
              channel: 'feishu',
              status: 'uncertain',
              text: Array.from(
                { length: 6 },
                (_, idx) =>
                  `第 ${idx + 1} 段：这是一条很长的主动消息正文，用于测试 4 行截断（line-clamp-4）和窄容器下的换行与按钮排布是否正常。`,
              ).join('\n'),
            });
            for (let i = 0; i < 24; i += 1) {
              backend.addOutbox({
                session_id: longSession.id,
                channel: i % 2 === 0 ? 'app' : 'feishu',
                status: 'sent',
                text: `批量主动通知 #${i + 1}：定期巡检任务已完成，详细日志请点击右上角打开对应会话查看。`,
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
