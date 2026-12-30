import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect, useRef, useState } from 'react';
import { fn } from 'storybook/test';

import type {
  ProviderQuotaItem,
  QuotaDisplayMode,
} from './provider-quota-types';
import {
  ProviderQuotaPopover,
  ProviderQuotaPopoverPanel,
} from './ProviderQuotaPopover';
import { ProviderQuotaTrigger } from './ProviderQuotaTrigger';

import { useI18n } from '@/hooks/use-i18n';

const FIXED_NOW_MS = Date.parse('2026-12-23T00:00:00.000Z');
const minutesFromNow = (mins: number) =>
  new Date(FIXED_NOW_MS + mins * 60_000).toISOString();
const minutesAgo = (mins: number) =>
  new Date(FIXED_NOW_MS - mins * 60_000).toISOString();

const CLAUDE_ACTIVE_HEALTHY: ProviderQuotaItem = {
  providerId: 'claude',
  displayName: 'Claude',
  iconKey: 'claude',
  billingKind: 'windowed',
  isActiveInSession: true,
  accountLabel: 'Max',
  canSwitchAccount: true,
  windows: [
    {
      id: '5h',
      label: { zh: '5 小时窗口', en: '5h window' },
      usedPercent: 36,
      resetsAt: minutesFromNow(2 * 60 + 18),
    },
    {
      id: 'weekly',
      label: { zh: '本周窗口', en: 'Weekly' },
      usedPercent: 19,
      resetsAt: minutesFromNow(3 * 24 * 60 + 4 * 60),
    },
  ],
};

const ANTIGRAVITY_MULTI_POOL: ProviderQuotaItem = {
  providerId: 'antigravity',
  displayName: 'Antigravity',
  iconKey: 'antigravity',
  billingKind: 'windowed',
  accountLabel: 'alan@gmail.com',
  canSwitchAccount: true,
  poolGroups: [
    {
      id: 'gemini-pool',
      label: { zh: 'Gemini 模型池', en: 'Gemini pool' },
      windows: [
        {
          id: 'gemini-3-pro',
          label: 'Gemini 3 Pro',
          usedPercent: 22,
          resetsAt: minutesFromNow(3 * 60 + 15),
        },
        {
          id: 'gemini-3-flash',
          label: 'Gemini 3 Flash',
          usedPercent: 6,
          resetsAt: minutesFromNow(4 * 60 + 20),
        },
      ],
    },
    {
      id: 'shared-pool',
      label: { zh: 'Claude / GPT 共享池', en: 'Claude / GPT shared pool' },
      windows: [
        {
          id: 'shared-5h',
          label: { zh: '5 小时窗口', en: '5h window' },
          summaryLabel: {
            zh: 'Claude / GPT 共享池',
            en: 'Claude / GPT shared pool',
          },
          usedPercent: 84,
          resetsAt: minutesFromNow(45),
        },
        {
          id: 'shared-weekly',
          label: { zh: '本周窗口', en: 'Weekly' },
          usedPercent: 32,
          resetsAt: minutesFromNow(4 * 24 * 60 + 2 * 60),
        },
      ],
    },
  ],
};

const ANTIGRAVITY_HEALTHY_ONLY: ProviderQuotaItem = {
  ...ANTIGRAVITY_MULTI_POOL,
  poolGroups: [
    {
      id: 'gemini-pool',
      label: { zh: 'Gemini 模型池', en: 'Gemini pool' },
      windows: [
        {
          id: 'gemini-3-pro',
          label: 'Gemini 3 Pro',
          usedPercent: 22,
          resetsAt: minutesFromNow(3 * 60 + 15),
        },
      ],
    },
  ],
};

const CODEX_SIGNED_OUT: ProviderQuotaItem = {
  providerId: 'codex',
  displayName: 'Codex',
  iconKey: 'codex',
  billingKind: 'unauthenticated',
  unauthenticatedReason: 'signed_out',
};

