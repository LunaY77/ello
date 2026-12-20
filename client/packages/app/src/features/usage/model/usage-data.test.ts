import { describe, expect, it } from 'vitest';

import { adaptApiUsageReport, emptyUsageReport } from './usage-data';

import type { UsageReportWithModels as ApiUsageReport } from '@/lib/api';

function sampleApiUsage(
  overrides: Partial<ApiUsageReport> = {},
): ApiUsageReport {
  return {
    window: '30d',
    window_start: '2026-11-20T00:00:00.000Z',
    window_end: '2026-12-20T00:00:00.000Z',
    run_count: 24,
    session_count: 14,
    total_tokens: 180_000,
    input_tokens: 100_000,
    output_tokens: 20_000,
    cache_read_tokens: 50_000,
    cache_write_tokens: 10_000,
    cost_usd_est: 4.82,
    cache_savings_usd_est: 1.35,
    active_days: 6,
    current_streak: 3,
    by_harness: [
      {
        harness: 'claude',
        run_count: 18,
        session_count: 10,
        total_tokens: 140_000,
        input_tokens: 80_000,
        output_tokens: 15_000,
        cache_read_tokens: 35_000,
        cache_write_tokens: 10_000,
        cost_usd_est: 3.9,
        cache_savings_usd_est: 1.1,
        cost_share: 0.81,
        token_share: 0.78,
      },
      {
        harness: 'codex',
        run_count: 6,
        session_count: 4,
        total_tokens: 40_000,
        input_tokens: 20_000,
        output_tokens: 5_000,
        cache_read_tokens: 15_000,
        cache_write_tokens: 0,
        cost_usd_est: 0.92,
        cache_savings_usd_est: 0.25,
        cost_share: 0.19,
        token_share: 0.22,
      },
    ],
    by_bot: [
      {
        bot_id: 'bot_dev',
        bot_name: 'Dev Lead',
        run_count: 24,
        session_count: 14,
        total_tokens: 180_000,
        input_tokens: 100_000,
        output_tokens: 20_000,
        cache_read_tokens: 50_000,
        cache_write_tokens: 10_000,
        cost_usd_est: 4.82,
        cache_savings_usd_est: 1.35,
      },
    ],
    daily_series: [],
    heatmap_days: [],
    limits: [],
    ...overrides,
  };
}

describe('adaptApiUsageReport (honest reference cost & Bot breakdown)', () => {
  it('maps backend cost_usd_est and by_bot without fabricating per-token-type USD weights', () => {
    const report = adaptApiUsageReport(sampleApiUsage());
    expect(report.netSpendUsd).toBe(4.82);
    expect(report.cacheSavingsUsd).toBe(1.35);
    expect(report.breakdownDimension).toBe('bot');
    expect(report.models[0]?.model).toBe('Dev Lead');
    expect('costByType' in report).toBe(false);
  });

  it('switches breakdownDimension to provider when by_bot is empty', () => {
    const report = adaptApiUsageReport(sampleApiUsage({ by_bot: [] }));
    expect(report.breakdownDimension).toBe('provider');
    expect(report.models.map((m) => m.model)).toEqual(['claude', 'codex']);
    expect(emptyUsageReport('7d').breakdownDimension).toBe('bot');
  });

  it('maps optional /v1/usage by_model breakdown buckets cleanly when present', () => {
    const report = adaptApiUsageReport(
      sampleApiUsage({
        by_model: [
          {
            model: 'claude-sonnet-4-6',
            harness: 'claude',
            run_count: 14,
            session_count: 8,
            total_tokens: 117_000,
            input_tokens: 70_000,
            output_tokens: 12_000,
            cached_tokens: 30_000,
            cache_read_tokens: 30_000,
            cache_write_tokens: 5_000,
            cost_usd_est: 3.45,
            cache_savings_usd_est: 0.85,
          },
          {
            model: 'gpt-5.4',
            harness: 'codex',
            run_count: 5,
            session_count: 4,
            total_tokens: 34_000,
            input_tokens: 20_000,
            output_tokens: 4_000,
            cached_tokens: 10_000,
            cache_read_tokens: 10_000,
            cache_write_tokens: 0,
            cost_usd_est: 0.92,
            cache_savings_usd_est: 0.25,
          },
        ],
      }),
    );
    expect(report.byModel).toHaveLength(2);
    expect(report.byModel?.[0]).toMatchObject({
      model: 'claude-sonnet-4-6',
      harness: 'claude',
      costUsd: 3.45,
      inputTokens: 70_000,
      outputTokens: 12_000,
      cacheReadTokens: 30_000,
    });
    expect(report.byModel?.[1]?.model).toBe('gpt-5.4');
  });
});
