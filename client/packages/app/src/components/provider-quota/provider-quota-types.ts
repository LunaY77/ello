import type { Locale, LocalizedText } from '@/lib/i18n';

/**
 * 通用供应商计费与认证形态（数据驱动，零单一供应商硬编码）：
 * - `windowed`：周期配额窗口型（如 5h / 周窗口、多模型池）；
 * - `metered`：已安装引擎的真实 24h 计量聚合态（展示真实 Token 与费用，无配额百分比时绝不画假进度条）；
 * - `pay_as_you_go`：按量计费型（API Key，仅展示今日用量与费用，无月度预算时不画假进度条）；
 * - `unlimited_local`：本地模型无限额型（紧凑单行态，无进度条）；
 * - `unauthenticated`：未登录或无有效订阅（展示引导登录 / 切号入口）；
 * - `error`：读取失败或缓存过期重试态（支持保留旧条或无数据直接重试）。
 */
export type ProviderBillingKind =
  | 'windowed'
  | 'metered'
  | 'pay_as_you_go'
  | 'unlimited_local'
  | 'unauthenticated'
  | 'error';

/**
 * 额度读数视角：默认 `remaining`（剩余），可切换 `used`（已用）。
 * 不变量：切换显示模式仅改变展示数值与进度条填充比例，健康色档位始终按 `usedPercent` 判定，绝不反转语义。
 */
export type QuotaDisplayMode = 'remaining' | 'used';

/**
 * 统一健康度档位（始终由已用率与限流态判定）：
 * - `healthy`：已用 `< 80%`；
 * - `warning`：已用 `80% – 89%`；
 * - `critical`：已用 `>= 90%` 或处于 429 限流态。
 */
export type ProviderQuotaSeverity = 'healthy' | 'warning' | 'critical';

/** 侧栏左下角主机连接圆点状态。 */
export type HostConnectionStatus =
  'online' | 'degraded' | 'probing' | 'offline';

/** 展开态侧栏左下角按需出现的服务降级 / 断线诊断条（正常在线时不占位）。 */
export interface ServiceDiagnosticNotice {
  /** 诊断描述文本（支持双语对象或纯字符串）。 */
  label: string | LocalizedText;
  /** 右侧操作文案（如「诊断」/「重试」）。 */
  actionLabel?: string | LocalizedText;
  /** 操作类型：`navigate` 为外跳/诊断（附带 `↗` 箭头），`inline` 为原位重试（不显示外跳箭头，默认 `inline`）。 */
  actionKind?: 'navigate' | 'inline';
  /** 降级使用 warning，断线使用 critical。 */
  severity: 'warning' | 'critical';
  /** 点击右侧操作回调。 */
  onAction?: () => void;
}

/** 单个周期配额窗口（如 5 小时窗口、本周窗口或具体模型池配额）。 */
export interface QuotaWindow {
  id: string;
  /** 完整展示名（支持双语对象或原始字符串）。 */
  label: string | LocalizedText;
  /** 多供应商折叠摘要态下的优先展示名（缺省回退 `label`）。 */
  summaryLabel?: string | LocalizedText;
  /** 已用百分比（0..100），健康色档位唯一真源。 */
  usedPercent: number;
  /** 可选所属模型池分组名；平铺传入 `windows` 时可据此归并分组。 */
  group?: string | LocalizedText;
  /** 可选 ISO 8601 重置时间戳，用于倒计时展示与平局排序。 */
  resetsAt?: string | null;
  /** 窗口级 429 限流标记；为 `true` 时强制判定为 `critical`。 */
  rateLimited?: boolean;
}

/** 模型池分组（用于单供应商完整展开与多供应商模型池展开视图）。 */
export interface QuotaPoolGroup {
  id: string;
  /** 分组标题（支持双语对象或原始字符串）。 */
  label: string | LocalizedText;
  windows: readonly QuotaWindow[];
}