const CODEX_RATE_LIMITED: ProviderQuotaItem = {
  providerId: 'codex',
  displayName: 'Codex',
  iconKey: 'codex',
  billingKind: 'windowed',
  rateLimited: true,
  accountLabel: 'Plus',
  canSwitchAccount: true,
  windows: [
    {
      id: 'codex-5h',
      label: { zh: '5 小时窗口', en: '5h window' },
      usedPercent: 100,
      resetsAt: minutesFromNow(42),
      rateLimited: true,
    },
  ],
};

const OLLAMA_UNLIMITED: ProviderQuotaItem = {
  providerId: 'ollama',
  displayName: 'Ollama',
  iconKey: 'ollama',
  billingKind: 'unlimited_local',
};

const KIMI_PAY_AS_YOU_GO: ProviderQuotaItem = {
  providerId: 'kimi',
  displayName: 'Kimi',
  iconKey: 'kimi',
  billingKind: 'pay_as_you_go',
  meteredSummary: {
    todayTokens: 142_000,
    todayCostText: '¥ 3.40',
  },
};

const OPENAI_REFRESH_FAILED: ProviderQuotaItem = {
  providerId: 'openai',
  displayName: 'OpenAI',
  iconKey: 'openai',
  billingKind: 'error',
  fetchedAt: minutesAgo(12),
};

const FOUR_PROVIDERS_MIXED: readonly ProviderQuotaItem[] = [
  CLAUDE_ACTIVE_HEALTHY,
  ANTIGRAVITY_MULTI_POOL,
  CODEX_SIGNED_OUT,
  OLLAMA_UNLIMITED,
];

const ALL_HEALTHY_PROVIDERS: readonly ProviderQuotaItem[] = [
  CLAUDE_ACTIVE_HEALTHY,
  ANTIGRAVITY_HEALTHY_ONLY,
  CODEX_SIGNED_OUT,
  OLLAMA_UNLIMITED,
];

const OVERFLOW_LONG_ENGLISH_PROVIDERS: readonly ProviderQuotaItem[] = [
  {
    providerId: 'enterprise-gateway-primary',
    displayName: 'Enterprise_Regional_MultiModal_LLM_Gateway_Primary_Cluster',
    iconKey: 'claude',
    billingKind: 'windowed',
    isActiveInSession: true,
    accountLabel:
      'alexander.bartholomew.chen-enterprise-admin@very-long-organization-domain.example.com',
    canSwitchAccount: true,
    poolGroups: [
      {
        id: 'pool-long-1',
        label:
          'Dedicated_High_Context_1M_Token_Burst_Allocation_Pool_AP_Northeast_1',
        windows: [
          {
            id: 'win-long-1',
            label:
              'Rolling_5_Hour_Sustained_Throughput_Window_With_Extended_Descriptor',
            summaryLabel:
              'Dedicated_High_Context_1M_Token_Burst_Allocation_Pool_AP_Northeast_1',
            usedPercent: 86,
            resetsAt: minutesFromNow(45),
          },
          {
            id: 'win-long-2',
            label:
              'Weekly_Organization_Shared_Reservation_Allocation_Limit_Tier_A',
            usedPercent: 42,
            resetsAt: minutesFromNow(3 * 24 * 60 + 5 * 60),
          },
          {
            id: 'win-long-3',
            label: 'Secondary_Low_Latency_Fast_Inference_Pool',
            usedPercent: 18,
            resetsAt: minutesFromNow(180),
          },
        ],
      },
    ],
  },
  {
    providerId: 'metered-overflow',
    displayName: 'Custom_PayAsYouGo_Inference_Proxy_EU_West',
    iconKey: 'kimi',
    billingKind: 'pay_as_you_go',
    meteredSummary: {
      todayTokens: 12_480_000,
      todayCostText: '$184.92',
      planLabel: 'Enterprise API Key · Pay-as-you-go',
    },
  },
  {
    providerId: 'failed-overflow',
    displayName: 'Upstream_Telemetry_Unreachable_Cluster_US_East_04',
    iconKey: 'openai',
    billingKind: 'error',
    errorMessage:
      'upstream_quota_service_timeout_exceeded_after_30000ms_on_regional_gateway_cluster_us_east_04',
  },
];

