import type { Meta, StoryObj } from '@storybook/react-vite';

import { AsyncState } from './AsyncState';

const meta: Meta<typeof AsyncState> = {
  title: 'Shared/AsyncState',
  component: AsyncState,
  args: {
    what: '运行记录',
    onRetry: () => {},
    children: (
      <div className="rounded-lg border border-border px-3 py-2 text-sm">
        已有 3 条运行记录
      </div>
    ),
  },
};

export default meta;
type Story = StoryObj<typeof AsyncState>;

export const Default: Story = {
  args: {
    status: 'ready',
    hasContent: true,
  },
};

export const Loading: Story = {
  args: {
    status: 'loading',
    hasContent: false,
  },
};

export const Empty: Story = {
  args: {
    status: 'ready',
    hasContent: false,
    empty: '暂时没有运行记录。',
  },
};

export const ErrorState: Story = {
  args: {
    status: 'error',
    hasContent: false,
    error: {
      text: '连接服务超时',
      detail: null,
      code: 'common.timeout',
      origin: 'system',
      retryable: true,
    },
  },
};

export const RefreshErrorWithContent: Story = {
  args: {
    status: 'error',
    hasContent: true,
    error: {
      text: '刷新失败',
      detail: null,
      code: 'common.service_unavailable',
      origin: 'system',
      retryable: true,
    },
  },
};
