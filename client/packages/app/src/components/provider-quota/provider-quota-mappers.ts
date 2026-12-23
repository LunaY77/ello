import {
  clampPercent,
  type ProviderQuotaItem,
  type QuotaPoolGroup,
  type QuotaWindow,
} from './provider-quota-types';

import {
  HARNESS_ORDER,
  type AgyAuthStatusResponse,
  type AgyQuotaBucket,
  type AgyQuotaSnapshot,
  type HarnessInfo,
  type UsageByHarnessItem,
  type UsageReport,
} from '@/lib/api';
import type { LocalizedText } from '@/lib/i18n';
import { formatUsd } from '@/utils/format';

/** 组装实时多供应商额度列表所需的后端聚合输入（100% 映射真实 Go 控制面响应）。 */
export interface BuildLiveProviderQuotaInput {
  /** `GET /v1/harnesses` 返回的已探测引擎列表。 */
  harnesses?: readonly HarnessInfo[] | null;
  /** `GET /v1/harnesses/agy/quota` 实时分组额度池快照。 */
  agyQuota?: AgyQuotaSnapshot | null;
  /** `GET /v1/harnesses/agy/auth/status` Antigravity 登录态与进行中登录流。 */
  agyAuth?: AgyAuthStatusResponse | null;
  /** `GET /v1/usage?window=24h` 过去 24 小时真实计量聚合。 */
  usage24h?: UsageReport | null;
  /** 当前活跃会话使用的供应商或 Harness ID。 */
  activeProviderId?: string | null;
  /** Antigravity 额度首次拉取中（尚无缓存快照时呈现加载态，绝不编造假额度）。 */
  agyLoading?: boolean;
  /** Antigravity 额度查询处于暂停/离线等待态（尚未触发首次请求，不应误报读取失败）。 */
  agyPending?: boolean;
  /** Antigravity 额度拉取或手动刷新失败时的错误描述。 */
  agyErrorMessage?: string | LocalizedText | null;
}

/** 单条 Antigravity 额度映射参数。 */
export interface MapAgyQuotaOptions {
  harness?: HarnessInfo | null;
  snapshot?: AgyQuotaSnapshot | null;
  auth?: AgyAuthStatusResponse | null;
  loading?: boolean;
  /** 查询处于未启用或离线暂停态（尚未发起真实请求，不误报错误）。 */
  pending?: boolean;
  errorMessage?: string | LocalizedText | null;
  isActive?: boolean;
}

/** 单条 24h 计量引擎映射参数。 */
export interface MapMeteredHarnessOptions {
  harnessId: string;
  harness?: HarnessInfo | null;
  usageItem?: UsageByHarnessItem | null;
  isActive?: boolean;
}

const KNOWN_HARNESS_NAMES: ReadonlyMap<string, string> = new Map([
  ['agy', 'Antigravity'],
  ['antigravity', 'Antigravity'],
  ['claude', 'Claude'],
  ['codex', 'Codex'],
  ['opencode', 'OpenCode'],
  ['native', 'Ello'],
]);

const HARNESS_ORDER_INDEX: ReadonlyMap<string, number> = new Map(
  HARNESS_ORDER.map((id, index) => [id, index]),
);

/**
 * 规范化供应商 / Harness 标识：去除空白并小写化，将 `antigravity` 统一归并为 `agy`，
 * 确保与后端 `GET /v1/harnesses` 及 `GET /v1/usage` 的 `HarnessId` 一致。
 */
export function normalizeProviderKey(
  raw: string | null | undefined,
): string | null {
  const trimmed = raw?.trim().toLowerCase() ?? '';
  if (!trimmed) return null;
  if (trimmed === 'antigravity') return 'agy';
  return trimmed;
}