const meta = {
  title: 'Chrome/ProviderQuota',
  component: ProviderQuotaPopoverPanel,
  args: {
    providers: FOUR_PROVIDERS_MIXED,
    activeProviderId: 'claude',
    nowMsOverride: FIXED_NOW_MS,
    onRefreshAll: fn(),
    onSignIn: fn(),
    onSwitchAccount: fn(),
    onRetry: fn(),
    onOpenUsage: fn(),
    onManageProviders: fn(),
  },
  parameters: {
    layout: 'padded',
  },
} satisfies Meta<typeof ProviderQuotaPopoverPanel>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 1. 侧栏收起态（72px）左下角：正常态、低额度预警、限流/断线 3 种健康度。 */
function CollapsedHealthStatesShowcase() {
  const { pick } = useI18n();
  const cases = [
    {
      id: 'healthy',
      caption: pick({ zh: '正常态', en: 'Healthy' }),
      providers: ALL_HEALTHY_PROVIDERS,
      host: {
        name: pick({ zh: '本机 · macbook-pro', en: 'Local · macbook-pro' }),
        status: 'online' as const,
      },
    },
    {
      id: 'warning',
      caption: pick({ zh: '低额度预警', en: 'Low quota warning' }),
      providers: FOUR_PROVIDERS_MIXED,
      host: {
        name: pick({ zh: '本机 · macbook-pro', en: 'Local · macbook-pro' }),
        status: 'online' as const,
      },
    },
    {
      id: 'critical',
      caption: pick({ zh: '限流 / 断线', en: 'Rate limited / Offline' }),
      providers: [CLAUDE_ACTIVE_HEALTHY, CODEX_RATE_LIMITED, OLLAMA_UNLIMITED],
      host: {
        name: 'linux-build',
        status: 'offline' as const,
      },
    },
  ];

  return (
    <div className="w-fit rounded-[var(--radius-paper)] bg-floor p-3.5 shadow-paper-lift">
      <div className="grid grid-cols-3 gap-2.5">
        {cases.map((item) => (
          <div
            key={item.id}
            className="flex w-[120px] flex-col items-center gap-1.5 rounded-[var(--radius-lg)] border border-border bg-paper px-2 pt-2.5 pb-1 text-center"
          >
            <span className="text-2xs font-medium text-muted-foreground">
              {item.caption}
            </span>
            <ProviderQuotaTrigger
              variant="collapsed"
              providers={item.providers}
              activeProviderId="claude"
              host={item.host}
              quotaActive
              nowMsOverride={FIXED_NOW_MS}
              className="border-t-0 pt-1 pb-1"
            />
          </div>
        ))}
      </div>
    </div>
  );
}

export const CollapsedHealthStates: Story = {
  render: () => <CollapsedHealthStatesShowcase />,
};