/** 按量计费（`pay_as_you_go`）供应商的今日消耗摘要。 */
export interface MeteredUsageSummary {
  /** 今日已消耗 token 数；未提供时回退无用量提示。 */
  todayTokens?: number;
  /** 今日费用格式化文案（如 `¥ 3.40` / `$0.48`）。 */
  todayCostText?: string | null;
  /** 可选月度预算已用率（0..100）；非有限数或未配置时绝不渲染假进度条。 */
  monthlyBudgetUsedPercent?: number | null;
  /** 可选本月已消耗金额（USD）；与 `budgetUsd` 配对且均为有效正数时才推导预算进度条。 */
  spentUsd?: number | null;
  /** 可选月度预算上限（USD）；`<= 0` 或非有限数时绝不渲染假进度条。 */
  budgetUsd?: number | null;
  /** 右上角计费说明覆盖（默认 `API Key · 按量计费` / `API Key · Pay-as-you-go`）。 */
  planLabel?: string | LocalizedText;
}

/** 通用多供应商额度模型：支持 1 家到 4+ 家任意云端/本地/自定义供应商。 */
export interface ProviderQuotaItem {
  /** 供应商唯一标识（任意字符串，零硬编码白名单）。 */
  providerId: string;
  /** 面向用户的供应商名称。 */
  displayName: string;
  /** 通用图标键，交由 `<ProviderIcon />` 分发，未知键自动回退 `<Box />`。 */
  iconKey: string;
  /** 计费与认证形态。 */
  billingKind: ProviderBillingKind;
  /** 是否为当前活跃会话使用的供应商（外部也可经 `activeProviderId` 覆盖）。 */
  isActiveInSession?: boolean;
  /** 账号邮箱或套餐名（支持双语对象或纯字符串；超长自动单行截断）。 */
  accountLabel?: string | LocalizedText | null;
  /** 是否正在执行首次额度拉取（尚无缓存快照时展示加载态，绝不编造假额度）。 */
  loading?: boolean;
  /** 是否在供应商头右侧显示「切号 / Switch」入口。 */
  canSwitchAccount?: boolean;
  /** 供应商级 429 限流标记。 */
  rateLimited?: boolean;
  /** 分组模型池列表（可选）。 */
  poolGroups?: readonly QuotaPoolGroup[];
  /** 平铺窗口列表（可选）。 */
  windows?: readonly QuotaWindow[];
  /** `billingKind === 'pay_as_you_go' | 'metered'` 时的按量 / 24h 计量用量摘要。 */
  meteredSummary?: MeteredUsageSummary;
  /** `billingKind === 'unauthenticated'` 细分未登录与无有效订阅。 */
  unauthenticatedReason?: 'signed_out' | 'no_plan';
  /** 未登录提示槽文案覆盖。 */
  unauthenticatedHint?: string | LocalizedText;
  /** 最近一次拉取或尝试刷新的 ISO 8601 时间戳。 */
  fetchedAt?: string | null;
  /** 是否处于过期缓存态（保留旧条并展示内联失败重试条）。 */
  stale?: boolean;
  /** 可选错误诊断信息。 */
  errorMessage?: string | LocalizedText | null;
  /** 最近使用时间戳（毫秒），用于在同紧迫度级别内打破平局。 */
  lastUsedAtMs?: number;
}

/** 侧栏左下角额度触发器摘要选择结果。 */
export interface PrimaryQuotaSummary {
  /** 选中的焦点供应商；`providers` 为空时为 `null`。 */
  provider: ProviderQuotaItem | null;
  /** 选中供应商的最紧约束窗口（无窗口形态时为 `null`）。 */
  window: QuotaWindow | null;
  /** 始终按已用率 / 限流判定的健康度档位。 */
  severity: ProviderQuotaSeverity;
  /** 是否因任一供应商预警或限流而自动上浮为紧迫焦点。 */
  isEscalated: boolean;
  /** 选中供应商或窗口是否处于 429 限流态。 */
  isRateLimited: boolean;
  /** 其余已配置供应商数量（`Math.max(0, providers.length - 1)`），供尾部 `+N` 展示。 */
  additionalCount: number;
  /** 代表已用百分比（0..100）；按量无预算 / 无限额 / 未登录 / 无缓存报错时为 `null`。 */
  usedPercent: number | null;
  /** 最紧窗口或最早可重置时间戳（ISO 8601）。 */
  resetsAt: string | null;
}

