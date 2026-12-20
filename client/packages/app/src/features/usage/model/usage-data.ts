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

import {
  isHarnessId,
  type HarnessId,
  type UsageReportWithModels as ApiUsageReport,
} from '@/lib/api';
import {
  formatResetRelative,
  formatShare,
  formatTokenCount,
  formatUsd,
} from '@/utils/format';

export { formatShare, formatTokenCount, formatUsd };

const MONTH_SHORT = [
  'JAN',
  'FEB',
  'MAR',
  'APR',
  'MAY',
  'JUN',
  'JUL',
  'AUG',
  'SEP',
  'OCT',
  'NOV',
  'DEC',
] as const;

function shortDateLabel(isoDate: string): string {
  const parts = isoDate.split('-');
  if (parts.length < 3) return isoDate;
  const monthIdx = Number(parts[1]) - 1;
  const day = Number(parts[2]);
  const month = MONTH_SHORT[monthIdx];
  if (!month || !Number.isFinite(day)) return isoDate;
  return `${month} ${day}`;
}

function parseHarnessRecord(
  raw: Record<string, unknown> | undefined,
): Partial<Record<HarnessId, number>> {
  const out: Partial<Record<HarnessId, number>> = {};
  if (!raw) return out;
  for (const [key, val] of Object.entries(raw)) {
    if (isHarnessId(key) && typeof val === 'number' && Number.isFinite(val)) {
      out[key] = val;
    }
  }
  return out;
}

function buildCalendarFromHeatmap(api: ApiUsageReport): UsageActivityCalendar {
  const days = api.heatmap_days;
  if (days.length === 0) {
    return {
      weeks: 0,
      activeDays: api.active_days,
      currentStreak: api.current_streak,
      cells: [],
    };
  }
  const cells: UsageActivityCell[] = days.map((day, idx) => {
    const parsed = new Date(`${day.date}T00:00:00Z`);
    const monthIndex = Number.isNaN(parsed.getTime())
      ? 0
      : parsed.getUTCMonth();
    const dayOfWeek = Number.isNaN(parsed.getTime())
      ? idx % 7
      : parsed.getUTCDay();
    const weekIndex = Math.floor(idx / 7);
    return {
      date: day.date,
      monthIndex,
      weekIndex,
      dayOfWeek,
      level: day.level,
      sessions: day.session_count,
      tokens: day.total_tokens,
      costUsd: day.cost_usd_est,
    };
  });
  const weeks = Math.max(1, Math.ceil(cells.length / 7));
  return {
    weeks,
    activeDays: api.active_days,
    currentStreak: api.current_streak,
    cells,
  };
}

