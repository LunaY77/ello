import type {
  UsageBotAvatarLookup,
  UsageBotItem,
  UsageBotOption,
  UsageHeatmapCell,
  UsageLimitItem,
  UsageModelItem,
  UsageProviderItem,
  UsageSectionActivityCalendar,
  UsageSectionDailyPoint,
  UsageSectionReport,
  UsageSectionWindow,
} from '../components/usage-section-types';
import {
  clampHeatmapLevel,
  computeSafeShare,
  formatAxisDateLabel,
  normalizeShares,
  sanitizeBotDisplayName,
  sanitizeNonNegativeInt,
  sanitizeNonNegativeNumber,
  sanitizeUsageAvatarRef,
  sanitizeUsd,
  USAGE_SECTION_WINDOWS,
} from '../components/usage-view-helpers';

import {
  isHarnessId,
  type Bot,
  type HarnessId,
  type UsageQuery,
  type UsageReportWithModels,
} from '@/lib/api';
import { formatResetRelative } from '@/utils/format';

/**
 * `GET /v1/usage` 后端载荷与 `UsageSectionReport` 视图模型之间的无损映射层（纯函数，零 DOM 依赖）。
 *
 * 工程不变量：
 * 1. 严格消费 `GET /v1/usage` 真实字段（`window`、`session_count`、`run_count`、`cost_usd_est`、
 *    `cache_savings_usd_est`、四类整型 Token、`by_harness`、`by_bot`、`by_model`、`daily_series`、
 *    `heatmap_days`、`limits`），严禁编造后端不存在的统计字段；
 * 2. 查询参数构建器严格归一化 `window`、`bot_id` 与 `harness`，确保 TanStack Query 缓存键稳定隔离；
 * 3. Bot 下拉选项同时合并真实 `useBots()` 与历史用量响应中的 `by_bot`，确保删除或归档 Bot 的历史明细可检索且不丢名。
 */

export interface UsageFilterState {
  readonly window: UsageSectionWindow;
  readonly botFilter: string;
  readonly harnessFilter: HarnessId | 'all';
}

/** 校验并归一化时间窗口值（非法输入安全回退 `'30d'`）。 */
export function normalizeUsageWindow(
  raw: string | null | undefined,
  fallback: UsageSectionWindow = '30d',
): UsageSectionWindow {
  if (raw && (USAGE_SECTION_WINDOWS as readonly string[]).includes(raw)) {
    return raw as UsageSectionWindow;
  }
  return fallback;
}

/** 将前端筛选状态归一化为 `GET /v1/usage` 真实查询参数对象（剔除 `'all'` 与空值）。 */
export function buildUsageQueryParams(filters: UsageFilterState): UsageQuery {
  const query: UsageQuery = {
    window: normalizeUsageWindow(filters.window),
  };
  const trimmedBotId = filters.botFilter.trim();
  if (trimmedBotId.length > 0 && trimmedBotId !== 'all') {
    query.bot_id = trimmedBotId;
  }
  if (filters.harnessFilter !== 'all' && isHarnessId(filters.harnessFilter)) {
    query.harness = filters.harnessFilter;
  }
  return query;
}

export { sanitizeUsageAvatarRef };

/**
 * 原型安全读取 Bot 头像查找表：
 * - `Map` 路径天然免疫 `__proto__` / `toString` / `constructor` 等原型链属性；
 * - 普通对象路径强制 `Object.hasOwn` + `string` 类型校验并统一过 `sanitizeUsageAvatarRef` 白名单清洗。
 */
export function lookupBotAvatar(
  botAvatars: UsageBotAvatarLookup | undefined,
  botId: string,
): string | null {
  if (!botAvatars) return null;
  const trimmedId = botId.trim();
  if (!trimmedId) return null;
  if (botAvatars instanceof Map) {
    return sanitizeUsageAvatarRef(botAvatars.get(trimmedId));
  }
  if (!Object.hasOwn(botAvatars, trimmedId)) {
    return null;
  }
  const raw = (botAvatars as Record<string, unknown>)[trimmedId];
  return sanitizeUsageAvatarRef(raw);
}

