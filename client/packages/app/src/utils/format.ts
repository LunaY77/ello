/**
 * 全局时间、Token、金额与 WorkItem 短编号格式化工具（单一真相源）。
 *
 * 将原本散落在 `items-helpers.ts`、`work-item-helpers.ts`、`usage-data.ts`、
 * `lib/composer/context.ts` 与 `DelegationCard.tsx` 的同类格式化函数统一收口至此，
 * 避免各自维护正则与口径漂移。
 */

import type { Locale } from '@/lib/i18n';

const EN_MONTHS = [
  'Jan',
  'Feb',
  'Mar',
  'Apr',
  'May',
  'Jun',
  'Jul',
  'Aug',
  'Sep',
  'Oct',
  'Nov',
  'Dec',
] as const;

/** 1 分钟内“刚刚”，1 小时内“N 分钟”，24 小时内“N 小时”，7 天内“N 天”，今年“M月D日”，更早“YYYY/M/D”。 */
export function relativeTime(
  iso: string | number,
  now = Date.now(),
  locale: Locale = 'zh-CN',
): string {
  const time = typeof iso === 'number' ? iso : Date.parse(iso);
  if (!Number.isFinite(time)) return '';
  const diff = Math.max(0, now - time);
  const minute = 60_000;
  const isEn = locale === 'en';
  if (diff < minute) return isEn ? 'just now' : '刚刚';
  if (diff < 60 * minute) {
    const mins = Math.floor(diff / minute);
    return isEn ? `${mins}m` : `${mins} 分钟`;
  }
  if (diff < 24 * 60 * minute) {
    const hours = Math.floor(diff / (60 * minute));
    return isEn ? `${hours}h` : `${hours} 小时`;
  }
  if (diff < 7 * 24 * 60 * minute) {
    const days = Math.floor(diff / (24 * 60 * minute));
    return isEn ? `${days}d` : `${days} 天`;
  }
  const date = new Date(time);
  if (date.getFullYear() === new Date(now).getFullYear()) {
    return isEn
      ? `${EN_MONTHS[date.getMonth()] ?? ''} ${date.getDate()}`
      : `${date.getMonth() + 1}月${date.getDate()}日`;
  }
  return `${date.getFullYear()}/${date.getMonth() + 1}/${date.getDate()}`;
}

/** 运行计时 `m:ss`（超过一小时 `h:mm:ss`）。 */
export function clock(ms: number): string {
  const total = Math.max(0, Math.floor(ms / 1000));
  const hours = Math.floor(total / 3600);
  const minutes = Math.floor((total % 3600) / 60);
  const seconds = String(total % 60).padStart(2, '0');
  return hours
    ? `${hours}:${String(minutes).padStart(2, '0')}:${seconds}`
    : `${minutes}:${seconds}`;
}

/** 一天里的时刻：中文 `HH:MM`（24 小时），英文 `h:MM AM/PM`，按本机时区。 */
export function timeOfDay(
  iso: string | Date,
  locale: Locale = 'zh-CN',
): string {
  const time = iso instanceof Date ? iso.getTime() : Date.parse(iso);
  if (!Number.isFinite(time)) return '';
  const date = new Date(time);
  const hours = date.getHours();
  const mm = String(date.getMinutes()).padStart(2, '0');
  if (locale === 'en') {
    const suffix = hours >= 12 ? 'PM' : 'AM';
    const h12 = hours % 12 || 12;
    return `${h12}:${mm} ${suffix}`;
  }
  return `${String(hours).padStart(2, '0')}:${mm}`;
}

/** 事件行时间标签：合法 ISO 转为当前语言时刻，非 ISO 字符串原样回退，空值返回 `null`。 */
export function formatRowTime(
  at?: string | null,
  locale: Locale = 'zh-CN',
): string | null {
  if (!at) return null;
  const parsed = Date.parse(at);
  if (Number.isFinite(parsed)) {
    return timeOfDay(at, locale);
  }
  return at;
}

