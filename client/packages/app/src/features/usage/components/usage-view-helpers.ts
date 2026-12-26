import type {
  UsageBarChartGeometry,
  UsageBarColumn,
  UsageBarSegment,
  UsageCacheHitRate,
  UsageChartGeometry,
  UsageChartHitZone,
  UsageChartPoint,
  UsageChartSeries,
  UsageLimitItem,
  UsageProviderItem,
  UsageSectionDailyPoint,
  UsageSectionWindow,
  UsageTokenMixSegment,
  UsageTrendMetric,
} from './usage-section-types';

import type { HarnessId } from '@/lib/api';
import type { Locale } from '@/lib/i18n';
import {
  formatShare as formatShareRaw,
  formatTokenCount as formatTokenCountRaw,
  formatUsd as formatUsdRaw,
} from '@/utils/format';

/**
 * 用量分析页纯视图计算与数值安全工具模块（零 DOM 依赖，纯 Node 单测全覆盖）。
 *
 * 工程不变量：
 * 1. 所有输入数字均经 `sanitizeFiniteNumber` / `sanitizeNonNegativeNumber` 清洗，彻底阻断 `NaN`、`Infinity` 与负值污染界面；
 * 2. 缓存命中率按 `cache_read_tokens / (input_tokens + cache_read_tokens + cache_write_tokens)` 计算，分母为 `0` 时诚实返回 `'—'`；
 * 3. 引擎配色、Token 构成与限额健康色档 100% 输出语义 CSS 变量表达式，零硬编码颜色字面量；
 * 4. Bot 显示名一律剥离前导 `@`。
 */

/** 严格对齐后端 `UsageWindow` 的四档真实时间窗口。 */
export const USAGE_SECTION_WINDOWS: readonly UsageSectionWindow[] = [
  '24h',
  '7d',
  '30d',
  '90d',
] as const;

const MONTH_SHORT_EN = [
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

const MONTH_TITLE_EN = [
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

/** 将任意可能非法的数值清洗为有限数，防御 `NaN` / `±Infinity` / `null` / `undefined`。 */
export function sanitizeFiniteNumber(
  value: number | null | undefined,
  fallback = 0,
): number {
  if (typeof value !== 'number' || !Number.isFinite(value)) {
    return fallback;
  }
  return value;
}

/** 清洗为非负有限数（负值与非有限值统一钳制为 `0`）。 */
export function sanitizeNonNegativeNumber(
  value: number | null | undefined,
): number {
  const safe = sanitizeFiniteNumber(value, 0);
  return safe > 0 ? safe : 0;
}

/** 清洗为非负安全整数（用于 Token、会话数与运行次数）。 */
export function sanitizeNonNegativeInt(
  value: number | null | undefined,
): number {
  return Math.round(sanitizeNonNegativeNumber(value));
}

/** 将美元金额四舍五入至 2 位小数（防御 `NaN`/`Infinity`/负数）。 */
export function sanitizeUsd(value: number | null | undefined): number {
  return Number(sanitizeNonNegativeNumber(value).toFixed(2));
}

const MAX_AVATAR_BYTES = 2 * 1024 * 1024;
const MAX_AVATAR_DATA_URL_CHARS = Math.ceil((MAX_AVATAR_BYTES * 4) / 3) + 64;
const PRESET_AVATAR_RE = /^preset:[a-z0-9][a-z0-9_-]{0,63}$/i;
const SAFE_RASTER_DATA_URL_RE =
  /^data:image\/(?:png|jpeg|webp|gif);base64,[A-Za-z0-9+/]+={0,2}$/i;
const SAFE_RELATIVE_RASTER_PATH_RE =
  /^\/(?!\/)[A-Za-z0-9._/-]+\.(?:png|jpe?g|webp|gif)$/i;
const LOOPBACK_HOSTS = new Set(['localhost', '127.0.0.1', '[::1]']);

function hasControlChar(value: string): boolean {
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i);
    if (code <= 0x1f || code === 0x7f) {
      return true;
    }
  }
  return false;
}

/**
 * 清洗并校验用量视图中使用的 Bot 头像载荷，防御 SVG XSS、`javascript:`、凭据 URL 与公网明文 HTTP 注入：
 * 仅放行受控预设键（`preset:*`）、安全位图 Base64 DataURL（png/jpeg/webp/gif 且受体积上限约束）、
 * 无凭据的 `https://` 或本机回环 `http://` URL、以及无路径穿越的站内位图相对路径；其余一律降级为 `null`。
 */
