import type {
  UsageActivityCalendar,
  UsageActivityCell,
  UsageDailyPoint,
  UsageLimitWindow,
  UsageModelBreakdown,
  UsageProviderSummary,
  UsageRange,
  UsageReport,
} from './usage-types';

import type { HarnessId } from '@/lib/api';

const RANGE_MULTIPLIER: Record<UsageRange, number> = {
  '24h': 0.14,
  '7d': 0.42,
  '30d': 1,
  '90d': 2.65,
};

const RANGE_SERIES_POINTS: Record<
  UsageRange,
  readonly { date: string; label: string }[]
> = {
  '24h': [
    { date: '2026-12-01 00:00', label: '00:00' },
    { date: '2026-12-01 03:00', label: '03:00' },
    { date: '2026-12-01 06:00', label: '06:00' },
    { date: '2026-12-01 09:00', label: '09:00' },
    { date: '2026-12-01 12:00', label: '12:00' },
    { date: '2026-12-01 15:00', label: '15:00' },
    { date: '2026-12-01 18:00', label: '18:00' },
    { date: '2026-12-01 21:00', label: '21:00' },
    { date: '2026-12-01 24:00', label: 'NOW' },
  ],
  '7d': [
    { date: '2026-11-25', label: 'NOV 25' },
    { date: '2026-11-26', label: 'NOV 26' },
    { date: '2026-11-27', label: 'NOV 27' },
    { date: '2026-11-28', label: 'NOV 28' },
    { date: '2026-11-29', label: 'NOV 29' },
    { date: '2026-11-30', label: 'NOV 30' },
    { date: '2026-12-01', label: 'DEC 1' },
  ],
  '30d': [
    { date: '2026-11-02', label: 'NOV 2' },
    { date: '2026-11-05', label: 'NOV 5' },
    { date: '2026-11-08', label: 'NOV 8' },
    { date: '2026-11-11', label: 'NOV 11' },
    { date: '2026-11-14', label: 'NOV 14' },
    { date: '2026-11-17', label: 'NOV 17' },
    { date: '2026-11-20', label: 'NOV 20' },
    { date: '2026-11-23', label: 'NOV 23' },
    { date: '2026-11-26', label: 'NOV 26' },
    { date: '2026-11-28', label: 'NOV 28' },
    { date: '2026-11-29', label: 'NOV 29' },
    { date: '2026-11-30', label: 'NOV 30' },
    { date: '2026-12-01', label: 'DEC 1' },
  ],
  '90d': [
    { date: '2026-09-05', label: 'SEP 5' },
    { date: '2026-09-15', label: 'SEP 15' },
    { date: '2026-09-25', label: 'SEP 25' },
    { date: '2026-10-05', label: 'OCT 5' },
    { date: '2026-10-15', label: 'OCT 15' },
    { date: '2026-10-25', label: 'OCT 25' },
    { date: '2026-11-04', label: 'NOV 4' },
    { date: '2026-11-14', label: 'NOV 14' },
    { date: '2026-11-24', label: 'NOV 24' },
    { date: '2026-12-01', label: 'DEC 1' },
  ],
};