/** 将原始百分比安全夹紧为 `0..100` 整数；非有限数归零。 */
export function clampPercent(value: number): number {
  if (!Number.isFinite(value)) return 0;
  return Math.min(100, Math.max(0, Math.round(value)));
}

/**
 * 依据**已用百分比**与限流标记判定健康色档位（唯一真源）：
 * - `rateLimited === true` 或 `usedPercent >= 90` -> `'critical'`
 * - `usedPercent >= 80` -> `'warning'`
 * - 其余 -> `'healthy'`
 *
 * 切到「剩余」视角时依然必须传入 `usedPercent`，绝不传入 `remainingPercent`，确保色档永不反转。
 */
export function computeWindowSeverity(
  usedPercent: number,
  rateLimited = false,
): ProviderQuotaSeverity {
  if (rateLimited) return 'critical';
  const used = clampPercent(usedPercent);
  if (used >= 90) return 'critical';
  if (used >= 80) return 'warning';
  return 'healthy';
}

/** 根据展示视角计算对外呈现的百分比读数（0..100）。 */
export function computeDisplayPercent(
  usedPercent: number,
  mode: QuotaDisplayMode,
): number {
  const used = clampPercent(usedPercent);
  return mode === 'remaining' ? 100 - used : used;
}

function parseIsoMs(iso: string | null | undefined): number | null {
  if (!iso) return null;
  const parsed = Date.parse(iso);
  return Number.isFinite(parsed) ? parsed : null;
}

function supportsQuotaWindows(kind: ProviderBillingKind): boolean {
  return kind === 'windowed' || kind === 'error';
}

/** 判定是否属于按量 / 24h 计量形态（无合法月度预算时绝不绘制假进度条）。 */
export function isMeteredBillingKind(kind: ProviderBillingKind): boolean {
  return kind === 'metered' || kind === 'pay_as_you_go';
}

/**
 * 安全解析按量计费的月度预算已用率（0..100）：
 * - 显式提供 `monthlyBudgetUsedPercent` 时严格校验 `Number.isFinite` 且 `>= 0`；
 * - 否则仅当 `spentUsd`（有限且 `>= 0`）与 `budgetUsd`（有限且 `> 0`）均有效时换算百分比；
 * - 任何非法值（`NaN` / `Infinity` / 负数 / 预算上限 `<= 0`）或未配置时一律返回 `null`，绝不画假进度条。
 */
export function resolveMeteredBudgetPercent(
  summary: MeteredUsageSummary | undefined,
): number | null {
  if (!summary) return null;
  const explicit = summary.monthlyBudgetUsedPercent;
  if (explicit !== undefined && explicit !== null) {
    if (!Number.isFinite(explicit) || explicit < 0) return null;
    return clampPercent(explicit);
  }
  const spent = summary.spentUsd;
  const budget = summary.budgetUsd;
  if (
    spent !== undefined &&
    spent !== null &&
    budget !== undefined &&
    budget !== null
  ) {
    if (
      !Number.isFinite(spent) ||
      !Number.isFinite(budget) ||
      spent < 0 ||
      budget <= 0
    ) {
      return null;
    }
    return clampPercent((spent / budget) * 100);
  }
  return null;
}

/**
 * 提取供应商全部配额窗口（统一合并 `poolGroups` 与平铺 `windows`），保留声明顺序。
 */
export function flattenProviderWindows(
  provider: ProviderQuotaItem,
): QuotaWindow[] {
  const result: QuotaWindow[] = [];
  const seenIds = new Set<string>();
  if (provider.poolGroups) {
    for (const group of provider.poolGroups) {
      for (const win of group.windows) {
        seenIds.add(win.id);
        result.push(win.group ? win : { ...win, group: group.label });
      }
    }
  }
  if (provider.windows) {
    for (const win of provider.windows) {
      if (!seenIds.has(win.id)) {
        seenIds.add(win.id);
        result.push(win);
      }
    }
  }
  return result;
}

