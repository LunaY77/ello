import { describe, expect, it } from 'vitest';

import {
  clampPercent,
  computeDisplayPercent,
  computeWindowSeverity,
  formatCompactReset,
  formatCompactTokens,
  formatDetailedReset,
  formatElapsedAge,
  getMostConstrainedWindow,
  getProviderSeverity,
  getProviderUsedPercent,
  isProviderRateLimited,
  resolveMeteredBudgetPercent,
  resolveProviderPoolGroups,
  selectPrimaryQuotaSummary,
  selectTopConstrainedWindows,
  sortProvidersForPopover,
  type ProviderQuotaItem,
} from './provider-quota-types';

const NOW_MS = Date.parse('2026-12-23T00:00:00.000Z');
const minutesLater = (mins: number) =>
  new Date(NOW_MS + mins * 60_000).toISOString();
const minutesBefore = (mins: number) =>
  new Date(NOW_MS - mins * 60_000).toISOString();

describe('computeWindowSeverity & display percent invariants', () => {
  it('classifies severity strictly by usedPercent boundaries', () => {
    expect(computeWindowSeverity(-10)).toBe('healthy');
    expect(computeWindowSeverity(0)).toBe('healthy');
    expect(computeWindowSeverity(79)).toBe('healthy');
    expect(computeWindowSeverity(79.4)).toBe('healthy');
    expect(computeWindowSeverity(79.6)).toBe('warning');
    expect(computeWindowSeverity(80)).toBe('warning');
    expect(computeWindowSeverity(84)).toBe('warning');
    expect(computeWindowSeverity(89)).toBe('warning');
    expect(computeWindowSeverity(89.4)).toBe('warning');
    expect(computeWindowSeverity(89.6)).toBe('critical');
    expect(computeWindowSeverity(90)).toBe('critical');
    expect(computeWindowSeverity(100)).toBe('critical');
    expect(computeWindowSeverity(140)).toBe('critical');
    expect(computeWindowSeverity(Number.NaN)).toBe('healthy');
  });

  it('escalates to critical when rateLimited is true regardless of usedPercent', () => {
    expect(computeWindowSeverity(12, true)).toBe('critical');
    expect(computeWindowSeverity(0, true)).toBe('critical');
  });

  it('never inverts severity when toggling remaining vs used display mode', () => {
    const used = 84;
    const remainingDisplay = computeDisplayPercent(used, 'remaining');
    const usedDisplay = computeDisplayPercent(used, 'used');

    expect(remainingDisplay).toBe(16);
    expect(usedDisplay).toBe(84);
    // 两种展示视角均必须依据 usedPercent 计算健康色档位，保持 warning 不变绿。
    expect(computeWindowSeverity(used)).toBe('warning');
    expect(computeDisplayPercent(36, 'remaining')).toBe(64);
    expect(computeDisplayPercent(36, 'used')).toBe(36);
    expect(clampPercent(-5)).toBe(0);
    expect(clampPercent(105)).toBe(100);
    expect(clampPercent(Number.POSITIVE_INFINITY)).toBe(0);
  });
});