/** 30 天基准账本数据（按真实多引擎工作台分布构造）。 */
const BASE_MODELS: readonly UsageModelBreakdown[] = [
  {
    id: 'm-gemini-neon',
    model: 'gemini-4-neon',
    harness: 'agy',
    botId: 'researcher',
    sessions: 112,
    costUsd: 248.6,
    cacheSavingsUsd: 1_240.5,
    inputTokens: 68_400_000,
    outputTokens: 5_820_000,
    cacheReadTokens: 642_000_000,
    cacheWriteTokens: 16_800_000,
  },
  {
    id: 'm-claude-opus',
    model: 'claude-opus-5-5:high',
    harness: 'claude',
    botId: 'dev-lead',
    sessions: 84,
    costUsd: 118.4,
    cacheSavingsUsd: 912.3,
    inputTokens: 48_200_000,
    outputTokens: 4_140_000,
    cacheReadTokens: 518_000_000,
    cacheWriteTokens: 12_400_000,
  },
  {
    id: 'm-gemini-hydrogen',
    model: 'gemini-4-hydrogen',
    harness: 'agy',
    botId: 'researcher',
    sessions: 52,
    costUsd: 42.15,
    cacheSavingsUsd: 386.2,
    inputTokens: 29_600_000,
    outputTokens: 2_180_000,
    cacheReadTokens: 312_000_000,
    cacheWriteTokens: 6_200_000,
  },
  {
    id: 'm-gpt-codex',
    model: 'gpt-5.5-codex',
    harness: 'codex',
    botId: 'qa-watch',
    sessions: 28,
    costUsd: 15.26,
    cacheSavingsUsd: 128.4,
    inputTokens: 11_400_000,
    outputTokens: 1_050_000,
    cacheReadTokens: 96_000_000,
    cacheWriteTokens: 2_300_000,
  },
  {
    id: 'm-claude-sonnet-sub',
    model: 'claude-sonnet-5-5:medium',
    harness: 'claude',
    botId: 'dev-lead',
    sessions: 19,
    costUsd: 0,
    cacheSavingsUsd: 64.18,
    unpriced: true,
    inputTokens: 5_800_000,
    outputTokens: 680_000,
    cacheReadTokens: 142_000_000,
    cacheWriteTokens: 1_900_000,
  },
  {
    id: 'm-ello-lite',
    model: 'ello-lite-gateway',
    harness: 'native',
    botId: 'daily-brief',
    sessions: 14,
    costUsd: 3.12,
    cacheSavingsUsd: 16.8,
    inputTokens: 3_400_000,
    outputTokens: 410_000,
    cacheReadTokens: 28_000_000,
    cacheWriteTokens: 640_000,
  },
];

const BASE_LIMITS: readonly UsageLimitWindow[] = [
  {
    id: 'lim-claude-5h',
    harness: 'claude',
    windowLabel: { zh: '5 小时滚动窗口', en: '5-hour rolling window' },
    usedPercent: 42,
    usedDetail: { zh: '已用 42% 套餐突发配额', en: '42% of plan burst quota' },
    resetsIn: { zh: '2 小时 18 分', en: '2h 18m' },
  },
  {
    id: 'lim-claude-wk',
    harness: 'claude',
    windowLabel: { zh: '每周团队上限', en: 'Weekly team ceiling' },
    usedPercent: 68,
    usedDetail: {
      zh: '本周预算已用 $184 / $270',
      en: '$184 / $270 weekly budget',
    },
    resetsIn: { zh: '3 天 11 小时', en: '3d 11h' },
  },
  {
    id: 'lim-agy-5h',
    harness: 'agy',
    windowLabel: {
      zh: 'Antigravity 工作区配额',
      en: 'Antigravity workspace quota',
    },
    usedPercent: 31,
    usedDetail: {
      zh: '已用 31% 滚动 Token 窗口',
      en: '31% of rolling token window',
    },
    resetsIn: { zh: '4 小时 05 分', en: '4h 05m' },
  },
  {
    id: 'lim-codex-5h',
    harness: 'codex',
    windowLabel: { zh: 'Codex 高推理配额', en: 'Codex high-reasoning cap' },
    usedPercent: 84,
    usedDetail: { zh: '已用 84% 5 小时配额', en: '84% of 5-hour quota' },
    resetsIn: { zh: '52 分钟', en: '52m' },
  },
];

/** 不同引擎的日波形权重（自然呈现峰谷波动，对照 T3 Code 曲线质感）。 */
const HARNESS_CURVE: Record<HarnessId, readonly number[]> = {
  agy: [
    0.05, 0.08, 0.14, 0.22, 0.18, 0.35, 0.48, 0.92, 1.38, 0.84, 0.56, 0.72,
    0.64,
  ],
  claude: [
    0.12, 0.24, 0.19, 0.34, 0.52, 0.44, 0.68, 1.15, 0.76, 0.49, 0.88, 0.62,
    0.58,
  ],
  codex: [
    0.04, 0.06, 0.18, 0.11, 0.28, 0.22, 0.31, 0.54, 0.42, 0.36, 0.48, 0.39,
    0.29,
  ],
  native: [
    0.22, 0.24, 0.21, 0.26, 0.25, 0.28, 0.27, 0.31, 0.29, 0.26, 0.28, 0.27,
    0.25,
  ],
};