/** 2. 侧栏展开态（272px）左下角：正常多供应商 / 预警自动上浮 / 服务降级+限流 3 种场景。 */
function ExpandedScenariosShowcase() {
  const { pick } = useI18n();
  const hostLocal = pick({
    zh: '本机 · macbook-pro',
    en: 'Local · macbook-pro',
  });

  return (
    <div className="flex w-fit flex-col gap-3 rounded-[var(--radius-paper)] bg-floor p-3.5 shadow-paper-lift">
      <div className="flex flex-col gap-1.5">
        <div className="flex items-center justify-between gap-2 text-2xs font-medium text-muted-foreground">
          <span>
            {pick({
              zh: 'A · 正常多供应商态',
              en: 'A · Healthy multi-provider',
            })}
          </span>
          <span>{pick({ zh: '当前会话 Claude', en: 'Active: Claude' })}</span>
        </div>
        <div className="w-[272px] rounded-[var(--radius-lg)] border border-border bg-paper">
          <ProviderQuotaTrigger
            variant="expanded"
            providers={ALL_HEALTHY_PROVIDERS}
            activeProviderId="claude"
            host={{ name: hostLocal, status: 'online' }}
            quotaActive
            nowMsOverride={FIXED_NOW_MS}
            className="border-t-0"
          />
        </div>
      </div>

      <div className="flex flex-col gap-1.5">
        <div className="flex items-center justify-between gap-2 text-2xs font-medium text-muted-foreground">
          <span>
            {pick({
              zh: 'B · 任一供应商低额度预警',
              en: 'B · Warning escalation',
            })}
          </span>
          <span>
            {pick({
              zh: '自动上浮 · 零琥珀铺底',
              en: 'Auto-floated · No amber fill',
            })}
          </span>
        </div>
        <div className="w-[272px] rounded-[var(--radius-lg)] border border-border bg-paper">
          <ProviderQuotaTrigger
            variant="expanded"
            providers={FOUR_PROVIDERS_MIXED}
            activeProviderId="claude"
            host={{ name: hostLocal, status: 'online' }}
            dndEnabled
            nowMsOverride={FIXED_NOW_MS}
            className="border-t-0"
          />
        </div>
      </div>

      <div className="flex flex-col gap-1.5">
        <div className="flex items-center justify-between gap-2 text-2xs font-medium text-muted-foreground">
          <span>
            {pick({
              zh: 'C · 服务降级 + 额度限流',
              en: 'C · Degraded + rate limited',
            })}
          </span>
          <span>
            {pick({ zh: '诊断条按需出现', en: 'On-demand diagnostic' })}
          </span>
        </div>
        <div className="w-[272px] rounded-[var(--radius-lg)] border border-border bg-paper">
          <ProviderQuotaTrigger
            variant="expanded"
            providers={[
              CLAUDE_ACTIVE_HEALTHY,
              CODEX_RATE_LIMITED,
              OLLAMA_UNLIMITED,
            ]}
            activeProviderId="claude"
            diagnostic={{
              severity: 'warning',
              label: { zh: '搜索索引降级', en: 'Search index degraded' },
              actionLabel: { zh: '诊断', en: 'Diagnose' },
              actionKind: 'navigate',
            }}
            host={{ name: 'linux-build', status: 'degraded' }}
            nowMsOverride={FIXED_NOW_MS}
            className="border-t-0"
          />
        </div>
      </div>
    </div>
  );
}

export const ExpandedScenarios: Story = {
  render: () => <ExpandedScenariosShowcase />,
};

/** 3. Popover 单供应商完整展开态（Antigravity 多模型池分组全量呈现）。 */
export const PopoverSingleProvider: Story = {
  render: (args) => (
    <div className="w-fit rounded-[var(--radius-xl)] border border-border bg-popover shadow-lg">
      <ProviderQuotaPopoverPanel
        {...args}
        providers={[{ ...ANTIGRAVITY_MULTI_POOL, isActiveInSession: true }]}
        activeProviderId="antigravity"
      />
    </div>
  ),
};

/** 4. Popover 4 供应商混合扩展态（Claude 当前会话 + Antigravity 预警可展开 + Codex 未登录 + Ollama 本地无限额）。 */
export const PopoverFourProvidersMixed: Story = {
  render: (args) => (
    <div className="w-fit rounded-[var(--radius-xl)] border border-border bg-popover shadow-lg">
      <ProviderQuotaPopoverPanel
        {...args}
        providers={FOUR_PROVIDERS_MIXED}
        activeProviderId="claude"
      />
    </div>
  ),
};

/** 5. 按量计费、24h 计量与刷新失败重试态（无预算不画假进度条 + 失败重试 + 过期旧缓存重试）。 */
export const PopoverPayAsYouGoAndError: Story = {
  render: (args) => (
    <div className="flex flex-wrap items-start gap-6">
      <div className="w-fit rounded-[var(--radius-xl)] border border-border bg-popover shadow-lg">
        <ProviderQuotaPopoverPanel
          {...args}
          providers={[
            {
              providerId: 'opencode',
              displayName: 'OpenCode',
              iconKey: 'opencode',
              billingKind: 'metered',
              meteredSummary: {
                todayTokens: 329_900,
                todayCostText: '$0.92',
                planLabel: {
                  zh: '个人订阅 · 24h 计量',
                  en: 'Personal · 24h metered',
                },
              },
            },
            KIMI_PAY_AS_YOU_GO,
            OPENAI_REFRESH_FAILED,
          ]}
          activeProviderId={null}
        />
      </div>

      <div className="w-fit rounded-[var(--radius-xl)] border border-border bg-popover shadow-lg">
        <ProviderQuotaPopoverPanel
          {...args}
          providers={[
            {
              ...CLAUDE_ACTIVE_HEALTHY,
              stale: true,
              fetchedAt: minutesAgo(26),
            },
            CODEX_RATE_LIMITED,
          ]}
          activeProviderId="claude"
        />
      </div>
    </div>
  ),
};

