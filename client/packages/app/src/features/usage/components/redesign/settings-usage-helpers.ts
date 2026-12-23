import type {
  SettingsUsageActivityCalendar,
  SettingsUsageBotItem,
  SettingsUsageBotOption,
  SettingsUsageCacheHitRate,
  SettingsUsageChartGeometry,
  SettingsUsageChartHitZone,
  SettingsUsageChartPoint,
  SettingsUsageChartSeries,
  SettingsUsageDailyPoint,
  SettingsUsageHeatmapCell,
  SettingsUsageLimitItem,
  SettingsUsageModelItem,
  SettingsUsageProviderItem,
  SettingsUsageReport,
  SettingsUsageTokenMixSegment,
  SettingsUsageTrendMetric,
  SettingsUsageWindow,
} from './settings-usage-types';

import {
  isHarnessId,
  type HarnessId,
  type UsageReportWithModels,
} from '@/lib/api';
import type { Locale } from '@/lib/i18n';
import {
  formatResetRelative,
  formatShare as formatShareRaw,
  formatTokenCount as formatTokenCountRaw,
  formatUsd as formatUsdRaw,
} from '@/utils/format';

/**
 * `11-SettingsUsage` 纯逻辑与数值安全计算模块（零 DOM 依赖，纯 Node 单测全覆盖）。
 *
 * 工程不变量：
 * 1. 所有输入数字均经 `sanitizeFiniteNumber` / `sanitizeNonNegativeNumber` 清洗，彻底阻断 `NaN`、`Infinity` 与负值污染界面；
 * 2. 缓存命中率严格按 `cache_read_tokens / (input_tokens + cache_read_tokens + cache_write_tokens)` 计算，分母为 `0` 时诚实返回 `'—'`；
 * 3. 引擎配色、Token 构成与限额健康色档 100% 输出语义 CSS 变量表达式，绝不返回硬编码颜色字面量；
 * 4. Bot 显示名一律剥离前导 `@`，遵守 Owner 永久红线。
 */

