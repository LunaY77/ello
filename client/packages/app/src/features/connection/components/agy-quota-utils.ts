import type { AgyQuotaBucket } from '@/lib/api';
import type { Locale } from '@/lib/i18n';

export type QuotaHealthLevel = 'healthy' | 'warning' | 'critical';

export interface AgyQuotaGroupSummary {
  /** 后端原始模型池分组名（如 `Gemini models`）。 */
  group: string;
  /** 底栏 24px 芯片使用的克制短名（如 `Gemini`）。 */
  shortName: string;
  /** 该分组内所有配额窗口。 */
  buckets: AgyQuotaBucket[];
  /** 最紧约束窗口（`used_percent` 最大，平局优先最早重置）。 */
  mostConstrained: AgyQuotaBucket;
}

/** 裁剪模型池分组名尾部 `models` 字样并压缩 `and` 连接词，供 24px 底部状态栏紧凑展示。 */
export function shortenGroupName(group: string): string {
  const trimmed = group.trim();
  if (!trimmed) return 'AGY';
  const stripped = trimmed
    .replace(/\s+models?$/i, '')
    .replace(/\s+and\s+/gi, '/')
    .trim();
  return stripped || trimmed;
}

/**
 * 依据已用百分比判定浮层 6px 健康色条档位（RFC-1C §3.3）：
 * - `< 80%`：健康（翠绿 `--success`）
 * - `80% – 89%`：预警（琥珀 `--warning-dot`，仅限 6px 进度条）
 * - `>= 90%`：紧急（红色 `--destructive`）
 */
export function quotaHealthLevel(usedPercent: number): QuotaHealthLevel {
  if (usedPercent >= 90) return 'critical';
  if (usedPercent >= 80) return 'warning';
  return 'healthy';
}

/** 将原始百分比夹紧至 `0..100` 整数。 */
export function clampPercent(value: number): number {
  if (!Number.isFinite(value)) return 0;
  return Math.min(100, Math.max(0, Math.round(value)));
}

function parseIsoMs(iso: string | null | undefined): number | null {
  if (!iso) return null;
  const parsed = Date.parse(iso);
  return Number.isFinite(parsed) ? parsed : null;
}

/** 按 `bucket.group` 顺序归并模型池，并挑选每组最紧约束窗口。 */
export function groupQuotaBuckets(
  buckets: readonly AgyQuotaBucket[],
): AgyQuotaGroupSummary[] {
  const order: string[] = [];
  const map = new Map<string, AgyQuotaBucket[]>();

  for (const bucket of buckets) {
    const key = bucket.group.trim() || 'Antigravity';
    const existing = map.get(key);
    if (existing) {
      existing.push(bucket);
    } else {
      order.push(key);
      map.set(key, [bucket]);
    }
  }

  return order.map((group) => {
    const items = map.get(group) ?? [];
    let mostConstrained = items[0] as AgyQuotaBucket;
    for (let i = 1; i < items.length; i += 1) {
      const candidate = items[i];
      if (!candidate) continue;
      if (candidate.used_percent > mostConstrained.used_percent) {
        mostConstrained = candidate;
      } else if (candidate.used_percent === mostConstrained.used_percent) {
        const candReset = parseIsoMs(candidate.resets_at);
        const currReset = parseIsoMs(mostConstrained.resets_at);
        if (
          candReset !== null &&
          (currReset === null || candReset < currReset)
        ) {
          mostConstrained = candidate;
        }
      }
    }
    return {
      group,
      shortName: shortenGroupName(group),
      buckets: items,
      mostConstrained,
    };
  });
}

/** 提取全部模型池中最早的有效重置时间戳（用于 429 限流倒计时）。 */
export function earliestResetAt(
  buckets: readonly AgyQuotaBucket[],
): string | null {
  let bestIso: string | null = null;
  let bestMs = Number.POSITIVE_INFINITY;
  for (const bucket of buckets) {
    const ms = parseIsoMs(bucket.resets_at);
    if (ms !== null && ms < bestMs) {
      bestMs = ms;
      bestIso = bucket.resets_at ?? null;
    }
  }
  return bestIso;
}

/** 底栏紧凑重置倒计时（如 `45m` / `3h` / `2d`）。 */
export function formatResetCompact(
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

/** 浮层完整重置倒计时文案（双语）。 */
export function formatResetDetailed(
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
    return isEn ? `Resets in ${diffMin}m` : `将于 ${diffMin} 分钟后重置`;
  }
  const totalHours = Math.floor(diffMin / 60);
  const remMin = diffMin % 60;
  if (totalHours < 24) {
    if (remMin > 0) {
      return isEn
        ? `Resets in ${totalHours}h ${remMin}m`
        : `将于 ${totalHours} 小时 ${remMin} 分钟后重置`;
    }
    return isEn ? `Resets in ${totalHours}h` : `将于 ${totalHours} 小时后重置`;
  }
  const days = Math.floor(totalHours / 24);
  const remHours = totalHours % 24;
  if (remHours > 0) {
    return isEn
      ? `Resets in ${days}d ${remHours}h`
      : `将于 ${days} 天 ${remHours} 小时后重置`;
  }
  return isEn ? `Resets in ${days}d` : `将于 ${days} 天后重置`;
}

/** 缓存过期/刷新时间相对描述（双语）。 */
export function formatFetchedAge(
  fetchedAt: string | null | undefined,
  locale: Locale,
  nowMs = Date.now(),
): string | null {
  const ts = parseIsoMs(fetchedAt);
  if (ts === null) return null;
  const diffMin = Math.max(0, Math.floor((nowMs - ts) / 60_000));
  const isEn = locale === 'en';
  if (diffMin < 1) {
    return isEn ? 'Updated just now' : '刚刚更新';
  }
  if (diffMin < 60) {
    return isEn ? `Updated ${diffMin}m ago` : `数据于 ${diffMin} 分钟前更新`;
  }
  const hours = Math.floor(diffMin / 60);
  if (hours < 24) {
    return isEn ? `Updated ${hours}h ago` : `数据于 ${hours} 小时前更新`;
  }
  const days = Math.floor(hours / 24);
  return isEn ? `Updated ${days}d ago` : `数据于 ${days} 天前更新`;
}
