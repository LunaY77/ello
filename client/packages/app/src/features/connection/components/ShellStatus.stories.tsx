import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect, type ReactNode } from 'react';

import { ShellStatus } from './ShellStatus';

import type { Health } from '@/lib/api';
import { useShellStore, type ConnectionView } from '@/store/shell';

function baseHealth(overrides: Partial<Health> = {}): Health {
  return {
    status: 'ok',
    version: '2.0.0',
    api_schema_version: 2,
    db_ok: true,
    draining: false,
    active_runs: 0,
    connectors_connected: 2,
    desktop_host_online: false,
    server_time: '2026-12-02T08:00:00.000Z',
    observability: {
      enabled: false,
      exporter: 'none',
      content_policy: 'metadata',
      langfuse_configured: false,
      langfuse_base_url: null,
      exported_spans: 0,
      failed_exports: 0,
      trace_url_template: null,
    },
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

/** 运行态：多个任务并发运行。 */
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
          active_runs: 3,
          connectors_connected: 2,
        }),
      }}
    >
      <ShellStatus />
    </StatusSeed>
  ),
};

/** 异常态：服务降级、数据库连接异常。 */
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
          db_ok: false,
          connectors_connected: 0,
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
          draining: true,
          active_runs: 12,
          connectors_connected: 0,
        }),
      }}
    >
      <ShellStatus />
    </StatusSeed>
  ),
};