export function sanitizeUsageAvatarRef(avatarRef: unknown): string | null {
  if (typeof avatarRef !== 'string' || hasControlChar(avatarRef)) return null;
  const trimmed = avatarRef.trim();
  if (!trimmed) return null;

  if (PRESET_AVATAR_RE.test(trimmed)) {
    return trimmed;
  }

  if (
    trimmed.length <= MAX_AVATAR_DATA_URL_CHARS &&
    SAFE_RASTER_DATA_URL_RE.test(trimmed)
  ) {
    return trimmed;
  }

  if (
    SAFE_RELATIVE_RASTER_PATH_RE.test(trimmed) &&
    !trimmed.includes('..') &&
    !trimmed.includes('\\') &&
    !trimmed.includes(':')
  ) {
    return trimmed;
  }

  try {
    const parsed = new URL(trimmed);
    if (parsed.username || parsed.password) return null;
    if (parsed.protocol === 'https:') {
      return trimmed;
    }
    if (
      parsed.protocol === 'http:' &&
      LOOPBACK_HOSTS.has(parsed.hostname.toLowerCase())
    ) {
      return trimmed;
    }
  } catch {
    // 非法 URL 统一降级为 null，由 BotAvatar 回退至确定性内置预设头像
  }

  return null;
}

/** 清洗 Bot 显示名：移除首尾空白及任意前导 `@` 符号。 */
export function sanitizeBotDisplayName(
  rawName: string | null | undefined,
  fallback = '',
): string {
  const cleaned = (rawName ?? '').trim().replace(/^@+/, '').trim();
  if (cleaned.length > 0) return cleaned;
  return fallback.trim().replace(/^@+/, '').trim();
}

/**
 * 计算缓存命中率：`cache_read_tokens / (input_tokens + cache_read_tokens + cache_write_tokens)`。
 * 当分母为 `0`、负值或包含 `NaN`/`Infinity` 时安全归 `0`（不产生 `NaN`/`Infinity`）。
 */
export function computeCacheHitRate(
  inputTokens: number | null | undefined,
  cacheReadTokens: number | null | undefined,
  cacheWriteTokens: number | null | undefined,
): UsageCacheHitRate {
  const input = sanitizeNonNegativeNumber(inputTokens);
  const cacheRead = sanitizeNonNegativeNumber(cacheReadTokens);
  const cacheWrite = sanitizeNonNegativeNumber(cacheWriteTokens);
  const denominator = input + cacheRead + cacheWrite;
  if (denominator <= 0) {
    return { ratio: 0, percent: 0, hasDenominator: false };
  }
  const ratio = Math.min(1, Math.max(0, cacheRead / denominator));
  return {
    ratio,
    percent: Number((ratio * 100).toFixed(1)),
    hasDenominator: true,
  };
}

/**
 * 格式化缓存命中率：
 * - 分母（`input + cacheRead + cacheWrite`）为 `0` 或非有限值时诚实返回 `'—'`；
 * - 分母大于 `0` 且命中为 `0` 时返回 `'0%'`；
 * - 其余保留 1 位小数，整数省略 `.0`（如 `50.0%` → `'50%'`、`71.4%` → `'71.4%'`、`100%` → `'100%'`）。
 */
export function formatCacheHitRate(
  inputTokens: number | null | undefined,
  cacheReadTokens: number | null | undefined,
  cacheWriteTokens: number | null | undefined,
): string {
  const { hasDenominator, percent } = computeCacheHitRate(
    inputTokens,
    cacheReadTokens,
    cacheWriteTokens,
  );
  if (!hasDenominator) return '—';
  if (percent <= 0) return '0%';
  if (percent >= 100) return '100%';
  return `${percent.toFixed(1).replace(/\.0$/, '')}%`;
}

/** 安全格式化美元金额（先清洗 `NaN`/`±Infinity`/负数，杜绝渲染 `$NaN` 或负金额）。 */
export function formatUsd(amount: number | null | undefined): string {
  return formatUsdRaw(sanitizeUsd(amount));
}

/** 安全格式化大额 Token 数（先清洗为非负有限整数，杜绝渲染 `InfinityB`/`NaN`/负数）。 */
export function formatTokenCount(count: number | null | undefined): string {
  return formatTokenCountRaw(sanitizeNonNegativeInt(count));
}

/** 安全格式化 `[0, 1]` 占比百分比（先清洗并钳制到 `[0, 1]`，杜绝渲染 `NaN%`/`Infinity%`）。 */
export function formatShare(ratio: number | null | undefined): string {
  const safe = Math.min(1, sanitizeNonNegativeNumber(ratio));
  return formatShareRaw(safe);
}

/** 安全计算 `part / total`，输出 `[0, 1]`；分母为 `0` 或非有限值时返回 `0`。 */
export function computeSafeShare(
  part: number | null | undefined,
  total: number | null | undefined,
): number {
  const safePart = sanitizeNonNegativeNumber(part);
  const safeTotal = sanitizeNonNegativeNumber(total);
  if (safeTotal <= 0 || safePart <= 0) return 0;
  return Math.min(1, Math.max(0, safePart / safeTotal));
}

