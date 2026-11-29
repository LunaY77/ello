import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect, type ReactNode } from 'react';

import { ShellStatus } from './ShellStatus';

import type { Health } from '@/lib/api';
import { useShellStore, type ConnectionView } from '@/store/shell';

function baseHealth(overrides: Partial<Health> = {}): Health {
  return {
    status: 'ok',
    version: '0.1.0',
    started_at: '2026-11-23T08:00:00.000Z',
    timezone: 'Asia/Shanghai',
    model_source: {
      source: 'file',
      ok: true,
      error: null,
      primary: 'gpt-5',
    },
    connectors: {
      feishu: {
        enabled: true,
        connected: true,
        error: null,
      },
      qq: {
        enabled: false,
        connected: false,
        error: null,
      },
    },
    counts: {
      running_runs: 0,
      pending_events: 0,
      outbox_pending: 0,
      outbox_dead: 0,
      outbox_uncertain: 0,
      approvals_pending: 0,
    },
    quiet_hours: null,
    ...overrides,
  };
}

function StatusSeed({
  connection,
  children,
}: {
  connection: ConnectionView;
  children: ReactNode;
}) {
  useEffect(() => {
    useShellStore.setState({ connection });
    return useShellStore.subscribe((state) => {
      if (state.connection !== connection) {
        useShellStore.setState({ connection });
      }
    });
  }, [connection]);

  return children;
}

const meta = {
  title: 'Connection/ShellStatus',
  component: ShellStatus,
  decorators: [
    (Story) => (
      <div className="w-[260px] rounded-md border border-border bg-sidebar p-2">
        {Story()}
      </div>
    ),
  ],
} satisfies Meta<typeof ShellStatus>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 默认态：服务在线且所有子系统正常。 */
export const Default: Story = {
  render: () => (
    <StatusSeed
      connection={{
        phase: 'live',
        reason: null,
        error: null,
        attempt: 0,
        retryIn: null,
        nextRetryAt: null,
        everLive: true,
        health: baseHealth(),
      }}
    >
      <ShellStatus />
    </StatusSeed>
  ),
};

/** 空/未连接态：尚未连上服务时显示未连接。 */
export const Empty: Story = {
  render: () => (
    <StatusSeed
      connection={{
        phase: 'offline',
        reason: 'network',
        error: null,
        attempt: 1,
        retryIn: 3000,
        nextRetryAt: null,
        everLive: false,
        health: null,
      }}
    >
      <ShellStatus />
    </StatusSeed>
  ),
};

/** 运行态：多个任务与待处理事件排队，同时处于免打扰时段。 */
export const Loading: Story = {
  render: () => (
    <StatusSeed
      connection={{
        phase: 'live',
        reason: null,
        error: null,
        attempt: 0,
        retryIn: null,
        nextRetryAt: null,
        everLive: true,
        health: baseHealth({
          counts: {
            running_runs: 2,
            pending_events: 3,
            outbox_pending: 1,
            outbox_dead: 0,
            outbox_uncertain: 0,
            approvals_pending: 0,
          },
          quiet_hours: { active: true, until: '2026-11-24T00:00:00.000Z' },
        }),
      }}
    >
      <ShellStatus />
    </StatusSeed>
  ),
};

/** 异常态：模型配置出错、飞书未连接、消息投递不确定或失败。 */
export const Error: Story = {
  render: () => (
    <StatusSeed
      connection={{
        phase: 'live',
        reason: null,
        error: null,
        attempt: 0,
        retryIn: null,
        nextRetryAt: null,
        everLive: true,
        health: baseHealth({
          status: 'degraded',
          model_source: {
            source: 'file',
            ok: false,
            error: 'A0004: models.json 解析失败',
            primary: null,
          },
          connectors: {
            feishu: {
              enabled: true,
              connected: false,
              error: 'WebSocket 握手超时',
            },
          },
          counts: {
            running_runs: 0,
            pending_events: 0,
            outbox_pending: 0,
            outbox_dead: 2,
            outbox_uncertain: 1,
            approvals_pending: 0,
          },
        }),
      }}
    >
      <ShellStatus />
    </StatusSeed>
  ),
};

/** 溢出与窄屏边界：极窄侧栏下多条告警与计数截断不撑破容器。 */
export const Overflow: Story = {
  decorators: [
    (Story) => (
      <div className="w-[180px] rounded-md border border-border bg-sidebar p-2">
        {Story()}
      </div>
    ),
  ],
  render: () => (
    <StatusSeed
      connection={{
        phase: 'live',
        reason: null,
        error: null,
        attempt: 0,
        retryIn: null,
        nextRetryAt: null,
        everLive: true,
        health: baseHealth({
          status: 'degraded',
          model_source: {
            source: 'file',
            ok: false,
            error: '配置字段缺失',
            primary: null,
          },
          connectors: {
            feishu: { enabled: true, connected: false, error: '连接断开' },
          },
          counts: {
            running_runs: 12,
            pending_events: 99,
            outbox_pending: 4,
            outbox_dead: 15,
            outbox_uncertain: 7,
            approvals_pending: 3,
          },
          quiet_hours: { active: true, until: '2026-11-24T00:00:00.000Z' },
        }),
      }}
    >
      <ShellStatus />
    </StatusSeed>
  ),
};
