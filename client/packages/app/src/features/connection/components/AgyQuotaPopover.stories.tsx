import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { AgyQuotaPopoverPanel } from './AgyQuotaPopover';

import type { AgyQuotaSnapshot } from '@/lib/api';

const FIXED_NOW_MS = Date.parse('2026-12-12T10:00:00.000Z');

const NORMAL_SNAPSHOT: AgyQuotaSnapshot = {
  status: 'ok',
  fetched_at: '2026-12-12T09:56:00.000Z',
  stale: false,
  error_message: null,
  most_constrained_percent: 42,
  buckets: [
    {
      id: 'gemini-5h',
      group: 'Gemini models',
      label: '5h',
      window: '5h',
      window_minutes: 300,
      remaining_fraction: 0.58,
      used_percent: 42,
      resets_at: '2026-12-12T12:15:00.000Z',
    },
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
      resets_at: '2026-12-12T13:30:00.000Z',
    },
  ],
};

const meta = {
  title: 'Connection/AgyQuotaPopover',
  component: AgyQuotaPopoverPanel,
  args: {
    nowMsOverride: FIXED_NOW_MS,
    onRefresh: fn(),
    onSignIn: fn(),
    onSwitchAccount: fn(),
    onOpenUsage: fn(),
    onOpenEngines: fn(),
  },
  decorators: [
    (Story) => (
      <div className="p-4">
        <div className="w-fit rounded-[8px] border border-border bg-popover shadow-md">
          <Story />
        </div>
      </div>
    ),
  ],
} satisfies Meta<typeof AgyQuotaPopoverPanel>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 正常态（<80%）：按模型池分组展示翠绿 6px 进度条与重置倒计时。 */
export const Normal: Story = {
  args: {
    snapshot: NORMAL_SNAPSHOT,
  },
};

/** 剩余视角：切换「剩余」展示 `100 - usedPercent`，健康色仍按已用比例判定。 */
export const RemainingMode: Story = {
  args: {
    snapshot: NORMAL_SNAPSHOT,
    initialMode: 'remaining',
  },
};

/** 预警态（80–89%）：仅 6px 进度条启用琥珀预警色，绝不大面积铺底。 */
export const Warning: Story = {
  args: {
    snapshot: {
      ...NORMAL_SNAPSHOT,
      most_constrained_percent: 85,
      buckets: [
        {
          id: 'gemini-5h',
          group: 'Gemini models',
          label: '5h',
          window: '5h',
          window_minutes: 300,
          remaining_fraction: 0.15,
          used_percent: 85,
          resets_at: '2026-12-12T11:45:00.000Z',
        },
        {
          id: 'claude-weekly',
          group: 'Claude models',
          label: 'Weekly',
          window: 'weekly',
          window_minutes: 10080,
          remaining_fraction: 0.45,
          used_percent: 55,
          resets_at: '2026-12-15T10:00:00.000Z',
        },
      ],
    },
  },
};

/** 紧急态（>=90%）：仅 6px 进度条启用红色警示。 */
export const Critical: Story = {
  args: {
    snapshot: {
      ...NORMAL_SNAPSHOT,
      most_constrained_percent: 95,
      buckets: [
        {
          id: 'gemini-5h',
          group: 'Gemini models',
          label: '5h',
          window: '5h',
          window_minutes: 300,
          remaining_fraction: 0.05,
          used_percent: 95,
          resets_at: '2026-12-12T10:35:00.000Z',
        },
        {
          id: 'gemini-weekly',
          group: 'Gemini models',
          label: 'Weekly',
          window: 'weekly',
          window_minutes: 10080,
          remaining_fraction: 0.12,
          used_percent: 88,
          resets_at: '2026-12-14T10:00:00.000Z',
        },
      ],
    },
  },
};

/** 429 限流态：顶部中性限流提示 + 保留缓存窗口倒计时。 */
export const RateLimited429: Story = {
  args: {
    snapshot: {
      status: 'rate_limited',
      fetched_at: '2026-12-12T09:59:00.000Z',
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

/** 过期缓存态：展示上次更新时间、失败提示与内联重试入口。 */
export const StaleCache: Story = {
  args: {
    snapshot: {
      ...NORMAL_SNAPSHOT,
      fetched_at: '2026-12-12T09:12:00.000Z',
      stale: true,
    },
  },
};

/** 未登录态：浮层内置「使用 Google 登录」直接入口。 */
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

/** 无订阅态：提供切换账号入口。 */
export const NoSubscription: Story = {
  args: {
    snapshot: {
      status: 'no_subscription',
      fetched_at: '2026-12-12T09:58:00.000Z',
      stale: false,
      error_message: null,
      most_constrained_percent: null,
      buckets: [],
    },
  },
};

/** 最坏边界态：超长模型分组名、超长窗口名与超长诊断文案不溢出不裁切。 */
export const WorstCaseLongGroupAndError: Story = {
  args: {
    snapshot: {
      status: 'error',
      fetched_at: '2026-12-12T08:40:00.000Z',
      stale: true,
      error_message:
        'upstream_quota_service_timeout_exceeded_after_30000ms_on_regional_antigravity_gateway_cluster_ap_northeast_1',
      most_constrained_percent: 93,
      buckets: [
        {
          id: 'worst-1',
          group:
            'Enterprise_Gemini_4_Pro_Extended_Context_1M_High_Priority_Quota_Pool_models',
          label:
            'Rolling_5_Hour_Burst_Allocation_Limit_With_Very_Long_Descriptor_Name',
          window: '5h',
          window_minutes: 300,
          remaining_fraction: 0.07,
          used_percent: 93,
          resets_at: '2026-12-12T11:20:00.000Z',
        },
        {
          id: 'worst-2',
          group:
            'Anthropic_Claude_Opus_Dedicated_Enterprise_Shared_Allocation_Pool',
          label: 'Weekly_Sustained_Throughput_Window',
          window: 'weekly',
          window_minutes: 10080,
          remaining_fraction: 0.16,
          used_percent: 84,
          resets_at: '2026-12-17T10:00:00.000Z',
        },
      ],
    },
  },
};