/**
 * 归一化一组非负权重为 `[0, 1]` 占比数组：
 * - 非有限值与负值自动归 `0`；
 * - 若总和为 `0` 或为空数组，全部安全返回 `0`；
 * - 总和大于 `0` 时，各元素之和精确收敛到 `1`。
 */
export function normalizeShares(values: readonly number[]): number[] {
  if (values.length === 0) return [];
  const cleaned = values.map((v) => sanitizeNonNegativeNumber(v));
  const total = cleaned.reduce((sum, v) => sum + v, 0);
  if (total <= 0) {
    return cleaned.map(() => 0);
  }
  return cleaned.map((v) => v / total);
}

/** 将 `[0, 1]` 占比映射为进度条宽度百分比 `[0, 100]`，非零微小项保留可见最小宽度。 */
export function computeBarWidthPercent(
  ratio: number | null | undefined,
  minNonZeroPct = 2,
): number {
  const safe = sanitizeNonNegativeNumber(ratio);
  if (safe <= 0) return 0;
  const clampedMin = Math.min(
    100,
    Math.max(0, sanitizeFiniteNumber(minNonZeroPct, 0)),
  );
  return Math.min(100, Math.max(clampedMin, safe * 100));
}

/**
 * 根据单日消耗与窗口峰值计算 5 档热力图强度（`0 | 1 | 2 | 3 | 4`）：
 * - `value <= 0`、`maxValue <= 0` 或非有限值统一归 `0`；
 * - 正值按 25% / 50% / 75% 分位落入 `1..4` 档。
 */
export function classifyHeatmapLevel(
  value: number | null | undefined,
  maxValue: number | null | undefined,
): 0 | 1 | 2 | 3 | 4 {
  const safeVal = sanitizeNonNegativeNumber(value);
  const safeMax = sanitizeNonNegativeNumber(maxValue);
  if (safeVal <= 0 || safeMax <= 0) return 0;
  const ratio = safeVal / safeMax;
  if (ratio <= 0.25) return 1;
  if (ratio <= 0.5) return 2;
  if (ratio <= 0.75) return 3;
  return 4;
}

/** 将任意外部热力图 level 值安全钳制到 `0 | 1 | 2 | 3 | 4`。 */
export function clampHeatmapLevel(
  level: number | null | undefined,
): 0 | 1 | 2 | 3 | 4 {
  const rounded = Math.round(sanitizeFiniteNumber(level, 0));
  if (rounded <= 0) return 0;
  if (rounded === 1) return 1;
  if (rounded === 2) return 2;
  if (rounded === 3) return 3;
  return 4;
}

/** 每个引擎对应的语义 CSS 变量（零硬编码色值，亮暗双主题高区分度）。 */
export function usageHarnessColor(harness: HarnessId): string {
  switch (harness) {
    case 'claude':
      return 'var(--hl-num)';
    case 'agy':
      return 'var(--primary)';
    case 'codex':
      return 'var(--running)';
    case 'native':
      return 'var(--success)';
  }
}

/** 按 Bot 排行条的中性灰阶阶梯（克制层次，零装饰彩色干扰）。 */
export function usageBotRankFill(rankIndex: number): string {
  switch (rankIndex) {
    case 0:
      return 'var(--foreground)';
    case 1:
      return 'color-mix(in srgb, var(--foreground) 72%, var(--paper-inset))';
    case 2:
      return 'color-mix(in srgb, var(--foreground) 54%, var(--paper-inset))';
    case 3:
      return 'color-mix(in srgb, var(--foreground) 40%, var(--paper-inset))';
    default:
      return 'color-mix(in srgb, var(--foreground) 30%, var(--paper-inset))';
  }
}

/** 构造 Token 构成 4 段水平占比条数据（顺序：缓存读取 / 未缓存输入 / 输出 / 缓存写入）。 */
export function computeTokenMixSegments(tokens: {
  readonly input: number;
  readonly output: number;
  readonly cacheRead: number;
  readonly cacheWrite: number;
}): readonly UsageTokenMixSegment[] {
  const cacheRead = sanitizeNonNegativeInt(tokens.cacheRead);
  const input = sanitizeNonNegativeInt(tokens.input);
  const output = sanitizeNonNegativeInt(tokens.output);
  const cacheWrite = sanitizeNonNegativeInt(tokens.cacheWrite);
  const ratios = normalizeShares([cacheRead, input, output, cacheWrite]);

  return [
    {
      id: 'cacheRead',
      tokens: cacheRead,
      ratio: ratios[0] ?? 0,
      widthPercent: computeBarWidthPercent(ratios[0] ?? 0, 1.5),
      fillCssVar:
        'color-mix(in srgb, var(--foreground) 34%, var(--paper-inset))',
    },
    {
      id: 'input',
      tokens: input,
      ratio: ratios[1] ?? 0,
      widthPercent: computeBarWidthPercent(ratios[1] ?? 0, 1.5),
      fillCssVar:
        'color-mix(in srgb, var(--foreground) 62%, var(--paper-inset))',
    },
    {
      id: 'output',
      tokens: output,
      ratio: ratios[2] ?? 0,
      widthPercent: computeBarWidthPercent(ratios[2] ?? 0, 1.5),
      fillCssVar: 'var(--foreground)',
    },
    {
      id: 'cacheWrite',
      tokens: cacheWrite,
      ratio: ratios[3] ?? 0,
      widthPercent: computeBarWidthPercent(ratios[3] ?? 0, 1.5),
      fillCssVar:
        'color-mix(in srgb, var(--foreground) 48%, var(--paper-inset))',
    },
  ];
}