/** 严格对齐后端 `UsageWindow` 的四档真实时间窗口。 */
export const SETTINGS_USAGE_WINDOWS: readonly SettingsUsageWindow[] = [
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

/** 清洗 Bot 显示名：移除首尾空白及任意前导 `@` 符号（具体 Bot 零 `@` 前缀红线）。 */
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
): SettingsUsageCacheHitRate {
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
 * 格式化缓存命中率（严格对齐 Spec §3.1）：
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

/** 每个引擎对应的语义 CSS 变量（严格零硬编码色值，亮暗双主题高区分度）。 */
export function settingsUsageHarnessColor(harness: HarnessId): string {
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

/** 按 Bot 排行条的克制中性灰阶阶梯（与设计稿一致，零装饰彩色干扰）。 */
export function settingsUsageBotRankFill(rankIndex: number): string {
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

/** 构造 Token 构成 4 段水平占比条数据（顺序对齐定稿图：缓存读取 / 未缓存输入 / 输出 / 缓存写入）。 */
export function computeTokenMixSegments(tokens: {
  readonly input: number;
  readonly output: number;
  readonly cacheRead: number;
  readonly cacheWrite: number;
}): readonly SettingsUsageTokenMixSegment[] {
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

/** 限额进度条健康色档（严格沿用 `<80%` 健康、`80-89%` `--warning-dot`、`>=90%` `--destructive`，严禁大面积琥珀铺底）。 */
export type SettingsUsageLimitTone =
  'primary' | 'success' | 'warning' | 'destructive';

export function resolveLimitTone(
  limit: Pick<SettingsUsageLimitItem, 'unit' | 'usedPercent'>,
): SettingsUsageLimitTone {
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

export function limitToneBarCssVar(tone: SettingsUsageLimitTone): string {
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
  window: SettingsUsageWindow,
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

/** 格式化时间窗口分段按钮的紧凑标签（对齐定稿图与 Spec §5）。 */
export function formatWindowButtonLabel(
  window: SettingsUsageWindow,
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

/** Catmull-Rom 转平滑三次贝塞尔 SVG 路径（防御 0/1 点与非有限坐标，钳制在图表上下界内）。 */
export function buildSmoothCurvePath(
  points: readonly SettingsUsageChartPoint[],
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
  points: readonly SettingsUsageChartPoint[],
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

/**
 * 本地化并清洗限额项的窗口副标签（避免中文下透出英文 `'Concurrency'` 或与主标题重复引擎名）。
 */
export function formatLimitWindowLabel(
  limit: Pick<SettingsUsageLimitItem, 'harness' | 'windowLabel' | 'unit'>,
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

  // 去除可能重复的前置引擎名（如 `Claude Code Concurrency` 前已显示 `Claude Code`）
  const prefixes = [
    primaryTitle.trim(),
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
    normalized === 'concurrent_runs'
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

/** 计算严格钳制在 `[padLeft, plotRight]` 内的悬停命中列，杜绝末列向右越界侵入相邻卡片。 */
export function computeTrendHitZones(
  pointCount: number,
  padLeft: number,
  plotRight: number,
  stepX: number,
): SettingsUsageChartHitZone[] {
  const usableWidth = Math.max(0, plotRight - padLeft);
  if (pointCount <= 0 || usableWidth <= 0) return [];
  if (pointCount === 1) {
    return [{ index: 0, x: padLeft, width: usableWidth }];
  }
  const zones: SettingsUsageChartHitZone[] = [];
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

/** 计算每日趋势 SVG 折线/面积图的全部坐标与刻度几何数据（纯计算，零 NaN/Infinity）。 */
export function buildTrendChartGeometry(
  daily: readonly SettingsUsageDailyPoint[],
  providers: readonly SettingsUsageProviderItem[],
  metric: SettingsUsageTrendMetric,
  dims: {
    readonly width?: number;
    readonly height?: number;
    readonly padLeft?: number;
    readonly padRight?: number;
    readonly padTop?: number;
    readonly padBottom?: number;
  } = {},
): SettingsUsageChartGeometry {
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
  const maxVal = rawMax > 0 ? rawMax * 1.12 : 1;

  // 若 daily 非空但 providers 为空（如仅返回总日序列），自动回退绘制单条总趋势线，避免只剩空坐标轴
  const series: SettingsUsageChartSeries[] =
    providers.length > 0
      ? providers.map((prov) => {
          const points: SettingsUsageChartPoint[] = daily.map((day, idx) => {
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
            colorCssVar: settingsUsageHarnessColor(prov.harness),
            points,
            linePath: buildSmoothCurvePath(points, padTop, baseY),
            areaPath: buildSmoothAreaPath(points, padTop, baseY),
          };
        })
      : pointCount > 0
        ? (() => {
            const points: SettingsUsageChartPoint[] = daily.map((day, idx) => {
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

/** 查找每日趋势中的峰值日下标（用于非悬停时的安静读数参考；空数组返回 `null`）。 */
export function findPeakDayIndex(
  daily: readonly SettingsUsageDailyPoint[],
  metric: SettingsUsageTrendMetric,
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

/** 构造空用量报告（零会话、零 Token、可保留实时 `limits`）。 */
export function createEmptySettingsUsageReport(
  window: SettingsUsageWindow = '30d',
  limits: readonly SettingsUsageLimitItem[] = [],
): SettingsUsageReport {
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

/** 判定当前报告是否处于无用量空态（严格对齐 Spec §3.3）。 */
export function isSettingsUsageReportEmpty(
  report: SettingsUsageReport | null | undefined,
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
export function hasActiveSettingsUsageFilters(filters: {
  readonly window: SettingsUsageWindow;
  readonly botFilter: string;
  readonly harnessFilter: HarnessId | 'all';
}): boolean {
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
): SettingsUsageActivityCalendar {
  const days = Array.isArray(api.heatmap_days) ? api.heatmap_days : [];
  if (days.length === 0) {
    return {
      weeks: 0,
      activeDays: sanitizeNonNegativeInt(api.active_days),
      currentStreak: sanitizeNonNegativeInt(api.current_streak),
      cells: [],
    };
  }
  const cells: SettingsUsageHeatmapCell[] = days.map((day, idx) => {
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
 * 无损适配为 `SettingsUsageReport`，完整透传 `run_count`、`by_model`、`by_bot`、`by_harness`、`daily_series`、`heatmap_days` 与 `limits`。
 */
export function adaptSettingsUsageApiReport(
  api: UsageReportWithModels,
  options: {
    readonly botAvatars?: Readonly<Record<string, string | null | undefined>>;
    readonly now?: number;
  } = {},
): SettingsUsageReport {
  const botAvatars = options.botAvatars ?? {};
  const now = options.now ?? Date.now();

  const rawProviders = Array.isArray(api.by_harness) ? api.by_harness : [];
  const providers: SettingsUsageProviderItem[] = rawProviders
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
  const daily: SettingsUsageDailyPoint[] = rawDaily.map((d) => ({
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
  const byModel: SettingsUsageModelItem[] = rawByModel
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
  const byBot: SettingsUsageBotItem[] = rawByBot.map((b) => ({
    botId: b.bot_id,
    botName: sanitizeBotDisplayName(b.bot_name, b.bot_id),
    avatar: botAvatars[b.bot_id] ?? null,
    sessions: sanitizeNonNegativeInt(b.session_count),
    runs: sanitizeNonNegativeInt(b.run_count),
    costUsd: sanitizeUsd(b.cost_usd_est),
    cacheSavingsUsd: sanitizeUsd(b.cache_savings_usd_est),
    inputTokens: sanitizeNonNegativeInt(b.input_tokens),
    outputTokens: sanitizeNonNegativeInt(b.output_tokens),
    cacheReadTokens: sanitizeNonNegativeInt(b.cache_read_tokens),
    cacheWriteTokens: sanitizeNonNegativeInt(b.cache_write_tokens),
    totalTokens: sanitizeNonNegativeInt(b.total_tokens),
  }));

  const rawLimits = Array.isArray(api.limits) ? api.limits : [];
  const limits: SettingsUsageLimitItem[] = rawLimits.map((l) => ({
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
    window: api.window,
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
export function filterSettingsUsageReport(
  report: SettingsUsageReport,
  filters: {
    readonly harnessFilter?: HarnessId | 'all';
    readonly botFilter?: string;
  },
): SettingsUsageReport {
  const harnessFilter = filters.harnessFilter ?? 'all';
  const botFilter = filters.botFilter ?? 'all';

  if (harnessFilter === 'all' && botFilter === 'all') {
    return report;
  }

  // 1. 先按引擎裁剪 providers / byModel / daily / limits
  let providers =
    harnessFilter === 'all'
      ? [...report.providers]
      : report.providers.filter((p) => p.harness === harnessFilter);

  let byModel =
    harnessFilter === 'all'
      ? [...report.byModel]
      : report.byModel.filter((m) => m.harness === harnessFilter);

  const dailyHarnessFiltered: SettingsUsageDailyPoint[] =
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

  // 2. 再按 Bot 过滤并等比缩放跨维统计（保持数学自洽且不虚构不存在的指标）
  const matchedBot =
    botFilter === 'all'
      ? null
      : (report.byBot.find((b) => b.botId === botFilter) ?? null);

  if (botFilter !== 'all' && !matchedBot) {
    return createEmptySettingsUsageReport(report.window, limits);
  }

  if (harnessFilter !== 'all' && providers.length === 0) {
    return createEmptySettingsUsageReport(report.window, limits);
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
    return createEmptySettingsUsageReport(report.window, limits);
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

  // 重新归一化 provider 占比
  const provCostShares = normalizeShares(providers.map((p) => p.costUsd));
  const provTokenShares = normalizeShares(providers.map((p) => p.tokens));
  providers = providers.map((p, idx) => ({
    ...p,
    costShare: provCostShares[idx] ?? 0,
    tokenShare: provTokenShares[idx] ?? 0,
  }));

  const byBot: SettingsUsageBotItem[] =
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

  const daily: SettingsUsageDailyPoint[] =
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

  // 单维筛选直接对齐目标维度真实费用/计数/Tokens，双维筛选用费用与 Token 独立比例保持 KPI 与明细严丝合缝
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

/** 从报告或外部选项构建清洗去重后的 Bot 下拉选项列表（零 `@` 前缀）。 */
export function resolveBotFilterOptions(
  bots: readonly SettingsUsageBotOption[] | undefined,
  byBot: readonly SettingsUsageBotItem[],
): SettingsUsageBotOption[] {
  const source: SettingsUsageBotOption[] =
    bots && bots.length > 0
      ? bots.map((b) => ({
          id: b.id,
          name: sanitizeBotDisplayName(b.name, b.id),
          avatar: b.avatar ?? null,
        }))
      : byBot.map((b) => ({
          id: b.botId,
          name: sanitizeBotDisplayName(b.botName, b.botId),
          avatar: b.avatar ?? null,
        }));

  const seen = new Set<string>();
  const deduped: SettingsUsageBotOption[] = [];
  for (const item of source) {
    if (!item.id || seen.has(item.id)) continue;
    seen.add(item.id);
    deduped.push(item);
  }
  return deduped;
}

/** 格式化图表 Y 轴刻度标签（`0` 固定显示 `'0'`，其余走精确美元或紧凑 Token）。 */
export function formatTrendAxisTick(
  value: number,
  metric: SettingsUsageTrendMetric,
): string {
  const safe = sanitizeNonNegativeNumber(value);
  if (safe <= 0) return '0';
  if (metric === 'cost') {
    return safe >= 10 ? `$${safe.toFixed(0)}` : `$${safe.toFixed(1)}`;
  }
  return formatTokenCount(Math.round(safe));
}