/** 解析供应商面向用户的展示名称（使用 `Map` 避开原型链键碰撞，未知引擎自动首字母大写）。 */
export function resolveHarnessDisplayName(harnessId: string): string {
  const key = normalizeProviderKey(harnessId) ?? harnessId.trim().toLowerCase();
  const known = KNOWN_HARNESS_NAMES.get(key);
  if (known) return known;
  const clean = harnessId.trim();
  if (!clean) return 'Provider';
  const words = clean
    .split(/[-_\s]+/)
    .filter(Boolean)
    .map((part) => part.charAt(0).toUpperCase() + part.slice(1));
  return words.length > 0 ? words.join(' ') : clean;
}

/** 解析交由 `<ProviderIcon />` 渲染的图标键。 */
export function resolveHarnessIconKey(harnessId: string): string {
  const key = normalizeProviderKey(harnessId) ?? harnessId.trim().toLowerCase();
  if (key === 'agy') return 'antigravity';
  return key || 'custom';
}

function clampNonNegativeTokens(value: number | null | undefined): number {
  if (value === null || value === undefined || !Number.isFinite(value)) {
    return 0;
  }
  return Math.max(0, Math.round(value));
}

function clampNonNegativeCost(value: number | null | undefined): number {
  if (value === null || value === undefined || !Number.isFinite(value)) {
    return 0;
  }
  return Math.max(0, value);
}

function sanitizeOptionalMessage(
  raw: string | LocalizedText | null | undefined,
): string | LocalizedText | null {
  if (!raw) return null;
  if (typeof raw === 'string') {
    const trimmed = raw.trim();
    return trimmed ? trimmed : null;
  }
  const zh = raw.zh.trim();
  const en = raw.en.trim();
  if (!zh && !en) return null;
  return { zh: zh || en, en: en || zh };
}

/**
 * 格式化 24h 计量引擎的美元费用：
 * - 非法或负数返回 `null`；
 * - `(0, 0.01)` 展示 `<$0.01`，诚实体现小额消耗；
 * - `>= 0.01` 格式化为两位小数美元（如 `$0.92`）；
 * - `0` 在存在真实 Token 消耗时展示 `$0.00`，无用量时返回 `null`。
 */
export function formatMeteredUsdCost(
  costUsd: number | null | undefined,
  totalTokens = 0,
): string | null {
  if (costUsd === null || costUsd === undefined || !Number.isFinite(costUsd)) {
    return null;
  }
  if (costUsd < 0) return null;
  if (costUsd === 0) {
    return totalTokens > 0 ? '$0.00' : null;
  }
  if (costUsd < 0.01) return '<$0.01';
  return formatUsd(costUsd);
}

/** 按 `HarnessInfo.auth_mode` 生成 24h 计量引擎的诚实右上角标签（不编造订阅套餐名或配额百分比）。 */
export function formatMeteredAuthPlanLabel(
  authMode: string | undefined,
): LocalizedText {
  switch (authMode) {
    case 'personal_subscription':
      return { zh: '个人订阅 · 24h 计量', en: 'Personal · 24h metered' };
    case 'api_key':
      return { zh: 'API Key · 24h 计量', en: 'API Key · 24h metered' };
    case 'enterprise_adc':
      return { zh: '企业凭据 · 24h 计量', en: 'Enterprise · 24h metered' };
    default:
      return { zh: '24h 计量', en: '24h metered' };
  }
}

function resolveAgyAccountLabel(
  auth: AgyAuthStatusResponse | null | undefined,
  harness: HarnessInfo | null | undefined,
): string | LocalizedText | null {
  const phase = auth?.flow?.phase;
  if (phase === 'starting' || phase === 'waiting' || phase === 'verifying') {
    return { zh: '登录中…', en: 'Signing in…' };
  }
  const mode = auth?.auth_mode || harness?.auth_mode;
  switch (mode) {
    case 'personal_subscription':
      return { zh: 'Google 订阅', en: 'Google plan' };
    case 'enterprise_adc':
      return { zh: '企业 ADC', en: 'Enterprise ADC' };
    case 'api_key':
      return 'API Key';
    default:
      return null;
  }
}

function shortenPoolGroupTitle(groupName: string): string {
  const trimmed = groupName.trim();
  if (!trimmed) return 'Antigravity';
  const stripped = trimmed
    .replace(/\s+models?$/i, '')
    .replace(/\s+and\s+/gi, ' / ')
    .trim();
  return stripped || trimmed;
}

