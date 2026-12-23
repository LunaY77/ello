import { describe, expect, it } from 'vitest';

import {
  buildLiveProviderQuotaItems,
  formatMeteredAuthPlanLabel,
  formatMeteredUsdCost,
  mapAgyBucketsToPoolGroups,
  mapAgyQuotaToProviderItem,
  mapMeteredHarnessToProviderItem,
  normalizeProviderKey,
  resolveHarnessDisplayName,
  resolveHarnessIconKey,
} from './provider-quota-mappers';
import {
  getProviderSeverity,
  isProviderRateLimited,
  resolveMeteredBudgetPercent,
  selectPrimaryQuotaSummary,
} from './provider-quota-types';

import type {
  AgyAuthStatusResponse,
  AgyQuotaSnapshot,
  HarnessInfo,
  UsageByHarnessItem,
  UsageReport,
} from '@/lib/api';

const STAMP = '2026-12-23T00:00:00.000Z';
const RESET_SOON = '2026-12-23T01:30:00.000Z';
const RESET_LATER = '2026-12-26T00:00:00.000Z';

function makeHarness(
  harnessId: HarnessInfo['harness_id'],
  overrides: Partial<HarnessInfo> = {},
): HarnessInfo {
  return {
    harness_id: harnessId,
    installed: true,
    healthy: true,
    auth_mode: 'personal_subscription',
    authenticated: true,
    cli_version: '1.0.0',
    latest_version: '1.0.0',
    upgrade_available: false,
    upgrade_hint: null,
    probed_at: STAMP,
    skill_roots: [],
    provider_commands: [],
    models: [],
    capabilities: {
      exact_context_breakdown: true,
      inline_tool_approval: true,
      live_steer: true,
      mid_run_model_switch: true,
      native_compact: true,
      native_fork_any_node: false,
      native_fork_at_head: true,
      native_rewind_any_node: false,
      prompt_suggestions: false,
      streaming_reasoning: true,
      streaming_text: true,
      streaming_tool_events: true,
      supports_smart_auto: true,
    },
    ...overrides,
  };
}

function makeUsageByHarness(
  harness: UsageByHarnessItem['harness'],
  overrides: Partial<UsageByHarnessItem> = {},
): UsageByHarnessItem {
  return {
    harness,
    input_tokens: 100_000,
    output_tokens: 20_000,
    cache_read_tokens: 50_000,
    cache_write_tokens: 10_000,
    total_tokens: 180_000,
    cost_usd_est: 0.92,
    cache_savings_usd_est: 0.25,
    cost_share: 0.6,
    token_share: 0.6,
    run_count: 5,
    session_count: 2,
    ...overrides,
  };
}

function makeUsageReport(
  byHarness: UsageByHarnessItem[],
  overrides: Partial<UsageReport> = {},
): UsageReport {
  return {
    window: '24h',
    window_start: '2026-12-22T00:00:00.000Z',
    window_end: STAMP,
    harness: null,
    bot_id: null,
    input_tokens: 0,
    output_tokens: 0,
    cache_read_tokens: 0,
    cache_write_tokens: 0,
    total_tokens: 0,
    cost_usd_est: 0,
    cache_savings_usd_est: 0,
    run_count: 0,
    session_count: 0,
    active_days: 1,
    current_streak: 1,
    daily_series: [],
    heatmap_days: [],
    by_harness: byHarness,
    by_bot: [],
    limits: [],
    ...overrides,
  };
}

