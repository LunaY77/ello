import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect, type ReactNode } from 'react';

import { ShellStatus } from './ShellStatus';

import type { Health } from '@/lib/api';
import { usePrefsStore } from '@/store/prefs';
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
  dndEnabled = false,
  children,
}: {
  connection: ConnectionView;
  dndEnabled?: boolean;
  children: ReactNode;
}) {
  useEffect(() => {
    useShellStore.setState({ connection });
    usePrefsStore.getState().setDnd({ enabled: dndEnabled });
    return () => {
      usePrefsStore.getState().setDnd({ enabled: false });
    };
  }, [connection, dndEnabled]);

  return children;
}

const meta = {
  title: 'Connection/ShellStatus',
  component: ShellStatus,
  decorators: [
    (Story) => (
      <div className="w-full max-w-[760px] border border-border bg-background pt-8">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof ShellStatus>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 默认态：24px 底部状态栏，配额 4%，服务在线。 */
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
      <ShellStatus quotaPercentOverride={4} />
    </StatusSeed>
  ),
};

/** 断连态：未连接 + 重试入口 + 配额未知 `--`。 */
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
      <ShellStatus quotaPercentOverride={null} />
    </StatusSeed>
  ),
};

/** 运行态：3 个任务运行中 + 配额 92% 琥珀预警。 */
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
        health: baseHealth({ active_runs: 3 }),
      }}
    >
      <ShellStatus quotaPercentOverride={92} runningCountOverride={3} />
    </StatusSeed>
  ),
};

/** 异常与配额耗尽态：100% Limit reached + 服务降级 + 素色 DND 开启。 */
export const Error: Story = {
  render: () => (
    <StatusSeed
      dndEnabled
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
      <ShellStatus quotaPercentOverride={100} />
    </StatusSeed>
  ),
};

/** 最坏窄屏溢出边界：320px 下横向不换行不裁切。 */
export const Overflow: Story = {
  decorators: [
    (Story) => (
      <div className="w-[320px] border border-border bg-background pt-8">
        <Story />
      </div>
    ),
  ],
  render: () => (
    <StatusSeed
      dndEnabled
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
      <ShellStatus quotaPercentOverride={100} runningCountOverride={12} />
    </StatusSeed>
  ),
};