function resolveAgyBucketLabel(bucket: AgyQuotaBucket): {
  label: string | LocalizedText;
  isGenericWindow: boolean;
} {
  const raw = bucket.label.trim();
  const lowered = raw.toLowerCase();
  if (lowered === '5h' || (!raw && bucket.window === '5h')) {
    return {
      label: { zh: '5 小时窗口', en: '5h window' },
      isGenericWindow: true,
    };
  }
  if (lowered === 'weekly' || (!raw && bucket.window === 'weekly')) {
    return {
      label: { zh: '本周窗口', en: 'Weekly' },
      isGenericWindow: true,
    };
  }
  return {
    label: raw || bucket.id || 'Quota',
    isGenericWindow: false,
  };
}

function computeBucketUsedPercent(bucket: AgyQuotaBucket): number {
  if (Number.isFinite(bucket.used_percent)) {
    return clampPercent(bucket.used_percent);
  }
  if (Number.isFinite(bucket.remaining_fraction)) {
    const clampedRemaining = Math.min(
      1,
      Math.max(0, bucket.remaining_fraction),
    );
    return clampPercent((1 - clampedRemaining) * 100);
  }
  return 0;
}

function parseIsoMs(iso: string | null | undefined): number | null {
  if (!iso) return null;
  const parsed = Date.parse(iso);
  return Number.isFinite(parsed) ? parsed : null;
}

/**
 * 将 `GET /v1/harnesses/agy/quota` 的平铺 `buckets` 按后端原始 `group` 顺序归并为 `QuotaPoolGroup[]`。
 * 当处于 `rate_limited` 状态时仅对已耗尽（或最紧约束）窗口标记 `rateLimited`，保留其他健康模型池的真实余量。
 */
export function mapAgyBucketsToPoolGroups(
  buckets: readonly AgyQuotaBucket[],
  rateLimitedStatus = false,
): QuotaPoolGroup[] {
  if (buckets.length === 0) return [];

  const order: string[] = [];
  const grouped = new Map<string, QuotaWindow[]>();
  const seenWindowIds = new Set<string>();
  const flatRefs: QuotaWindow[] = [];

  for (let idx = 0; idx < buckets.length; idx += 1) {
    const bucket = buckets[idx];
    if (!bucket) continue;

    const groupName = bucket.group.trim() || 'Antigravity';
    const shortGroup = shortenPoolGroupTitle(groupName);
    const usedPercent = computeBucketUsedPercent(bucket);
    const { label, isGenericWindow } = resolveAgyBucketLabel(bucket);

    const baseId = bucket.id.trim() || `${shortGroup.toLowerCase()}-${idx}`;
    let uniqueId = baseId;
    let suffix = 1;
    while (seenWindowIds.has(uniqueId)) {
      uniqueId = `${baseId}-${suffix}`;
      suffix += 1;
    }
    seenWindowIds.add(uniqueId);

    const summaryLabel: string | LocalizedText | undefined = isGenericWindow
      ? typeof label === 'string'
        ? `${shortGroup} · ${label}`
        : {
            zh: `${shortGroup} · ${label.zh}`,
            en: `${shortGroup} · ${label.en}`,
          }
      : undefined;

    const win: QuotaWindow = {
      id: uniqueId,
      label,
      ...(summaryLabel ? { summaryLabel } : {}),
      usedPercent,
      group: groupName,
      resetsAt: bucket.resets_at ?? null,
      ...(rateLimitedStatus && usedPercent >= 100 ? { rateLimited: true } : {}),
    };

    flatRefs.push(win);
    const existing = grouped.get(groupName);
    if (existing) {
      existing.push(win);
    } else {
      order.push(groupName);
      grouped.set(groupName, [win]);
    }
  }

  // 若整体返回 rate_limited 但后端未把任一桶标为 100%，则仅将最紧约束桶标为 rateLimited。
  if (rateLimitedStatus && !flatRefs.some((w) => w.rateLimited === true)) {
    let tightest: QuotaWindow | null = null;
    for (const candidate of flatRefs) {
      if (!tightest) {
        tightest = candidate;
        continue;
      }
      if (candidate.usedPercent > tightest.usedPercent) {
        tightest = candidate;
      } else if (candidate.usedPercent === tightest.usedPercent) {
        const candReset = parseIsoMs(candidate.resetsAt);
        const curReset = parseIsoMs(tightest.resetsAt);
        if (candReset !== null && (curReset === null || candReset < curReset)) {
          tightest = candidate;
        }
      }
    }
    if (tightest) {
      tightest.rateLimited = true;
    }
  }

  return order.map((groupName, groupIndex) => ({
    id: `agy-pool-${groupIndex}-${groupName.toLowerCase().replace(/[^a-z0-9]+/g, '-')}`,
    label: groupName,
    windows: grouped.get(groupName) ?? [],
  }));
}