function buildActivityCalendar(
  totalTokens: number,
  totalCostUsd: number,
  totalSessions: number,
  seedFactor: number,
): UsageActivityCalendar {
  const weeks = 44;
  const totalDays = weeks * 7;
  // End on 2026-12-01 (Tuesday); align start to Monday so rows 0..6 are Mon..Sun
  const endDate = new Date(Date.UTC(2026, 11, 1));
  const endDow = (endDate.getUTCDay() + 6) % 7; // Mon=0 .. Sun=6
  const startDate = new Date(endDate);
  startDate.setUTCDate(endDate.getUTCDate() - (totalDays - 1) - (6 - endDow));

  const cells: UsageActivityCell[] = [];
  let activeDays = 0;

  for (let i = 0; i < totalDays; i++) {
    const cellDate = new Date(startDate);
    cellDate.setUTCDate(startDate.getUTCDate() + i);
    const weekIndex = Math.floor(i / 7);
    const dayOfWeek = i % 7;
    const isFuture = cellDate.getTime() > endDate.getTime();
    const iso = cellDate.toISOString().slice(0, 10);

    if (totalSessions === 0 || isFuture) {
      cells.push({
        date: iso,
        monthIndex: cellDate.getUTCMonth(),
        weekIndex,
        dayOfWeek,
        level: 0,
        sessions: 0,
        tokens: 0,
        costUsd: 0,
      });
      continue;
    }

    // Deterministic organic activity wave with stronger recent sprint density
    const recencyBoost =
      weekIndex > weeks - 10 ? 1.35 : weekIndex > weeks - 20 ? 1.05 : 0.72;
    const weekdayFactor = dayOfWeek >= 5 ? 0.55 : 1.0;
    const hash = Math.abs(
      Math.sin((i + 1) * 12.9898 + seedFactor * 78.233) * 43758.5453,
    );
    const frac = hash - Math.floor(hash);
    const intensity = frac * recencyBoost * weekdayFactor;

    let level: 0 | 1 | 2 | 3 | 4 = 0;
    if (intensity > 0.92) level = 4;
    else if (intensity > 0.68) level = 3;
    else if (intensity > 0.44) level = 2;
    else if (intensity > 0.24) level = 1;

    // Guarantee recent active streak over last 12 days up to endDate
    const daysFromEnd = Math.round(
      (endDate.getTime() - cellDate.getTime()) / 86_400_000,
    );
    if (daysFromEnd >= 0 && daysFromEnd < 12 && level === 0) {
      level = ((daysFromEnd % 3) + 1) as 1 | 2 | 3;
    }

    if (level > 0) activeDays += 1;

    const unitScale = level === 0 ? 0 : level * 0.45 + 0.3;
    const avgDaySessions = Math.max(1, totalSessions / 30);
    const avgDayTokens = totalTokens / 30;
    const avgDayCost = totalCostUsd / 30;

    cells.push({
      date: iso,
      monthIndex: cellDate.getUTCMonth(),
      weekIndex,
      dayOfWeek,
      level,
      sessions:
        level === 0
          ? 0
          : Math.max(1, Math.round(avgDaySessions * unitScale * 0.6)),
      tokens: level === 0 ? 0 : Math.round(avgDayTokens * unitScale * 0.45),
      costUsd:
        level === 0 ? 0 : Number((avgDayCost * unitScale * 0.45).toFixed(2)),
    });
  }

  // Compute current streak ending on endDate
  let currentStreak = 0;
  for (let i = cells.length - 1; i >= 0; i--) {
    const cell = cells[i];
    if (!cell) continue;
    if (cell.date > '2026-12-01') continue;
    if (cell.level > 0) currentStreak += 1;
    else break;
  }

  return {
    weeks,
    activeDays,
    currentStreak,
    cells,
  };
}