function groupLabelKey(label: string | LocalizedText): string {
  return typeof label === 'string' ? label : `${label.zh}\u0000${label.en}`;
}

/**
 * 将供应商的配额窗口归并为分组结构（供单供应商完整展开与多供应商「展开全部」视图复用）。
 * 若显式传入 `poolGroups`，会同时保留并合并未归入分组的 `provider.windows`，确保展开后绝不丢失窗口；
 * 若仅有平铺窗口且均无 `group` 字段，则返回空数组由调用方直接平铺渲染。
 */
export function resolveProviderPoolGroups(
  provider: ProviderQuotaItem,
): QuotaPoolGroup[] {
  const hasPoolGroups = Boolean(
    provider.poolGroups && provider.poolGroups.length > 0,
  );
  const flat = provider.windows ?? [];
  const hasExplicitFlatGroup = flat.some((w) => w.group !== undefined);

  if (!hasPoolGroups && !hasExplicitFlatGroup) return [];

  const groups: QuotaPoolGroup[] = [];
  const indexByKey = new Map<string, number>();
  const seenWindowIds = new Set<string>();

  if (provider.poolGroups) {
    for (const group of provider.poolGroups) {
      const key = groupLabelKey(group.label);
      indexByKey.set(key, groups.length);
      for (const win of group.windows) {
        seenWindowIds.add(win.id);
      }
      groups.push({
        id: group.id,
        label: group.label,
        windows: [...group.windows],
      });
    }
  }

  const fallbackLabel: LocalizedText = { zh: '其他窗口', en: 'Other windows' };

  for (const win of flat) {
    if (seenWindowIds.has(win.id)) continue;
    seenWindowIds.add(win.id);
    const label =
      win.group ?? (hasPoolGroups ? fallbackLabel : provider.displayName);
    const key = groupLabelKey(label);
    const existingIdx = indexByKey.get(key);
    if (existingIdx !== undefined) {
      const target = groups[existingIdx];
      if (target) {
        groups[existingIdx] = {
          ...target,
          windows: [...target.windows, win],
        };
      }
    } else {
      indexByKey.set(key, groups.length);
      groups.push({
        id: `${provider.providerId}-group-${groups.length}`,
        label,
        windows: [win],
      });
    }
  }
  return groups;
}

function compareWindowUrgency(a: QuotaWindow, b: QuotaWindow): number {
  const aRate = a.rateLimited ? 1 : 0;
  const bRate = b.rateLimited ? 1 : 0;
  if (aRate !== bRate) return bRate - aRate;

  const aUsed = clampPercent(a.usedPercent);
  const bUsed = clampPercent(b.usedPercent);
  if (aUsed !== bUsed) return bUsed - aUsed;

  const aReset = parseIsoMs(a.resetsAt);
  const bReset = parseIsoMs(b.resetsAt);
  if (aReset !== null && bReset !== null && aReset !== bReset) {
    return aReset - bReset;
  }
  if (aReset !== null && bReset === null) return -1;
  if (aReset === null && bReset !== null) return 1;
  return 0;
}

/**
 * 选出供应商最紧约束窗口：按 `billingKind` 门控（仅 `windowed` 与缓存态 `error` 消费窗口），
 * 限流窗口优先，其次已用率最高，平局取最早重置时间。
 */
export function getMostConstrainedWindow(
  provider: ProviderQuotaItem,
): QuotaWindow | null {
  if (!supportsQuotaWindows(provider.billingKind)) return null;
  const windows = flattenProviderWindows(provider);
  if (windows.length === 0) return null;
  let best = windows[0];
  for (let i = 1; i < windows.length; i += 1) {
    const candidate = windows[i];
    if (candidate && best && compareWindowUrgency(candidate, best) < 0) {
      best = candidate;
    }
  }
  return best ?? null;
}