/** 日期和时刻 `YYYY-MM-DD HH:MM`，按本机时区；不是时间时原样返回。 */
export function localDateTime(iso: string): string {
  const time = Date.parse(iso);
  if (!Number.isFinite(time)) return iso;
  const date = new Date(time);
  const pad = (value: number) => String(value).padStart(2, '0');
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

/**
 * 一个带时区偏移的 ISO 时间（定时器的 `next_fire_local`）显示为“今天 09:00”“明天 09:00”“11月25日 09:00”。
 * 日期和时刻取文本里写的（即服务时区的墙上时间），“今天”按本机日期比；不是这种格式时原样返回。
 */
export function localFire(
  iso: string,
  now = Date.now(),
  locale: Locale = 'zh-CN',
): string {
  const match = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})/.exec(iso);
  if (!match) return iso;
  const [, year, month, day, hour, minute] = match;
  const key = (date: Date) =>
    `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, '0')}-${String(date.getDate()).padStart(2, '0')}`;
  const at = `${hour}:${minute}`;
  const date = `${year}-${month}-${day}`;
  const isEn = locale === 'en';
  if (date === key(new Date(now))) return isEn ? `Today ${at}` : `今天 ${at}`;
  if (date === key(new Date(now + 86_400_000)))
    return isEn ? `Tomorrow ${at}` : `明天 ${at}`;
  const sameYear = Number(year) === new Date(now).getFullYear();
  if (isEn) {
    const mon = EN_MONTHS[Number(month) - 1] ?? month;
    return `${mon} ${Number(day)}${sameYear ? '' : `, ${year}`} ${at}`;
  }
  return `${sameYear ? '' : `${year}年`}${Number(month)}月${Number(day)}日 ${at}`;
}

/** “刚刚”“5 分钟前”“3 小时前”“2 天前”，更早是日期。 */
export function relativeAgo(
  iso: string | number,
  now = Date.now(),
  locale: Locale = 'zh-CN',
): string {
  const text = relativeTime(iso, now, locale);
  if (locale === 'en') {
    return /^\d+[mhd]$/.test(text) ? `${text} ago` : text;
  }
  return /^\d+ (分钟|小时|天)$/.test(text) ? `${text}前` : text;
}

/** 已经过了多久：不到 1 分钟“不到 1 分钟”，之后“N 分钟”“N 小时 M 分钟”“N 天 M 小时”。 */
export function elapsed(
  since: string | number,
  now = Date.now(),
  locale: Locale = 'zh-CN',
): string {
  const time = typeof since === 'number' ? since : Date.parse(since);
  if (!Number.isFinite(time)) return '';
  const minutes = Math.floor(Math.max(0, now - time) / 60_000);
  const isEn = locale === 'en';
  if (minutes < 1) return isEn ? '< 1m' : '不到 1 分钟';
  if (minutes < 60) return isEn ? `${minutes}m` : `${minutes} 分钟`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24) {
    if (isEn) return minutes % 60 ? `${hours}h ${minutes % 60}m` : `${hours}h`;
    return minutes % 60
      ? `${hours} 小时 ${minutes % 60} 分钟`
      : `${hours} 小时`;
  }
  const days = Math.floor(hours / 24);
  if (isEn) return hours % 24 ? `${days}d ${hours % 24}h` : `${days}d`;
  return hours % 24 ? `${days} 天 ${hours % 24} 小时` : `${days} 天`;
}

/** 紧凑相对时间（英文 `now` / `2m` / `1h` / `2d`，中文 `刚刚` / `2 分钟前` / `1 小时前` / `2 天前`）。 */
export function formatCompactAge(
  iso: string,
  now = Date.now(),
  locale: Locale = 'zh-CN',
): string {
  const ts = Date.parse(iso);
  if (!Number.isFinite(ts)) return '';
  const diffSec = Math.max(0, Math.floor((now - ts) / 1000));
  const isEn = locale === 'en';
  if (diffSec < 60) return isEn ? 'now' : '刚刚';
  const mins = Math.floor(diffSec / 60);
  if (mins < 60) return isEn ? `${String(mins)}m` : `${String(mins)} 分钟前`;
  const hours = Math.floor(mins / 60);
  if (hours < 24) return isEn ? `${String(hours)}h` : `${String(hours)} 小时前`;
  const days = Math.floor(hours / 24);
  return isEn ? `${String(days)}d` : `${String(days)} 天前`;
}

