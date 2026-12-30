import { useMemo, useState } from 'react';

import type {
  UsageProviderItem,
  UsageSectionDailyPoint,
  UsageTrendMetric,
} from './usage-section-types';
import {
  buildDailyBarChartGeometry,
  findPeakDayIndex,
  formatReadableDayLabel,
  formatTokenCount,
  formatTrendAxisTick,
  formatUsd,
  usageHarnessColor,
} from './usage-view-helpers';

import { useChromeI18n } from '@/components/layouts/chrome';
import { HARNESS_UI_META } from '@/lib/composer';
import { cn } from '@/utils/cn';

export interface UsageTrendCardProps {
  readonly daily: readonly UsageSectionDailyPoint[];
  readonly providers: readonly UsageProviderItem[];
  readonly metric: UsageTrendMetric;
  readonly onMetricChange: (metric: UsageTrendMetric) => void;
}

/**
 * 诚实的按日堆叠柱状图卡片（无平滑插值假峰）：
 * - 支持在卡头切换 `费用 | Tokens`；
 * - 按日绘制真实比例垂直柱（多引擎由底向上堆叠），悬停任意日期列显示淡底高亮与单日精确明细（日期 · 费用 · Tokens）；
 * - 纯 SVG + 语义 CSS 变量绘制，零硬编码颜色字面量，亮暗双主题自动适配。
 */
