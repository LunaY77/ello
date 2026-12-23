import { describe, expect, it } from 'vitest';

import {
  adaptSettingsUsageApiReport,
  buildSmoothAreaPath,
  buildSmoothCurvePath,
  buildTrendChartGeometry,
  clampHeatmapLevel,
  classifyHeatmapLevel,
  computeBarWidthPercent,
  computeCacheHitRate,
  computeSafeShare,
  computeTokenMixSegments,
  computeTrendHitZones,
  createEmptySettingsUsageReport,
  filterSettingsUsageReport,
  findPeakDayIndex,
  formatAxisDateLabel,
  formatCacheHitRate,
  formatLimitWindowLabel,
  formatReadableDayLabel,
  formatShare,
  formatTokenCount,
  formatUsd,
  formatWindowButtonLabel,
  formatWindowSummaryLabel,
  hasActiveSettingsUsageFilters,
  isSettingsUsageReportEmpty,
  normalizeShares,
  resolveBotFilterOptions,
  resolveLimitTone,
  sanitizeBotDisplayName,
  sanitizeFiniteNumber,
  sanitizeNonNegativeInt,
  sanitizeNonNegativeNumber,
  SETTINGS_USAGE_WINDOWS,
  settingsUsageHarnessColor,
} from './settings-usage-helpers';

import type { UsageReportWithModels } from '@/lib/api';

