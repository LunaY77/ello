import type { Meta, StoryObj } from '@storybook/react-vite';

import { AgyQuotaChip } from './AgyQuotaChip';

import type { AgyQuotaSnapshot } from '@/lib/api';

const FIXED_NOW_MS = Date.parse('2026-12-12T10:00:00.000Z');

const NORMAL_SNAPSHOT: AgyQuotaSnapshot = {
  status: 'ok',
  fetched_at: '2026-12-12T09:55:00.000Z',
  stale: false,
  error_message: null,
  most_constrained_percent: 22,
  buckets: [
    {
      id: 'gemini-weekly',
      group: 'Gemini models',
      label: 'Weekly',
      window: 'weekly',
      window_minutes: 10080,
      remaining_fraction: 0.78,
      used_percent: 22,
      resets_at: '2026-12-16T10:00:00.000Z',
    },
    {
      id: 'claude-5h',
      group: 'Claude models',
      label: '5h',
      window: '5h',
      window_minutes: 300,
      remaining_fraction: 0.92,
      used_percent: 8,
      resets_at: '2026-12-12T13:00:00.000Z',
    },
  ],
};

const meta = {
  title: 'Connection/AgyQuotaChip',
  component: AgyQuotaChip,
  args: {
    nowMsOverride: FIXED_NOW_MS,
  },
  decorators: [
    (Story) => (
      <div className="flex h-6 w-fit max-w-full items-center border border-border bg-sidebar px-2">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof AgyQuotaChip>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 正常态（<80%）：底栏 4px 进度条严格不着色（`tone="plain"`）。 */
export const Normal: Story = {
  args: {
    snapshot: NORMAL_SNAPSHOT,
  },
};

/** 预警态（80–89%）：保持底栏素色，紧跟紧凑重置倒计时。 */
export const Warning: Story = {
  args: {
    snapshot: {
      ...NORMAL_SNAPSHOT,
      most_constrained_percent: 84,
      buckets: [
        {
          id: 'gemini-5h',
          group: 'Gemini models',
          label: '5h',
          window: '5h',
          window_minutes: 300,
          remaining_fraction: 0.16,
          used_percent: 84,
          resets_at: '2026-12-12T12:30:00.000Z',
        },
        {
          id: 'claude-weekly',
          group: 'Claude models',
          label: 'Weekly',
          window: 'weekly',
          window_minutes: 10080,
          remaining_fraction: 0.55,
          used_percent: 45,
          resets_at: '2026-12-15T10:00:00.000Z',
        },
      ],
    },
  },
};

/** 紧急态（>=90%）：底栏仍保持克制无红绿灯，带倒计时提示。 */
export const Critical: Story = {
  args: {
    snapshot: {
      ...NORMAL_SNAPSHOT,
      most_constrained_percent: 96,
      buckets: [
        {
          id: 'gemini-5h',
          group: 'Gemini models',
          label: '5h',
          window: '5h',
          window_minutes: 300,
          remaining_fraction: 0.04,
          used_percent: 96,
          resets_at: '2026-12-12T10:45:00.000Z',
        },
      ],
    },
  },
};

/** 429 限流态：展示已达上限与最近重置倒计时。 */
export const RateLimited429: Story = {
  args: {
    snapshot: {
      status: 'rate_limited',
      fetched_at: '2026-12-12T09:58:00.000Z',
      stale: false,
      error_message: 'RESOURCE_EXHAUSTED',
      most_constrained_percent: 100,
      buckets: [
        {
          id: 'gemini-5h',
          group: 'Gemini models',
          label: '5h',
          window: '5h',
          window_minutes: 300,
          remaining_fraction: 0,
          used_percent: 100,
          resets_at: '2026-12-12T12:00:00.000Z',
        },
      ],
    },
  },
};

/** 过期缓存态：保留上次百分比 + 11px 灰色 `AlertTriangle`。 */
export const StaleCache: Story = {
  args: {
    snapshot: {
      ...NORMAL_SNAPSHOT,
      fetched_at: '2026-12-12T09:15:00.000Z',
      stale: true,
    },
  },
};

/** 未登录态：点击直达 Google 登录。 */
export const SignedOut: Story = {
  args: {
    snapshot: {
      status: 'missing_credentials',
      fetched_at: null,
      stale: false,
      error_message: null,
      most_constrained_percent: null,
      buckets: [],
    },
  },
};

/** 首次加载态。 */
export const Loading: Story = {
  args: {
    snapshot: null,
    loading: true,
  },
};

/** 最坏边界态：超长模型分组名在 24px 窄底栏内安全截断不撑破。 */
export const WorstCaseLongGroupNames: Story = {
  args: {
    snapshot: {
      status: 'ok',
      fetched_at: '2026-12-12T09:10:00.000Z',
      stale: true,
      error_message: null,
      most_constrained_percent: 91,
      buckets: [
        {
          id: 'long-group-1',
          group: 'Enterprise Gemini Ultra Experimental Thinking Pool models',
          label: 'Weekly',
          window: 'weekly',
          window_minutes: 10080,
          remaining_fraction: 0.09,
          used_percent: 91,
          resets_at: '2026-12-14T10:00:00.000Z',
        },
        {
          id: 'long-group-2',
          group: 'Anthropic Claude Opus Extended Enterprise Cluster models',
          label: '5h',
          window: '5h',
          window_minutes: 300,
          remaining_fraction: 0.18,
          used_percent: 82,
          resets_at: '2026-12-12T13:00:00.000Z',
        },
      ],
    },
  },
  decorators: [
    (Story) => (
      <div className="flex h-6 w-[280px] items-center overflow-hidden border border-border bg-sidebar px-2">
        <Story />
      </div>
    ),
  ],
};