describe('selectPrimaryQuotaSummary', () => {
  const claudeHealthy: ProviderQuotaItem = {
    providerId: 'claude',
    displayName: 'Claude',
    iconKey: 'claude',
    billingKind: 'windowed',
    isActiveInSession: true,
    windows: [
      { id: '5h', label: '5h', usedPercent: 36, resetsAt: minutesLater(138) },
      {
        id: 'weekly',
        label: 'Weekly',
        usedPercent: 19,
        resetsAt: minutesLater(4560),
      },
    ],
  };

  const providerWarning: ProviderQuotaItem = {
    providerId: 'provider-b',
    displayName: 'Provider B',
    iconKey: 'antigravity',
    billingKind: 'windowed',
    poolGroups: [
      {
        id: 'pool-1',
        label: 'Fast Pool',
        windows: [
          {
            id: 'fast-5h',
            label: '5h',
            usedPercent: 22,
            resetsAt: minutesLater(195),
          },
        ],
      },
      {
        id: 'pool-2',
        label: 'Shared Pool',
        windows: [
          {
            id: 'shared-5h',
            label: '5h',
            usedPercent: 84,
            resetsAt: minutesLater(45),
          },
        ],
      },
    ],
  };

  const codexSignedOut: ProviderQuotaItem = {
    providerId: 'codex',
    displayName: 'Codex',
    iconKey: 'codex',
    billingKind: 'unauthenticated',
  };

  const ollamaLocal: ProviderQuotaItem = {
    providerId: 'ollama',
    displayName: 'Ollama',
    iconKey: 'ollama',
    billingKind: 'unlimited_local',
  };

  it('returns an empty healthy summary for an empty provider list', () => {
    expect(selectPrimaryQuotaSummary([], 'claude')).toEqual({
      provider: null,
      window: null,
      severity: 'healthy',
      isEscalated: false,
      isRateLimited: false,
      additionalCount: 0,
      usedPercent: null,
      resetsAt: null,
    });
  });

  it('shows active session provider + additionalCount when all providers are healthy', () => {
    const summary = selectPrimaryQuotaSummary(
      [
        ollamaLocal,
        claudeHealthy,
        codexSignedOut,
        {
          providerId: 'kimi',
          displayName: 'Kimi',
          iconKey: 'kimi',
          billingKind: 'pay_as_you_go',
          meteredSummary: { todayTokens: 142_000, todayCostText: '¥ 3.40' },
        },
      ],
      'claude',
    );

    expect(summary.provider?.providerId).toBe('claude');
    expect(summary.window?.id).toBe('5h');
    expect(summary.usedPercent).toBe(36);
    expect(summary.severity).toBe('healthy');
    expect(summary.isEscalated).toBe(false);
    expect(summary.additionalCount).toBe(3);
  });

  it('automatically floats up a warning provider above a healthy active provider', () => {
    const summary = selectPrimaryQuotaSummary(
      [claudeHealthy, providerWarning, codexSignedOut, ollamaLocal],
      'claude',
    );

    expect(summary.provider?.providerId).toBe('provider-b');
    expect(summary.window?.id).toBe('shared-5h');
    expect(summary.usedPercent).toBe(84);
    expect(summary.severity).toBe('warning');
    expect(summary.isEscalated).toBe(true);
    expect(summary.additionalCount).toBe(3);
  });

  it('prioritizes rate_limited > critical > warning > higher usedPercent > earlier reset', () => {
    const critical92: ProviderQuotaItem = {
      providerId: 'p-crit-92',
      displayName: 'Crit 92',
      iconKey: 'custom',
      billingKind: 'windowed',
      windows: [
        { id: 'w', label: '5h', usedPercent: 92, resetsAt: minutesLater(60) },
      ],
    };
    const critical92Earlier: ProviderQuotaItem = {
      providerId: 'p-crit-92-early',
      displayName: 'Crit 92 Early',
      iconKey: 'custom',
      billingKind: 'windowed',
      windows: [
        { id: 'w', label: '5h', usedPercent: 92, resetsAt: minutesLater(20) },
      ],
    };
    const rateLimited: ProviderQuotaItem = {
      providerId: 'p-429',
      displayName: 'RateLimited',
      iconKey: 'codex',
      billingKind: 'windowed',
      rateLimited: true,
      windows: [
        {
          id: 'w',
          label: '5h',
          usedPercent: 100,
          resetsAt: minutesLater(42),
          rateLimited: true,
        },
      ],
    };

    const critWinner = selectPrimaryQuotaSummary(
      [claudeHealthy, providerWarning, critical92, critical92Earlier],
      'claude',
    );
    expect(critWinner.provider?.providerId).toBe('p-crit-92-early');
    expect(critWinner.severity).toBe('critical');

    const rateLimitWinner = selectPrimaryQuotaSummary(
      [claudeHealthy, providerWarning, critical92Earlier, rateLimited],
      'claude',
    );
    expect(rateLimitWinner.provider?.providerId).toBe('p-429');
    expect(rateLimitWinner.isRateLimited).toBe(true);
    expect(rateLimitWinner.severity).toBe('critical');
  });

  it('works cleanly with a single non-windowed provider (pay_as_you_go or unlimited_local)', () => {
    const kimiOnly: ProviderQuotaItem = {
      providerId: 'kimi',
      displayName: 'Kimi',
      iconKey: 'kimi',
      billingKind: 'pay_as_you_go',
      meteredSummary: { todayTokens: 50_000, todayCostText: '¥ 1.20' },
    };
    const kimiSummary = selectPrimaryQuotaSummary([kimiOnly]);
    expect(kimiSummary.provider?.providerId).toBe('kimi');
    expect(kimiSummary.usedPercent).toBeNull();
    expect(kimiSummary.additionalCount).toBe(0);

    const localSummary = selectPrimaryQuotaSummary([ollamaLocal]);
    expect(localSummary.provider?.providerId).toBe('ollama');
    expect(localSummary.severity).toBe('healthy');
  });
});

