import type {
  UsageDailyPoint,
  UsageLimitWindow,
  UsageModelBreakdown,
  UsageRange,
  UsageReport,
} from './usage-types';

import type { HarnessId } from '@/lib/api';

const RANGE_MULTIPLIER: Record<UsageRange, number> = {
  '24h': 1,
  '7d': 5.8,
  '30d': 22.4,
  '90d': 61.5,
};

const RANGE_POINTS: Record<UsageRange, readonly string[]> = {
  '24h': ['00:00', '04:00', '08:00', '12:00', '16:00', '20:00'],
  '7d': ['11-25', '11-26', '11-27', '11-28', '11-29', '11-30', '12-01'],
  '30d': ['11-05', '11-10', '11-15', '11-20', '11-25', '11-28', '12-01'],
  '90d': ['09-15', '10-01', '10-15', '11-01', '11-15', '11-25', '12-01'],
};

const BASE_MODELS: readonly UsageModelBreakdown[] = [
  {
    id: 'm-claude-opus',
    model: 'Claude Opus 5.5',
    harness: 'claude',
    botId: 'dev-lead',
    runs: 28,
    netUsd: 18.42,
    cacheSavingsUsd: 49.85,
    inputTokens: 1_240_000,
    outputTokens: 310_000,
    cacheReadTokens: 11_480_000,
    cacheWriteTokens: 890_000,
  },
  {
    id: 'm-claude-sonnet',
    model: 'Claude Sonnet 5.5',
    harness: 'claude',
    botId: 'dev-lead',
    runs: 19,
    netUsd: 6.18,
    cacheSavingsUsd: 16.4,
    inputTokens: 820_000,
    outputTokens: 215_000,
    cacheReadTokens: 6_340_000,
    cacheWriteTokens: 430_000,
  },
  {
    id: 'm-gemini-h2',
    model: 'Gemini 4 Hydrogen',
    harness: 'agy',
    botId: 'researcher',
    runs: 14,
    netUsd: 4.95,
    cacheSavingsUsd: 11.2,
    inputTokens: 960_000,
    outputTokens: 248_000,
    cacheReadTokens: 5_120_000,
    cacheWriteTokens: 310_000,
  },
  {
    id: 'm-gpt-codex',
    model: 'GPT-5.5 Codex',
    harness: 'codex',
    botId: 'qa-watch',
    runs: 11,
    netUsd: 3.74,
    cacheSavingsUsd: 8.62,
    inputTokens: 540_000,
    outputTokens: 165_000,
    cacheReadTokens: 3_210_000,
    cacheWriteTokens: 210_000,
  },
  {
    id: 'm-ello-lite',
    model: 'Ello Lite',
    harness: 'native',
    botId: 'daily-brief',
    runs: 9,
    netUsd: 0.84,
    cacheSavingsUsd: 1.95,
    inputTokens: 310_000,
    outputTokens: 92_000,
    cacheReadTokens: 1_190_000,
    cacheWriteTokens: 78_000,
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
  {
    id: 'lim-native',
    harness: 'native',
    windowLabel: { zh: 'Ello 内置网关', en: 'Ello built-in gateway' },
    usedPercent: null,
    usedDetail: { zh: '直连 API 按量计费', en: 'Direct API billing' },
    resetsIn: null,
  },
];

const TREND_WEIGHTS = [0.72, 0.94, 1.18, 0.86, 1.24, 1.05, 1.32] as const;

/** 根据时间范围、Bot 与 Harness 筛选构造确定性 FinOps 用量报告。 */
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
        model: `enterprise-routing-cluster/claude-opus-5-5-extended-context-tier-${idx + 1}`,
        harness: idx % 2 === 0 ? 'claude' : 'agy',
        botId: 'dev-lead',
        runs: 120 + idx * 17,
        netUsd: 142.5 + idx * 38.25,
        cacheSavingsUsd: 412.8 + idx * 96.4,
        inputTokens: 9_400_000 + idx * 1_200_000,
        outputTokens: 2_300_000 + idx * 450_000,
        cacheReadTokens: 84_000_000 + idx * 11_000_000,
        cacheWriteTokens: 5_100_000 + idx * 800_000,
      }))
    : [];

  const models: UsageModelBreakdown[] = [...filteredBase, ...extraModels].map(
    (row) => ({
      ...row,
      runs: Math.max(1, Math.round(row.runs * mult)),
      netUsd: Number((row.netUsd * mult).toFixed(2)),
      cacheSavingsUsd: Number((row.cacheSavingsUsd * mult).toFixed(2)),
      inputTokens: Math.round(row.inputTokens * mult),
      outputTokens: Math.round(row.outputTokens * mult),
      cacheReadTokens: Math.round(row.cacheReadTokens * mult),
      cacheWriteTokens: Math.round(row.cacheWriteTokens * mult),
    }),
  );

  let netSpendUsd = 0;
  let cacheSavingsUsd = 0;
  let totalRuns = 0;
  let input = 0;
  let output = 0;
  let cacheRead = 0;
  let cacheWrite = 0;

  for (const row of models) {
    netSpendUsd += row.netUsd;
    cacheSavingsUsd += row.cacheSavingsUsd;
    totalRuns += row.runs;
    input += row.inputTokens;
    output += row.outputTokens;
    cacheRead += row.cacheReadTokens;
    cacheWrite += row.cacheWriteTokens;
  }

  const totalTokens = input + output + cacheRead + cacheWrite;
  const grossSpendUsd = Number((netSpendUsd + cacheSavingsUsd).toFixed(2));
  const promptTotal = input + cacheRead + cacheWrite;
  const cacheHitRate = promptTotal > 0 ? cacheRead / promptTotal : 0;

  const labels = RANGE_POINTS[options.range];
  const weightSum = labels.reduce(
    (acc, _l, idx) => acc + (TREND_WEIGHTS[idx % TREND_WEIGHTS.length] ?? 1),
    0,
  );
  const daily: UsageDailyPoint[] =
    models.length === 0
      ? []
      : labels.map((date, idx) => {
          const share =
            (TREND_WEIGHTS[idx % TREND_WEIGHTS.length] ?? 1) / weightSum;
          return {
            date,
            netUsd: Number((netSpendUsd * share).toFixed(2)),
            cacheSavingsUsd: Number((cacheSavingsUsd * share).toFixed(2)),
            inputTokens: Math.round(input * share),
            outputTokens: Math.round(output * share),
            cacheReadTokens: Math.round(cacheRead * share),
            cacheWriteTokens: Math.round(cacheWrite * share),
          };
        });

  const limits = BASE_LIMITS.filter(
    (item) => options.harness === 'all' || item.harness === options.harness,
  );

  return {
    range: options.range,
    netSpendUsd: Number(netSpendUsd.toFixed(2)),
    cacheSavingsUsd: Number(cacheSavingsUsd.toFixed(2)),
    grossSpendUsd,
    cacheHitRate,
    totalRuns,
    tokens: {
      input,
      output,
      cacheRead,
      cacheWrite,
      total: totalTokens,
    },
    daily,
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

/** 紧凑格式化 Token 总量（如 12.4M / 842k）。 */
export function formatTokenCount(count: number): string {
  if (count >= 1_000_000_000) return `${(count / 1_000_000_000).toFixed(2)}B`;
  if (count >= 1_000_000) return `${(count / 1_000_000).toFixed(1)}M`;
  if (count >= 1_000) return `${(count / 1_000).toFixed(1)}k`;
  return String(count);
}

/** 格式化百分比（保留 1 位小数）。 */
export function formatPercent(ratio: number): string {
  return `${(ratio * 100).toFixed(1)}%`;
}