/** 限额进度条健康色档（`<80%` 健康、`80-89%` `--warning-dot`、`>=90%` `--destructive`）。 */
export type UsageLimitTone = 'primary' | 'success' | 'warning' | 'destructive';

export function resolveLimitTone(
  limit: Pick<UsageLimitItem, 'unit' | 'usedPercent'>,
): UsageLimitTone {
  const pct = Math.min(
    100,
    Math.max(0, Math.round(sanitizeNonNegativeNumber(limit.usedPercent))),
  );
  if (limit.unit === 'quota_percent') {
    if (pct >= 90) return 'destructive';
    if (pct >= 80) return 'warning';
    return 'success';
  }
  if (pct >= 95) return 'destructive';
  if (pct >= 80) return 'warning';
  return 'primary';
}

export function limitToneBarCssVar(tone: UsageLimitTone): string {
  switch (tone) {
    case 'destructive':
      return 'var(--destructive)';
    case 'warning':
      return 'var(--warning-dot)';
    case 'success':
      return 'var(--success)';
    case 'primary':
      return 'var(--primary)';
  }
}

/** 将 `YYYY-MM-DD` 转为 X 轴等宽简写标签（如 `NOV 24`）。 */
export function formatAxisDateLabel(isoDate: string): string {
  const parts = isoDate.split('-');
  if (parts.length < 3) return isoDate;
  const monthIdx = Number(parts[1]) - 1;
  const day = Number(parts[2]);
  const month = MONTH_SHORT_EN[monthIdx];
  if (!month || !Number.isFinite(day)) return isoDate;
  return `${month} ${String(day).padStart(2, '0')}`;
}

/** 将 `YYYY-MM-DD` 转为悬停读数的双语友好日期（如 `12月18日` / `Dec 18`）。 */
export function formatReadableDayLabel(
  isoDate: string,
  locale: Locale,
): string {
  const parts = isoDate.split('-');
  if (parts.length < 3) return isoDate;
  const month = Number(parts[1]);
  const day = Number(parts[2]);
  if (
    !Number.isFinite(month) ||
    !Number.isFinite(day) ||
    month < 1 ||
    month > 12
  ) {
    return isoDate;
  }
  if (locale === 'en') {
    return `${MONTH_TITLE_EN[month - 1] ?? ''} ${String(day)}`;
  }
  return `${String(month)}月${String(day)}日`;
}

/** 格式化页头时间窗口副摘要前缀（如 `最近 30 天` / `Past 30 days`）。 */
export function formatWindowSummaryLabel(
  window: UsageSectionWindow,
  locale: Locale,
): string {
  const isEn = locale === 'en';
  switch (window) {
    case '24h':
      return isEn ? 'Past 24 hours' : '最近 24 小时';
    case '7d':
      return isEn ? 'Past 7 days' : '最近 7 天';
    case '30d':
      return isEn ? 'Past 30 days' : '最近 30 天';
    case '90d':
      return isEn ? 'Past 90 days' : '最近 90 天';
  }
}

/** 格式化时间窗口分段按钮的紧凑标签。 */
export function formatWindowButtonLabel(
  window: UsageSectionWindow,
  locale: Locale,
): string {
  const isEn = locale === 'en';
  switch (window) {
    case '24h':
      return '24h';
    case '7d':
      return isEn ? '7d' : '7 天';
    case '30d':
      return isEn ? '30d' : '30 天';
    case '90d':
      return isEn ? '90d' : '90 天';
  }
}

/**
 * 本地化并清洗限额项的窗口副标签：
 * - 自动剥离与主标题重复的前置引擎名或原始 `HarnessId`（如 `agy concurrent runs`、`native concurrent runs`）；
 * - 将英文并发描述统一本地化，避免中文界面透出未翻译英文。
 */