/** 根据时间范围、Bot 与引擎筛选构造确定性 FinOps 用量报告（含多引擎日趋势与贡献热力图）。 */
export function buildUsageReport(options: {
  range: UsageRange;
  botId: string;
  harness: HarnessId | 'all';
  overflow?: boolean;
}): UsageReport {
  const mult = RANGE_MULTIPLIER[options.range];
  const filteredBase = BASE_MODELS.filter((row) => {
    if (options.botId !== 'all' && row.botId !== options.botId) return false;
    if (options.harness !== 'all' && row.harness !== options.harness) {
      return false;
    }
    return true;
  });

  const extraModels: UsageModelBreakdown[] = options.overflow
    ? Array.from({ length: 8 }, (_, idx) => ({
        id: `m-overflow-${idx}`,
        model: `enterprise-cluster/claude-opus-5-5-extended-context-tier-${idx + 1}`,
        harness: idx % 2 === 0 ? 'claude' : 'agy',
        botId: 'dev-lead',
        sessions: 48 + idx * 9,
        costUsd: idx > 5 ? 0 : 86.4 + idx * 24.5,
        cacheSavingsUsd: 312.8 + idx * 74.2,
        unpriced: idx > 5,
        inputTokens: 18_400_000 + idx * 2_400_000,
        outputTokens: 3_100_000 + idx * 520_000,
        cacheReadTokens: 142_000_000 + idx * 18_000_000,
        cacheWriteTokens: 6_200_000 + idx * 920_000,
      }))
    : [];

  const models: UsageModelBreakdown[] = [...filteredBase, ...extraModels].map(
    (row) => ({
      ...row,
      sessions: Math.max(1, Math.round(row.sessions * mult)),
      costUsd: row.unpriced ? 0 : Number((row.costUsd * mult).toFixed(2)),
      cacheSavingsUsd: Number((row.cacheSavingsUsd * mult).toFixed(2)),
      inputTokens: Math.round(row.inputTokens * mult),
      outputTokens: Math.round(row.outputTokens * mult),
      cacheReadTokens: Math.round(row.cacheReadTokens * mult),
      cacheWriteTokens: Math.round(row.cacheWriteTokens * mult),
    }),
  );

  let netSpendUsd = 0;
  let cacheSavingsUsd = 0;
  let totalSessions = 0;
  let input = 0;
  let output = 0;
  let cacheRead = 0;
  let cacheWrite = 0;

  const providerMap = new Map<
    HarnessId,
    { sessions: number; costUsd: number; tokens: number }
  >();

  for (const row of models) {
    const rowTokens =
      row.inputTokens +
      row.outputTokens +
      row.cacheReadTokens +
      row.cacheWriteTokens;
    netSpendUsd += row.costUsd;
    cacheSavingsUsd += row.cacheSavingsUsd;
    totalSessions += row.sessions;
    input += row.inputTokens;
    output += row.outputTokens;
    cacheRead += row.cacheReadTokens;
    cacheWrite += row.cacheWriteTokens;

    const prev = providerMap.get(row.harness) ?? {
      sessions: 0,
      costUsd: 0,
      tokens: 0,
    };
    providerMap.set(row.harness, {
      sessions: prev.sessions + row.sessions,
      costUsd: prev.costUsd + row.costUsd,
      tokens: prev.tokens + rowTokens,
    });
  }

  const totalTokens = input + output + cacheRead + cacheWrite;
  const roundedNet = Number(netSpendUsd.toFixed(2));
  const roundedSaved = Number(cacheSavingsUsd.toFixed(2));

  const providers: UsageProviderSummary[] = Array.from(
    providerMap.entries(),
  ).map(([harness, agg]) => ({
    harness,
    sessions: agg.sessions,
    costUsd: Number(agg.costUsd.toFixed(2)),
    costShare: roundedNet > 0 ? agg.costUsd / roundedNet : 0,
    tokens: agg.tokens,
    tokenShare: totalTokens > 0 ? agg.tokens / totalTokens : 0,
  }));

  // Cost by type split (Input / Cache read / Output) matching T3 Code Cost bar
  const inputUsd = Number((roundedNet * 0.45).toFixed(2));
  const cacheReadUsd = Number((roundedNet * 0.33).toFixed(2));
  const outputUsd = Number(
    Math.max(0, roundedNet - inputUsd - cacheReadUsd).toFixed(2),
  );

  // Build smooth daily time series with per-harness breakdown
  const seriesPoints = RANGE_SERIES_POINTS[options.range];
  const daily: UsageDailyPoint[] =
    models.length === 0
      ? []
      : seriesPoints.map((pt, idx) => {
          const costByHarness: Partial<Record<HarnessId, number>> = {};
          const tokensByHarness: Partial<Record<HarnessId, number>> = {};
          let dayCost = 0;
          let dayTokens = 0;
          let daySessions = 0;

          for (const prov of providers) {
            const curve = HARNESS_CURVE[prov.harness];
            const weightSum = seriesPoints.reduce(
              (acc, _p, i) => acc + (curve[i % curve.length] ?? 0.2),
              0,
            );
            const share = (curve[idx % curve.length] ?? 0.2) / (weightSum || 1);
            const c = Number((prov.costUsd * share).toFixed(2));
            const tok = Math.round(prov.tokens * share);
            costByHarness[prov.harness] = c;
            tokensByHarness[prov.harness] = tok;
            dayCost += c;
            dayTokens += tok;
            daySessions += Math.max(1, Math.round(prov.sessions * share));
          }

          return {
            date: pt.date,
            label: pt.label,
            sessions: daySessions,
            costUsd: Number(dayCost.toFixed(2)),
            cacheSavingsUsd: Number(
              (roundedSaved / seriesPoints.length).toFixed(2),
            ),
            tokens: dayTokens,
            costByHarness,
            tokensByHarness,
          };
        });

  const seedFactor =
    options.botId.length * 3 +
    (options.harness === 'all' ? 1 : options.harness.length * 7);
  const activity = buildActivityCalendar(
    totalTokens,
    roundedNet,
    totalSessions,
    seedFactor,
  );

  const limits = BASE_LIMITS.filter(
    (item) => options.harness === 'all' || item.harness === options.harness,
  );

  return {
    range: options.range,
    totalSessions,
    netSpendUsd: roundedNet,
    cacheSavingsUsd: roundedSaved,
    costByType: {
      inputUsd,
      cacheReadUsd,
      outputUsd,
    },
    tokens: {
      input,
      output,
      cacheRead,
      cacheWrite,
      total: totalTokens,
    },
    providers,
    daily,
    activity,
    models,
    limits,
  };
}