/**
 * 将真实 Antigravity（AGY）探针、登录态与实时额度快照映射为 `ProviderQuotaItem`。
 * 若 AGY 未安装且无有效快照/加载/错误，返回 `null` 不占位。
 */
export function mapAgyQuotaToProviderItem({
  harness = null,
  snapshot = null,
  auth = null,
  loading = false,
  pending = false,
  errorMessage = null,
  isActive = false,
}: MapAgyQuotaOptions): ProviderQuotaItem | null {
  const installed = harness?.installed === true;
  const externalError = sanitizeOptionalMessage(errorMessage);
  const snapshotError = sanitizeOptionalMessage(snapshot?.error_message);
  const circuitReason =
    harness?.circuit_breaker?.state === 'open'
      ? sanitizeOptionalMessage(harness.circuit_breaker.reason)
      : null;

  const hasUsableSnapshot =
    snapshot !== null && snapshot.status !== 'unavailable';

  if (!installed && !hasUsableSnapshot && !loading && !externalError) {
    return null;
  }

  const base = {
    providerId: 'agy',
    displayName: 'Antigravity',
    iconKey: 'antigravity',
    isActiveInSession: isActive,
  } as const;

  const authPhase = auth?.flow?.phase;
  const isSigningIn =
    authPhase === 'starting' ||
    authPhase === 'waiting' ||
    authPhase === 'verifying';
  const explicitlySignedOut =
    auth?.authenticated === false ||
    (auth == null && harness?.authenticated === false);

  // 1. 明确未登录（`missing_credentials` 或已确认未认证且尚无快照）
  if (
    snapshot?.status === 'missing_credentials' ||
    (!snapshot && !externalError && explicitlySignedOut)
  ) {
    return {
      ...base,
      billingKind: 'unauthenticated',
      unauthenticatedReason: 'signed_out',
      unauthenticatedHint: isSigningIn
        ? {
            zh: '正在等待 Google 登录授权完成…',
            en: 'Waiting for Google sign-in to complete…',
          }
        : {
            zh: '登录 Google 账号后同步 Antigravity 额度池',
            en: 'Sign in with Google to sync Antigravity quota pools',
          },
      fetchedAt: snapshot?.fetched_at ?? null,
    };
  }

  // 2. 已登录但无有效订阅（`no_subscription`）
  if (snapshot?.status === 'no_subscription') {
    return {
      ...base,
      billingKind: 'unauthenticated',
      unauthenticatedReason: 'no_plan',
      unauthenticatedHint: snapshotError ?? {
        zh: '当前 Google 账号暂无有效 Antigravity 订阅',
        en: 'No active Antigravity subscription on this account',
      },
      canSwitchAccount: true,
      fetchedAt: snapshot.fetched_at ?? null,
    };
  }

  // 3. 首次拉取加载中或离线/禁用等待态（尚无缓存快照时不编造假额度，也不误报失败）
  if ((loading || pending) && !snapshot && !externalError) {
    return {
      ...base,
      billingKind: 'windowed',
      loading,
      accountLabel: resolveAgyAccountLabel(auth, harness),
      poolGroups: [],
    };
  }

  const isRateLimitedStatus = snapshot?.status === 'rate_limited';
  const poolGroups = mapAgyBucketsToPoolGroups(
    snapshot?.buckets ?? [],
    isRateLimitedStatus,
  );
  const accountLabel = resolveAgyAccountLabel(auth, harness);
  const canSwitch =
    auth?.authenticated === true ||
    harness?.authenticated === true ||
    snapshot?.status === 'ok' ||
    isRateLimitedStatus;

  // 4. 429 限流态（保留真实模型池分布与最早重置倒计时）
  if (isRateLimitedStatus) {
    return {
      ...base,
      billingKind: 'windowed',
      accountLabel,
      canSwitchAccount: true,
      rateLimited: poolGroups.length === 0,
      poolGroups,
      stale: Boolean(snapshot.stale || externalError),
      fetchedAt: snapshot.fetched_at ?? null,
      errorMessage: externalError ?? snapshotError,
    };
  }

  // 5. 正常额度快照（含 stale 过期缓存或手动刷新失败时的降级重试提示）
  if (snapshot?.status === 'ok') {
    const isStale = Boolean(snapshot.stale || externalError);
    return {
      ...base,
      billingKind: 'windowed',
      accountLabel,
      canSwitchAccount: true,
      poolGroups,
      stale: isStale,
      fetchedAt: snapshot.fetched_at ?? null,
      errorMessage: externalError ?? (isStale ? snapshotError : null),
    };
  }

  // 6. 已安装但接口报告 `unavailable`：若已知未登录则给登录引导，否则按缓存或错误态处理
  if (snapshot?.status === 'unavailable') {
    if (explicitlySignedOut) {
      return {
        ...base,
        billingKind: 'unauthenticated',
        unauthenticatedReason: 'signed_out',
        unauthenticatedHint: {
          zh: '登录 Google 账号后同步 Antigravity 额度池',
          en: 'Sign in with Google to sync Antigravity quota pools',
        },
        fetchedAt: snapshot.fetched_at ?? null,
      };
    }
    if (poolGroups.length > 0) {
      return {
        ...base,
        billingKind: 'windowed',
        accountLabel,
        canSwitchAccount: canSwitch,
        poolGroups,
        stale: true,
        fetchedAt: snapshot.fetched_at ?? null,
        errorMessage: externalError ?? snapshotError ?? circuitReason,
      };
    }
    return {
      ...base,
      billingKind: 'error',
      accountLabel,
      canSwitchAccount: canSwitch,
      fetchedAt: snapshot.fetched_at ?? null,
      errorMessage: externalError ??
        snapshotError ??
        circuitReason ?? {
          zh: 'Antigravity 额度暂不可用',
          en: 'Antigravity quota is currently unavailable',
        },
    };
  }

  // 7. `status === 'error'` 或请求异常（有旧缓存桶时保留进度条并附内联重试条）
  return {
    ...base,
    billingKind: 'error',
    accountLabel,
    canSwitchAccount: canSwitch,
    poolGroups,
    stale: snapshot?.stale === true || poolGroups.length > 0,
    fetchedAt: snapshot?.fetched_at ?? null,
    errorMessage: externalError ??
      snapshotError ??
      circuitReason ?? {
        zh: '读取 Antigravity 额度失败',
        en: 'Failed to fetch Antigravity quota',
      },
  };
}