/** 从真实 `Bot[]` 构建原型安全的 `Map<botId, sanitizedAvatarRef>` 查找表，为 `by_bot` 明细行补全真实头像。 */
export function buildBotAvatarMap(
  bots: readonly Pick<Bot, 'id' | 'avatar_ref'>[],
): Map<string, string | null> {
  const map = new Map<string, string | null>();
  for (const bot of bots) {
    if (typeof bot.id !== 'string') continue;
    const trimmedId = bot.id.trim();
    if (trimmedId.length === 0) continue;
    map.set(trimmedId, sanitizeUsageAvatarRef(bot.avatar_ref));
  }
  return map;
}

/**
 * 合并真实 `Bot[]`、当前用量响应中的 `by_bot` 以及同会话内已见过的历史 Bot 选项：
 * - 以实时 `Bot[]` 的纯名（零 `@`）与经白名单清洗的 `avatar_ref` 为优先真值；
 * - 保留仅存在于 `by_bot` 或历史缓存中的已归档/已删除 Bot，避免切换筛选时选项丢失；
 * - 按 `id` 严格去重并维持稳定顺序。
 */
export function mergeUsageBotOptions(
  liveBots: readonly Pick<Bot, 'id' | 'name' | 'avatar_ref'>[],
  reportByBot: readonly UsageBotItem[],
  retainedOptions: readonly UsageBotOption[] = [],
): UsageBotOption[] {
  const seen = new Set<string>();
  const result: UsageBotOption[] = [];

  const pushUnique = (
    id: string | null | undefined,
    name: string | null | undefined,
    avatar: string | null | undefined,
  ) => {
    if (typeof id !== 'string') return;
    const trimmedId = id.trim();
    if (!trimmedId || seen.has(trimmedId)) return;
    seen.add(trimmedId);
    result.push({
      id: trimmedId,
      name: sanitizeBotDisplayName(name, trimmedId),
      avatar: sanitizeUsageAvatarRef(avatar),
    });
  };

  for (const bot of liveBots) {
    pushUnique(bot.id, bot.name, bot.avatar_ref);
  }
  for (const row of reportByBot) {
    pushUnique(row.botId, row.botName, row.avatar);
  }
  for (const retained of retainedOptions) {
    pushUnique(retained.id, retained.name, retained.avatar);
  }

  return result;
}

/** 从外部选项或报告 `byBot` 构建清洗去重后的 Bot 下拉选项列表（零 `@` 前缀，头像过安全白名单）。 */
export function resolveBotFilterOptions(
  bots: readonly UsageBotOption[] | undefined,
  byBot: readonly UsageBotItem[],
): UsageBotOption[] {
  const source: UsageBotOption[] =
    bots && bots.length > 0
      ? bots.map((b) => ({
          id: typeof b.id === 'string' ? b.id.trim() : '',
          name: sanitizeBotDisplayName(b.name, b.id),
          avatar: sanitizeUsageAvatarRef(b.avatar),
        }))
      : byBot.map((b) => ({
          id: typeof b.botId === 'string' ? b.botId.trim() : '',
          name: sanitizeBotDisplayName(b.botName, b.botId),
          avatar: sanitizeUsageAvatarRef(b.avatar),
        }));

  const seen = new Set<string>();
  const deduped: UsageBotOption[] = [];
  for (const item of source) {
    if (!item.id || seen.has(item.id)) continue;
    seen.add(item.id);
    deduped.push(item);
  }
  return deduped;
}