/** 格式化美元金额（保留 2 位小数并支持千分位）。 */
export function formatUsd(amount: number): string {
  return `$${amount.toLocaleString('en-US', {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  })}`;
}

/** 紧凑格式化 Token 总量（如 2.24B / 163M / 17.8K）。 */
export function formatTokenCount(count: number): string {
  if (count >= 1_000_000_000) return `${(count / 1_000_000_000).toFixed(2)}B`;
  if (count >= 100_000_000) return `${(count / 1_000_000).toFixed(0)}M`;
  if (count >= 1_000_000) return `${(count / 1_000_000).toFixed(1)}M`;
  if (count >= 1_000) return `${(count / 1_000).toFixed(1)}K`;
  return String(count);
}

/** 格式化占比百分比（小于 0.1% 显示 `<0.1%`，对照 T3 Code 样式）。 */
export function formatShare(ratio: number): string {
  if (ratio <= 0) return '0.0%';
  const pct = ratio * 100;
  if (pct < 0.1) return '<0.1%';
  return `${pct.toFixed(1)}%`;
}

/** 每个引擎对应的语义 CSS Token（零硬编码色值，亮暗双主题自动适配）。 */
export function harnessAccentVar(harness: HarnessId): string {
  switch (harness) {
    case 'agy':
      return 'var(--primary)';
    case 'claude':
      return 'var(--hl-num)';
    case 'codex':
      return 'var(--foreground)';
    case 'native':
      return 'var(--success)';
  }
}