/**
 * 按紧迫度降序返回多供应商预览态最值得关注的前 `limit` 个窗口：
 * 若供应商存在多个模型池分组，优先从每个模型池各取最紧约束的 1 个窗口（避免同一池占满预览槽），
 * 再按全局紧迫度补足剩余名额。`limit <= 0` 或非有限数直接返回空数组。
 */
export function selectTopConstrainedWindows(
  provider: ProviderQuotaItem,
  limit = 2,
): QuotaWindow[] {
  if (!Number.isFinite(limit) || limit <= 0) return [];
  if (!supportsQuotaWindows(provider.billingKind)) return [];
  const maxItems = Math.floor(limit);
  const windows = flattenProviderWindows(provider);
  if (windows.length <= maxItems) return windows;

  const groups = resolveProviderPoolGroups(provider);
  if (groups.length > 1) {
    const perGroupBest = groups
      .map((group, groupIndex) => {
        const sorted = group.windows
          .map((win, idx) => ({ win, idx }))
          .sort((a, b) => {
            const diff = compareWindowUrgency(a.win, b.win);
            return diff !== 0 ? diff : a.idx - b.idx;
          });
        const best = sorted[0]?.win;
        return best ? { win: best, groupIndex } : null;
      })
      .filter(
        (entry): entry is { win: QuotaWindow; groupIndex: number } =>
          entry !== null,
      )
      .sort((a, b) => {
        const diff = compareWindowUrgency(a.win, b.win);
        return diff !== 0 ? diff : a.groupIndex - b.groupIndex;
      })
      .map((entry) => entry.win);

    if (perGroupBest.length >= maxItems) {
      return perGroupBest.slice(0, maxItems);
    }

    const chosenIds = new Set(perGroupBest.map((w) => w.id));
    const rest = windows
      .filter((w) => !chosenIds.has(w.id))
      .map((win, index) => ({ win, index }))
      .sort((a, b) => {
        const diff = compareWindowUrgency(a.win, b.win);
        return diff !== 0 ? diff : a.index - b.index;
      })
      .map((entry) => entry.win);

    return [...perGroupBest, ...rest].slice(0, maxItems);
  }

  return windows
    .map((win, index) => ({ win, index }))
    .sort((a, b) => {
      const diff = compareWindowUrgency(a.win, b.win);
      return diff !== 0 ? diff : a.index - b.index;
    })
    .slice(0, maxItems)
    .map((entry) => entry.win);
}

/**
 * 判定单个供应商是否处于限流态（严格按 `billingKind` 门控，与 Popover 渲染口径一致）：
 * - `unauthenticated` / `unlimited_local` 恒为 `false`（忽略任何残留窗口数据）；
 * - `pay_as_you_go` 仅响应 `provider.rateLimited === true`；
 * - `windowed` / `error` 响应供应商级或任一窗口级 `rateLimited === true`。
 */
export function isProviderRateLimited(provider: ProviderQuotaItem): boolean {
  if (
    provider.billingKind === 'unauthenticated' ||
    provider.billingKind === 'unlimited_local'
  ) {
    return false;
  }
  if (provider.rateLimited) return true;
  if (!supportsQuotaWindows(provider.billingKind)) return false;
  return flattenProviderWindows(provider).some((w) => w.rateLimited === true);
}

/**
 * 获取供应商的代表已用百分比（严格按 `billingKind` 门控，防止非窗口形态误读残留 `windows`）：
 * - `unauthenticated` / `unlimited_local` 恒为 `null`；
 * - `pay_as_you_go` 仅采用合法月度预算百分比（或显式限流时返回 `100`）；
 * - `windowed` / `error` 取最紧约束窗口 `usedPercent`（或限流无窗口时返回 `100`）。
 */
