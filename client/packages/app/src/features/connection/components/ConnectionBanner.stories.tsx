import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect, type ReactNode } from 'react';

import { ConnectionBanner } from './ConnectionBanner';

import {
  type ConnectionView,
  patchConnectionState,
  subscribeConnection,
} from '@/store/connection';

function ConnectionSeed({
  connection,
  emptyHint,
  children,
}: {
  connection: ConnectionView;
  emptyHint?: string;
  children: ReactNode;
}) {
  useEffect(() => {
    patchConnectionState({ connection });
    return subscribeConnection((state) => {
      if (state.connection !== connection) {
        patchConnectionState({ connection });
      }
    });
  }, [connection]);

  return (
    <div className="flex flex-col overflow-hidden rounded-md border border-border bg-background">
      {children}
      <div className="px-4 py-3 text-xs text-muted-foreground">
        {emptyHint ?? '会话内容照常显示，等待连接恢复。'}
      </div>
    </div>
  );
}

const baseConnection: ConnectionView = {
  phase: 'offline',
  reason: 'network',
  error: null,
  attempt: 1,
  retryIn: 5000,
  nextRetryAt: null,
  everLive: true,
  health: null,
};

const meta = {
  title: 'Connection/ConnectionBanner',
  component: ConnectionBanner,
  decorators: [(Story) => <div className="w-[640px]">{Story()}</div>],
} satisfies Meta<typeof ConnectionBanner>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 默认态：已连通过后网络断开，展示倒计时与立即重试按钮。 */
export const Default: Story = {
  render: () => (
    <ConnectionSeed connection={baseConnection}>
      <ConnectionBanner />
    </ConnectionSeed>
  ),
};

/** 空态：连接处于正常在线状态，横幅不渲染。 */
export const Empty: Story = {
  render: () => (
    <ConnectionSeed
      connection={{
        ...baseConnection,
        phase: 'live',
        reason: null,
        retryIn: null,
      }}
      emptyHint="连接正常，断线横幅处于隐藏状态。"
    >
      <ConnectionBanner />
    </ConnectionSeed>
  ),
};

/** 加载/重连态：倒计时归零，正在发起重连。 */
export const Loading: Story = {
  render: () => (
    <ConnectionSeed connection={{ ...baseConnection, retryIn: 0 }}>
      <ConnectionBanner />
    </ConnectionSeed>
  ),
};

/** 异常态：服务返回 503 暂时不可用。 */
export const Error: Story = {
  render: () => (
    <ConnectionSeed
      connection={{
        ...baseConnection,
        reason: 'unavailable',
        attempt: 4,
        retryIn: 12000,
      }}
    >
      <ConnectionBanner />
    </ConnectionSeed>
  ),
};

/** 溢出与窄屏边界：窄宽度下提示文案省略截断，操作按钮保持不换行。 */
export const Overflow: Story = {
  decorators: [(Story) => <div className="w-[300px]">{Story()}</div>],
  render: () => (
    <ConnectionSeed
      connection={{
        ...baseConnection,
        reason: 'unavailable',
        retryIn: 30000,
      }}
    >
      <ConnectionBanner />
    </ConnectionSeed>
  ),
};