export function formatLimitWindowLabel(
  limit: Pick<UsageLimitItem, 'harness' | 'windowLabel' | 'unit'>,
  primaryTitle: string,
  locale: Locale,
): string {
  let raw = limit.windowLabel.trim();
  const isEn = locale === 'en';
  if (!raw) {
    return limit.harness !== null && limit.unit === 'concurrent_runs'
      ? isEn
        ? 'Concurrency'
        : '并发上限'
      : '';
  }

  // 去除可能重复的前置引擎名或后端原始 HarnessId（如 `agy concurrent runs` / `Claude Code Concurrency`）
  const prefixes = [
    primaryTitle.trim(),
    limit.harness ?? '',
    limit.harness === 'claude' ? 'Claude Code' : '',
    limit.harness === 'claude' ? 'Claude' : '',
    limit.harness === 'agy' ? 'Antigravity' : '',
    limit.harness === 'codex' ? 'Codex' : '',
    limit.harness === 'native' ? 'Ello Native' : '',
  ].filter((p) => p.length > 0);

  for (const prefix of prefixes) {
    if (raw.toLowerCase().startsWith(prefix.toLowerCase())) {
      const rest = raw.slice(prefix.length).replace(/^[\s·:\-/]+/, '');
      if (rest.length === 0) {
        raw = '';
        break;
      }
      if (
        raw.length === prefix.length ||
        /[\s·:\-/]/.test(raw[prefix.length] ?? '')
      ) {
        raw = rest;
        break;
      }
    }
  }

  const normalized = raw.toLowerCase();
  if (
    normalized === 'concurrency' ||
    normalized === 'concurrency limit' ||
    normalized === 'concurrent runs' ||
    normalized === 'concurrent_runs' ||
    normalized === 'global concurrent runs'
  ) {
    if (limit.harness === null) return '';
    return isEn ? 'Concurrency' : '并发上限';
  }
  if (normalized === '5h window' || normalized === '5-hour window') {
    return isEn ? '5h window' : '5 小时窗口';
  }
  if (normalized === '7d window' || normalized === 'weekly') {
    return isEn ? '7d window' : '7 天窗口';
  }
  if (normalized === 'gemini pool') {
    return isEn ? 'Gemini Pool' : 'Gemini 池';
  }
  if (limit.harness === null) {
    return '';
  }
  return raw;
}

/** Catmull-Rom 转平滑三次贝塞尔 SVG 路径（防御 0/1 点与非有限坐标，钳制在图表上下界内）。 */
export function buildSmoothCurvePath(
  points: readonly UsageChartPoint[],
  minY: number,
  maxY: number,
): string {
  if (points.length === 0) return '';
  const first = points[0];
  if (!first) return '';
  if (points.length === 1) {
    return `M ${first.x.toFixed(1)} ${first.y.toFixed(1)}`;
  }
  const parts: string[] = [`M ${first.x.toFixed(1)} ${first.y.toFixed(1)}`];
  for (let i = 0; i < points.length - 1; i += 1) {
    const p0 = points[Math.max(0, i - 1)] ?? first;
    const p1 = points[i] ?? first;
    const p2 = points[i + 1] ?? p1;
    const p3 = points[Math.min(points.length - 1, i + 2)] ?? p2;

    const cp1x = p1.x + (p2.x - p0.x) / 6;
    const cp1y = Math.min(maxY, Math.max(minY, p1.y + (p2.y - p0.y) / 6));
    const cp2x = p2.x - (p3.x - p1.x) / 6;
    const cp2y = Math.min(maxY, Math.max(minY, p2.y - (p3.y - p1.y) / 6));

    parts.push(
      `C ${cp1x.toFixed(1)} ${cp1y.toFixed(1)}, ${cp2x.toFixed(1)} ${cp2y.toFixed(1)}, ${p2.x.toFixed(1)} ${p2.y.toFixed(1)}`,
    );
  }
  return parts.join(' ');
}

/** 在平滑折线基础上闭合底部面积填充路径。 */
export function buildSmoothAreaPath(
  points: readonly UsageChartPoint[],
  minY: number,
  baseY: number,
): string {
  if (points.length === 0) return '';
  const first = points[0];
  const last = points[points.length - 1];
  if (!first || !last) return '';
  const line = buildSmoothCurvePath(points, minY, baseY);
  return `${line} L ${last.x.toFixed(1)} ${baseY.toFixed(1)} L ${first.x.toFixed(1)} ${baseY.toFixed(1)} Z`;
}