describe('sortProvidersForPopover & window helpers', () => {
  it('pins active provider first, then sorts by urgency tier and recency', () => {
    const sorted = sortProvidersForPopover(
      [
        {
          providerId: 'ollama',
          displayName: 'Ollama',
          iconKey: 'ollama',
          billingKind: 'unlimited_local',
          lastUsedAtMs: 500,
        },
        {
          providerId: 'codex',
          displayName: 'Codex',
          iconKey: 'codex',
          billingKind: 'unauthenticated',
          lastUsedAtMs: 400,
        },
        {
          providerId: 'provider-warn',
          displayName: 'Warn Provider',
          iconKey: 'antigravity',
          billingKind: 'windowed',
          windows: [{ id: 'w1', label: '5h', usedPercent: 85 }],
        },
        {
          providerId: 'claude',
          displayName: 'Claude',
          iconKey: 'claude',
          billingKind: 'windowed',
          windows: [{ id: 'w1', label: '5h', usedPercent: 30 }],
        },
        {
          providerId: 'provider-429',
          displayName: 'RateLimited',
          iconKey: 'openai',
          billingKind: 'windowed',
          rateLimited: true,
          windows: [{ id: 'w1', label: '5h', usedPercent: 100 }],
        },
      ],
      'claude',
    );

    expect(sorted.map((p) => p.providerId)).toEqual([
      'claude',
      'provider-429',
      'provider-warn',
      'codex',
      'ollama',
    ]);
  });

  it('picks top 2 constrained windows with pool-group diversity when multiple pools exist', () => {
    const flatTop2 = selectTopConstrainedWindows(
      {
        providerId: 'multi-pool-flat',
        displayName: 'Multi Pool Flat',
        iconKey: 'custom',
        billingKind: 'windowed',
        windows: [
          { id: 'w1', label: 'A', usedPercent: 10 },
          { id: 'w2', label: 'B', usedPercent: 84, resetsAt: minutesLater(45) },
          { id: 'w3', label: 'C', usedPercent: 22, resetsAt: minutesLater(90) },
          { id: 'w4', label: 'D', usedPercent: 6 },
        ],
      },
      2,
    );
    expect(flatTop2.map((w) => w.id)).toEqual(['w2', 'w3']);

    const groupedTop2 = selectTopConstrainedWindows(
      {
        providerId: 'multi-pool-grouped',
        displayName: 'Multi Pool Grouped',
        iconKey: 'custom',
        billingKind: 'windowed',
        poolGroups: [
          {
            id: 'pool-a',
            label: 'Pool A',
            windows: [
              { id: 'a-pro', label: 'A Pro', usedPercent: 22 },
              { id: 'a-lite', label: 'A Lite', usedPercent: 6 },
            ],
          },
          {
            id: 'pool-b',
            label: 'Pool B',
            windows: [
              { id: 'b-5h', label: '5h', usedPercent: 84 },
              { id: 'b-weekly', label: 'Weekly', usedPercent: 32 },
            ],
          },
        ],
      },
      2,
    );
    expect(groupedTop2.map((w) => w.id)).toEqual(['b-5h', 'a-pro']);

    // limit <= 0 或非有限数安全返回空数组
    expect(
      selectTopConstrainedWindows(
        {
          providerId: 'multi-pool-zero',
          displayName: 'Zero',
          iconKey: 'custom',
          billingKind: 'windowed',
          windows: [{ id: 'w1', label: 'A', usedPercent: 50 }],
        },
        0,
      ),
    ).toEqual([]);
    expect(
      selectTopConstrainedWindows(
        {
          providerId: 'multi-pool-neg',
          displayName: 'Neg',
          iconKey: 'custom',
          billingKind: 'windowed',
          windows: [{ id: 'w1', label: 'A', usedPercent: 50 }],
        },
        -3,
      ),
    ).toEqual([]);
    expect(
      selectTopConstrainedWindows(
        {
          providerId: 'multi-pool-nan',
          displayName: 'NaN',
          iconKey: 'custom',
          billingKind: 'windowed',
          windows: [{ id: 'w1', label: 'A', usedPercent: 50 }],
        },
        Number.NaN,
      ),
    ).toEqual([]);
  });

  it('preserves extra flat windows when poolGroups is also provided', () => {
    const groups = resolveProviderPoolGroups({
      providerId: 'hybrid-pools',
      displayName: 'Hybrid',
      iconKey: 'custom',
      billingKind: 'windowed',
      poolGroups: [
        {
          id: 'g-1',
          label: 'Pool A',
          windows: [{ id: 'w-a1', label: 'A1', usedPercent: 20 }],
        },
      ],
      windows: [
        { id: 'w-a1', label: 'A1 dup', usedPercent: 20 },
        { id: 'w-a2', label: 'A2', group: 'Pool A', usedPercent: 45 },
        { id: 'w-extra', label: 'Standalone', usedPercent: 60 },
      ],
    });

    expect(groups).toHaveLength(2);
    expect(groups[0]?.windows.map((w) => w.id)).toEqual(['w-a1', 'w-a2']);
    expect(groups[1]?.windows.map((w) => w.id)).toEqual(['w-extra']);
  });
});