function hasMetered24hActivity(item: UsageByHarnessItem | undefined): boolean {
  if (!item) return false;
  return (
    clampNonNegativeTokens(item.total_tokens) > 0 ||
    (Number.isFinite(item.cost_usd_est) && item.cost_usd_est > 0) ||
    (Number.isFinite(item.run_count) && item.run_count > 0)
  );
}

/**
 * 将非 AGY 的已安装引擎（Claude / Codex / OpenCode / Native 等）映射为真实 24h 计量项（`billingKind: 'metered'`）。
 * 严禁凭空编造后端目前未提供的订阅剩余百分比或月度预算进度条。
 */
export function mapMeteredHarnessToProviderItem({
  harnessId,
  harness = null,
  usageItem = null,
  isActive = false,
}: MapMeteredHarnessOptions): ProviderQuotaItem {
  const normalizedId = normalizeProviderKey(harnessId) ?? harnessId.trim();
  const totalTokens = clampNonNegativeTokens(usageItem?.total_tokens);
  const costText = formatMeteredUsdCost(usageItem?.cost_usd_est, totalTokens);

  return {
    providerId: normalizedId,
    displayName: resolveHarnessDisplayName(normalizedId),
    iconKey: resolveHarnessIconKey(normalizedId),
    billingKind: 'metered',
    isActiveInSession: isActive,
    meteredSummary: {
      todayTokens: totalTokens,
      todayCostText: costText,
      planLabel: formatMeteredAuthPlanLabel(harness?.auth_mode),
    },
  };
}