/** 计算严格钳制在 `[padLeft, plotRight]` 内的悬停命中列，杜绝末列向右越界侵入相邻卡片。 */
export function computeTrendHitZones(
  pointCount: number,
  padLeft: number,
  plotRight: number,
  stepX: number,
): UsageChartHitZone[] {
  const usableWidth = Math.max(0, plotRight - padLeft);
  if (pointCount <= 0 || usableWidth <= 0) return [];
  if (pointCount === 1) {
    return [{ index: 0, x: padLeft, width: usableWidth }];
  }
  const zones: UsageChartHitZone[] = [];
  for (let idx = 0; idx < pointCount; idx += 1) {
    const centerX = padLeft + idx * stepX;
    const leftBound =
      idx === 0 ? padLeft : Math.max(padLeft, centerX - stepX / 2);
    const rightBound =
      idx === pointCount - 1
        ? plotRight
        : Math.min(plotRight, centerX + stepX / 2);
    zones.push({
      index: idx,
      x: leftBound,
      width: Math.max(0, rightBound - leftBound),
    });
  }
  return zones;
}

const NICE_STEP_MULTIPLIERS = [1, 2, 3, 4, 5, 6, 8, 10] as const;

/** 金额 Y 轴的最小步长下界（与 `formatTrendAxisTick` 最高 4 位小数精度严格对齐）。 */
const MIN_COST_AXIS_STEP = 0.0001;

/**
 * 为 3 等分（4 条刻度）Y 轴选择严格单调、相邻等距且零重复刻度标签的整洁上限（`maxVal = 3 * step`）：
 * - 仅采用整数倍率 `[1, 2, 3, 4, 5, 6, 8, 10]`，避免 `1.5`/`2.5` 半步长在分档舍入时产生不等距刻度；
 * - `cost` 指标钳制 `step >= 0.0001`（匹配 4 位小数精度上限），`tokens` 指标强制整数步长 `step >= 1`；
 * - 对极大有限值施加溢出防护，防止乘数放大为 `Infinity`。
 */
export function computeNiceTrendAxisMax(
  rawMax: number,
  metric: UsageTrendMetric,
): number {
  const safeRaw = sanitizeNonNegativeNumber(rawMax);
  if (safeRaw <= 0) {
    return metric === 'cost' ? 1.2 : 3;
  }

  const targetStep = (safeRaw / 3) * 1.12;
  if (!Number.isFinite(targetStep) || targetStep <= 0) {
    return safeRaw;
  }

  const exponent = Math.floor(Math.log10(targetStep));
  const magnitude = 10 ** exponent;

  let chosenStep = magnitude * 10;
  for (const mult of NICE_STEP_MULTIPLIERS) {
    const candidate = Number((mult * magnitude).toPrecision(12));
    if (candidate + 1e-12 >= targetStep) {
      chosenStep = candidate;
      break;
    }
  }

  if (metric === 'cost') {
    chosenStep = Math.max(MIN_COST_AXIS_STEP, chosenStep);
  } else {
    chosenStep = Math.max(1, Math.ceil(chosenStep));
  }

  const scaledMax = chosenStep * 3;
  if (!Number.isFinite(scaledMax)) {
    return safeRaw;
  }

  return Number(scaledMax.toPrecision(12));
}

