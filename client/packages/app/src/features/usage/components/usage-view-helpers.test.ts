import { describe, expect, it } from 'vitest';

import {
  buildDailyBarChartGeometry,
  buildSmoothAreaPath,
  buildSmoothCurvePath,
  buildTrendChartGeometry,
  clampHeatmapLevel,
  classifyHeatmapLevel,
  computeBarWidthPercent,
  computeCacheHitRate,
  computeNiceTrendAxisMax,
  computeSafeShare,
  computeTokenMixSegments,
  computeTrendHitZones,
  findPeakDayIndex,
  formatAxisDateLabel,
  formatCacheHitRate,
  formatLimitWindowLabel,
  formatReadableDayLabel,
  formatShare,
  formatTokenCount,
  formatTrendAxisTick,
  formatUsd,
  formatWindowButtonLabel,
  formatWindowSummaryLabel,
  limitToneBarCssVar,
  normalizeShares,
  resolveLimitTone,
  sanitizeBotDisplayName,
  sanitizeFiniteNumber,
  sanitizeNonNegativeInt,
  sanitizeNonNegativeNumber,
  USAGE_SECTION_WINDOWS,
  usageBotRankFill,
  usageHarnessColor,
} from './usage-view-helpers';

describe('usage-view-helpers (pure Node logic)', () => {
  it('enforces exact real UsageWindow enum values and formats bilingual labels', () => {
    expect(USAGE_SECTION_WINDOWS).toEqual(['24h', '7d', '30d', '90d']);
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
    expect(formatTrendAxisTick(0, 'cost')).toBe('0');
    expect(formatTrendAxisTick(12.4, 'cost')).toBe('$12');
    expect(formatTrendAxisTick(12.4, 'cost', Number.POSITIVE_INFINITY)).toBe(
      '$12',
    );
    expect(formatTrendAxisTick(12.4, 'cost', Number.NaN)).toBe('$12');
    expect(formatTrendAxisTick(12.4, 'cost', -5)).toBe('$12');
    expect(formatTrendAxisTick(2.45, 'cost')).toBe('$2.5');
    expect(formatTrendAxisTick(0.12, 'cost', 0.12)).toBe('$0.12');
    expect(formatTrendAxisTick(0.08, 'cost', 0.12)).toBe('$0.08');
    expect(formatTrendAxisTick(0.04, 'cost', 0.12)).toBe('$0.04');
    expect(formatTrendAxisTick(0.004, 'cost', 0.006)).toBe('$0.004');
    expect(formatTrendAxisTick(120_000, 'tokens')).toBe('120.0K');
  });

  it('produces strictly monotonic, equally spaced, non-duplicate Y-axis ticks across sub-millicent to large costs and tiny tokens', () => {
    const parseUsdTick = (label: string): number =>
      label === '0' ? 0 : Number(label.replace(/^\$/, ''));

    // Full log sweep (10^-6 to 10^6) plus critical boundary values
    const costPeaks = [
      0, 0.00001, 0.00005, 0.0001, 0.0002, 0.0005, 0.001, 0.003, 0.004, 0.006,
      0.009, 0.021, 0.03, 0.04, 0.05, 0.06, 0.12, 0.7, 0.9, 2.5, 8, 12.4, 88,
    ];
    for (let exp = -6; exp <= 6; exp += 0.1) {
      costPeaks.push(10 ** exp);
    }

    for (const peak of costPeaks) {
      const geo = buildTrendChartGeometry(
        [
          {
            date: '2026-12-23',
            label: 'DEC 23',
            sessions: 1,
            runs: 1,
            costUsd: peak,
            cacheSavingsUsd: 0,
            tokens: 1000,
            costByHarness: { claude: peak },
            tokensByHarness: { claude: 1000 },
          },
        ],
        [
          {
            harness: 'claude',
            sessions: 1,
            runs: 1,
            costUsd: peak,
            costShare: 1,
            tokens: 1000,
            tokenShare: 1,
          },
        ],
        'cost',
      );
      const labels = geo.yTicks.map((t) =>
        formatTrendAxisTick(t.value, 'cost', geo.maxVal),
      );
      expect(labels).toHaveLength(4);
      expect(new Set(labels).size).toBe(4);
      expect(labels[3]).toBe('0');
      expect(geo.maxVal).toBeGreaterThanOrEqual(peak);

      // Verify displayed numbers are strictly decreasing, never fake "$0.0000", and equally spaced
      const parsed = labels.map(parseUsdTick);
      const [t0 = 0, t1 = 0, t2 = 0, t3 = 0] = parsed;
      expect(t0).toBeGreaterThan(t1);
      expect(t1).toBeGreaterThan(t2);
      expect(t2).toBeGreaterThan(t3);
      expect(t3).toBe(0);
      expect(t0 - t1).toBeCloseTo(t2 - t3, 10);
      expect(t1 - t2).toBeCloseTo(t2 - t3, 10);
      expect(t0).toBeGreaterThanOrEqual(peak - 1e-12);
    }

    // Explicit exact tick assertions for sub-millicent, cent-tier, and QA $0.12 cases
    const tickLabelsForPeak = (peak: number) => {
      const maxVal = computeNiceTrendAxisMax(peak, 'cost');
      return [1, 2 / 3, 1 / 3, 0].map((f) =>
        formatTrendAxisTick(maxVal * f, 'cost', maxVal),
      );
    };
    expect(tickLabelsForPeak(0.00001)).toEqual([
      '$0.0003',
      '$0.0002',
      '$0.0001',
      '0',
    ]);
    expect(tickLabelsForPeak(0.0001)).toEqual([
      '$0.0003',
      '$0.0002',
      '$0.0001',
      '0',
    ]);
    expect(tickLabelsForPeak(0.0002)).toEqual([
      '$0.0003',
      '$0.0002',
      '$0.0001',
      '0',
    ]);
    expect(tickLabelsForPeak(0.004)).toEqual([
      '$0.006',
      '$0.004',
      '$0.002',
      '0',
    ]);
    expect(tickLabelsForPeak(0.03)).toEqual(['$0.06', '$0.04', '$0.02', '0']);
    expect(tickLabelsForPeak(0.04)).toEqual(['$0.06', '$0.04', '$0.02', '0']);
    expect(tickLabelsForPeak(0.06)).toEqual(['$0.09', '$0.06', '$0.03', '0']);
    expect(computeNiceTrendAxisMax(0.12, 'cost')).toBe(0.15);
    expect(tickLabelsForPeak(0.12)).toEqual(['$0.15', '$0.10', '$0.05', '0']);

    // Extreme finite / non-finite guardrails never return NaN or Infinity
    expect(Number.isFinite(computeNiceTrendAxisMax(1e308, 'cost'))).toBe(true);
    expect(
      Number.isFinite(computeNiceTrendAxisMax(Number.MAX_VALUE, 'cost')),
    ).toBe(true);
    expect(computeNiceTrendAxisMax(Number.NaN, 'cost')).toBe(1.2);
    expect(computeNiceTrendAxisMax(-5, 'cost')).toBe(1.2);
    expect(computeNiceTrendAxisMax(Number.POSITIVE_INFINITY, 'cost')).toBe(1.2);

    // Tiny token peaks (0, 1, 2, 15, 200_000) also produce 4 strictly distinct labels
    for (const tokenPeak of [0, 1, 2, 15, 200_000]) {
      const geo = buildTrendChartGeometry(
        [
          {
            date: '2026-12-23',
            label: 'DEC 23',
            sessions: 1,
            runs: 1,
            costUsd: 0.01,
            cacheSavingsUsd: 0,
            tokens: tokenPeak,
            costByHarness: { claude: 0.01 },
            tokensByHarness: { claude: tokenPeak },
          },
        ],
        [
          {
            harness: 'claude',
            sessions: 1,
            runs: 1,
            costUsd: 0.01,
            costShare: 1,
            tokens: tokenPeak,
            tokenShare: 1,
          },
        ],
        'tokens',
      );
      const labels = geo.yTicks.map((t) =>
        formatTrendAxisTick(t.value, 'tokens', geo.maxVal),
      );
      expect(new Set(labels).size).toBe(4);
      expect(labels[3]).toBe('0');
    }

    // Honest daily stacked bar chart geometry never overshoots and stacks strictly within [padTop, baseY]
    const barGeo = buildDailyBarChartGeometry(
      [
        {
          date: '2026-12-22',
          label: 'DEC 22',
          sessions: 2,
          runs: 4,
          costUsd: 0.04,
          cacheSavingsUsd: 0,
          tokens: 1200,
          costByHarness: { claude: 0.03, agy: 0.01 },
          tokensByHarness: { claude: 900, agy: 300 },
        },
        {
          date: '2026-12-23',
          label: 'DEC 23',
          sessions: 3,
          runs: 6,
          costUsd: 0.12,
          cacheSavingsUsd: 0,
          tokens: 3600,
          costByHarness: { claude: 0.09, agy: 0.03 },
          tokensByHarness: { claude: 2700, agy: 900 },
        },
      ],
      [
        {
          harness: 'claude',
          sessions: 5,
          runs: 10,
          costUsd: 0.12,
          costShare: 0.75,
          tokens: 3600,
          tokenShare: 0.75,
        },
        {
          harness: 'agy',
          sessions: 5,
          runs: 10,
          costUsd: 0.04,
          costShare: 0.25,
          tokens: 1200,
          tokenShare: 0.25,
        },
      ],
      'cost',
    );
    expect(barGeo.maxVal).toBe(0.15);
    expect(barGeo.columns).toHaveLength(2);
    expect(barGeo.columns[1]?.segments).toHaveLength(2);
    for (const col of barGeo.columns) {
      for (const seg of col.segments) {
        expect(seg.y).toBeGreaterThanOrEqual(barGeo.padTop);
        expect(seg.y + seg.height).toBeLessThanOrEqual(barGeo.baseY + 1e-6);
      }
    }
  });

  it('computes cache hit rate safely: returns — for 0 denominator, omits .0 on integers, preserves 1 decimal otherwise', () => {
    expect(computeCacheHitRate(0, 0, 0)).toEqual({
      ratio: 0,
      percent: 0,
      hasDenominator: false,
    });
    expect(formatCacheHitRate(0, 0, 0)).toBe('—');
    expect(formatCacheHitRate(Number.NaN, Number.POSITIVE_INFINITY, -5)).toBe(
      '—',
    );
    expect(formatCacheHitRate(1000, 0, 0)).toBe('0%');
    expect(formatCacheHitRate(500, 500, 0)).toBe('50%');

    const normal = computeCacheHitRate(9_600_000, 28_600_000, 1_850_000);
    expect(normal.hasDenominator).toBe(true);
    expect(normal.percent).toBe(71.4);
    expect(formatCacheHitRate(9_600_000, 28_600_000, 1_850_000)).toBe('71.4%');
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

  it('strips leading @ from bot names and outputs semantic CSS tokens only', () => {
    expect(sanitizeBotDisplayName('@主控')).toBe('主控');
    expect(sanitizeBotDisplayName('@@lead-mac ')).toBe('lead-mac');
    expect(sanitizeBotDisplayName('   ', '@fallback')).toBe('fallback');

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

    expect(limitToneBarCssVar('warning')).toBe('var(--warning-dot)');
    expect(limitToneBarCssVar('destructive')).toBe('var(--destructive)');
    expect(usageBotRankFill(0)).toBe('var(--foreground)');
    expect(usageBotRankFill(4)).toContain('color-mix');

    for (const h of ['claude', 'agy', 'codex', 'native'] as const) {
      expect(usageHarnessColor(h)).toMatch(/^var\(--/);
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

  it('localizes Go backend concurrent_runs labels and strips duplicate engine prefixes', () => {
    expect(
      formatLimitWindowLabel(
        {
          harness: null,
          windowLabel: 'Global concurrent runs',
          unit: 'concurrent_runs',
        },
        '全局并发上限',
        'zh-CN',
      ),
    ).toBe('');
    expect(
      formatLimitWindowLabel(
        {
          harness: 'agy',
          windowLabel: 'agy concurrent runs',
          unit: 'concurrent_runs',
        },
        'Antigravity',
        'zh-CN',
      ),
    ).toBe('并发上限');
    expect(
      formatLimitWindowLabel(
        {
          harness: 'native',
          windowLabel: 'native concurrent runs',
          unit: 'concurrent_runs',
        },
        'Ello Native',
        'en',
      ),
    ).toBe('Concurrency');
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
});