function mergeUsageByHarness(
  report: UsageReport | null | undefined,
): Map<string, UsageByHarnessItem> {
  const merged = new Map<string, UsageByHarnessItem>();
  for (const row of report?.by_harness ?? []) {
    const key = normalizeProviderKey(row.harness);
    if (!key) continue;
    const prev = merged.get(key);
    if (!prev) {
      merged.set(key, {
        ...row,
        input_tokens: clampNonNegativeTokens(row.input_tokens),
        output_tokens: clampNonNegativeTokens(row.output_tokens),
        cache_read_tokens: clampNonNegativeTokens(row.cache_read_tokens),
        cache_write_tokens: clampNonNegativeTokens(row.cache_write_tokens),
        total_tokens: clampNonNegativeTokens(row.total_tokens),
        cost_usd_est: clampNonNegativeCost(row.cost_usd_est),
        cache_savings_usd_est: clampNonNegativeCost(row.cache_savings_usd_est),
        run_count: clampNonNegativeTokens(row.run_count),
        session_count: clampNonNegativeTokens(row.session_count),
      });
      continue;
    }
    merged.set(key, {
      ...prev,
      input_tokens:
        clampNonNegativeTokens(prev.input_tokens) +
        clampNonNegativeTokens(row.input_tokens),
      output_tokens:
        clampNonNegativeTokens(prev.output_tokens) +
        clampNonNegativeTokens(row.output_tokens),
      cache_read_tokens:
        clampNonNegativeTokens(prev.cache_read_tokens) +
        clampNonNegativeTokens(row.cache_read_tokens),
      cache_write_tokens:
        clampNonNegativeTokens(prev.cache_write_tokens) +
        clampNonNegativeTokens(row.cache_write_tokens),
      total_tokens:
        clampNonNegativeTokens(prev.total_tokens) +
        clampNonNegativeTokens(row.total_tokens),
      cost_usd_est:
        clampNonNegativeCost(prev.cost_usd_est) +
        clampNonNegativeCost(row.cost_usd_est),
      cache_savings_usd_est:
        clampNonNegativeCost(prev.cache_savings_usd_est) +
        clampNonNegativeCost(row.cache_savings_usd_est),
      run_count:
        clampNonNegativeTokens(prev.run_count) +
        clampNonNegativeTokens(row.run_count),
      session_count:
        clampNonNegativeTokens(prev.session_count) +
        clampNonNegativeTokens(row.session_count),
    });
  }
  return merged;
}

/**
 * 将 `GET /v1/harnesses`、`GET /v1/harnesses/agy/quota`、`GET /v1/harnesses/agy/auth/status`
 * 与 `GET /v1/usage?window=24h` 实时数据统一适配为 `ProviderQuotaItem[]`：
 * - Antigravity（`agy`）消费真实模型池额度与登录态；
 * - 其余已安装引擎（Claude / Codex / OpenCode / Native 等）按真实 24h Token 与费用展示为 `billingKind: 'metered'`；
 * - 未安装任何引擎且无 24h 用量时返回空数组，交由上层展示诚实空态。
 */