/** 6. 长英文溢出耐久态：验证超长供应商名、超长邮箱单行截断、超长模型池/错误串零横向溢出。 */
export const LongEnglishOverflow: Story = {
  render: (args) => (
    <div className="flex flex-wrap items-start gap-6">
      <div className="w-[272px] rounded-[var(--radius-lg)] border border-border bg-paper shadow-paper-lift">
        <ProviderQuotaTrigger
          variant="expanded"
          providers={OVERFLOW_LONG_ENGLISH_PROVIDERS}
          activeProviderId="enterprise-gateway-primary"
          diagnostic={{
            severity: 'critical',
            label:
              'Connection interrupted to regional-inference-gateway-ap-northeast-01',
            actionLabel: 'Retry',
            actionKind: 'inline',
          }}
          host={{
            name: 'workstation-engineering-macbook-pro-16-m4-max.internal',
            status: 'offline',
          }}
          nowMsOverride={FIXED_NOW_MS}
          className="border-t-0"
        />
      </div>

      <div className="w-fit rounded-[var(--radius-xl)] border border-border bg-popover shadow-lg">
        <ProviderQuotaPopoverPanel
          {...args}
          providers={OVERFLOW_LONG_ENGLISH_PROVIDERS}
          activeProviderId="enterprise-gateway-primary"
        />
      </div>
    </div>
  ),
};

