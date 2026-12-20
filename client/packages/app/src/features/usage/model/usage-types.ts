import type { HarnessId, UsageWindow } from '@/lib/api';

export type UsageRange = UsageWindow;
export type UsageViewTab = 'cost' | 'tokens' | 'limits';
export type UsageBreakdownMode = 'bot' | 'model' | 'day';
export type UsageBreakdownDimension = 'bot' | 'provider';

export interface UsageProviderSummary {
  harness: HarnessId;
  sessions: number;
  costUsd: number;
  costShare: number;
  tokens: number;
  tokenShare: number;
}

export interface UsageDailyPoint {
  date: string;
  label: string;
  sessions: number;
  costUsd: number;
  cacheSavingsUsd: number;
  tokens: number;
  costByHarness: Partial<Record<HarnessId, number>>;
  tokensByHarness: Partial<Record<HarnessId, number>>;
}

export interface UsageActivityCell {
  date: string;
  monthIndex: number;
  weekIndex: number;
  dayOfWeek: number;
  level: 0 | 1 | 2 | 3 | 4;
  sessions: number;
  tokens: number;
  costUsd: number;
}

export interface UsageActivityCalendar {
  weeks: number;
  activeDays: number;
  currentStreak: number;
  cells: UsageActivityCell[];
}

export interface UsageModelBreakdown {
  id: string;
  model: string;
  harness: HarnessId;
  botId: string;
  sessions: number;
  costUsd: number;
  cacheSavingsUsd: number;
  unpriced?: boolean;
  inputTokens: number;
  outputTokens: number;
  cacheReadTokens: number;
  cacheWriteTokens: number;
}

export interface UsageLimitWindow {
  id: string;
  harness: HarnessId | null;
  windowLabel: string;
  usedPercent: number;
  usedDetail: string;
  used?: number;
  limit?: number;
  unit?: string;
  resetsIn: string;
}

export interface UsageReport {
  range: UsageRange;
  totalSessions: number;
  netSpendUsd: number;
  cacheSavingsUsd: number;
  /** 明细排行的真实维度：`by_bot` 非空时为 `'bot'`，退化到 `by_harness` 时为 `'provider'`。 */
  breakdownDimension: UsageBreakdownDimension;
  tokens: {
    input: number;
    output: number;
    cacheRead: number;
    cacheWrite: number;
    total: number;
  };
  providers: UsageProviderSummary[];
  daily: UsageDailyPoint[];
  activity: UsageActivityCalendar;
  models: UsageModelBreakdown[];
  /** 可选按模型明细（仅当后端 `/v1/usage` 返回 `by_model` 时填充）。 */
  byModel?: UsageModelBreakdown[];
  limits: UsageLimitWindow[];
}