/** 构造空用量报告（零会话、零 Token、可保留实时 `limits`）。 */
export function createEmptyUsageSectionReport(
  window: UsageSectionWindow = '30d',
  limits: readonly UsageLimitItem[] = [],
): UsageSectionReport {
  return {
    window,
    totalSessions: 0,
    totalRuns: 0,
    netSpendUsd: 0,
    cacheSavingsUsd: 0,
    tokens: {
      input: 0,
      output: 0,
      cacheRead: 0,
      cacheWrite: 0,
      total: 0,
    },
    providers: [],
    daily: [],
    byModel: [],
    byBot: [],
    activity: {
      weeks: 0,
      activeDays: 0,
      currentStreak: 0,
      cells: [],
    },
    limits,
  };
}

/** 判定当前报告是否处于无用量空态。 */
export function isUsageSectionReportEmpty(
  report: UsageSectionReport | null | undefined,
): boolean {
  if (!report) return true;
  return (
    sanitizeNonNegativeInt(report.totalSessions) === 0 &&
    sanitizeNonNegativeInt(report.tokens.total) === 0 &&
    report.byModel.length === 0 &&
    report.byBot.length === 0
  );
}

/** 判定当前是否存在非默认筛选条件（用于区分「全新零历史」与「筛选无匹配」）。 */
export function hasActiveUsageSectionFilters(
  filters: UsageFilterState,
): boolean {
  return (
    filters.window !== '30d' ||
    filters.botFilter !== 'all' ||
    filters.harnessFilter !== 'all'
  );
}

function parseHarnessMetricMap(
  raw: Record<string, unknown> | undefined,
): Partial<Record<HarnessId, number>> {
  const out: Partial<Record<HarnessId, number>> = {};
  if (!raw) return out;
  for (const [key, val] of Object.entries(raw)) {
    if (isHarnessId(key) && typeof val === 'number' && Number.isFinite(val)) {
      out[key] = Math.max(0, val);
    }
  }
  return out;
}

function adaptHeatmapDays(
  api: UsageReportWithModels,
): UsageSectionActivityCalendar {
  const days = Array.isArray(api.heatmap_days) ? api.heatmap_days : [];
  if (days.length === 0) {
    return {
      weeks: 0,
      activeDays: sanitizeNonNegativeInt(api.active_days),
      currentStreak: sanitizeNonNegativeInt(api.current_streak),
      cells: [],
    };
  }
  const cells: UsageHeatmapCell[] = days.map((day, idx) => {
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
      level: clampHeatmapLevel(day.level),
      sessions: sanitizeNonNegativeInt(day.session_count),
      runs: sanitizeNonNegativeInt(day.run_count),
      tokens: sanitizeNonNegativeInt(day.total_tokens),
      costUsd: sanitizeUsd(day.cost_usd_est),
    };
  });
  return {
    weeks: Math.max(1, Math.ceil(cells.length / 7)),
    activeDays: sanitizeNonNegativeInt(api.active_days),
    currentStreak: sanitizeNonNegativeInt(api.current_streak),
    cells,
  };
}

/**
 * 将后端真实 `GET /v1/usage` 载荷（`UsageReportResponse` / `UsageReportWithModels`）
 * 无损适配为 `UsageSectionReport`，完整透传 `run_count`、`by_model`、`by_bot`、`by_harness`、`daily_series`、`heatmap_days` 与 `limits`。
 */