export function getProviderUsedPercent(
  provider: ProviderQuotaItem,
): number | null {
  if (
    provider.billingKind === 'unauthenticated' ||
    provider.billingKind === 'unlimited_local'
  ) {
    return null;
  }
  if (isMeteredBillingKind(provider.billingKind)) {
    const budgetPercent = resolveMeteredBudgetPercent(provider.meteredSummary);
    if (budgetPercent !== null) return budgetPercent;
    return provider.rateLimited ? 100 : null;
  }
  const topWindow = getMostConstrainedWindow(provider);
  if (topWindow) {
    return clampPercent(topWindow.usedPercent);
  }
  if (provider.rateLimited) {
    return 100;
  }
  return null;
}

/** 判定单个供应商的整体健康度档位（按 `billingKind` 门控，并始终依据已用率与限流态判定）。 */
export function getProviderSeverity(
  provider: ProviderQuotaItem,
): ProviderQuotaSeverity {
  if (
    provider.billingKind === 'unauthenticated' ||
    provider.billingKind === 'unlimited_local'
  ) {
    return 'healthy';
  }
  if (isProviderRateLimited(provider)) return 'critical';
  const used = getProviderUsedPercent(provider);
  if (used !== null) {
    return computeWindowSeverity(used, false);
  }
  return 'healthy';
}

function getEarliestResetIso(provider: ProviderQuotaItem): string | null {
  if (!supportsQuotaWindows(provider.billingKind)) return null;
  const windows = flattenProviderWindows(provider);
  let bestIso: string | null = null;
  let bestMs = Number.POSITIVE_INFINITY;
  for (const win of windows) {
    const ms = parseIsoMs(win.resetsAt);
    if (ms !== null && ms < bestMs) {
      bestMs = ms;
      bestIso = win.resetsAt ?? null;
    }
  }
  return bestIso;
}

function resolveActiveProviderId(
  providers: readonly ProviderQuotaItem[],
  activeProviderId?: string | null,
): string | null {
  if (activeProviderId) {
    const matched = providers.find((p) => p.providerId === activeProviderId);
    if (matched) return matched.providerId;
  }
  const flagged = providers.find((p) => p.isActiveInSession);
  if (flagged) return flagged.providerId;
  return providers[0]?.providerId ?? null;
}

const SEVERITY_RANK: Record<ProviderQuotaSeverity, number> = {
  critical: 2,
  warning: 1,
  healthy: 0,
};

/**
 * 侧栏左下角焦点供应商自动选择纯函数（零配置顺手规则）：
 * 1. 若存在任一供应商处于 429 限流、紧急（`>=90%`）或低额度预警（`80..89%`），自动上浮最紧缺供应商；
 *    紧迫排序：429 限流 > `critical` > `warning` > 已用率高 > 更早重置 > 当前活跃会话 > 原列表顺序；
 * 2. 若全部供应商健康，默认展示当前活跃会话供应商（优先匹配 `activeProviderId`，其次 `isActiveInSession`，
 *    最后回退首位默认供应商），并在 `additionalCount` 给出其余供应商数量（尾部 `+N`）。
 */