/** 计算每日趋势 SVG 折线/面积图的全部坐标与刻度几何数据（纯计算，零 NaN/Infinity）。 */
export function buildTrendChartGeometry(
  daily: readonly UsageSectionDailyPoint[],
  providers: readonly UsageProviderItem[],
  metric: UsageTrendMetric,
  dims: {
    readonly width?: number;
    readonly height?: number;
    readonly padLeft?: number;
    readonly padRight?: number;
    readonly padTop?: number;
    readonly padBottom?: number;
  } = {},
): UsageChartGeometry {
  const width = dims.width ?? 490;
  const height = dims.height ?? 164;
  const padLeft = dims.padLeft ?? 44;
  const padRight = dims.padRight ?? 10;
  const padTop = dims.padTop ?? 12;
  const padBottom = dims.padBottom ?? 24;

  const plotRight = Math.max(padLeft + 1, width - padRight);
  const usableWidth = Math.max(1, plotRight - padLeft);
  const usableHeight = Math.max(1, height - padTop - padBottom);
  const baseY = height - padBottom;
  const pointCount = daily.length;
  const stepX = pointCount > 1 ? usableWidth / (pointCount - 1) : 0;

  let rawMax = 0;
  for (const day of daily) {
    if (providers.length === 0) {
      const totalVal = sanitizeNonNegativeNumber(
        metric === 'cost' ? day.costUsd : day.tokens,
      );
      if (totalVal > rawMax) rawMax = totalVal;
    } else {
      for (const prov of providers) {
        const val = sanitizeNonNegativeNumber(
          metric === 'cost'
            ? day.costByHarness[prov.harness]
            : day.tokensByHarness[prov.harness],
        );
        if (val > rawMax) rawMax = val;
      }
    }
  }
  const maxVal = computeNiceTrendAxisMax(rawMax, metric);

  // 若 daily 非空但 providers 为空（如仅返回总日序列），自动回退绘制单条总趋势线，避免只剩空坐标轴
  const series: UsageChartSeries[] =
    providers.length > 0
      ? providers.map((prov) => {
          const points: UsageChartPoint[] = daily.map((day, idx) => {
            const val = sanitizeNonNegativeNumber(
              metric === 'cost'
                ? day.costByHarness[prov.harness]
                : day.tokensByHarness[prov.harness],
            );
            const x =
              pointCount === 1
                ? padLeft + usableWidth / 2
                : padLeft + idx * stepX;
            const y = baseY - (val / maxVal) * usableHeight;
            return { x, y };
          });
          return {
            id: prov.harness,
            harness: prov.harness,
            colorCssVar: usageHarnessColor(prov.harness),
            points,
            linePath: buildSmoothCurvePath(points, padTop, baseY),
            areaPath: buildSmoothAreaPath(points, padTop, baseY),
          };
        })
      : pointCount > 0
        ? (() => {
            const points: UsageChartPoint[] = daily.map((day, idx) => {
              const val = sanitizeNonNegativeNumber(
                metric === 'cost' ? day.costUsd : day.tokens,
              );
              const x =
                pointCount === 1
                  ? padLeft + usableWidth / 2
                  : padLeft + idx * stepX;
              const y = baseY - (val / maxVal) * usableHeight;
              return { x, y };
            });
            return [
              {
                id: 'total',
                harness: null,
                colorCssVar: 'var(--primary)',
                points,
                linePath: buildSmoothCurvePath(points, padTop, baseY),
                areaPath: buildSmoothAreaPath(points, padTop, baseY),
              },
            ];
          })()
        : [];

  const hitZones = computeTrendHitZones(pointCount, padLeft, plotRight, stepX);

  const yTicks = [1, 2 / 3, 1 / 3, 0].map((frac) => ({
    y: baseY - frac * usableHeight,
    value: frac === 0 ? 0 : maxVal * frac,
  }));

  let xTickIndices: number[] = [];
  if (pointCount === 1) {
    xTickIndices = [0];
  } else if (pointCount === 2) {
    xTickIndices = [0, 1];
  } else if (pointCount >= 3) {
    xTickIndices = [0, Math.floor((pointCount - 1) / 2), pointCount - 1];
  }

  return {
    width,
    height,
    padLeft,
    padRight,
    padTop,
    padBottom,
    usableWidth,
    usableHeight,
    maxVal,
    stepX,
    series,
    hitZones,
    yTicks,
    xTickIndices,
  };
}

/**
 * 计算按日堆叠柱状图的精确几何布局（严格按真实单日数值线性成比例，无平滑插值假峰）：
 * - 按各引擎分桶由底向上堆叠；若当日无引擎拆分则回退绘制单根总柱；
 * - Y 轴沿用 `computeNiceTrendAxisMax` 保证 4 条刻度严格单调、相邻等距且零重复。
 */