export function adaptUsageApiReport(
  api: UsageReportWithModels,
  options: {
    readonly botAvatars?: UsageBotAvatarLookup;
    readonly now?: number;
  } = {},
): UsageSectionReport {
  const botAvatars = options.botAvatars;
  const now = options.now ?? Date.now();

  const rawProviders = Array.isArray(api.by_harness) ? api.by_harness : [];
  const providers: UsageProviderItem[] = rawProviders
    .filter((item) => isHarnessId(item.harness))
    .map((item) => ({
      harness: item.harness,
      sessions: sanitizeNonNegativeInt(item.session_count),
      runs: sanitizeNonNegativeInt(item.run_count),
      costUsd: sanitizeUsd(item.cost_usd_est),
      costShare: computeSafeShare(item.cost_share, 1),
      tokens: sanitizeNonNegativeInt(item.total_tokens),
      tokenShare: computeSafeShare(item.token_share, 1),
    }));

  const rawDaily = Array.isArray(api.daily_series) ? api.daily_series : [];
  const daily: UsageSectionDailyPoint[] = rawDaily.map((d) => ({
    date: d.date,
    label: formatAxisDateLabel(d.date),
    sessions: sanitizeNonNegativeInt(d.session_count),
    runs: sanitizeNonNegativeInt(d.run_count),
    costUsd: sanitizeUsd(d.cost_usd_est),
    cacheSavingsUsd: sanitizeUsd(d.cache_savings_usd_est),
    tokens: sanitizeNonNegativeInt(d.total_tokens),
    costByHarness: parseHarnessMetricMap(
      d.cost_by_harness as Record<string, unknown> | undefined,
    ),
    tokensByHarness: parseHarnessMetricMap(
      d.tokens_by_harness as Record<string, unknown> | undefined,
    ),
  }));

  const rawByModel = Array.isArray(api.by_model) ? api.by_model : [];
  const byModel: UsageModelItem[] = rawByModel
    .filter(
      (entry) =>
        Boolean(entry) &&
        typeof entry.model === 'string' &&
        entry.model.trim().length > 0,
    )
    .map((entry, idx) => {
      const harness: HarnessId = isHarnessId(entry.harness)
        ? entry.harness
        : (api.harness ?? providers[0]?.harness ?? 'native');
      const inputTokens = sanitizeNonNegativeInt(entry.input_tokens);
      const outputTokens = sanitizeNonNegativeInt(entry.output_tokens);
      const rawCacheRead =
        typeof entry.cache_read_tokens === 'number'
          ? entry.cache_read_tokens
          : entry.cached_tokens;
      const cacheReadTokens = sanitizeNonNegativeInt(rawCacheRead);
      const cacheWriteTokens = sanitizeNonNegativeInt(entry.cache_write_tokens);
      const rawTotal =
        typeof entry.total_tokens === 'number' &&
        Number.isFinite(entry.total_tokens)
          ? entry.total_tokens
          : inputTokens + outputTokens + cacheReadTokens + cacheWriteTokens;
      const totalTokens = sanitizeNonNegativeInt(rawTotal);
      return {
        id: `model:${harness}:${entry.model.trim()}:${String(idx)}`,
        model: entry.model.trim(),
        harness,
        sessions: sanitizeNonNegativeInt(entry.session_count),
        runs: sanitizeNonNegativeInt(entry.run_count),
        costUsd: sanitizeUsd(entry.cost_usd_est),
        cacheSavingsUsd: sanitizeUsd(entry.cache_savings_usd_est),
        inputTokens,
        outputTokens,
        cacheReadTokens,
        cacheWriteTokens,
        totalTokens,
      };
    });

  const rawByBot = Array.isArray(api.by_bot) ? api.by_bot : [];
  const byBot: UsageBotItem[] = rawByBot
    .filter(
      (b) =>
        Boolean(b) &&
        typeof b.bot_id === 'string' &&
        b.bot_id.trim().length > 0,
    )
    .map((b) => {
      const trimmedId = b.bot_id.trim();
      return {
        botId: trimmedId,
        botName: sanitizeBotDisplayName(b.bot_name, trimmedId),
        avatar: lookupBotAvatar(botAvatars, trimmedId),
        sessions: sanitizeNonNegativeInt(b.session_count),
        runs: sanitizeNonNegativeInt(b.run_count),
        costUsd: sanitizeUsd(b.cost_usd_est),
        cacheSavingsUsd: sanitizeUsd(b.cache_savings_usd_est),
        inputTokens: sanitizeNonNegativeInt(b.input_tokens),
        outputTokens: sanitizeNonNegativeInt(b.output_tokens),
        cacheReadTokens: sanitizeNonNegativeInt(b.cache_read_tokens),
        cacheWriteTokens: sanitizeNonNegativeInt(b.cache_write_tokens),
        totalTokens: sanitizeNonNegativeInt(b.total_tokens),
      };
    });

  const rawLimits = Array.isArray(api.limits) ? api.limits : [];
  const limits: UsageLimitItem[] = rawLimits.map((l) => ({
    id: l.id,
    harness: l.harness && isHarnessId(l.harness) ? l.harness : null,
    windowLabel: l.label,
    used: sanitizeNonNegativeInt(l.used),
    limit: sanitizeNonNegativeInt(l.limit),
    unit: l.unit,
    usedPercent: Math.min(
      100,
      Math.max(0, Math.round(sanitizeNonNegativeNumber(l.used_percent))),
    ),
    resetsIn: formatResetRelative(l.resets_at, now),
    resetsAt: l.resets_at ?? null,
  }));

  const inputTokens = sanitizeNonNegativeInt(api.input_tokens);
  const outputTokens = sanitizeNonNegativeInt(api.output_tokens);
  const cacheReadTokens = sanitizeNonNegativeInt(api.cache_read_tokens);
  const cacheWriteTokens = sanitizeNonNegativeInt(api.cache_write_tokens);
  const totalTokens = sanitizeNonNegativeInt(api.total_tokens);

  return {
    window: normalizeUsageWindow(api.window),
    totalSessions: sanitizeNonNegativeInt(api.session_count),
    totalRuns: sanitizeNonNegativeInt(api.run_count),
    netSpendUsd: sanitizeUsd(api.cost_usd_est),
    cacheSavingsUsd: sanitizeUsd(api.cache_savings_usd_est),
    tokens: {
      input: inputTokens,
      output: outputTokens,
      cacheRead: cacheReadTokens,
      cacheWrite: cacheWriteTokens,
      total: totalTokens,
    },
    providers,
    daily,
    byModel,
    byBot,
    activity: adaptHeatmapDays(api),
    limits,
  };
}