export function selectPrimaryQuotaSummary(
  providers: readonly ProviderQuotaItem[],
  activeProviderId?: string | null,
): PrimaryQuotaSummary {
  if (providers.length === 0) {
    return {
      provider: null,
      window: null,
      severity: 'healthy',
      isEscalated: false,
      isRateLimited: false,
      additionalCount: 0,
      usedPercent: null,
      resetsAt: null,
    };
  }

  const resolvedActiveId = resolveActiveProviderId(providers, activeProviderId);
  const additionalCount = Math.max(0, providers.length - 1);

  const candidates = providers.map((provider, index) => {
    const win = getMostConstrainedWindow(provider);
    const rateLimited = isProviderRateLimited(provider);
    const severity = getProviderSeverity(provider);
    const usedPercent = getProviderUsedPercent(provider);
    const resetsAt = win?.resetsAt ?? getEarliestResetIso(provider);
    const isActive = provider.providerId === resolvedActiveId;
    return {
      provider,
      window: win,
      rateLimited,
      severity,
      usedPercent,
      resetsAt,
      isActive,
      index,
    };
  });

  const urgentCandidates = candidates.filter(
    (entry) => entry.rateLimited || entry.severity !== 'healthy',
  );

  if (urgentCandidates.length > 0) {
    urgentCandidates.sort((a, b) => {
      if (a.rateLimited !== b.rateLimited) return a.rateLimited ? -1 : 1;
      const sevDiff = SEVERITY_RANK[b.severity] - SEVERITY_RANK[a.severity];
      if (sevDiff !== 0) return sevDiff;

      const aUsed = a.usedPercent ?? -1;
      const bUsed = b.usedPercent ?? -1;
      if (aUsed !== bUsed) return bUsed - aUsed;

      const aReset = parseIsoMs(a.resetsAt);
      const bReset = parseIsoMs(b.resetsAt);
      if (aReset !== null && bReset !== null && aReset !== bReset) {
        return aReset - bReset;
      }
      if (aReset !== null && bReset === null) return -1;
      if (aReset === null && bReset !== null) return 1;

      if (a.isActive !== b.isActive) return a.isActive ? -1 : 1;
      return a.index - b.index;
    });

    const winner = urgentCandidates[0];
    if (winner) {
      return {
        provider: winner.provider,
        window: winner.window,
        severity: winner.severity,
        isEscalated: true,
        isRateLimited: winner.rateLimited,
        additionalCount,
        usedPercent: winner.usedPercent,
        resetsAt: winner.resetsAt,
      };
    }
  }

  const activeEntry =
    candidates.find((entry) => entry.isActive) ?? candidates[0];
  if (!activeEntry) {
    return {
      provider: null,
      window: null,
      severity: 'healthy',
      isEscalated: false,
      isRateLimited: false,
      additionalCount: 0,
      usedPercent: null,
      resetsAt: null,
    };
  }

  return {
    provider: activeEntry.provider,
    window: activeEntry.window,
    severity: activeEntry.severity,
    isEscalated: false,
    isRateLimited: activeEntry.rateLimited,
    additionalCount,
    usedPercent: activeEntry.usedPercent,
    resetsAt: activeEntry.resetsAt,
  };
}

function providerUrgencyTier(provider: ProviderQuotaItem): number {
  if (isProviderRateLimited(provider)) return 0;
  const severity = getProviderSeverity(provider);
  if (severity === 'critical') return 1;
  if (severity === 'warning') return 2;
  if (
    provider.billingKind === 'windowed' ||
    isMeteredBillingKind(provider.billingKind)
  ) {
    return 3;
  }
  if (
    provider.billingKind === 'unauthenticated' ||
    provider.billingKind === 'error'
  ) {
    return 4;
  }
  // unlimited_local
  return 5;
}

/**
 * Popover 内多供应商稳定排序：
 * 1. 当前活跃会话供应商置顶；
 * 2. 紧迫度：`rate_limited` > `critical` > `warning` > 健康云端/按量 > `unauthenticated` / `error` > `unlimited_local`；
 * 3. 同级按已用率降序、最近使用时间（`lastUsedAtMs`）降序及原始顺序稳定排列。
 */
export function sortProvidersForPopover(
  providers: readonly ProviderQuotaItem[],
  activeProviderId?: string | null,
): ProviderQuotaItem[] {
  const activeId =
    activeProviderId && providers.some((p) => p.providerId === activeProviderId)
      ? activeProviderId
      : (providers.find((p) => p.isActiveInSession)?.providerId ?? null);

  return providers
    .map((provider, index) => ({ provider, index }))
    .sort((a, b) => {
      const aActive = activeId !== null && a.provider.providerId === activeId;
      const bActive = activeId !== null && b.provider.providerId === activeId;
      if (aActive !== bActive) return aActive ? -1 : 1;

      const tierDiff =
        providerUrgencyTier(a.provider) - providerUrgencyTier(b.provider);
      if (tierDiff !== 0) return tierDiff;

      const aUsed = getProviderUsedPercent(a.provider) ?? -1;
      const bUsed = getProviderUsedPercent(b.provider) ?? -1;
      if (aUsed !== bUsed) return bUsed - aUsed;

      const aRecent = a.provider.lastUsedAtMs ?? 0;
      const bRecent = b.provider.lastUsedAtMs ?? 0;
      if (aRecent !== bRecent) return bRecent - aRecent;

      return a.index - b.index;
    })
    .map((entry) => entry.provider);
}

