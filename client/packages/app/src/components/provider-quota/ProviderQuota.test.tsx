import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { ProviderQuotaItem } from './provider-quota-types';
import {
  ProviderQuotaPopover,
  ProviderQuotaPopoverPanel,
} from './ProviderQuotaPopover';
import { ProviderQuotaTrigger } from './ProviderQuotaTrigger';

import { getOverlaysState, resetOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import { renderWithProviders } from '@/testing/RenderWithProviders';

const NOW_MS = Date.parse('2026-12-23T00:00:00.000Z');
const minutesLater = (mins: number) =>
  new Date(NOW_MS + mins * 60_000).toISOString();
const minutesBefore = (mins: number) =>
  new Date(NOW_MS - mins * 60_000).toISOString();

const MIXED_PROVIDERS: readonly ProviderQuotaItem[] = [
  {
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
        resetsAt: minutesLater(138),
      },
      {
        id: 'weekly',
        label: { zh: '本周窗口', en: 'Weekly' },
        usedPercent: 19,
        resetsAt: minutesLater(3 * 24 * 60 + 240),
      },
    ],
  },
  {
    providerId: 'gateway-b',
    displayName: 'Gateway B',
    iconKey: 'antigravity',
    billingKind: 'windowed',
    accountLabel: 'alan@gmail.com',
    canSwitchAccount: true,
    poolGroups: [
      {
        id: 'pool-a',
        label: { zh: '高速模型池', en: 'Fast pool' },
        windows: [
          {
            id: 'fast-pro',
            label: 'Fast Pro',
            usedPercent: 22,
            resetsAt: minutesLater(195),
          },
          {
            id: 'fast-lite',
            label: 'Fast Lite',
            usedPercent: 6,
            resetsAt: minutesLater(260),
          },
        ],
      },
      {
        id: 'pool-b',
        label: { zh: '共享推理池', en: 'Shared pool' },
        windows: [
          {
            id: 'shared-5h',
            label: { zh: '5 小时窗口', en: '5h window' },
            summaryLabel: { zh: '共享推理池', en: 'Shared pool' },
            usedPercent: 84,
            resetsAt: minutesLater(45),
          },
          {
            id: 'shared-weekly',
            label: { zh: '本周窗口', en: 'Weekly' },
            usedPercent: 32,
            resetsAt: minutesLater(4 * 24 * 60 + 120),
          },
        ],
      },
    ],
  },
  {
    providerId: 'codex',
    displayName: 'Codex',
    iconKey: 'codex',
    billingKind: 'unauthenticated',
  },
  {
    providerId: 'ollama',
    displayName: 'Ollama',
    iconKey: 'ollama',
    billingKind: 'unlimited_local',
  },
];