export function UsageTrendCard({
  daily,
  providers,
  metric,
  onMetricChange,
}: UsageTrendCardProps) {
  const { locale, t, pick } = useChromeI18n();
  const [hoveredDayIdx, setHoveredDayIdx] = useState<number | null>(null);

  const sortedProviders = useMemo(
    () =>
      [...providers].sort((a, b) =>
        metric === 'cost' ? b.costUsd - a.costUsd : b.tokens - a.tokens,
      ),
    [providers, metric],
  );

  const geometry = useMemo(
    () =>
      buildDailyBarChartGeometry(daily, sortedProviders, metric, {
        padLeft: 52,
        padBottom: 26,
      }),
    [daily, sortedProviders, metric],
  );

  const peakDayIdx = useMemo(
    () => findPeakDayIndex(daily, metric),
    [daily, metric],
  );

  const readoutIdx =
    hoveredDayIdx !== null && hoveredDayIdx < daily.length
      ? hoveredDayIdx
      : peakDayIdx;
  const readoutDay = readoutIdx !== null ? (daily[readoutIdx] ?? null) : null;

  const cardTitle = pick({ zh: '每日趋势', en: 'Daily trend' });
  const chartAriaLabel =
    metric === 'cost' ? t('usage.dailyCost') : t('usage.dailyTokens');

  return (
    <section
      aria-label={cardTitle}
      data-testid="usage-trend-card"
      className="flex min-w-0 flex-col rounded-[var(--radius-lg)] border border-[var(--usage-inset-border)] bg-paper-inset px-[15px] py-[13px]"
    >
      <div className="mb-2.5 flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 flex-wrap items-baseline gap-2.5">
          <h2 className="text-sm font-semibold text-foreground">{cardTitle}</h2>
          {readoutDay ? (
            <span
              data-testid="usage-trend-readout"
              className="truncate font-mono text-2xs text-muted-foreground tabular-nums"
            >
              {formatReadableDayLabel(readoutDay.date, locale)}
              {' · '}
              {formatUsd(readoutDay.costUsd)}
              {' · '}
              {formatTokenCount(readoutDay.tokens)}
            </span>
          ) : null}
        </div>

        <div
          role="group"
          aria-label={pick({ zh: '趋势指标切换', en: 'Trend metric' })}
          className="inline-flex h-[23px] shrink-0 items-center rounded-[var(--radius-sm)] border border-[var(--usage-inset-border)] bg-[var(--usage-seg-bg)] p-[2px]"
        >
          <button
            type="button"
            data-testid="usage-trend-cost"
            aria-pressed={metric === 'cost'}
            onClick={() => {
              onMetricChange('cost');
            }}
            className={cn(
              'ello-press-subtle inline-flex h-[17px] items-center rounded-[var(--radius-xs)] px-[7px] text-2xs font-medium transition-colors duration-[120ms]',
              metric === 'cost'
                ? 'bg-paper text-foreground shadow-sm'
                : 'text-muted-foreground hover:text-foreground',
            )}
          >
            {t('usage.tabCost')}
          </button>
          <button
            type="button"
            data-testid="usage-trend-tokens"
            aria-pressed={metric === 'tokens'}
            onClick={() => {
              onMetricChange('tokens');
            }}
            className={cn(
              'ello-press-subtle inline-flex h-[17px] items-center rounded-[var(--radius-xs)] px-[7px] text-2xs font-medium transition-colors duration-[120ms]',
              metric === 'tokens'
                ? 'bg-paper text-foreground shadow-sm'
                : 'text-muted-foreground hover:text-foreground',
            )}
          >
            {t('usage.tabTokens')}
          </button>
        </div>
      </div>

      {daily.length === 0 ? (
        <div className="flex h-[160px] items-center justify-center text-xs text-muted-foreground">
          {pick({ zh: '暂无每日趋势数据', en: 'No daily trend data' })}
        </div>
      ) : (
        <div
          className="relative w-full"
          onMouseLeave={() => {
            setHoveredDayIdx(null);
          }}
        >
          <svg
            role="img"
            aria-label={chartAriaLabel}
            data-chart-type="bar"
            viewBox={`0 0 ${geometry.width} ${geometry.height}`}
            className="block h-[160px] w-full overflow-visible"
          >
            {/* 水平辅助网格线与 Y 轴刻度 */}
            {geometry.yTicks.map((tick, idx) => (
              <g key={idx}>
                <line
                  x1={geometry.padLeft}
                  x2={geometry.width - geometry.padRight}
                  y1={tick.y}
                  y2={tick.y}
                  stroke="var(--usage-inset-border)"
                  strokeWidth={1}
                />
                <text
                  data-testid={`usage-trend-y-tick-${idx}`}
                  x={geometry.padLeft - 8}
                  y={tick.y + 4}
                  textAnchor="end"
                  fill="var(--muted-faint)"
                  fontSize={11}
                  fontFamily="var(--font-mono)"
                >
                  {formatTrendAxisTick(tick.value, metric, geometry.maxVal)}
                </text>
              </g>
            ))}

            {/* 每日垂直柱（按引擎由底向上堆叠） */}
            {geometry.columns.map((col) => {
              const isHovered = hoveredDayIdx === col.index;
              return (
                <g key={col.date}>
                  {isHovered ? (
                    <rect
                      x={col.slotX}
                      y={geometry.padTop}
                      width={col.slotWidth}
                      height={geometry.usableHeight}
                      fill="var(--foreground)"
                      fillOpacity={0.045}
                      rx={3}
                    />
                  ) : null}

                  {col.segments.map((seg) => (
                    <rect
                      key={`${col.date}-${seg.id}`}
                      data-testid={`usage-trend-bar-${col.index}-${seg.id}`}
                      x={col.barX}
                      y={seg.y}
                      width={col.barWidth}
                      height={seg.height}
                      rx={seg.isTop ? 2 : 0}
                      fill={seg.colorCssVar}
                      fillOpacity={
                        hoveredDayIdx === null || isHovered ? 0.9 : 0.45
                      }
                    />
                  ))}

                  {/* 整列悬停命中热区 */}
                  <rect
                    data-testid={`usage-trend-col-${col.index}`}
                    x={col.slotX}
                    y={geometry.padTop}
                    width={col.slotWidth}
                    height={geometry.usableHeight}
                    fill="transparent"
                    onMouseEnter={() => {
                      setHoveredDayIdx(col.index);
                    }}
                  />
                </g>
              );
            })}

            {/* X 轴起止与中点刻度 */}
            {geometry.xTickIndices.map((idx) => {
              const col = geometry.columns[idx];
              if (!col) return null;
              const anchor =
                geometry.columns.length === 1
                  ? 'middle'
                  : idx === 0
                    ? 'start'
                    : idx === geometry.columns.length - 1
                      ? 'end'
                      : 'middle';
              const x =
                anchor === 'start'
                  ? col.barX
                  : anchor === 'end'
                    ? col.barX + col.barWidth
                    : col.centerX;
              return (
                <text
                  key={`${col.date}-${idx}`}
                  data-testid={`usage-trend-x-tick-${idx}`}
                  x={x}
                  y={geometry.height - 4}
                  textAnchor={anchor}
                  fill="var(--muted-faint)"
                  fontSize={11}
                  fontFamily="var(--font-mono)"
                >
                  {col.label}
                </text>
              );
            })}
          </svg>
        </div>
      )}

      {/* 底部引擎图例 */}
      {sortedProviders.length > 0 ? (
        <div className="mt-1.5 flex flex-wrap items-center gap-x-3 gap-y-1 text-2xs text-muted-foreground">
          {sortedProviders.map((prov) => (
            <span
              key={prov.harness}
              className="inline-flex items-center gap-1.5"
            >
              <span
                aria-hidden="true"
                style={{
                  backgroundColor: usageHarnessColor(prov.harness),
                }}
                className="size-[7px] shrink-0 rounded-full"
              />
              <span>{pick(HARNESS_UI_META[prov.harness].label)}</span>
            </span>
          ))}
        </div>
      ) : null}
    </section>
  );
}