/** 侧栏触发行紧凑倒计时（如 `45m` / `3h` / `2d` / `<1m`）。 */
export function formatCompactReset(
  resetsAt: string | null | undefined,
  nowMs = Date.now(),
): string | null {
  const targetMs = parseIsoMs(resetsAt);
  if (targetMs === null) return null;
  const diffMin = Math.max(0, Math.round((targetMs - nowMs) / 60_000));
  if (diffMin < 1) return '<1m';
  if (diffMin < 60) return `${diffMin}m`;
  const hours = Math.round(diffMin / 60);
  if (hours < 24) return `${hours}h`;
  const days = Math.round(hours / 24);
  return `${days}d`;
}

/** Popover 窗口行清晰重置倒计时（双语，如 `3h 15m 后重置` / `Resets in 3h 15m`）。 */
export function formatDetailedReset(
  resetsAt: string | null | undefined,
  locale: Locale,
  nowMs = Date.now(),
): string | null {
  const targetMs = parseIsoMs(resetsAt);
  if (targetMs === null) return null;
  const diffMin = Math.max(0, Math.round((targetMs - nowMs) / 60_000));
  const isEn = locale === 'en';
  if (diffMin < 1) {
    return isEn ? 'Resets soon' : '即将重置';
  }
  if (diffMin < 60) {
    return isEn ? `Resets in ${diffMin}m` : `${diffMin}m 后重置`;
  }
  const totalHours = Math.floor(diffMin / 60);
  const remMin = diffMin % 60;
  if (totalHours < 24) {
    const span = remMin > 0 ? `${totalHours}h ${remMin}m` : `${totalHours}h`;
    return isEn ? `Resets in ${span}` : `${span} 后重置`;
  }
  const days = Math.floor(totalHours / 24);
  const remHours = totalHours % 24;
  const span = remHours > 0 ? `${days}d ${remHours}h` : `${days}d`;
  return isEn ? `Resets in ${span}` : `${span} 后重置`;
}

/** 上次刷新时间的相对描述（双语，如 `12 分钟前` / `12m ago`）。 */
export function formatElapsedAge(
  fetchedAt: string | null | undefined,
  locale: Locale,
  nowMs = Date.now(),
): string | null {
  const ts = parseIsoMs(fetchedAt);
  if (ts === null) return null;
  const diffMin = Math.max(0, Math.floor((nowMs - ts) / 60_000));
  const isEn = locale === 'en';
  if (diffMin < 1) {
    return isEn ? 'just now' : '刚刚';
  }
  if (diffMin < 60) {
    return isEn ? `${diffMin}m ago` : `${diffMin} 分钟前`;
  }
  const hours = Math.floor(diffMin / 60);
  if (hours < 24) {
    return isEn ? `${hours}h ago` : `${hours} 小时前`;
  }
  const days = Math.floor(hours / 24);
  return isEn ? `${days}d ago` : `${days} 天前`;
}

/** 格式化按量计费的 token 计数（如 `142k` / `1.2M` / `850`；`999_500` 正确进位为 `1M` 而非 `1000k`）。 */
export function formatCompactTokens(tokens: number): string {
  if (!Number.isFinite(tokens) || tokens <= 0) return '0';
  const rounded = Math.round(tokens);
  if (rounded >= 999_500) {
    const scaled =
      rounded >= 10_000_000
        ? Math.round(rounded / 1_000_000)
        : Math.round(rounded / 100_000) / 10;
    return `${scaled}M`;
  }
  if (rounded >= 1_000) {
    const scaled =
      rounded >= 10_000
        ? Math.round(rounded / 1_000)
        : Math.round(rounded / 100) / 10;
    return `${scaled}k`;
  }
  return String(rounded);
}
