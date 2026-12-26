import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect, type ReactNode } from 'react';

import { NewSessionView } from './NewSessionView';

import { ConnectionProvider, type Credentials } from '@/features/connection';
import {
  type ConnectionView,
  type Outgoing,
  patchConnectionState,
  subscribeConnection,
} from '@/store/connection';

const liveConnection: ConnectionView = {
  phase: 'live',
  reason: null,
  error: null,
  attempt: 0,
  retryIn: null,
  nextRetryAt: null,
  everLive: true,
  health: null,
};

const disconnectedCredentials: Credentials = {
  localAvailable: false,
  load: () => Promise.resolve(null),
  save: () => Promise.resolve(),
  clear: () => Promise.resolve(),
};

function NewSessionSeed({
  outgoing = {},
  connection = liveConnection,
  disconnected = false,
  children,
}: {
  outgoing?: Record<string, Outgoing>;
  connection?: ConnectionView;
  disconnected?: boolean;
  children: ReactNode;
}) {
  useEffect(() => {
    patchConnectionState({ outgoing, connection });
    return subscribeConnection((state) => {
      if (state.connection !== connection || state.outgoing !== outgoing) {
        patchConnectionState({ outgoing, connection });
      }
    });
  }, [outgoing, connection]);

  if (disconnected) {
    return (
      <ConnectionProvider credentials={disconnectedCredentials}>
        {children}
      </ConnectionProvider>
    );
  }
  return children;
}

const meta = {
  title: 'Session/NewSessionView',
  component: NewSessionView,
  args: {},
  parameters: { layout: 'fullscreen' },
  decorators: [
    (Story) => <div className="flex h-[640px] flex-col">{Story()}</div>,
  ],
} satisfies Meta<typeof NewSessionView>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 默认态：已连接服务，显示欢迎引导与可用输入框。 */
export const Default: Story = {
  render: () => (
    <NewSessionSeed>
      <NewSessionView />
    </NewSessionSeed>
  ),
};

/** 空/未连接态：服务尚未就绪，输入框处于忙碌禁用状态。 */
export const Empty: Story = {
  render: () => (
    <NewSessionSeed disconnected>
      <NewSessionView />
    </NewSessionSeed>
  ),
};

/** 加载/发送中态：第一条消息正在发往服务等待建会话。 */
export const Loading: Story = {
  render: () => (
    <NewSessionSeed
      outgoing={{
        'c-sending': {
          clientId: 'c-sending',
          sessionId: null,
          text: '帮我梳理本周团队周报里的阻塞项',
          attachments: [],
          status: 'sending',
          inputId: null,
          error: null,
          createdAt: Date.parse('2026-11-23T08:00:10Z'),
        },
      }}
    >
      <NewSessionView />
    </NewSessionSeed>
  ),
};

/** 异常态：网络断开且第一条消息发送失败，显示断线横幅与重发入口。 */
export const Error: Story = {
  render: () => (
    <NewSessionSeed
      connection={{
        ...liveConnection,
        phase: 'offline',
        reason: 'network',
        attempt: 2,
        retryIn: 5000,
      }}
      outgoing={{
        'c-failed': {
          clientId: 'c-failed',
          sessionId: null,
          text: '明早九点提醒我提交报销单',
          attachments: [],
          status: 'failed',
          inputId: null,
          error: {
            text: '与服务的连接断开',
            code: 'common.service_unavailable',
            detail: null,
            origin: 'system',
            retryable: true,
          },
          createdAt: Date.parse('2026-11-23T08:00:10Z'),
        },
      }}
    >
      <NewSessionView />
    </NewSessionSeed>
  ),
};

/** 溢出与窄屏边界：多条长待发消息在较矮、较窄容器中滚动显示。 */
export const Overflow: Story = {
  decorators: [
    (Story) => (
      <div className="mx-auto flex h-[420px] w-[360px] flex-col border border-border">
        {Story()}
      </div>
    ),
  ],
  render: () => (
    <NewSessionSeed
      outgoing={{
        'c-1': {
          clientId: 'c-1',
          sessionId: null,
          text: '第一条长消息：请把上周所有会议纪要、飞书群里的待办事项以及邮件中未回复的客户反馈统一汇总成结构化清单。',
          attachments: [],
          status: 'failed',
          inputId: null,
          error: {
            text: '请求超时',
            code: 'common.timeout',
            detail: null,
            origin: 'system',
            retryable: true,
          },
          createdAt: Date.parse('2026-11-23T08:00:10Z'),
        },
        'c-2': {
          clientId: 'c-2',
          sessionId: null,
          text: '第二条长消息：顺便检查一下 reports/2026-11 目录下的 PDF 报表是否已经完成归档，如果有遗漏请列出文件名。',
          attachments: [],
          status: 'failed',
          inputId: null,
          error: {
            text: '请求超时',
            code: 'common.timeout',
            detail: null,
            origin: 'system',
            retryable: true,
          },
          createdAt: Date.parse('2026-11-23T08:00:20Z'),
        },
        'c-3': {
          clientId: 'c-3',
          sessionId: null,
          text: '第三条长消息：确认无误后在今天下班前同步到项目看板。',
          attachments: [],
          status: 'sending',
          inputId: null,
          error: null,
          createdAt: Date.parse('2026-11-23T08:00:30Z'),
        },
      }}
    >
      <NewSessionView />
    </NewSessionSeed>
  ),
};