describe('settings-usage-helpers (pure Node logic)', () => {
  it('enforces exact real UsageWindow enum values without fake all option', () => {
    expect(SETTINGS_USAGE_WINDOWS).toEqual(['24h', '7d', '30d', '90d']);
    expect(formatWindowButtonLabel('24h', 'zh-CN')).toBe('24h');
    expect(formatWindowButtonLabel('7d', 'zh-CN')).toBe('7 天');
    expect(formatWindowButtonLabel('30d', 'en')).toBe('30d');
    expect(formatWindowSummaryLabel('90d', 'zh-CN')).toBe('最近 90 天');
    expect(formatWindowSummaryLabel('24h', 'en')).toBe('Past 24 hours');
  });

  it('defends against NaN, Infinity, negative numbers, and nullish values in sanitizers and formatters', () => {
    expect(sanitizeFiniteNumber(Number.NaN, 7)).toBe(7);
    expect(sanitizeFiniteNumber(Number.POSITIVE_INFINITY, 3)).toBe(3);
    expect(sanitizeFiniteNumber(Number.NEGATIVE_INFINITY, 0)).toBe(0);
    expect(sanitizeFiniteNumber(undefined, 5)).toBe(5);
    expect(sanitizeNonNegativeNumber(-42)).toBe(0);
    expect(sanitizeNonNegativeNumber(Number.NaN)).toBe(0);
    expect(sanitizeNonNegativeInt(12.6)).toBe(13);
    expect(sanitizeNonNegativeInt(-9.9)).toBe(0);

    // 包装版格式化函数严禁输出 $NaN / InfinityB / NaN% / 负数
    expect(formatUsd(Number.NaN)).toBe('$0.00');
    expect(formatUsd(Number.POSITIVE_INFINITY)).toBe('$0.00');
    expect(formatUsd(-12.34)).toBe('$0.00');
    expect(formatUsd(undefined)).toBe('$0.00');
    expect(formatTokenCount(Number.NaN)).toBe('0');
    expect(formatTokenCount(Number.POSITIVE_INFINITY)).toBe('0');
    expect(formatTokenCount(-999)).toBe('0');
    expect(formatTokenCount(null)).toBe('0');
    expect(formatShare(Number.NaN)).toBe('0.0%');
    expect(formatShare(Number.POSITIVE_INFINITY)).toBe('0.0%');
    expect(formatShare(-0.5)).toBe('0.0%');
    expect(formatShare(1.8)).toBe('100.0%');
  });

  it('computes cache hit rate safely: returns — for 0 denominator, omits .0 on integers, preserves 1 decimal otherwise', () => {
    // 0 分母诚实返回 '—'（Spec §3.1）
    expect(computeCacheHitRate(0, 0, 0)).toEqual({
      ratio: 0,
      percent: 0,
      hasDenominator: false,
    });
    expect(formatCacheHitRate(0, 0, 0)).toBe('—');
    expect(formatCacheHitRate(Number.NaN, Number.POSITIVE_INFINITY, -5)).toBe(
      '—',
    );

    // 非零分母且 0 命中 -> '0%'
    expect(formatCacheHitRate(1000, 0, 0)).toBe('0%');

    // 整数百分比省略 '.0'
    expect(formatCacheHitRate(500, 500, 0)).toBe('50%');

    // 标准场景：28.6M / (9.6M + 28.6M + 1.85M) = 71.41% -> 71.4%
    const normal = computeCacheHitRate(9_600_000, 28_600_000, 1_850_000);
    expect(normal.hasDenominator).toBe(true);
    expect(normal.percent).toBe(71.4);
    expect(formatCacheHitRate(9_600_000, 28_600_000, 1_850_000)).toBe('71.4%');

    // 100% 命中边界
    expect(formatCacheHitRate(0, 5000, 0)).toBe('100%');
  });

  it('normalizes shares safely across empty, all-zero, and NaN/negative inputs', () => {
    expect(normalizeShares([])).toEqual([]);
    expect(normalizeShares([0, 0, 0])).toEqual([0, 0, 0]);
    expect(
      normalizeShares([Number.NaN, -10, Number.POSITIVE_INFINITY]),
    ).toEqual([0, 0, 0]);

    const shares = normalizeShares([20, 30, 50]);
    expect(shares[0]).toBeCloseTo(0.2, 6);
    expect(shares[1]).toBeCloseTo(0.3, 6);
    expect(shares[2]).toBeCloseTo(0.5, 6);
    expect(shares.reduce((a, b) => a + b, 0)).toBeCloseTo(1, 6);

    expect(computeSafeShare(10, 0)).toBe(0);
    expect(computeSafeShare(Number.NaN, 100)).toBe(0);
    expect(computeSafeShare(250, 100)).toBe(1);
    expect(computeBarWidthPercent(0)).toBe(0);
    expect(computeBarWidthPercent(0.001, 2)).toBe(2);
    expect(computeBarWidthPercent(1.5)).toBe(100);
  });

  it('classifies heatmap levels into 0..4 quartiles safely', () => {
    expect(classifyHeatmapLevel(0, 100)).toBe(0);
    expect(classifyHeatmapLevel(-5, 100)).toBe(0);
    expect(classifyHeatmapLevel(50, 0)).toBe(0);
    expect(classifyHeatmapLevel(Number.NaN, 100)).toBe(0);
    expect(classifyHeatmapLevel(10, 100)).toBe(1);
    expect(classifyHeatmapLevel(25, 100)).toBe(1);
    expect(classifyHeatmapLevel(40, 100)).toBe(2);
    expect(classifyHeatmapLevel(65, 100)).toBe(3);
    expect(classifyHeatmapLevel(95, 100)).toBe(4);

    expect(clampHeatmapLevel(-2)).toBe(0);
    expect(clampHeatmapLevel(99)).toBe(4);
    expect(clampHeatmapLevel(Number.NaN)).toBe(0);
  });

  it('strips leading @ from bot names and deduplicates bot filter options', () => {
    expect(sanitizeBotDisplayName('@主控')).toBe('主控');
    expect(sanitizeBotDisplayName('@@lead-mac ')).toBe('lead-mac');
    expect(sanitizeBotDisplayName('   ', '@fallback')).toBe('fallback');

    const opts = resolveBotFilterOptions(
      [
        { id: 'b1', name: '@主控', avatar: 'preset:lead' },
        { id: 'b1', name: '@重复主控', avatar: 'preset:lead' },
        { id: 'b2', name: '后端', avatar: 'preset:backend' },
      ],
      [],
    );
    expect(opts).toEqual([
      { id: 'b1', name: '主控', avatar: 'preset:lead' },
      { id: 'b2', name: '后端', avatar: 'preset:backend' },
    ]);
  });

  it('builds safe token mix segments and limit health tones with semantic CSS vars only', () => {
    const segments = computeTokenMixSegments({
      cacheRead: 600,
      input: 200,
      output: 150,
      cacheWrite: 50,
    });
    expect(segments.map((s) => s.id)).toEqual([
      'cacheRead',
      'input',
      'output',
      'cacheWrite',
    ]);
    expect(segments[0]?.ratio).toBeCloseTo(0.6, 5);
    expect(segments[2]?.ratio).toBeCloseTo(0.15, 5);

    expect(resolveLimitTone({ unit: 'quota_percent', usedPercent: 35 })).toBe(
      'success',
    );
    expect(resolveLimitTone({ unit: 'quota_percent', usedPercent: 82 })).toBe(
      'warning',
    );
    expect(resolveLimitTone({ unit: 'quota_percent', usedPercent: 93 })).toBe(
      'destructive',
    );
    expect(resolveLimitTone({ unit: 'concurrent_runs', usedPercent: 50 })).toBe(
      'primary',
    );
    expect(resolveLimitTone({ unit: 'concurrent_runs', usedPercent: 96 })).toBe(
      'destructive',
    );

    for (const h of ['claude', 'agy', 'codex', 'native'] as const) {
      expect(settingsUsageHarnessColor(h)).toMatch(/^var\(--/);
    }
  });

  it('handles 0, 1, and multi-point SVG trend chart geometry without NaN coordinates', () => {
    expect(buildSmoothCurvePath([], 10, 100)).toBe('');
    expect(buildSmoothAreaPath([], 10, 100)).toBe('');
    expect(buildSmoothCurvePath([{ x: 50, y: 40 }], 10, 100)).toBe(
      'M 50.0 40.0',
    );

    const emptyGeo = buildTrendChartGeometry([], [], 'cost');
    expect(emptyGeo.series).toEqual([]);
    expect(emptyGeo.xTickIndices).toEqual([]);
    expect(findPeakDayIndex([], 'cost')).toBeNull();

    const singleDay = [
      {
        date: '2026-12-23',
        label: 'DEC 23',
        sessions: 2,
        runs: 6,
        costUsd: 1.5,
        cacheSavingsUsd: 0.4,
        tokens: 200_000,
        costByHarness: { claude: 1.5 },
        tokensByHarness: { claude: 200_000 },
      },
    ];
    const singleGeo = buildTrendChartGeometry(
      singleDay,
      [
        {
          harness: 'claude',
          sessions: 2,
          runs: 6,
          costUsd: 1.5,
          costShare: 1,
          tokens: 200_000,
          tokenShare: 1,
        },
      ],
      'cost',
    );
    expect(singleGeo.xTickIndices).toEqual([0]);
    expect(singleGeo.series[0]?.linePath).not.toContain('NaN');
    expect(singleGeo.series[0]?.areaPath).not.toContain('NaN');

    expect(formatAxisDateLabel('2026-12-18')).toBe('DEC 18');
    expect(formatReadableDayLabel('2026-12-18', 'zh-CN')).toBe('12月18日');
    expect(formatReadableDayLabel('2026-12-18', 'en')).toBe('Dec 18');

    // 钳制悬停命中列区间：1 / 2(24h) / 7(7d) / 30(30d) / 90(90d) 点均严格落于 [padLeft, plotRight]
    const padLeft = 44;
    const plotRight = 480;
    for (const count of [1, 2, 7, 30, 90]) {
      const stepX = count > 1 ? (plotRight - padLeft) / (count - 1) : 0;
      const zones = computeTrendHitZones(count, padLeft, plotRight, stepX);
      expect(zones).toHaveLength(count);
      for (const zone of zones) {
        expect(zone.x).toBeGreaterThanOrEqual(padLeft - 1e-6);
        expect(zone.x + zone.width).toBeLessThanOrEqual(plotRight + 1e-6);
        expect(zone.width).toBeGreaterThan(0);
      }
    }

    // daily 非空但 providers 为空时，仍须绘制单条总趋势线，不能只剩空坐标轴
    const aggregateOnlyGeo = buildTrendChartGeometry(
      [
        ...singleDay,
        {
          date: '2026-12-24',
          label: 'DEC 24',
          sessions: 3,
          runs: 9,
          costUsd: 2.5,
          cacheSavingsUsd: 0.7,
          tokens: 340_000,
          costByHarness: {},
          tokensByHarness: {},
        },
      ],
      [],
      'cost',
    );
    expect(aggregateOnlyGeo.series).toHaveLength(1);
    expect(aggregateOnlyGeo.series[0]?.id).toBe('total');
    expect(aggregateOnlyGeo.series[0]?.linePath).toContain('C ');
    expect(aggregateOnlyGeo.series[0]?.areaPath).toContain('Z');
    expect(aggregateOnlyGeo.hitZones).toHaveLength(2);
    expect(
      (aggregateOnlyGeo.hitZones[1]?.x ?? 0) +
        (aggregateOnlyGeo.hitZones[1]?.width ?? 0),
    ).toBeLessThanOrEqual(480);
  });

  it('localizes single-engine concurrent_runs and strips duplicate provider prefixes in limit window labels', () => {
    expect(
      formatLimitWindowLabel(
        { harness: null, windowLabel: 'Concurrency', unit: 'concurrent_runs' },
        '全局并发上限',
        'zh-CN',
      ),
    ).toBe('');
    expect(
      formatLimitWindowLabel(
        {
          harness: 'claude',
          windowLabel: 'Claude Code Concurrency',
          unit: 'concurrent_runs',
        },
        'Claude Code',
        'zh-CN',
      ),
    ).toBe('并发上限');
    expect(
      formatLimitWindowLabel(
        { harness: 'claude', windowLabel: '5h Window', unit: 'quota_percent' },
        'Claude Code',
        'zh-CN',
      ),
    ).toBe('5 小时窗口');
    expect(
      formatLimitWindowLabel(
        { harness: 'claude', windowLabel: '5h Window', unit: 'quota_percent' },
        'Claude Code',
        'en',
      ),
    ).toBe('5h window');
  });

  it('adapts real GET /v1/usage payload preserving run_count, by_model, by_bot, and limits', () => {
    const apiPayload: UsageReportWithModels = {
      window: '30d',
      window_start: '2026-11-24T00:00:00Z',
      window_end: '2026-12-23T23:59:59Z',
      session_count: 12,
      run_count: 84,
      input_tokens: 400_000,
      output_tokens: 100_000,
      cache_read_tokens: 500_000,
      cache_write_tokens: 100_000,
      total_tokens: 1_100_000,
      cost_usd_est: 6.45,
      cache_savings_usd_est: 2.15,
      active_days: 19,
      current_streak: 5,
      by_harness: [
        {
          harness: 'claude',
          session_count: 8,
          run_count: 60,
          input_tokens: 300_000,
          output_tokens: 70_000,
          cache_read_tokens: 400_000,
          cache_write_tokens: 80_000,
          total_tokens: 850_000,
          cost_usd_est: 5.0,
          cache_savings_usd_est: 1.8,
          cost_share: 0.775,
          token_share: 0.773,
        },
        {
          harness: 'codex',
          session_count: 4,
          run_count: 24,
          input_tokens: 100_000,
          output_tokens: 30_000,
          cache_read_tokens: 100_000,
          cache_write_tokens: 20_000,
          total_tokens: 250_000,
          cost_usd_est: 1.45,
          cache_savings_usd_est: 0.35,
          cost_share: 0.225,
          token_share: 0.227,
        },
      ],
      by_bot: [
        {
          bot_id: 'bot-1',
          bot_name: '@主控',
          session_count: 7,
          run_count: 50,
          input_tokens: 250_000,
          output_tokens: 60_000,
          cache_read_tokens: 300_000,
          cache_write_tokens: 60_000,
          total_tokens: 670_000,
          cost_usd_est: 4.1,
          cache_savings_usd_est: 1.4,
        },
        {
          bot_id: 'bot-2',
          bot_name: '后端',
          session_count: 5,
          run_count: 34,
          input_tokens: 150_000,
          output_tokens: 40_000,
          cache_read_tokens: 200_000,
          cache_write_tokens: 40_000,
          total_tokens: 430_000,
          cost_usd_est: 2.35,
          cache_savings_usd_est: 0.75,
        },
      ],
      by_model: [
        {
          model: 'claude-sonnet-4-5',
          harness: 'claude',
          session_count: 8,
          run_count: 60,
          input_tokens: 300_000,
          output_tokens: 70_000,
          cached_tokens: 400_000,
          cache_read_tokens: 400_000,
          cache_write_tokens: 80_000,
          total_tokens: 850_000,
          cost_usd_est: 5.0,
          cache_savings_usd_est: 1.8,
        },
        {
          model: 'gpt-5.3-codex',
          harness: 'codex',
          session_count: 4,
          run_count: 24,
          input_tokens: 100_000,
          output_tokens: 30_000,
          cached_tokens: 100_000,
          cache_read_tokens: 100_000,
          cache_write_tokens: 20_000,
          total_tokens: 250_000,
          cost_usd_est: 1.45,
          cache_savings_usd_est: 0.35,
        },
      ],
      daily_series: [
        {
          date: '2026-12-22',
          session_count: 5,
          run_count: 30,
          input_tokens: 160_000,
          output_tokens: 40_000,
          cache_read_tokens: 200_000,
          cache_write_tokens: 40_000,
          total_tokens: 440_000,
          cost_usd_est: 2.45,
          cache_savings_usd_est: 0.85,
          cost_by_harness: { claude: 1.9, codex: 0.55 },
          tokens_by_harness: { claude: 340_000, codex: 100_000 },
        },
        {
          date: '2026-12-23',
          session_count: 7,
          run_count: 54,
          input_tokens: 240_000,
          output_tokens: 60_000,
          cache_read_tokens: 300_000,
          cache_write_tokens: 60_000,
          total_tokens: 660_000,
          cost_usd_est: 4.0,
          cache_savings_usd_est: 1.3,
          cost_by_harness: { claude: 3.1, codex: 0.9 },
          tokens_by_harness: { claude: 510_000, codex: 150_000 },
        },
      ],
      heatmap_days: [
        {
          date: '2026-12-22',
          level: 2,
          session_count: 5,
          run_count: 30,
          total_tokens: 440_000,
          cost_usd_est: 2.45,
        },
        {
          date: '2026-12-23',
          level: 4,
          session_count: 7,
          run_count: 54,
          total_tokens: 660_000,
          cost_usd_est: 4.0,
        },
      ],
      limits: [
        {
          id: 'global:concurrent',
          harness: null,
          label: 'Concurrency',
          used: 2,
          limit: 6,
          unit: 'concurrent_runs',
          used_percent: 33.3,
          resets_at: null,
        },
      ],
    };

    const adapted = adaptSettingsUsageApiReport(apiPayload, {
      botAvatars: { 'bot-1': 'preset:lead' },
    });

    expect(adapted.totalSessions).toBe(12);
    expect(adapted.totalRuns).toBe(84);
    expect(adapted.byBot[0]?.botName).toBe('主控');
    expect(adapted.byBot[0]?.avatar).toBe('preset:lead');
    expect(adapted.byModel).toHaveLength(2);
    expect(adapted.limits[0]?.usedPercent).toBe(33);
    expect(isSettingsUsageReportEmpty(adapted)).toBe(false);

    // 按引擎过滤：仅保留 codex，重新归一化占比，且 KPI 费用严格等于明细真实费用（杜绝按 token 比例重乘偏差）
    const codexOnly = filterSettingsUsageReport(adapted, {
      harnessFilter: 'codex',
    });
    expect(codexOnly.providers).toHaveLength(1);
    expect(codexOnly.providers[0]?.harness).toBe('codex');
    expect(codexOnly.providers[0]?.costShare).toBeCloseTo(1, 5);
    expect(codexOnly.netSpendUsd).toBe(1.45);
    expect(codexOnly.netSpendUsd).toBe(codexOnly.providers[0]?.costUsd);
    expect(codexOnly.totalSessions).toBe(4);
    expect(codexOnly.totalRuns).toBe(24);
    expect(codexOnly.byModel.map((m) => m.model)).toEqual(['gpt-5.3-codex']);

    // 按不存在的引擎过滤 -> 安全归空报告且保留全局并发限额
    const noMatch = filterSettingsUsageReport(adapted, {
      harnessFilter: 'native',
    });
    expect(isSettingsUsageReportEmpty(noMatch)).toBe(true);
    expect(noMatch.limits).toHaveLength(1);

    // 按单 Bot 过滤：KPI 费用、会话数、运行数与 Token 严格等于目标 Bot 真实明细
    const bot1Only = filterSettingsUsageReport(adapted, {
      botFilter: 'bot-1',
    });
    expect(bot1Only.byBot).toHaveLength(1);
    expect(bot1Only.byBot[0]?.botId).toBe('bot-1');
    expect(bot1Only.netSpendUsd).toBe(4.1);
    expect(bot1Only.netSpendUsd).toBe(bot1Only.byBot[0]?.costUsd);
    expect(bot1Only.totalSessions).toBe(7);
    expect(bot1Only.totalRuns).toBe(50);
    expect(bot1Only.tokens.total).toBe(670_000);

    expect(
      hasActiveSettingsUsageFilters({
        window: '30d',
        botFilter: 'all',
        harnessFilter: 'all',
      }),
    ).toBe(false);
    expect(
      hasActiveSettingsUsageFilters({
        window: '7d',
        botFilter: 'all',
        harnessFilter: 'all',
      }),
    ).toBe(true);
    expect(isSettingsUsageReportEmpty(createEmptySettingsUsageReport())).toBe(
      true,
    );
  });
});