/** 面向未来重置时刻的紧凑倒计时（如 `—` / `now` / `45m` / `2h 15m` / `1d 3h`）。 */
export function formatResetRelative(
  resetsAt: string | null | undefined,
  now = Date.now(),
): string {
  if (!resetsAt) return '—';
  const ms = Date.parse(resetsAt) - now;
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

const CHANNELS: Record<string, { zh: string; en: string }> = {
  app: { zh: 'App', en: 'App' },
  feishu: { zh: '飞书', en: 'Feishu' },
};

/** 渠道名按语言本地化；未知的原样返回。 */
export function channelName(channel: string, locale: Locale = 'zh-CN'): string {
  const entry = CHANNELS[channel];
  if (!entry) return channel;
  return locale === 'en' ? entry.en : entry.zh;
}

function clampNonNegInt(value: number | undefined | null): number {
  if (value === undefined || value === null || !Number.isFinite(value)) {
    return 0;
  }
  return Math.max(0, Math.round(value));
}

/** token 数量简写（例如 1200 -> 1.2k，10000+ -> 10k）。 */
export function formatTokens(value: number): string {
  if (value >= 10_000) return `${Math.round(value / 1000)}k`;
  if (value >= 1000) return `${(value / 1000).toFixed(1)}k`;
  return String(value);
}

/** 格式化精确整型 Token 数（千位分隔，例如 `12,480`）。 */
export function formatExactTokens(tokens: number): string {
  return clampNonNegInt(tokens).toLocaleString('en-US');
}

/** 格式化紧凑 Token 摘要（例如 `69.2k`、`1.0M`），用于 Composer 上下文胶囊。 */
export function formatCompactTokens(tokens: number): string {
  const safe = clampNonNegInt(tokens);
  if (safe >= 1_000_000) return `${(safe / 1_000_000).toFixed(1)}M`;
  if (safe >= 1_000) return `${(safe / 1000).toFixed(1)}k`;
  return String(safe);
}

/** 格式化紧凑上下文上限标签（例如 `1M`、`200k`）。 */
export function formatMaxTokensLabel(maxTokens: number): string {
  const safe = Math.max(1, clampNonNegInt(maxTokens));
  if (safe >= 1_000_000) {
    const m = safe / 1_000_000;
    return `${Number.isInteger(m) ? m : m.toFixed(1)}M`;
  }
  return `${Math.round(safe / 1000)}k`;
}

/** 格式化上下文占比百分比（`< 0.05%` 展示 `<0.1%`，整数省略 `.0`）。 */
export function formatExactContextPct(pct: number): string {
  const safe = Math.max(0, Number.isFinite(pct) ? pct : 0);
  if (safe > 0 && safe < 0.05) return '<0.1%';
  return `${(Math.round(safe * 10) / 10).toFixed(1).replace(/\.0$/, '')}%`;
}

/** 格式化美元金额（保留 2 位小数并支持千分位）。 */
export function formatUsd(amount: number): string {
  return `$${amount.toLocaleString('en-US', {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  })}`;
}

/** 紧凑格式化大额 Token 总量（如 `2.24B` / `163M` / `17.8K`），用于 Usage 看板。 */
export function formatTokenCount(count: number): string {
  if (count >= 1_000_000_000) return `${(count / 1_000_000_000).toFixed(2)}B`;
  if (count >= 100_000_000) return `${(count / 1_000_000).toFixed(0)}M`;
  if (count >= 1_000_000) return `${(count / 1_000_000).toFixed(1)}M`;
  if (count >= 1_000) return `${(count / 1_000).toFixed(1)}K`;
  return String(count);
}

/** 格式化比例百分比（输入 0–1 小数，小于 0.1% 显示 `<0.1%`）。 */
export function formatShare(ratio: number): string {
  if (ratio <= 0) return '0.0%';
  const pct = ratio * 100;
  if (pct < 0.1) return '<0.1%';
  return `${pct.toFixed(1)}%`;
}

/**
 * 识别标准 26 位 Crockford Base32 ULID（可选 `witem_` / `wi_` / `item_` 等前缀）。
 * 注意：当前世纪内 ULID 48-bit 毫秒时间戳始终以 `01` 开头，因此必须在任意数字提取前优先识别，
 * 彻底杜绝把全部真实 ULID 误提取成 `#1` 的撞号缺陷。
 */
const WORK_ITEM_ULID_RE = /^(?:[a-z]+[_-])?([0-9A-HJKMNP-TV-Z]{26})$/i;

/** 识别其它无分隔符长随机 ID（≥16 位且同时包含字母与数字，如 nanoid / 非标准 ULID）。 */
const WORK_ITEM_OPAQUE_LONG_ID_RE =
  /^(?:[a-z]+[_-])?(?=[a-z0-9]*[a-z])(?=[a-z0-9]*\d)([a-z0-9]{16,})$/i;

/** 识别短数字测试/顺序 ID（如 `witem_12`、`wi_183`、`wi_closed_7`、`42`）。 */
const WORK_ITEM_NUMERIC_TAIL_RE = /^(?:[a-z][a-z0-9_-]*[_-])?0*(\d{1,6})$/i;

/** 识别带显式序号前缀的下划线 seed ID（如 `witem_01seed_needs_you`），仅匹配短前缀绝不误伤 ULID。 */
const WORK_ITEM_SEED_PREFIX_RE = /^[a-z]+[_-]0*(\d{1,4})[a-z]+[_-]/i;

/**
 * WorkItem 紧凑短编号展示：
 * 1. 真实 ULID（`witem_01M9G5...G5JA`）或长随机 ID：取末 4 位随机段大写（`#G5JA`），杜绝 `01` 前缀全撞 `#1`；
 * 2. 短数字测试 ID（`witem_12`、`wi_183`、`wi_closed_7`）：展示 `#12` / `#183` / `#7`；
 * 3. 带显式序号的 seed ID（`witem_01seed_needs_you`）：展示 `#1`；
 * 4. 其它命名 ID 兜底：去除分隔符取末 4 位大写（`item_alpha_beta` → `#BETA`）。
 */
export function formatWorkItemNum(id: string): string {
  const trimmed = id.trim();
  if (!trimmed) return '#ITEM';

  const ulidMatch = WORK_ITEM_ULID_RE.exec(trimmed);
  if (ulidMatch?.[1]) {
    return `#${ulidMatch[1].slice(-4).toUpperCase()}`;
  }

  const opaqueMatch = WORK_ITEM_OPAQUE_LONG_ID_RE.exec(trimmed);
  if (opaqueMatch?.[1]) {
    return `#${opaqueMatch[1].slice(-4).toUpperCase()}`;
  }

  const numericTail = WORK_ITEM_NUMERIC_TAIL_RE.exec(trimmed);
  if (numericTail?.[1]) {
    const parsed = Number.parseInt(numericTail[1], 10);
    if (Number.isFinite(parsed)) return `#${String(parsed)}`;
  }

  const seedPrefix = WORK_ITEM_SEED_PREFIX_RE.exec(trimmed);
  if (seedPrefix?.[1]) {
    const parsed = Number.parseInt(seedPrefix[1], 10);
    if (Number.isFinite(parsed)) return `#${String(parsed)}`;
  }

  const clean = trimmed
    .replace(/[^a-zA-Z0-9]/g, '')
    .slice(-4)
    .toUpperCase();
  return `#${clean || 'ITEM'}`;
}

/** 将 WorkItem 长 ID 截短为紧凑标识（不含 `#` 前缀，如 `witem_parent_mc` → `parent_mc`，ULID 取末 6 位）。 */
export function formatShortItemId(itemId: string): string {
  const stripped = itemId.startsWith('witem_') ? itemId.slice(6) : itemId;
  if (stripped.length <= 10) return stripped;
  return stripped.slice(-6);
}