describe('billingKind gating & metered budget guards', () => {
  it('validates monthlyBudgetUsedPercent and spentUsd/budgetUsd against NaN, Infinity, and <= 0', () => {
    expect(resolveMeteredBudgetPercent(undefined)).toBeNull();
    expect(
      resolveMeteredBudgetPercent({ monthlyBudgetUsedPercent: Number.NaN }),
    ).toBeNull();
    expect(
      resolveMeteredBudgetPercent({
        monthlyBudgetUsedPercent: Number.POSITIVE_INFINITY,
      }),
    ).toBeNull();
    expect(
      resolveMeteredBudgetPercent({ monthlyBudgetUsedPercent: -15 }),
    ).toBeNull();
    expect(resolveMeteredBudgetPercent({ monthlyBudgetUsedPercent: 0 })).toBe(
      0,
    );
    expect(
      resolveMeteredBudgetPercent({ monthlyBudgetUsedPercent: 84.4 }),
    ).toBe(84);

    expect(
      resolveMeteredBudgetPercent({ spentUsd: 12, budgetUsd: 0 }),
    ).toBeNull();
    expect(
      resolveMeteredBudgetPercent({ spentUsd: 12, budgetUsd: -50 }),
    ).toBeNull();
    expect(
      resolveMeteredBudgetPercent({ spentUsd: Number.NaN, budgetUsd: 100 }),
    ).toBeNull();
    expect(
      resolveMeteredBudgetPercent({
        spentUsd: 10,
        budgetUsd: Number.POSITIVE_INFINITY,
      }),
    ).toBeNull();
    expect(
      resolveMeteredBudgetPercent({ spentUsd: -5, budgetUsd: 100 }),
    ).toBeNull();
    expect(resolveMeteredBudgetPercent({ spentUsd: 42, budgetUsd: 100 })).toBe(
      42,
    );
  });

  it('ignores stale leftover windows on unauthenticated, unlimited_local, and pay_as_you_go providers', () => {
    const staleWindows = [
      {
        id: 'stale-5h',
        label: '5h',
        usedPercent: 95,
        rateLimited: true,
        resetsAt: minutesLater(30),
      },
    ];

    const signedOutDirty: ProviderQuotaItem = {
      providerId: 'codex-dirty',
      displayName: 'Codex',
      iconKey: 'codex',
      billingKind: 'unauthenticated',
      rateLimited: true,
      windows: staleWindows,
    };
    expect(isProviderRateLimited(signedOutDirty)).toBe(false);
    expect(getMostConstrainedWindow(signedOutDirty)).toBeNull();
    expect(getProviderUsedPercent(signedOutDirty)).toBeNull();
    expect(getProviderSeverity(signedOutDirty)).toBe('healthy');

    const localDirty: ProviderQuotaItem = {
      providerId: 'ollama-dirty',
      displayName: 'Ollama',
      iconKey: 'ollama',
      billingKind: 'unlimited_local',
      rateLimited: true,
      windows: staleWindows,
    };
    expect(isProviderRateLimited(localDirty)).toBe(false);
    expect(getMostConstrainedWindow(localDirty)).toBeNull();
    expect(getProviderUsedPercent(localDirty)).toBeNull();
    expect(getProviderSeverity(localDirty)).toBe('healthy');

    const meteredDirty: ProviderQuotaItem = {
      providerId: 'kimi-dirty',
      displayName: 'Kimi',
      iconKey: 'kimi',
      billingKind: 'pay_as_you_go',
      meteredSummary: {
        todayTokens: 120_000,
        todayCostText: '¥ 2.10',
        monthlyBudgetUsedPercent: Number.NaN,
      },
      windows: staleWindows,
    };
    expect(isProviderRateLimited(meteredDirty)).toBe(false);
    expect(getMostConstrainedWindow(meteredDirty)).toBeNull();
    expect(getProviderUsedPercent(meteredDirty)).toBeNull();
    expect(getProviderSeverity(meteredDirty)).toBe('healthy');

    const metered24hDirty: ProviderQuotaItem = {
      providerId: 'claude-metered-dirty',
      displayName: 'Claude',
      iconKey: 'claude',
      billingKind: 'metered',
      meteredSummary: {
        todayTokens: 320_000,
        todayCostText: '$0.92',
      },
      windows: staleWindows,
    };
    expect(isProviderRateLimited(metered24hDirty)).toBe(false);
    expect(getMostConstrainedWindow(metered24hDirty)).toBeNull();
    expect(getProviderUsedPercent(metered24hDirty)).toBeNull();
    expect(getProviderSeverity(metered24hDirty)).toBe('healthy');

    // 不得因残留窗口抢占健康活跃会话焦点
    const claudeHealthy: ProviderQuotaItem = {
      providerId: 'claude',
      displayName: 'Claude',
      iconKey: 'claude',
      billingKind: 'windowed',
      isActiveInSession: true,
      windows: [{ id: '5h', label: '5h', usedPercent: 30 }],
    };
    const summary = selectPrimaryQuotaSummary(
      [
        claudeHealthy,
        signedOutDirty,
        localDirty,
        meteredDirty,
        metered24hDirty,
      ],
      'claude',
    );
    expect(summary.provider?.providerId).toBe('claude');
    expect(summary.isEscalated).toBe(false);
  });
});