describe('provider-quota-mappers primitives', () => {
  it('normalizes provider keys, display names, icon keys, and USD costs accurately', () => {
    expect(normalizeProviderKey('Antigravity')).toBe('agy');
    expect(normalizeProviderKey('  AGY  ')).toBe('agy');
    expect(normalizeProviderKey('Claude')).toBe('claude');
    expect(normalizeProviderKey('   ')).toBeNull();
    expect(normalizeProviderKey(null)).toBeNull();

    expect(resolveHarnessDisplayName('agy')).toBe('Antigravity');
    expect(resolveHarnessDisplayName('claude')).toBe('Claude');
    expect(resolveHarnessDisplayName('codex')).toBe('Codex');
    expect(resolveHarnessDisplayName('opencode')).toBe('OpenCode');
    expect(resolveHarnessDisplayName('native')).toBe('Ello');
    expect(resolveHarnessDisplayName('custom-engine')).toBe('Custom Engine');

    expect(resolveHarnessIconKey('agy')).toBe('antigravity');
    expect(resolveHarnessIconKey('claude')).toBe('claude');
    expect(resolveHarnessIconKey('opencode')).toBe('opencode');

    expect(formatMeteredUsdCost(0.92, 120_000)).toBe('$0.92');
    expect(formatMeteredUsdCost(0.004, 5_000)).toBe('<$0.01');
    expect(formatMeteredUsdCost(0, 12_000)).toBe('$0.00');
    expect(formatMeteredUsdCost(0, 0)).toBeNull();
    expect(formatMeteredUsdCost(-1, 100)).toBeNull();
    expect(formatMeteredUsdCost(Number.NaN, 100)).toBeNull();

    expect(formatMeteredAuthPlanLabel('personal_subscription').en).toBe(
      'Personal · 24h metered',
    );
    expect(formatMeteredAuthPlanLabel('api_key').en).toBe(
      'API Key · 24h metered',
    );
    expect(formatMeteredAuthPlanLabel('enterprise_adc').en).toBe(
      'Enterprise · 24h metered',
    );
    expect(formatMeteredAuthPlanLabel('unknown').en).toBe('24h metered');
  });
});

