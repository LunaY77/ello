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
  decorators: [
    (Story) => <div className="w-full max-w-[640px]">{Story()}</div>,
  ],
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
            code: 'common.internal_error',
          });
          backend.failNext((req) => req.path.startsWith('/v1/inbox'), {
            status: 500,
            code: 'common.internal_error',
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
      <div className="w-[360px]">
        <StoryShell
          setup={(backend) => {
            const session = backend.addSession({ title: '长命令测试' });
            const longCmd = Array.from(
              { length: 14 },
              (_, index) =>
                `curl -sS --header "X-Trace-Id: trace_2026_batch5_${index}" https://api.example.com/v1/items/${index}?expand=metadata,audit | jq '.data.records[].summary'`,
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

/** 恶意外部 CSS 覆写主题变量验证：.security-surface 消费 --sec-* 抗篡改。 */
export const HostileCssOverride: Story = {
  decorators: [
    (Story) => (
      <div
        style={
          {
            '--background': '#ff00ff',
            '--card': '#00ff00',
            '--foreground': '#ffff00',
            '--muted-foreground': '#00ffaa',
            '--warning': '#ff00aa',
            '--border': '#00ffff',
            '--primary': '#ff0000',
          } as React.CSSProperties
        }
        className="w-full max-w-[640px] rounded-lg p-3"
      >
        <StoryShell
          setup={(backend) => {
            const session = backend.addSession({ title: '宿主隔离校验' });
            backend.inbox.unshift({
              id: 'in-story-1',
              kind: 'cmd',
              bot_id: SEED_BOT_IDS.devLead,
              session_id: session.id,
              run_id: null,
              state: 'pending',
              outcome: null,
              title: '删除生产目录',
              summary: 'rm -rf /tmp/staging-cache',
              payload: { tool: 'bash', command: 'rm -rf /tmp/staging-cache' },
              resolution: null,
              args_hash: 'a'.repeat(64),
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

/** 永久内联已决态（单行 h-7 可展开，带 decided_via 与时间）。 */
export const ResolvedInline: Story = {
  decorators: [
    (Story) => (
      <StoryShell
        setup={(backend) => {
          const session = backend.addSession({ title: '已决审批持久化' });
          backend.inbox.unshift({
            id: 'in-story-1',
            kind: 'cmd',
            bot_id: SEED_BOT_IDS.devLead,
            session_id: session.id,
            run_id: null,
            state: 'resolved',
            outcome: 'approved',
            title: '运行数据库初始化',
            summary: 'ello-server db migrate',
            payload: { tool: 'bash', command: 'ello-server db migrate' },
            resolution: {
              kind: 'cmd',
              decision: 'allow',
              remember_scope: 'once',
              decided_via: 'app',
            },
            args_hash: 'b'.repeat(64),
            revision: 2,
            created_at: backend.stamp(),
            resolved_at: backend.stamp(),
          });
        }}
      >
        <Story />
      </StoryShell>
    ),
  ],
};

/** 标准待审批卡验证（双主题自动巡检）。 */
export const HighRiskWithArgsHash: Story = {
  decorators: [
    (Story) => (
      <div className="w-full max-w-[640px] rounded-lg bg-background p-4">
        <StoryShell
          setup={(backend) => {
            const session = backend.addSession({ title: '暗色审批' });
            backend.inbox.unshift({
              id: 'in-story-1',
              kind: 'cmd',
              bot_id: SEED_BOT_IDS.devLead,
              session_id: session.id,
              run_id: null,
              state: 'pending',
              outcome: null,
              title: '推送分支',
              summary: 'git push origin feat/91-ui-ux-batch5',
              payload: {
                tool: 'bash',
                command: 'git push origin feat/91-ui-ux-batch5',
              },
              resolution: null,
              args_hash: 'c'.repeat(64),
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

/** 三栏窄宽（260px）+ 30 字符 ULID + browser_write 长 URL 审批卡回归。 */
export const NarrowThreeColumnUlid: Story = {
  args: {
    approvalId: 'inb_01MA95K2F7V9W3X8Y4Z6ABCDEF',
    tool: 'browser_write',
    args: JSON.stringify({
      action: 'click',
      selector: '#submit-order-button',
      url: 'https://staging-checkout.example.com/orders/2026/confirm?token=preview',
    }),
  },
  decorators: [
    (Story) => (
      <div className="w-[260px] rounded-lg bg-background p-2">
        <StoryShell
          setup={(backend) => {
            const session = backend.addSession({ title: '窄屏浏览器写入审批' });
            backend.inbox.unshift({
              id: 'inb_01MA95K2F7V9W3X8Y4Z6ABCDEF',
              kind: 'browser_write',
              bot_id: SEED_BOT_IDS.devLead,
              session_id: session.id,
              run_id: null,
              state: 'pending',
              outcome: null,
              title:
                '在受管浏览器页面提交表单 https://staging-checkout.example.com/orders/2026/confirm',
              summary: 'Click #submit-order-button',
              payload: {
                browser_tab_id: 'btab_narrow_1',
                origin: 'https://staging-checkout.example.com',
                action_summary: 'Click #submit-order-button',
                action_args: { selector: '#submit-order-button' },
              },
              resolution: null,
              args_hash: 'd'.repeat(64),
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