describe('duration and token formatting helpers', () => {
  it('formats compact resets, detailed bilingual resets, elapsed ages, and token counts', () => {
    expect(formatCompactReset(minutesLater(0), NOW_MS)).toBe('<1m');
    expect(formatCompactReset(minutesLater(45), NOW_MS)).toBe('45m');
    expect(formatCompactReset(minutesLater(180), NOW_MS)).toBe('3h');
    expect(formatCompactReset(minutesLater(48 * 60), NOW_MS)).toBe('2d');
    expect(formatCompactReset('invalid', NOW_MS)).toBeNull();

    expect(formatDetailedReset(minutesLater(45), 'zh-CN', NOW_MS)).toBe(
      '45m 后重置',
    );
    expect(formatDetailedReset(minutesLater(195), 'zh-CN', NOW_MS)).toBe(
      '3h 15m 后重置',
    );
    expect(formatDetailedReset(minutesLater(45), 'en', NOW_MS)).toBe(
      'Resets in 45m',
    );
    expect(
      formatDetailedReset(minutesLater(4 * 24 * 60 + 120), 'en', NOW_MS),
    ).toBe('Resets in 4d 2h');

    expect(formatElapsedAge(minutesBefore(12), 'zh-CN', NOW_MS)).toBe(
      '12 分钟前',
    );
    expect(formatElapsedAge(minutesBefore(12), 'en', NOW_MS)).toBe('12m ago');

    expect(formatCompactTokens(850)).toBe('850');
    expect(formatCompactTokens(999)).toBe('999');
    expect(formatCompactTokens(9_950)).toBe('10k');
    expect(formatCompactTokens(142_000)).toBe('142k');
    expect(formatCompactTokens(999_499)).toBe('999k');
    expect(formatCompactTokens(999_500)).toBe('1M');
    expect(formatCompactTokens(999_999)).toBe('1M');
    expect(formatCompactTokens(1_500_000)).toBe('1.5M');
    expect(formatCompactTokens(-5)).toBe('0');
  });
});