describe('mapAgyQuotaToProviderItem & mapAgyBucketsToPoolGroups', () => {
  it('maps healthy AGY grouped buckets with bilingual generic window labels and summary labels', () => {
    const snapshot: AgyQuotaSnapshot = {
      status: 'ok',
      fetched_at: STAMP,
      stale: false,
      error_message: null,
      most_constrained_percent: 84,
      buckets: [
        {
          id: 'gemini-weekly',
          group: 'Gemini models',
          label: 'Weekly',
          window: 'weekly',
          window_minutes: 10080,
          remaining_fraction: 0.78,
          used_percent: 22,
          resets_at: RESET_LATER,
        },
        {
          id: 'claude-5h',
          group: 'Claude models',
          label: '5h',
          window: '5h',
          window_minutes: 300,
          remaining_fraction: 0.16,
          used_percent: 84,
          resets_at: RESET_SOON,
        },
      ],
    };

    const item = mapAgyQuotaToProviderItem({
      harness: makeHarness('agy'),
      snapshot,
      auth: {
        authenticated: true,
        auth_mode: 'personal_subscription',
        flow: null,
      },
    });

    expect(item).not.toBeNull();
    if (!item) throw new Error('expected mapped AGY item');
    expect(item.providerId).toBe('agy');
    expect(item.billingKind).toBe('windowed');
    expect(item.canSwitchAccount).toBe(true);
    expect(item.stale).toBe(false);
    expect(item.poolGroups).toHaveLength(2);
    expect(item.poolGroups?.[0]?.label).toBe('Gemini models');
    expect(item.poolGroups?.[0]?.windows[0]).toMatchObject({
      id: 'gemini-weekly',
      usedPercent: 22,
      resetsAt: RESET_LATER,
      label: { zh: '本周窗口', en: 'Weekly' },
      summaryLabel: { zh: 'Gemini · 本周窗口', en: 'Gemini · Weekly' },
    });
    expect(item.poolGroups?.[1]?.windows[0]).toMatchObject({
      id: 'claude-5h',
      usedPercent: 84,
      resetsAt: RESET_SOON,
      label: { zh: '5 小时窗口', en: '5h window' },
      summaryLabel: { zh: 'Claude · 5 小时窗口', en: 'Claude · 5h window' },
    });
    expect(getProviderSeverity(item)).toBe('warning');
  });

  it('derives usedPercent from remaining_fraction when used_percent is non-finite and deduplicates bucket IDs', () => {
    const groups = mapAgyBucketsToPoolGroups([
      {
        id: 'dup',
        group: 'Gemini models',
        label: 'Gemini 3 Pro',
        window: '5h',
        window_minutes: 300,
        remaining_fraction: 0.25,
        used_percent: Number.NaN,
        resets_at: RESET_SOON,
      },
      {
        id: 'dup',
        group: 'Gemini models',
        label: 'Gemini 3 Flash',
        window: '5h',
        window_minutes: 300,
        remaining_fraction: 0.9,
        used_percent: 10,
        resets_at: RESET_LATER,
      },
    ]);

    expect(groups).toHaveLength(1);
    expect(groups[0]?.windows.map((w) => w.id)).toEqual(['dup', 'dup-1']);
    expect(groups[0]?.windows[0]?.usedPercent).toBe(75);
    expect(groups[0]?.windows[0]?.summaryLabel).toBeUndefined();
  });

  it('marks only exhausted bucket rateLimited on rate_limited status without clobbering healthy sibling pools', () => {
    const snapshot: AgyQuotaSnapshot = {
      status: 'rate_limited',
      fetched_at: STAMP,
      stale: false,
      error_message: null,
      most_constrained_percent: 100,
      buckets: [
        {
          id: 'gemini-weekly',
          group: 'Gemini models',
          label: 'Weekly',
          window: 'weekly',
          window_minutes: 10080,
          remaining_fraction: 0.78,
          used_percent: 22,
          resets_at: RESET_LATER,
        },
        {
          id: 'claude-5h',
          group: 'Claude models',
          label: '5h',
          window: '5h',
          window_minutes: 300,
          remaining_fraction: 0,
          used_percent: 100,
          resets_at: RESET_SOON,
        },
      ],
    };

    const item = mapAgyQuotaToProviderItem({
      harness: makeHarness('agy'),
      snapshot,
    });

    expect(item).not.toBeNull();
    if (!item) throw new Error('expected mapped AGY item');
    expect(item.rateLimited).toBe(false);
    expect(item.poolGroups?.[0]?.windows[0]?.rateLimited).toBeUndefined();
    expect(item.poolGroups?.[0]?.windows[0]?.usedPercent).toBe(22);
    expect(item.poolGroups?.[1]?.windows[0]?.rateLimited).toBe(true);
    expect(isProviderRateLimited(item)).toBe(true);
    expect(getProviderSeverity(item)).toBe('critical');
  });

  it('handles rate_limited status with empty buckets at the provider level', () => {
    const item = mapAgyQuotaToProviderItem({
      harness: makeHarness('agy'),
      snapshot: {
        status: 'rate_limited',
        fetched_at: STAMP,
        stale: false,
        error_message: null,
        most_constrained_percent: 100,
        buckets: [],
      },
    });

    expect(item).not.toBeNull();
    if (!item) throw new Error('expected mapped AGY item');
    expect(item.rateLimited).toBe(true);
    expect(isProviderRateLimited(item)).toBe(true);
    expect(getProviderSeverity(item)).toBe('critical');
  });

  it('maps missing_credentials, active login flow, and no_subscription honestly', () => {
    const waitingAuth: AgyAuthStatusResponse = {
      authenticated: false,
      auth_mode: 'personal_subscription',
      flow: {
        flow_id: 'flow_1',
        intent: 'sign_in',
        phase: 'waiting',
        url: 'https://accounts.google.com/o/oauth2/auth',
        opens_host_browser: true,
        expires_at: RESET_SOON,
        error: null,
      },
    };

    const signedOut = mapAgyQuotaToProviderItem({
      harness: makeHarness('agy', { authenticated: false }),
      snapshot: {
        status: 'missing_credentials',
        fetched_at: STAMP,
        stale: false,
        error_message: null,
        buckets: [],
      },
      auth: waitingAuth,
    });

    expect(signedOut?.billingKind).toBe('unauthenticated');
    expect(signedOut?.unauthenticatedReason).toBe('signed_out');
    expect(signedOut?.unauthenticatedHint).toEqual({
      zh: '正在等待 Google 登录授权完成…',
      en: 'Waiting for Google sign-in to complete…',
    });

    const noPlan = mapAgyQuotaToProviderItem({
      harness: makeHarness('agy'),
      snapshot: {
        status: 'no_subscription',
        fetched_at: STAMP,
        stale: false,
        error_message: 'Subscription expired on this Google account.',
        buckets: [],
      },
    });

    expect(noPlan?.billingKind).toBe('unauthenticated');
    expect(noPlan?.unauthenticatedReason).toBe('no_plan');
    expect(noPlan?.canSwitchAccount).toBe(true);
    expect(noPlan?.unauthenticatedHint).toBe(
      'Subscription expired on this Google account.',
    );
  });

  it('preserves cached buckets on error/stale refresh failure and omits uninstalled unavailable AGY', () => {
    const staleError = mapAgyQuotaToProviderItem({
      harness: makeHarness('agy'),
      snapshot: {
        status: 'error',
        fetched_at: STAMP,
        stale: true,
        error_message: 'Upstream 503',
        buckets: [
          {
            id: 'gemini-weekly',
            group: 'Gemini models',
            label: 'Weekly',
            window: 'weekly',
            window_minutes: 10080,
            remaining_fraction: 0.65,
            used_percent: 35,
            resets_at: RESET_LATER,
          },
        ],
      },
    });

    expect(staleError?.billingKind).toBe('error');
    expect(staleError?.stale).toBe(true);
    expect(staleError?.poolGroups).toHaveLength(1);

    const loadingItem = mapAgyQuotaToProviderItem({
      harness: makeHarness('agy'),
      snapshot: null,
      loading: true,
    });
    expect(loadingItem?.loading).toBe(true);
    expect(loadingItem?.poolGroups).toEqual([]);

    const omitted = mapAgyQuotaToProviderItem({
      harness: makeHarness('agy', { installed: false }),
      snapshot: {
        status: 'unavailable',
        fetched_at: null,
        stale: false,
        error_message: null,
        buckets: [],
      },
    });
    expect(omitted).toBeNull();
  });
});

