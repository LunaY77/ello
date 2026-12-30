import { render, screen, within } from '@testing-library/react';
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
          monthlyBudgetUsedPercent: Number.NaN,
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

    render(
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

    // 按量计费（非法 NaN 预算或无月度预算）严禁画假进度条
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

    render(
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

  it('renders collapsed and expanded triggers with auto-escalation, rateLimited mode parity, and diagnostic action arrow gating', () => {
    const onDiagAction = vi.fn();
    const { rerender } = render(
      <ProviderQuotaTrigger
        variant="expanded"
        providers={MIXED_PROVIDERS}
        activeProviderId="claude"
        diagnostic={{
          severity: 'warning',
          label: { zh: '搜索索引降级', en: 'Search index degraded' },
          actionLabel: { zh: '诊断', en: 'Diagnose' },
          actionKind: 'navigate',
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
    expect(
      screen
        .getByTestId('provider-quota-diagnostic-action')
        .querySelector('svg'),
    ).not.toBeNull();

    // inline 重试动作不渲染外跳箭头
    rerender(
      <ProviderQuotaTrigger
        variant="expanded"
        providers={MIXED_PROVIDERS}
        activeProviderId="claude"
        diagnostic={{
          severity: 'critical',
          label: { zh: '连接中断', en: 'Connection interrupted' },
          actionLabel: { zh: '重试', en: 'Retry' },
          actionKind: 'inline',
        }}
        host={{ name: 'macbook-pro', status: 'offline' }}
        nowMsOverride={NOW_MS}
      />,
    );
    expect(
      screen
        .getByTestId('provider-quota-diagnostic-action')
        .querySelector('svg'),
    ).toBeNull();

    // 收起态：rateLimited 在 remaining -> 0%，在 used -> 100%
    const rateLimitedList: ProviderQuotaItem[] = [
      {
        providerId: 'codex',
        displayName: 'Codex',
        iconKey: 'codex',
        billingKind: 'windowed',
        rateLimited: true,
        windows: [
          { id: '5h', label: '5h', usedPercent: 100, rateLimited: true },
        ],
      },
    ];
    rerender(
      <ProviderQuotaTrigger
        variant="collapsed"
        providers={rateLimitedList}
        displayMode="remaining"
        host={{ name: 'macbook-pro', status: 'online' }}
        nowMsOverride={NOW_MS}
      />,
    );
    expect(
      screen.getByTestId('provider-quota-trigger-collapsed'),
    ).toHaveTextContent('0%');

    rerender(
      <ProviderQuotaTrigger
        variant="collapsed"
        providers={rateLimitedList}
        displayMode="used"
        host={{ name: 'macbook-pro', status: 'online' }}
        nowMsOverride={NOW_MS}
      />,
    );
    expect(
      screen.getByTestId('provider-quota-trigger-collapsed'),
    ).toHaveTextContent('100%');

    // 收起态按量/24h 计量供应商：显示紧凑金额且不渲染 0% 细灰杠，绝不展示 --
    rerender(
      <ProviderQuotaTrigger
        variant="collapsed"
        providers={[
          {
            providerId: 'claude',
            displayName: 'Claude',
            iconKey: 'claude',
            billingKind: 'metered',
            meteredSummary: {
              todayTokens: 98_000,
              todayCostText: '$0.75',
            },
          },
        ]}
        host={{ name: 'macbook-pro', status: 'online' }}
        nowMsOverride={NOW_MS}
      />,
    );
    const meteredCollapsed = screen.getByTestId(
      'provider-quota-trigger-collapsed',
    );
    expect(meteredCollapsed).toHaveTextContent('$0.75');
    expect(meteredCollapsed.textContent).not.toContain('--');
    expect(screen.queryByTestId('provider-quota-collapsed-bar')).toBeNull();

    // 收起态无窗口（未登录）：显示单色供应商图标与读屏语义，不渲染 -- 与 0% 空条
    rerender(
      <ProviderQuotaTrigger
        variant="collapsed"
        providers={[
          {
            providerId: 'codex',
            displayName: 'Codex',
            iconKey: 'codex',
            billingKind: 'unauthenticated',
          },
        ]}
        host={{ name: 'macbook-pro', status: 'online' }}
        nowMsOverride={NOW_MS}
      />,
    );
    const signedOutCollapsed = screen.getByTestId(
      'provider-quota-trigger-collapsed',
    );
    expect(signedOutCollapsed).toHaveAccessibleName(/Codex.*未登录/);
    expect(signedOutCollapsed.textContent).not.toContain('--');
    expect(
      screen.getByTestId('provider-quota-collapsed-icon'),
    ).toBeInTheDocument();
    expect(screen.queryByTestId('provider-quota-collapsed-bar')).toBeNull();
  });

  it('opens accessible Radix Popover dialog, symmetrically updates native browser occlusion, and releases on unmount', async () => {
    const user = userEvent.setup();
    const onOpenChange = vi.fn();
    const onOpenUsage = vi.fn();

    const { unmount } = render(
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

    const dialog = await screen.findByRole('dialog', { name: '模型额度' });
    expect(dialog).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    expect(onOpenChange).toHaveBeenCalledWith(true);

    // 点击「完整用量」自动关闭 Popover 并对称释放原生视口遮罩
    await user.click(screen.getByTestId('provider-quota-open-usage'));
    expect(onOpenUsage).toHaveBeenCalledTimes(1);
    expect(onOpenChange).toHaveBeenCalledWith(false);
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // 再次打开并在打开态直接 unmount，验证 cleanup 自动归零遮罩计数
    await user.click(screen.getByTestId('provider-quota-trigger-expanded'));
    expect(
      await screen.findByRole('dialog', { name: '模型额度' }),
    ).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('renders neutral unavailable label for empty-bucket windowed providers and disables retry while refreshing or loading', () => {
    const emptyWindowed: ProviderQuotaItem = {
      providerId: 'agy',
      displayName: 'Antigravity',
      iconKey: 'antigravity',
      billingKind: 'windowed',
      poolGroups: [],
    };
    const failedProvider: ProviderQuotaItem = {
      providerId: 'openai',
      displayName: 'OpenAI',
      iconKey: 'openai',
      billingKind: 'error',
      fetchedAt: minutesBefore(5),
    };

    const { rerender } = render(
      <ProviderQuotaTrigger
        variant="expanded"
        providers={[emptyWindowed]}
        nowMsOverride={NOW_MS}
      />,
    );
    const trigger = screen.getByTestId('provider-quota-trigger-expanded');
    expect(trigger).toHaveTextContent('暂无额度数据');
    expect(trigger).not.toHaveTextContent('读取失败');
    expect(trigger.querySelector('.text-destructive')).toBeNull();

    rerender(
      <ProviderQuotaPopoverPanel
        providers={[emptyWindowed, failedProvider]}
        refreshing
        nowMsOverride={NOW_MS}
      />,
    );
    expect(
      screen.getByTestId('provider-unavailable-strip-agy'),
    ).toHaveTextContent('暂无额度数据');
    expect(screen.getByTestId('provider-quota-refresh-all')).toBeDisabled();
    expect(screen.getByTestId('provider-retry-openai')).toBeDisabled();

    rerender(
      <ProviderQuotaPopoverPanel
        providers={[failedProvider]}
        loading
        nowMsOverride={NOW_MS}
      />,
    );
    expect(screen.getByTestId('provider-quota-refresh-all')).toBeDisabled();
    expect(screen.getByTestId('provider-retry-openai')).toBeDisabled();
  });

  it('uses 100% opaque bg-popover across panel and renders neutral pulsing skeleton during cold-start probing without flashing "未配置供应商"', () => {
    const { container, rerender } = render(
      <>
        <ProviderQuotaTrigger
          variant="expanded"
          providers={[]}
          loading
          nowMsOverride={NOW_MS}
        />
        <ProviderQuotaPopoverPanel
          providers={[]}
          loading
          nowMsOverride={NOW_MS}
        />
      </>,
    );

    // 1. 冷启动探活期渲染中性脉冲骨架条，绝不闪现假报错「未配置供应商」
    const trigger = screen.getByTestId('provider-quota-trigger-expanded');
    expect(trigger).toHaveAttribute('data-quota-provider', 'probing');
    expect(trigger).toHaveTextContent('探测中');
    expect(trigger.textContent).not.toContain('未配置供应商');
    expect(
      screen.getByTestId('provider-quota-trigger-skeleton'),
    ).toBeInTheDocument();

    const panel = screen.getByTestId('provider-quota-popover');
    expect(
      screen.getByTestId('provider-quota-loading-skeleton'),
    ).toHaveTextContent('探测中');
    expect(screen.queryByTestId('provider-quota-empty')).toBeNull();

    // 2. 整张浮层（含顶栏、主体与底栏）100% 实底 bg-popover，严禁 bg-card/70 等半透明背景
    expect(panel.className).toContain('bg-popover');
    for (const child of Array.from(panel.children)) {
      expect(child.className).toContain('bg-popover');
      expect(child.className).not.toMatch(/\bbg-(?:card|popover|background)\//);
    }
    expect(container.querySelectorAll('[class*="bg-card/"]')).toHaveLength(0);

    // 3. 折叠态冷启动探活同样展示中性骨架，绝不闪现未配置
    rerender(
      <ProviderQuotaTrigger
        variant="collapsed"
        providers={[]}
        loading
        nowMsOverride={NOW_MS}
      />,
    );
    const collapsedTrigger = screen.getByTestId(
      'provider-quota-trigger-collapsed',
    );
    expect(collapsedTrigger).toHaveAttribute('data-quota-provider', 'probing');
    expect(
      screen.getByTestId('provider-quota-trigger-skeleton'),
    ).toBeInTheDocument();
  });
});