export function buildLiveProviderQuotaItems(
  input: BuildLiveProviderQuotaInput,
): ProviderQuotaItem[] {
  const activeKey = normalizeProviderKey(input.activeProviderId);
  const harnessMap = new Map<string, HarnessInfo>();
  const harnessOrderSeen: string[] = [];

  for (const harness of input.harnesses ?? []) {
    const key = normalizeProviderKey(harness.harness_id);
    if (!key) continue;
    harnessMap.set(key, harness);
    if (!harnessOrderSeen.includes(key)) {
      harnessOrderSeen.push(key);
    }
  }

  const usageMap = mergeUsageByHarness(input.usage24h);

  const agyItem = mapAgyQuotaToProviderItem({
    harness: harnessMap.get('agy') ?? null,
    snapshot: input.agyQuota ?? null,
    auth: input.agyAuth ?? null,
    loading: input.agyLoading ?? false,
    pending: input.agyPending ?? false,
    errorMessage: input.agyErrorMessage ?? null,
    isActive: activeKey === 'agy',
  });

  // 收集全部非 AGY 的已安装引擎，以及虽未出现在探针列表但过去 24h 有真实消耗的引擎
  const meteredIds: string[] = [];
  const meteredSeen = new Set<string>();
  const pushMeteredId = (id: string) => {
    if (id === 'agy' || meteredSeen.has(id)) return;
    meteredSeen.add(id);
    meteredIds.push(id);
  };

  for (const id of HARNESS_ORDER) {
    if (id === 'agy') continue;
    const h = harnessMap.get(id);
    if (h?.installed === true || hasMetered24hActivity(usageMap.get(id))) {
      pushMeteredId(id);
    }
  }
  for (const id of harnessOrderSeen) {
    if (id === 'agy') continue;
    const h = harnessMap.get(id);
    if (h?.installed === true || hasMetered24hActivity(usageMap.get(id))) {
      pushMeteredId(id);
    }
  }
  for (const [id, usageRow] of usageMap.entries()) {
    if (id === 'agy') continue;
    if (hasMetered24hActivity(usageRow)) {
      pushMeteredId(id);
    }
  }

  const meteredItems = meteredIds
    .map((id, index) => {
      const usageItem = usageMap.get(id) ?? null;
      const hasActivity = hasMetered24hActivity(usageItem ?? undefined);
      const cost =
        usageItem && Number.isFinite(usageItem.cost_usd_est)
          ? Math.max(0, usageItem.cost_usd_est)
          : 0;
      const tokens = clampNonNegativeTokens(usageItem?.total_tokens);
      const canonicalRank = HARNESS_ORDER_INDEX.get(id) ?? 100 + index;
      return {
        item: mapMeteredHarnessToProviderItem({
          harnessId: id,
          harness: harnessMap.get(id) ?? null,
          usageItem,
          isActive: activeKey === id,
        }),
        hasActivity,
        cost,
        tokens,
        canonicalRank,
        index,
      };
    })
    .sort((a, b) => {
      if (a.hasActivity !== b.hasActivity) return a.hasActivity ? -1 : 1;
      if (a.cost !== b.cost) return b.cost - a.cost;
      if (a.tokens !== b.tokens) return b.tokens - a.tokens;
      if (a.canonicalRank !== b.canonicalRank) {
        return a.canonicalRank - b.canonicalRank;
      }
      return a.index - b.index;
    })
    .map((entry) => entry.item);

  if (!agyItem) {
    return meteredItems;
  }

  // 当 AGY 具备真实周期配额窗口、处于限流态或正在首次拉取时置前，让未指定活跃供应商时的默认触发器直接呈现真实百分比；
  // 若 AGY 为未登录、无缓存错误态或离线暂停态且存在计量引擎，则把计量引擎放在首位展示真实 24h 消耗。
  const agyHasWindowFocus =
    agyItem.loading === true ||
    agyItem.rateLimited === true ||
    (agyItem.poolGroups?.length ?? 0) > 0;

  return agyHasWindowFocus
    ? [agyItem, ...meteredItems]
    : [...meteredItems, agyItem];
}