export function buildDailyBarChartGeometry(
  daily: readonly UsageSectionDailyPoint[],
  providers: readonly UsageProviderItem[],
  metric: UsageTrendMetric,
  dims: {
    readonly width?: number;
    readonly height?: number;
    readonly padLeft?: number;
    readonly padRight?: number;
    readonly padTop?: number;
    readonly padBottom?: number;
  } = {},
): UsageBarChartGeometry {
  const width = dims.width ?? 860;
  const height = dims.height ?? 164;
  const padLeft = dims.padLeft ?? 48;
  const padRight = dims.padRight ?? 12;
  const padTop = dims.padTop ?? 12;
  const padBottom = dims.padBottom ?? 24;

  const plotRight = Math.max(padLeft + 1, width - padRight);
  const usableWidth = Math.max(1, plotRight - padLeft);
  const usableHeight = Math.max(1, height - padTop - padBottom);
  const baseY = height - padBottom;
  const count = daily.length;

  const dayBreakdowns = daily.map((day) => {
    const rawTotal = sanitizeNonNegativeNumber(
      metric === 'cost' ? day.costUsd : day.tokens,
    );
    if (providers.length === 0) {
      return {
        totalValue: rawTotal,
        parts:
          rawTotal > 0
            ? [
                {
                  id: 'total',
                  harness: null as HarnessId | null,
                  colorCssVar: 'var(--primary)',
                  value: rawTotal,
                },
              ]
            : [],
      };
    }

    const parts: {
      id: string;
      harness: HarnessId | null;
      colorCssVar: string;
      value: number;
    }[] = [];
    let partSum = 0;
    for (const prov of providers) {
      const val = sanitizeNonNegativeNumber(
        metric === 'cost'
          ? day.costByHarness[prov.harness]
          : day.tokensByHarness[prov.harness],
      );
      if (val > 0) {
        parts.push({
          id: prov.harness,
          harness: prov.harness,
          colorCssVar: usageHarnessColor(prov.harness),
          value: val,
        });
        partSum += val;
      }
    }
    if (parts.length === 0 && rawTotal > 0) {
      return {
        totalValue: rawTotal,
        parts: [
          {
            id: 'total',
            harness: null as HarnessId | null,
            colorCssVar: 'var(--primary)',
            value: rawTotal,
          },
        ],
      };
    }
    return {
      totalValue: Math.max(rawTotal, partSum),
      parts,
    };
  });

  let rawMax = 0;
  for (const item of dayBreakdowns) {
    if (item.totalValue > rawMax) rawMax = item.totalValue;
  }
  const maxVal = computeNiceTrendAxisMax(rawMax, metric);

  const slotWidth = count > 0 ? usableWidth / count : usableWidth;
  const barWidth = Math.max(4, Math.min(28, slotWidth * 0.56));

  const columns: UsageBarColumn[] = daily.map((day, idx) => {
    const breakdown = dayBreakdowns[idx] ?? { totalValue: 0, parts: [] };
    const slotX = padLeft + idx * slotWidth;
    const centerX = slotX + slotWidth / 2;
    const barX = centerX - barWidth / 2;

    let cursorY = baseY;
    const segments: UsageBarSegment[] = [];
    for (let pIdx = 0; pIdx < breakdown.parts.length; pIdx += 1) {
      const part = breakdown.parts[pIdx];
      if (!part) continue;
      const segHeight = Math.max(1.5, (part.value / maxVal) * usableHeight);
      const nextY = Math.max(padTop, cursorY - segHeight);
      const clampedHeight = Math.max(0, cursorY - nextY);
      segments.push({
        id: part.id,
        harness: part.harness,
        colorCssVar: part.colorCssVar,
        value: part.value,
        y: nextY,
        height: clampedHeight,
        isTop: pIdx === breakdown.parts.length - 1,
      });
      cursorY = nextY;
    }

    return {
      index: idx,
      date: day.date,
      label: day.label,
      totalValue: breakdown.totalValue,
      slotX,
      slotWidth,
      barX,
      barWidth,
      centerX,
      segments,
    };
  });

  const yTicks = [1, 2 / 3, 1 / 3, 0].map((frac) => ({
    y: padTop + (1 - frac) * usableHeight,
    value: maxVal * frac,
  }));

  let xTickIndices: number[] = [];
  if (count === 1) {
    xTickIndices = [0];
  } else if (count === 2) {
    xTickIndices = [0, 1];
  } else if (count >= 3) {
    xTickIndices = [0, Math.floor((count - 1) / 2), count - 1];
  }

  return {
    width,
    height,
    padLeft,
    padRight,
    padTop,
    padBottom,
    usableWidth,
    usableHeight,
    baseY,
    maxVal,
    columns,
    yTicks,
    xTickIndices,
  };
}

/** 查找每日趋势中的峰值日下标（用于非悬停时的安静读数参考；空数组返回 `null`）。 */
export function findPeakDayIndex(
  daily: readonly UsageSectionDailyPoint[],
  metric: UsageTrendMetric,
): number | null {
  if (daily.length === 0) return null;
  let bestIdx = 0;
  let bestVal = -1;
  for (let i = 0; i < daily.length; i += 1) {
    const day = daily[i];
    if (!day) continue;
    const val = sanitizeNonNegativeNumber(
      metric === 'cost' ? day.costUsd : day.tokens,
    );
    if (val >= bestVal) {
      bestVal = val;
      bestIdx = i;
    }
  }
  return bestIdx;
}

/**
 * 格式化图表 Y 轴刻度标签（`0` 固定显示 `'0'`，其余按轴峰值自动提升小数精度，防止极小金额产生重复刻度）：
 * - 金额峰值 `>= $10`：整数美元（`$12`）；
 * - `$1 <= 峰值 < $10`：1 位小数（`$2.5`）；
 * - `$0.03 <= 峰值 < $1`：2 位小数（`$0.12`、`$0.08`、`$0.04`）；
 * - 更小金额继续升至 3–4 位小数，确保 4 条刻度严格单调不重复。
 */
export function formatTrendAxisTick(
  value: number,
  metric: UsageTrendMetric,
  maxValue?: number,
): string {
  const safe = sanitizeNonNegativeNumber(value);
  if (safe <= 0) return '0';
  if (metric === 'cost') {
    const sanitizedMax = sanitizeNonNegativeNumber(maxValue);
    const scale = sanitizedMax > 0 ? sanitizedMax : safe;
    if (scale >= 10) return `$${safe.toFixed(0)}`;
    if (scale >= 1) return `$${safe.toFixed(1)}`;
    if (scale >= 0.03) return `$${safe.toFixed(2)}`;
    if (scale >= 0.003) return `$${safe.toFixed(3)}`;
    return `$${safe.toFixed(4)}`;
  }
  return formatTokenCount(Math.round(safe));
}