/** 将后端 `GET /v1/usage` 响应无损映射为前端 Usage 看板视图模型。 */
export function adaptApiUsageReport(api: ApiUsageReport): UsageReport {
  const totalTokens = api.total_tokens;
  const netSpendUsd = Number(api.cost_usd_est.toFixed(2));
  const cacheSavingsUsd = Number(api.cache_savings_usd_est.toFixed(2));

  const providers: UsageProviderSummary[] = api.by_harness.map((h) => ({
    harness: h.harness,
    sessions: h.session_count,
    costUsd: Number(h.cost_usd_est.toFixed(2)),
    costShare: h.cost_share,
    tokens: h.total_tokens,
    tokenShare: h.token_share,
  }));

  const daily: UsageDailyPoint[] = api.daily_series.map((d) => ({
    date: d.date,
    label: shortDateLabel(d.date),
    sessions: d.session_count,
    costUsd: Number(d.cost_usd_est.toFixed(2)),
    cacheSavingsUsd: Number(d.cache_savings_usd_est.toFixed(2)),
    tokens: d.total_tokens,
    costByHarness: parseHarnessRecord(
      d.cost_by_harness as Record<string, unknown> | undefined,
    ),
    tokensByHarness: parseHarnessRecord(
      d.tokens_by_harness as Record<string, unknown> | undefined,
    ),
  }));

  const byBot = api.by_bot;
  const breakdownDimension = byBot.length > 0 ? 'bot' : 'provider';
  const models: UsageModelBreakdown[] =
    byBot.length > 0
      ? byBot.map((b) => ({
          id: `bot:${b.bot_id}`,
          model: b.bot_name,
          harness: api.harness ?? providers[0]?.harness ?? 'native',
          botId: b.bot_id,
          sessions: b.session_count,
          costUsd: Number(b.cost_usd_est.toFixed(2)),
          cacheSavingsUsd: Number(b.cache_savings_usd_est.toFixed(2)),
          inputTokens: b.input_tokens,
          outputTokens: b.output_tokens,
          cacheReadTokens: b.cache_read_tokens,
          cacheWriteTokens: b.cache_write_tokens,
        }))
      : api.by_harness.map((h) => ({
          id: `harness:${h.harness}`,
          model: h.harness,
          harness: h.harness,
          botId: api.bot_id ?? 'all',
          sessions: h.session_count,
          costUsd: Number(h.cost_usd_est.toFixed(2)),
          cacheSavingsUsd: Number(h.cache_savings_usd_est.toFixed(2)),
          inputTokens: h.input_tokens,
          outputTokens: h.output_tokens,
          cacheReadTokens: h.cache_read_tokens,
          cacheWriteTokens: h.cache_write_tokens,
        }));

  const rawByModel = Array.isArray(api.by_model) ? api.by_model : [];
  const byModel: UsageModelBreakdown[] = rawByModel
    .filter(
      (entry) =>
        Boolean(entry) &&
        typeof entry.model === 'string' &&
        entry.model.trim().length > 0,
    )
    .map((entry, idx) => {
      const harness: HarnessId =
        entry.harness && isHarnessId(entry.harness)
          ? entry.harness
          : (api.harness ?? providers[0]?.harness ?? 'native');
      const inputTokens =
        typeof entry.input_tokens === 'number' &&
        Number.isFinite(entry.input_tokens)
          ? Math.max(0, entry.input_tokens)
          : 0;
      const outputTokens =
        typeof entry.output_tokens === 'number' &&
        Number.isFinite(entry.output_tokens)
          ? Math.max(0, entry.output_tokens)
          : 0;
      const cacheReadTokens =
        typeof entry.cache_read_tokens === 'number' &&
        Number.isFinite(entry.cache_read_tokens)
          ? Math.max(0, entry.cache_read_tokens)
          : typeof entry.cached_tokens === 'number' &&
              Number.isFinite(entry.cached_tokens)
            ? Math.max(0, entry.cached_tokens)
            : 0;
      const cacheWriteTokens =
        typeof entry.cache_write_tokens === 'number' &&
        Number.isFinite(entry.cache_write_tokens)
          ? Math.max(0, entry.cache_write_tokens)
          : 0;
      const costUsd =
        typeof entry.cost_usd_est === 'number' &&
        Number.isFinite(entry.cost_usd_est)
          ? Number(entry.cost_usd_est.toFixed(2))
          : 0;
      const cacheSavingsUsd =
        typeof entry.cache_savings_usd_est === 'number' &&
        Number.isFinite(entry.cache_savings_usd_est)
          ? Number(entry.cache_savings_usd_est.toFixed(2))
          : 0;
      return {
        id: `model:${harness}:${entry.model.trim()}:${String(idx)}`,
        model: entry.model.trim(),
        harness,
        botId: api.bot_id ?? 'all',
        sessions:
          typeof entry.session_count === 'number' &&
          Number.isFinite(entry.session_count)
            ? entry.session_count
            : typeof entry.run_count === 'number' &&
                Number.isFinite(entry.run_count)
              ? entry.run_count
              : 0,
        costUsd,
        cacheSavingsUsd,
        inputTokens,
        outputTokens,
        cacheReadTokens,
        cacheWriteTokens,
      };
    });

  const limits: UsageLimitWindow[] = api.limits.map((l) => ({
    id: l.id,
    harness: l.harness ?? null,
    windowLabel: l.label,
    usedPercent: Math.round(l.used_percent),
    usedDetail: `${formatTokenCount(l.used)} / ${formatTokenCount(l.limit)}${l.unit ? ` ${l.unit}` : ''}`,
    used: l.used,
    limit: l.limit,
    unit: l.unit,
    resetsIn: formatResetRelative(l.resets_at),
  }));

  return {
    range: api.window,
    totalSessions: api.session_count,
    netSpendUsd,
    cacheSavingsUsd,
    breakdownDimension,
    tokens: {
      input: api.input_tokens,
      output: api.output_tokens,
      cacheRead: api.cache_read_tokens,
      cacheWrite: api.cache_write_tokens,
      total: totalTokens,
    },
    providers,
    daily,
    activity: buildCalendarFromHeatmap(api),
    models,
    byModel,
    limits,
  };
}

/** 空用量报告（当后端返回零会话或未连接时使用）。 */
export function emptyUsageReport(range: UsageRange = '30d'): UsageReport {
  return {
    range,
    totalSessions: 0,
    netSpendUsd: 0,
    cacheSavingsUsd: 0,
    breakdownDimension: 'bot',
    tokens: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, total: 0 },
    providers: [],
    daily: [],
    activity: { weeks: 0, activeDays: 0, currentStreak: 0, cells: [] },
    models: [],
    byModel: [],
    limits: [],
  };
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