/**
 * 纯函数筛选报告（按 `harnessFilter` 与 `botFilter` 过滤并重算占比）：
 * 生产环境直接走 `GET /v1/usage?window=...&bot_id=...&harness=...`；
 * 该纯函数用于静态数据演示、离网过滤与确定性单测。
 */
export function filterUsageSectionReport(
  report: UsageSectionReport,
  filters: {
    readonly harnessFilter?: HarnessId | 'all';
    readonly botFilter?: string;
  },
): UsageSectionReport {
  const harnessFilter = filters.harnessFilter ?? 'all';
  const botFilter = filters.botFilter ?? 'all';

  if (harnessFilter === 'all' && botFilter === 'all') {
    return report;
  }

  let providers =
    harnessFilter === 'all'
      ? [...report.providers]
      : report.providers.filter((p) => p.harness === harnessFilter);

  let byModel =
    harnessFilter === 'all'
      ? [...report.byModel]
      : report.byModel.filter((m) => m.harness === harnessFilter);

  const dailyHarnessFiltered: UsageSectionDailyPoint[] =
    harnessFilter === 'all'
      ? [...report.daily]
      : report.daily.map((d) => {
          const cost = sanitizeUsd(d.costByHarness[harnessFilter]);
          const tokens = sanitizeNonNegativeInt(
            d.tokensByHarness[harnessFilter],
          );
          const ratio = computeSafeShare(tokens, d.tokens);
          return {
            ...d,
            costUsd: cost,
            cacheSavingsUsd: sanitizeUsd(d.cacheSavingsUsd * ratio),
            tokens,
            sessions: Math.round(d.sessions * ratio),
            runs: Math.round(d.runs * ratio),
            costByHarness: cost > 0 ? { [harnessFilter]: cost } : {},
            tokensByHarness: tokens > 0 ? { [harnessFilter]: tokens } : {},
          };
        });

  const limits =
    harnessFilter === 'all'
      ? report.limits
      : report.limits.filter(
          (l) => l.harness === null || l.harness === harnessFilter,
        );

  const matchedBot =
    botFilter === 'all'
      ? null
      : (report.byBot.find((b) => b.botId === botFilter) ?? null);

  if (botFilter !== 'all' && !matchedBot) {
    return createEmptyUsageSectionReport(report.window, limits);
  }

  if (harnessFilter !== 'all' && providers.length === 0) {
    return createEmptyUsageSectionReport(report.window, limits);
  }

  const harnessTokenTotal = providers.reduce(
    (sum, p) => sum + sanitizeNonNegativeInt(p.tokens),
    0,
  );
  const harnessCostTotal = sanitizeUsd(
    providers.reduce((sum, p) => sum + sanitizeNonNegativeNumber(p.costUsd), 0),
  );
  const harnessTokenRatio =
    harnessFilter === 'all'
      ? 1
      : computeSafeShare(harnessTokenTotal, report.tokens.total);
  const harnessCostRatio =
    harnessFilter === 'all'
      ? 1
      : report.netSpendUsd > 0
        ? computeSafeShare(harnessCostTotal, report.netSpendUsd)
        : harnessTokenRatio;

  const botTokenRatio =
    matchedBot === null
      ? 1
      : computeSafeShare(matchedBot.totalTokens, report.tokens.total);
  const botCostRatio =
    matchedBot === null
      ? 1
      : report.netSpendUsd > 0
        ? computeSafeShare(matchedBot.costUsd, report.netSpendUsd)
        : botTokenRatio;

  const combinedTokenRatio = harnessTokenRatio * botTokenRatio;
  if (combinedTokenRatio <= 0 && harnessCostRatio * botCostRatio <= 0) {
    return createEmptyUsageSectionReport(report.window, limits);
  }

  const scaleInt = (value: number, ratio: number) =>
    Math.round(sanitizeNonNegativeNumber(value) * ratio);

  if (matchedBot !== null) {
    providers = providers.map((p) => ({
      ...p,
      sessions: Math.max(0, scaleInt(p.sessions, botTokenRatio)),
      runs: Math.max(0, scaleInt(p.runs, botTokenRatio)),
      costUsd: sanitizeUsd(p.costUsd * botCostRatio),
      tokens: scaleInt(p.tokens, botTokenRatio),
    }));
    byModel = byModel.map((m) => ({
      ...m,
      sessions: scaleInt(m.sessions, botTokenRatio),
      runs: scaleInt(m.runs, botTokenRatio),
      costUsd: sanitizeUsd(m.costUsd * botCostRatio),
      cacheSavingsUsd: sanitizeUsd(m.cacheSavingsUsd * botCostRatio),
      inputTokens: scaleInt(m.inputTokens, botTokenRatio),
      outputTokens: scaleInt(m.outputTokens, botTokenRatio),
      cacheReadTokens: scaleInt(m.cacheReadTokens, botTokenRatio),
      cacheWriteTokens: scaleInt(m.cacheWriteTokens, botTokenRatio),
      totalTokens: scaleInt(m.totalTokens, botTokenRatio),
    }));
  }

  const provCostShares = normalizeShares(providers.map((p) => p.costUsd));
  const provTokenShares = normalizeShares(providers.map((p) => p.tokens));
  providers = providers.map((p, idx) => ({
    ...p,
    costShare: provCostShares[idx] ?? 0,
    tokenShare: provTokenShares[idx] ?? 0,
  }));

  const byBot: UsageBotItem[] =
    matchedBot !== null
      ? [
          harnessFilter === 'all'
            ? matchedBot
            : {
                ...matchedBot,
                sessions: scaleInt(matchedBot.sessions, harnessTokenRatio),
                runs: scaleInt(matchedBot.runs, harnessTokenRatio),
                costUsd: sanitizeUsd(matchedBot.costUsd * harnessCostRatio),
                cacheSavingsUsd: sanitizeUsd(
                  matchedBot.cacheSavingsUsd * harnessCostRatio,
                ),
                inputTokens: scaleInt(
                  matchedBot.inputTokens,
                  harnessTokenRatio,
                ),
                outputTokens: scaleInt(
                  matchedBot.outputTokens,
                  harnessTokenRatio,
                ),
                cacheReadTokens: scaleInt(
                  matchedBot.cacheReadTokens,
                  harnessTokenRatio,
                ),
                cacheWriteTokens: scaleInt(
                  matchedBot.cacheWriteTokens,
                  harnessTokenRatio,
                ),
                totalTokens: scaleInt(
                  matchedBot.totalTokens,
                  harnessTokenRatio,
                ),
              },
        ]
      : report.byBot.map((b) => ({
          ...b,
          sessions: scaleInt(b.sessions, harnessTokenRatio),
          runs: scaleInt(b.runs, harnessTokenRatio),
          costUsd: sanitizeUsd(b.costUsd * harnessCostRatio),
          cacheSavingsUsd: sanitizeUsd(b.cacheSavingsUsd * harnessCostRatio),
          inputTokens: scaleInt(b.inputTokens, harnessTokenRatio),
          outputTokens: scaleInt(b.outputTokens, harnessTokenRatio),
          cacheReadTokens: scaleInt(b.cacheReadTokens, harnessTokenRatio),
          cacheWriteTokens: scaleInt(b.cacheWriteTokens, harnessTokenRatio),
          totalTokens: scaleInt(b.totalTokens, harnessTokenRatio),
        }));

  const daily: UsageSectionDailyPoint[] =
    matchedBot === null
      ? dailyHarnessFiltered
      : dailyHarnessFiltered.map((d) => {
          const nextCostByHarness: Partial<Record<HarnessId, number>> = {};
          const nextTokensByHarness: Partial<Record<HarnessId, number>> = {};
          for (const [k, v] of Object.entries(d.costByHarness)) {
            if (isHarnessId(k) && typeof v === 'number') {
              nextCostByHarness[k] = sanitizeUsd(v * botCostRatio);
            }
          }
          for (const [k, v] of Object.entries(d.tokensByHarness)) {
            if (isHarnessId(k) && typeof v === 'number') {
              nextTokensByHarness[k] = scaleInt(v, botTokenRatio);
            }
          }
          return {
            ...d,
            sessions: scaleInt(d.sessions, botTokenRatio),
            runs: scaleInt(d.runs, botTokenRatio),
            costUsd: sanitizeUsd(d.costUsd * botCostRatio),
            cacheSavingsUsd: sanitizeUsd(d.cacheSavingsUsd * botCostRatio),
            tokens: scaleInt(d.tokens, botTokenRatio),
            costByHarness: nextCostByHarness,
            tokensByHarness: nextTokensByHarness,
          };
        });

  if (matchedBot !== null && harnessFilter === 'all') {
    return {
      window: report.window,
      totalSessions: sanitizeNonNegativeInt(matchedBot.sessions),
      totalRuns: sanitizeNonNegativeInt(matchedBot.runs),
      netSpendUsd: sanitizeUsd(matchedBot.costUsd),
      cacheSavingsUsd: sanitizeUsd(matchedBot.cacheSavingsUsd),
      tokens: {
        input: sanitizeNonNegativeInt(matchedBot.inputTokens),
        output: sanitizeNonNegativeInt(matchedBot.outputTokens),
        cacheRead: sanitizeNonNegativeInt(matchedBot.cacheReadTokens),
        cacheWrite: sanitizeNonNegativeInt(matchedBot.cacheWriteTokens),
        total: sanitizeNonNegativeInt(matchedBot.totalTokens),
      },
      providers,
      daily,
      byModel,
      byBot,
      activity: report.activity,
      limits,
    };
  }

  if (matchedBot === null && harnessFilter !== 'all') {
    const modelInput = byModel.reduce((s, m) => s + m.inputTokens, 0);
    const modelOutput = byModel.reduce((s, m) => s + m.outputTokens, 0);
    const modelCacheRead = byModel.reduce((s, m) => s + m.cacheReadTokens, 0);
    const modelCacheWrite = byModel.reduce((s, m) => s + m.cacheWriteTokens, 0);
    const modelSavings = sanitizeUsd(
      byModel.reduce((s, m) => s + m.cacheSavingsUsd, 0),
    );
    const hasModelTokenBreakdown =
      byModel.length > 0 &&
      modelInput + modelOutput + modelCacheRead + modelCacheWrite > 0;

    const input = hasModelTokenBreakdown
      ? modelInput
      : scaleInt(report.tokens.input, harnessTokenRatio);
    const output = hasModelTokenBreakdown
      ? modelOutput
      : scaleInt(report.tokens.output, harnessTokenRatio);
    const cacheRead = hasModelTokenBreakdown
      ? modelCacheRead
      : scaleInt(report.tokens.cacheRead, harnessTokenRatio);
    const cacheWrite = hasModelTokenBreakdown
      ? modelCacheWrite
      : scaleInt(report.tokens.cacheWrite, harnessTokenRatio);
    const totalTokens = hasModelTokenBreakdown
      ? input + output + cacheRead + cacheWrite
      : harnessTokenTotal;

    return {
      window: report.window,
      totalSessions: sanitizeNonNegativeInt(
        providers.reduce((sum, p) => sum + p.sessions, 0),
      ),
      totalRuns: sanitizeNonNegativeInt(
        providers.reduce((sum, p) => sum + p.runs, 0),
      ),
      netSpendUsd: harnessCostTotal,
      cacheSavingsUsd:
        byModel.length > 0
          ? modelSavings
          : sanitizeUsd(report.cacheSavingsUsd * harnessCostRatio),
      tokens: {
        input,
        output,
        cacheRead,
        cacheWrite,
        total: totalTokens,
      },
      providers,
      daily,
      byModel,
      byBot,
      activity: report.activity,
      limits,
    };
  }

  const soleBot = byBot[0];
  const input = soleBot
    ? soleBot.inputTokens
    : scaleInt(report.tokens.input, combinedTokenRatio);
  const output = soleBot
    ? soleBot.outputTokens
    : scaleInt(report.tokens.output, combinedTokenRatio);
  const cacheRead = soleBot
    ? soleBot.cacheReadTokens
    : scaleInt(report.tokens.cacheRead, combinedTokenRatio);
  const cacheWrite = soleBot
    ? soleBot.cacheWriteTokens
    : scaleInt(report.tokens.cacheWrite, combinedTokenRatio);
  const totalTokens = input + output + cacheRead + cacheWrite;

  return {
    window: report.window,
    totalSessions: soleBot
      ? Math.max(totalTokens > 0 ? 1 : 0, soleBot.sessions)
      : Math.max(
          totalTokens > 0 ? 1 : 0,
          scaleInt(report.totalSessions, combinedTokenRatio),
        ),
    totalRuns: soleBot
      ? Math.max(totalTokens > 0 ? 1 : 0, soleBot.runs)
      : Math.max(
          totalTokens > 0 ? 1 : 0,
          scaleInt(report.totalRuns, combinedTokenRatio),
        ),
    netSpendUsd: soleBot
      ? soleBot.costUsd
      : sanitizeUsd(report.netSpendUsd * harnessCostRatio * botCostRatio),
    cacheSavingsUsd: soleBot
      ? soleBot.cacheSavingsUsd
      : sanitizeUsd(report.cacheSavingsUsd * harnessCostRatio * botCostRatio),
    tokens: {
      input,
      output,
      cacheRead,
      cacheWrite,
      total: totalTokens,
    },
    providers,
    daily,
    byModel,
    byBot,
    activity: report.activity,
    limits,
  };
}