describe('buildLiveProviderQuotaItems & metered 24h aggregation', () => {
  it('combines AGY real quota pools with Claude/Codex/Native 24h metered items without fabricating percentages', () => {
    const items = buildLiveProviderQuotaItems({
      harnesses: [
        makeHarness('claude', { auth_mode: 'personal_subscription' }),
        makeHarness('agy', { auth_mode: 'personal_subscription' }),
        makeHarness('codex', { auth_mode: 'api_key' }),
        makeHarness('native', { auth_mode: 'unknown' }),
      ],
      agyQuota: {
        status: 'ok',
        fetched_at: STAMP,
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
            resets_at: RESET_LATER,
          },
        ],
      },
      usage24h: makeUsageReport([
        makeUsageByHarness('claude', {
          total_tokens: 329_900,
          cost_usd_est: 0.92,
        }),
        makeUsageByHarness('agy', {
          total_tokens: 122_000,
          cost_usd_est: 0.31,
        }),
        makeUsageByHarness('codex', {
          total_tokens: 79_815,
          cost_usd_est: 0.18,
        }),
      ]),
      activeProviderId: 'claude',
    });

    // AGY 不重复出现为 metered；其余 3 个已安装引擎全为 metered
    expect(items.map((p) => p.providerId)).toEqual([
      'agy',
      'claude',
      'codex',
      'native',
    ]);

    const claude = items.find((p) => p.providerId === 'claude');
    expect(claude).toMatchObject({
      billingKind: 'metered',
      displayName: 'Claude',
      isActiveInSession: true,
      meteredSummary: {
        todayTokens: 329_900,
        todayCostText: '$0.92',
        planLabel: {
          zh: '个人订阅 · 24h 计量',
          en: 'Personal · 24h metered',
        },
      },
    });
    expect(resolveMeteredBudgetPercent(claude?.meteredSummary)).toBeNull();
    expect(claude?.windows).toBeUndefined();
    expect(claude?.poolGroups).toBeUndefined();

    const codex = items.find((p) => p.providerId === 'codex');
    expect(codex?.billingKind).toBe('metered');
    expect(codex?.meteredSummary?.todayCostText).toBe('$0.18');
    expect(resolveMeteredBudgetPercent(codex?.meteredSummary)).toBeNull();

    const nativeItem = items.find((p) => p.providerId === 'native');
    expect(nativeItem?.billingKind).toBe('metered');
    expect(nativeItem?.meteredSummary?.todayTokens).toBe(0);
    expect(nativeItem?.meteredSummary?.todayCostText).toBeNull();

    // 全健康且活跃会话为 Claude 时，主触发器聚焦 Claude；不强行抢占
    const summary = selectPrimaryQuotaSummary(items, 'claude');
    expect(summary.provider?.providerId).toBe('claude');
    expect(summary.additionalCount).toBe(3);
  });

  it('supports extra engines such as OpenCode and aggregates duplicate usage entries cleanly', () => {
    const opencodeItem = mapMeteredHarnessToProviderItem({
      harnessId: 'opencode',
      usageItem: {
        ...makeUsageByHarness('claude'),
        harness: 'opencode' as UsageByHarnessItem['harness'],
        total_tokens: 45_200,
        cost_usd_est: 0.14,
      },
    });

    expect(opencodeItem).toMatchObject({
      providerId: 'opencode',
      displayName: 'OpenCode',
      iconKey: 'opencode',
      billingKind: 'metered',
      meteredSummary: {
        todayTokens: 45_200,
        todayCostText: '$0.14',
      },
    });

    const merged = buildLiveProviderQuotaItems({
      harnesses: [makeHarness('claude')],
      usage24h: makeUsageReport([
        makeUsageByHarness('claude', {
          total_tokens: 100_000,
          cost_usd_est: 0.4,
        }),
        makeUsageByHarness('claude', {
          total_tokens: 50_000,
          cost_usd_est: 0.25,
        }),
      ]),
    });

    expect(merged).toHaveLength(1);
    expect(merged[0]?.meteredSummary?.todayTokens).toBe(150_000);
    expect(merged[0]?.meteredSummary?.todayCostText).toBe('$0.65');
  });

  it('returns an empty list when no harness is installed and 24h usage has no active providers', () => {
    const empty = buildLiveProviderQuotaItems({
      harnesses: [
        makeHarness('claude', { installed: false }),
        makeHarness('agy', { installed: false }),
        makeHarness('codex', { installed: false }),
        makeHarness('native', { installed: false }),
      ],
      agyQuota: {
        status: 'unavailable',
        fetched_at: null,
        stale: false,
        error_message: null,
        buckets: [],
      },
      usage24h: makeUsageReport([]),
    });

    expect(empty).toEqual([]);
  });

  it('guards against Object.prototype key collisions (__proto__, constructor, toString, valueOf)', () => {
    const protoKeys = ['__proto__', 'constructor', 'toString', 'valueOf'];
    for (const key of protoKeys) {
      const display = resolveHarnessDisplayName(key);
      expect(typeof display).toBe('string');
      expect(display.length).toBeGreaterThan(0);
      expect(typeof resolveHarnessIconKey(key)).toBe('string');
    }

    const adversarialHarnesses = protoKeys.map((key) =>
      makeHarness(key as HarnessInfo['harness_id'], { installed: true }),
    );
    const items = buildLiveProviderQuotaItems({
      harnesses: [makeHarness('claude'), ...adversarialHarnesses],
      usage24h: makeUsageReport([]),
    });

    // Claude 按规范序排在最前，全部原型键均返回合法字符串且无 NaN 排序破坏
    expect(items[0]?.providerId).toBe('claude');
    expect(items).toHaveLength(5);
    for (const item of items) {
      expect(typeof item.displayName).toBe('string');
      expect(item.displayName).not.toBe('[object Object]');
    }
  });

  it('clamps negative per-row costs in mergeUsageByHarness and keeps paused/pending AGY non-error', () => {
    const clamped = buildLiveProviderQuotaItems({
      harnesses: [makeHarness('claude'), makeHarness('codex')],
      usage24h: makeUsageReport([
        makeUsageByHarness('claude', {
          total_tokens: 100_000,
          cost_usd_est: -4.5,
          cache_savings_usd_est: -1.2,
        }),
        makeUsageByHarness('claude', {
          total_tokens: 50_000,
          cost_usd_est: 0.92,
          cache_savings_usd_est: 0.3,
        }),
        makeUsageByHarness('codex', {
          total_tokens: 0,
          cost_usd_est: -2.0,
          run_count: 1,
        }),
      ]),
    });

    const claude = clamped.find((p) => p.providerId === 'claude');
    expect(claude?.meteredSummary?.todayTokens).toBe(150_000);
    expect(claude?.meteredSummary?.todayCostText).toBe('$0.92');

    const codex = clamped.find((p) => p.providerId === 'codex');
    expect(codex?.meteredSummary?.todayCostText).toBeNull();

    const pausedAgy = mapAgyQuotaToProviderItem({
      harness: makeHarness('agy'),
      snapshot: null,
      loading: false,
      pending: true,
    });
    expect(pausedAgy).not.toBeNull();
    expect(pausedAgy?.billingKind).toBe('windowed');
    expect(pausedAgy?.loading).toBe(false);
    expect(pausedAgy?.poolGroups).toEqual([]);
  });
});