describe('ProviderQuotaTrigger & ProviderQuotaPopoverPanel', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    resetOverlaysState();
  });

  it('toggles Remaining / Used in Popover while keeping usedPercent-based severity intact and fires callbacks', async () => {
    const user = userEvent.setup();
    const onRefreshAll = vi.fn();
    const onSignIn = vi.fn();
    const onSwitchAccount = vi.fn();
    const onRetry = vi.fn();
    const onOpenUsage = vi.fn();
    const onManageProviders = vi.fn();

    const providersWithErrorAndMetered: ProviderQuotaItem[] = [
      ...MIXED_PROVIDERS,
      {
        providerId: 'kimi',
        displayName: 'Kimi',
        iconKey: 'kimi',
        billingKind: 'pay_as_you_go',
        meteredSummary: {
          todayTokens: 142_000,
          todayCostText: '¥ 3.40',
        },
      },
      {
        providerId: 'openai',
        displayName: 'OpenAI',
        iconKey: 'openai',
        billingKind: 'error',
        fetchedAt: minutesBefore(12),
      },
    ];

    renderWithProviders(
      <ProviderQuotaPopoverPanel
        providers={providersWithErrorAndMetered}
        activeProviderId="claude"
        nowMsOverride={NOW_MS}
        onRefreshAll={onRefreshAll}
        onSignIn={onSignIn}
        onSwitchAccount={onSwitchAccount}
        onRetry={onRetry}
        onOpenUsage={onOpenUsage}
        onManageProviders={onManageProviders}
      />,
    );

    // 默认 Remaining 模式：Claude 5h = 64% (healthy), Gateway B shared-5h = 16% (warning)
    expect(screen.getByTestId('provider-quota-count')).toHaveTextContent('6');
    expect(screen.getByTestId('quota-pct-claude-5h')).toHaveTextContent('64%');
    expect(screen.getByTestId('quota-bar-gateway-b-shared-5h')).toHaveAttribute(
      'data-severity',
      'warning',
    );
    expect(
      screen.getByTestId('quota-pct-gateway-b-shared-5h'),
    ).toHaveTextContent('16%');

    // 按量计费（无月度预算）严禁画假进度条
    const kimiSection = screen.getByTestId('provider-section-kimi');
    expect(within(kimiSection).queryByRole('progressbar')).toBeNull();
    expect(kimiSection).toHaveTextContent('今日已用 142k tokens');
    expect(kimiSection).toHaveTextContent('¥ 3.40');

    // 本地无限额单行展示且无进度条
    const ollamaSection = screen.getByTestId('provider-section-ollama');
    expect(within(ollamaSection).queryByRole('progressbar')).toBeNull();
    expect(ollamaSection).toHaveTextContent('无限额 · 本地运行');

    // 切换至「已用」模式：数值变为 36% / 84%，健康色档位保持不变（绝不反转）
    await user.click(screen.getByTestId('provider-quota-mode-used'));
    expect(screen.getByTestId('quota-pct-claude-5h')).toHaveTextContent('36%');
    expect(
      screen.getByTestId('quota-pct-gateway-b-shared-5h'),
    ).toHaveTextContent('84%');
    expect(screen.getByTestId('quota-bar-gateway-b-shared-5h')).toHaveAttribute(
      'data-severity',
      'warning',
    );

    // 多供应商折叠态展开全部 4 个模型池
    const expandBtn = screen.getByTestId('provider-expand-gateway-b');
    expect(expandBtn).toHaveTextContent('展开全部 4 个模型池');
    await user.click(expandBtn);
    expect(
      screen.getByTestId('quota-pct-gateway-b-fast-lite'),
    ).toBeInTheDocument();

    // 验证登录 / 重试 / 切号 / 刷新 / 底栏回调
    await user.click(screen.getByTestId('provider-signin-codex'));
    expect(onSignIn).toHaveBeenCalledWith('codex');

    await user.click(screen.getByTestId('provider-retry-openai'));
    expect(onRetry).toHaveBeenCalledWith('openai');

    await user.click(screen.getByTestId('provider-switch-claude'));
    expect(onSwitchAccount).toHaveBeenCalledWith('claude');

    await user.click(screen.getByTestId('provider-quota-refresh-all'));
    expect(onRefreshAll).toHaveBeenCalledTimes(1);

    await user.click(screen.getByTestId('provider-quota-open-usage'));
    expect(onOpenUsage).toHaveBeenCalledTimes(1);

    await user.click(screen.getByTestId('provider-quota-manage-providers'));
    expect(onManageProviders).toHaveBeenCalledTimes(1);
  });

  it('renders bilingual English labels cleanly when locale switches to en', () => {
    getPrefsActions().setLocale('en');

    renderWithProviders(
      <ProviderQuotaPopoverPanel
        providers={[
          ...MIXED_PROVIDERS,
          {
            providerId: 'openai',
            displayName: 'OpenAI',
            iconKey: 'openai',
            billingKind: 'error',
            fetchedAt: minutesBefore(12),
          },
        ]}
        activeProviderId="claude"
        nowMsOverride={NOW_MS}
      />,
    );

    expect(screen.getByText('Provider Quotas')).toBeInTheDocument();
    expect(
      screen.getByTestId('provider-quota-mode-remaining'),
    ).toHaveTextContent('Remaining');
    expect(screen.getByTestId('provider-quota-mode-used')).toHaveTextContent(
      'Used',
    );
    expect(screen.getByText('Active')).toBeInTheDocument();
    expect(screen.getByText('Sign in')).toBeInTheDocument();
    expect(screen.getByText('Unlimited · Local')).toBeInTheDocument();
    expect(
      screen.getByText('Last refresh failed (12m ago)'),
    ).toBeInTheDocument();
    expect(screen.getByText('Full usage')).toBeInTheDocument();
    expect(screen.getByText('Providers')).toBeInTheDocument();
  });

  it('renders collapsed and expanded triggers with auto-escalation and on-demand diagnostic strip', () => {
    const onDiagAction = vi.fn();
    const first = renderWithProviders(
      <ProviderQuotaTrigger
        variant="expanded"
        providers={MIXED_PROVIDERS}
        activeProviderId="claude"
        diagnostic={{
          severity: 'warning',
          label: { zh: '搜索索引降级', en: 'Search index degraded' },
          actionLabel: { zh: '诊断', en: 'Diagnose' },
          onAction: onDiagAction,
        }}
        host={{ name: 'macbook-pro', status: 'online' }}
        nowMsOverride={NOW_MS}
      />,
    );

    // 自动上浮低额度预警供应商 Gateway B，而非健康态的 Claude
    const expandedBtn = screen.getByTestId('provider-quota-trigger-expanded');
    expect(expandedBtn).toHaveAttribute('data-quota-provider', 'gateway-b');
    expect(expandedBtn).toHaveAttribute('data-quota-severity', 'warning');
    expect(expandedBtn).toHaveTextContent('16% · 45m');
    expect(
      screen.getByTestId('provider-quota-additional-count'),
    ).toHaveTextContent('+3');
    expect(
      screen.getByTestId('provider-quota-diagnostic-strip'),
    ).toHaveTextContent('搜索索引降级');

    first.unmount();
    renderWithProviders(
      <ProviderQuotaTrigger
        variant="collapsed"
        providers={MIXED_PROVIDERS.slice(0, 1)}
        activeProviderId="claude"
        host={{ name: 'macbook-pro', status: 'online' }}
        nowMsOverride={NOW_MS}
      />,
    );

    const collapsedBtn = screen.getByTestId('provider-quota-trigger-collapsed');
    expect(collapsedBtn).toHaveAttribute('data-quota-severity', 'healthy');
    expect(collapsedBtn).toHaveTextContent('64%');
    expect(screen.queryByTestId('provider-quota-collapsed-dot')).toBeNull();
  });

  it('opens Radix Popover from trigger, symmetrically updates native browser occlusion, and notifies onOpenChange', async () => {
    const user = userEvent.setup();
    const onOpenChange = vi.fn();
    const onOpenUsage = vi.fn();

    renderWithProviders(
      <ProviderQuotaPopover
        variant="expanded"
        includeFooterChrome
        providers={MIXED_PROVIDERS}
        activeProviderId="claude"
        host={{ name: 'macbook-pro', status: 'online' }}
        nowMsOverride={NOW_MS}
        onOpenChange={onOpenChange}
        onOpenUsage={onOpenUsage}
      />,
    );

    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    await user.click(screen.getByTestId('provider-quota-trigger-expanded'));

    expect(
      await screen.findByTestId('provider-quota-popover'),
    ).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    expect(onOpenChange).toHaveBeenCalledWith(true);

    // 点击「完整用量」自动关闭 Popover 并对称释放原生视口遮罩
    await user.click(screen.getByTestId('provider-quota-open-usage'));
    expect(onOpenUsage).toHaveBeenCalledTimes(1);
    expect(onOpenChange).toHaveBeenCalledWith(false);
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });
});