/** 7. 可点击交互演示：从收起态/展开态真实弹出 Radix Popover，体验口径切换、模型池展开与操作回调。 */
function InteractiveDemoShowcase() {
  const { pick } = useI18n();
  const [displayMode, setDisplayMode] = useState<QuotaDisplayMode>('remaining');
  const [refreshing, setRefreshing] = useState(false);
  const [dndEnabled, setDndEnabled] = useState(false);
  const [lastEvent, setLastEvent] = useState<string>('');
  const refreshTimerRef = useRef<number | null>(null);

  useEffect(() => {
    return () => {
      if (refreshTimerRef.current !== null) {
        window.clearTimeout(refreshTimerRef.current);
      }
    };
  }, []);

  const handleRefresh = () => {
    setRefreshing(true);
    setLastEvent(
      pick({ zh: '已触发全部供应商刷新', en: 'Triggered refresh all' }),
    );
    if (refreshTimerRef.current !== null) {
      window.clearTimeout(refreshTimerRef.current);
    }
    refreshTimerRef.current = window.setTimeout(() => {
      refreshTimerRef.current = null;
      setRefreshing(false);
    }, 600);
  };

  const displayModeLabel =
    displayMode === 'remaining'
      ? pick({ zh: '剩余', en: 'Remaining' })
      : pick({ zh: '已用', en: 'Used' });

  return (
    <div className="flex min-h-[620px] flex-col justify-end gap-5">
      <div className="flex flex-wrap items-end gap-8">
        <div className="flex flex-col gap-2">
          <span className="text-xs font-medium text-muted-foreground">
            {pick({
              zh: '收起侧栏触发（点击向右上方弹出）',
              en: 'Collapsed trigger (opens right-end)',
            })}
          </span>
          <div className="w-[72px] rounded-[var(--radius-xl)] border border-border bg-paper shadow-paper-lift">
            <ProviderQuotaPopover
              variant="collapsed"
              includeFooterChrome
              providers={FOUR_PROVIDERS_MIXED}
              activeProviderId="claude"
              displayMode={displayMode}
              onDisplayModeChange={setDisplayMode}
              refreshing={refreshing}
              nowMsOverride={FIXED_NOW_MS}
              host={{
                name: pick({
                  zh: '本机 · macbook-pro',
                  en: 'Local · macbook-pro',
                }),
                status: 'online',
                onClick: () => {
                  setLastEvent(
                    pick({ zh: '打开主机切换器', en: 'Opened host switcher' }),
                  );
                },
              }}
              onRefreshAll={handleRefresh}
              onSignIn={(id) => {
                setLastEvent(`signIn(${id})`);
              }}
              onSwitchAccount={(id) => {
                setLastEvent(`switchAccount(${id})`);
              }}
              onRetry={(id) => {
                setLastEvent(`retry(${id})`);
              }}
              onOpenUsage={() => {
                setLastEvent('openUsage(⌘U)');
              }}
              onManageProviders={() => {
                setLastEvent('manageProviders()');
              }}
              triggerClassName="border-t-0"
            />
          </div>
        </div>

        <div className="flex flex-col gap-2">
          <span className="text-xs font-medium text-muted-foreground">
            {pick({
              zh: '展开侧栏触发（点击向正上方弹出）',
              en: 'Expanded trigger (opens top-start)',
            })}
          </span>
          <div className="w-[272px] rounded-[var(--radius-xl)] border border-border bg-paper shadow-paper-lift">
            <ProviderQuotaPopover
              variant="expanded"
              includeFooterChrome
              providers={FOUR_PROVIDERS_MIXED}
              activeProviderId="claude"
              displayMode={displayMode}
              onDisplayModeChange={setDisplayMode}
              refreshing={refreshing}
              dndEnabled={dndEnabled}
              onToggleDnd={() => {
                setDndEnabled((prev) => !prev);
              }}
              onToggleTheme={() => {
                setLastEvent(
                  pick({ zh: '切换明暗主题', en: 'Toggled color theme' }),
                );
              }}
              onOpenSettings={() => {
                setLastEvent(pick({ zh: '打开设置', en: 'Opened settings' }));
              }}
              nowMsOverride={FIXED_NOW_MS}
              host={{
                name: pick({
                  zh: '本机 · macbook-pro',
                  en: 'Local · macbook-pro',
                }),
                status: 'online',
                onClick: () => {
                  setLastEvent(
                    pick({ zh: '打开主机切换器', en: 'Opened host switcher' }),
                  );
                },
              }}
              onRefreshAll={handleRefresh}
              onSignIn={(id) => {
                setLastEvent(`signIn(${id})`);
              }}
              onSwitchAccount={(id) => {
                setLastEvent(`switchAccount(${id})`);
              }}
              onRetry={(id) => {
                setLastEvent(`retry(${id})`);
              }}
              onOpenUsage={() => {
                setLastEvent('openUsage(⌘U)');
              }}
              onManageProviders={() => {
                setLastEvent('manageProviders()');
              }}
              triggerClassName="border-t-0"
            />
          </div>
        </div>
      </div>

      <div className="flex items-center gap-3 text-xs text-muted-foreground">
        <span>
          {pick({ zh: '当前口径：', en: 'Display mode: ' })}
          <strong className="font-medium text-foreground">
            {displayModeLabel}
          </strong>
        </span>
        {lastEvent && (
          <span>
            {pick({ zh: '最近事件：', en: 'Last action: ' })}
            <strong className="font-mono text-foreground">{lastEvent}</strong>
          </span>
        )}
      </div>
    </div>
  );
}

export const InteractiveDemo: Story = {
  render: () => <InteractiveDemoShowcase />,
};

export const ColdStartProbingSkeleton: Story = {
  render: () => (
    <div className="flex flex-col gap-4">
      <div className="w-[260px] rounded-[var(--r-md)] border border-border bg-sidebar p-2">
        <ProviderQuotaTrigger
          variant="expanded"
          providers={[]}
          loading
          nowMsOverride={FIXED_NOW_MS}
        />
      </div>
      <div className="rounded-[var(--r-md)] border border-border bg-popover shadow-[var(--shadow-float)]">
        <ProviderQuotaPopoverPanel
          providers={[]}
          loading
          nowMsOverride={FIXED_NOW_MS}
        />
      </div>
    </div>
  ),
};
