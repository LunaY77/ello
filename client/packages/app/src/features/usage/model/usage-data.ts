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
  type UsageReport as ApiUsageReport,
} from '@/lib/api';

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

function formatResetRelative(resetsAt: string | null | undefined): string {
  if (!resetsAt) return '—';
  const ms = Date.parse(resetsAt) - Date.now();
  if (!Number.isFinite(ms) || ms <= 0) return 'now';
  const mins = Math.round(ms / 60_000);
  if (mins < 60) return `${mins}m`;
  const hours = Math.floor(mins / 60);
  const remMins = mins % 60;
  if (hours < 24) return remMins > 0 ? `${hours}h ${remMins}m` : `${hours}h`;
  const days = Math.floor(hours / 24);
  const remHours = hours % 24;
  return remHours > 0 ? `${days}d ${remHours}h` : `${days}d`;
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
  const models: UsageModelBreakdown[] =
    byBot.length > 0
      ? byBot.map((b) => ({
          id: `bot:${b.bot_id}`,
          model: `@${b.bot_handle} · ${b.bot_display_name}`,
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

  const limits: UsageLimitWindow[] = api.limits.map((l) => ({
    id: l.id,
    harness: l.harness ?? 'native',
    windowLabel: l.label,
    usedPercent: Math.round(l.used_percent),
    usedDetail: `${formatTokenCount(l.used)} / ${formatTokenCount(l.limit)}${l.unit ? ` ${l.unit}` : ''}`,
    resetsIn: formatResetRelative(l.resets_at),
  }));

  // 按实际 token 权重切分三类成本估算条（总和严格等于 netSpendUsd）
  const tokenDenom =
    api.input_tokens + api.cache_read_tokens * 0.15 + api.output_tokens * 3;
  const inputUsd =
    tokenDenom > 0
      ? Number(((netSpendUsd * api.input_tokens) / tokenDenom).toFixed(2))
      : 0;
  const cacheReadUsd =
    tokenDenom > 0
      ? Number(
          ((netSpendUsd * api.cache_read_tokens * 0.15) / tokenDenom).toFixed(
            2,
          ),
        )
      : 0;
  const outputUsd = Number(
    Math.max(0, netSpendUsd - inputUsd - cacheReadUsd).toFixed(2),
  );

  return {
    range: api.window,
    totalSessions: api.session_count,
    netSpendUsd,
    cacheSavingsUsd,
    costByType: {
      inputUsd,
      cacheReadUsd,
      outputUsd,
    },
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
    costByType: { inputUsd: 0, cacheReadUsd: 0, outputUsd: 0 },
    tokens: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, total: 0 },
    providers: [],
    daily: [],
    activity: { weeks: 0, activeDays: 0, currentStreak: 0, cells: [] },
    models: [],
    limits: [],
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
