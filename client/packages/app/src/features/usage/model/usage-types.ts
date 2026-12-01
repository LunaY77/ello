import type { HarnessId } from '@/lib/api';
import type { LocalizedText } from '@/lib/i18n';

export type UsageRange = '24h' | '7d' | '30d' | '90d';
export type UsageViewTab = 'cost' | 'tokens' | 'limits';

export interface UsageDailyPoint {
  date: string;
  netUsd: number;
  cacheSavingsUsd: number;
  inputTokens: number;
  outputTokens: number;
  cacheReadTokens: number;
  cacheWriteTokens: number;
}

export interface UsageModelBreakdown {
  id: string;
  model: string;
  harness: HarnessId;
  botId: string;
  runs: number;
  netUsd: number;
  cacheSavingsUsd: number;
  inputTokens: number;
  outputTokens: number;
  cacheReadTokens: number;
  cacheWriteTokens: number;
}

export interface UsageLimitWindow {
  id: string;
  harness: HarnessId;
  windowLabel: LocalizedText;
  usedPercent: number | null;
  usedDetail: LocalizedText;
  resetsIn: LocalizedText | null;
}

export interface UsageReport {
  range: UsageRange;
  netSpendUsd: number;
  cacheSavingsUsd: number;
  grossSpendUsd: number;
  cacheHitRate: number;
  totalRuns: number;
  tokens: {
    input: number;
    output: number;
    cacheRead: number;
    cacheWrite: number;
    total: number;
  };
  daily: UsageDailyPoint[];
  models: UsageModelBreakdown[];
  limits: UsageLimitWindow[];
}
