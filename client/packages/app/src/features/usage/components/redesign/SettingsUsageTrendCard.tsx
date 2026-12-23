import { useId, useMemo, useState } from 'react';

import {
  buildTrendChartGeometry,
  findPeakDayIndex,
  formatReadableDayLabel,
  formatTokenCount,
  formatTrendAxisTick,
  formatUsd,
  settingsUsageHarnessColor,
} from './settings-usage-helpers';
import type {
  SettingsUsageDailyPoint,
  SettingsUsageProviderItem,
  SettingsUsageTrendMetric,
} from './settings-usage-types';

import { useRedesignI18n } from '@/components/layouts/redesign';
import { HARNESS_UI_META } from '@/lib/composer';
import { cn } from '@/utils/cn';

export interface SettingsUsageTrendCardProps {
  readonly daily: readonly SettingsUsageDailyPoint[];
  readonly providers: readonly SettingsUsageProviderItem[];
  readonly metric: SettingsUsageTrendMetric;
  readonly onMetricChange: (metric: SettingsUsageTrendMetric) => void;
}

/**
 * 第 2 层左卡：每日趋势折线/面积图。
 *
 * - 支持在卡头微切换 `费用 | Tokens`；
 * - 悬停任意日期列显示垂直准星线、各引擎节点与单日精确明细（日期 · 费用 · Tokens）；
 * - 纯 SVG + 语义 CSS 变量绘制，零硬编码颜色字面量，亮暗双主题自动适配。
 */
export function SettingsUsageTrendCard({
  daily,
  providers,
  metric,
  onMetricChange,
}: SettingsUsageTrendCardProps) {
  const { locale, t, pick } = useRedesignI18n();
  const rawId = useId();
  const gradPrefix = rawId.replace(/[^a-zA-Z0-9_-]/g, '');
  const [hoveredDayIdx, setHoveredDayIdx] = useState<number | null>(null);

  const sortedProviders = useMemo(
    () =>
      [...providers].sort((a, b) =>
        metric === 'cost' ? b.costUsd - a.costUsd : b.tokens - a.tokens,
      ),
    [providers, metric],
  );

  const geometry = useMemo(
    () => buildTrendChartGeometry(daily, sortedProviders, metric),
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
  const crosshairDay =
    hoveredDayIdx !== null && hoveredDayIdx < daily.length
      ? (daily[hoveredDayIdx] ?? null)
      : null;

  const cardTitle = pick({ zh: '每日趋势', en: 'Daily trend' });
  const chartAriaLabel =
    metric === 'cost' ? t('usage.dailyCost') : t('usage.dailyTokens');

  return (
    <section
      aria-label={cardTitle}
      data-testid="settings-usage-trend-card"
      className="flex min-w-0 flex-col rounded-[11px] border border-[var(--usage-inset-border)] bg-paper-inset px-[15px] py-[13px]"
    >
      <div className="mb-2.5 flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 flex-wrap items-baseline gap-2.5">
          <h2 className="text-[12.5px] font-semibold text-foreground">
            {cardTitle}
          </h2>
          {readoutDay ? (
            <span
              data-testid="settings-usage-trend-readout"
              className="truncate font-mono text-[11px] text-muted-foreground tabular-nums"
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
          className="inline-flex h-[23px] shrink-0 items-center rounded-[6px] border border-[var(--usage-inset-border)] bg-[var(--usage-seg-bg)] p-[2px]"
        >
          <button
            type="button"
            data-testid="settings-usage-trend-cost"
            aria-pressed={metric === 'cost'}
            onClick={() => {
              onMetricChange('cost');
            }}
            className={cn(
              'ello-press-subtle inline-flex h-[17px] items-center rounded-[4px] px-[7px] text-[11px] font-medium transition-colors duration-[120ms]',
              metric === 'cost'
                ? 'bg-paper text-foreground shadow-sm'
                : 'text-muted-foreground hover:text-foreground',
            )}
          >
            {t('usage.tabCost')}
          </button>
          <button
            type="button"
            data-testid="settings-usage-trend-tokens"
            aria-pressed={metric === 'tokens'}
            onClick={() => {
              onMetricChange('tokens');
            }}
            className={cn(
              'ello-press-subtle inline-flex h-[17px] items-center rounded-[4px] px-[7px] text-[11px] font-medium transition-colors duration-[120ms]',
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
        <div className="flex h-[156px] items-center justify-center text-[12px] text-muted-foreground">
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
            viewBox={`0 0 ${geometry.width} ${geometry.height}`}
            className="block h-[156px] w-full overflow-visible"
          >
            <defs>
              {geometry.series.map((s) => (
                <linearGradient
                  key={s.harness}
                  id={`${gradPrefix}-${s.harness}`}
                  x1="0"
                  y1="0"
                  x2="0"
                  y2="1"
                >
                  <stop
                    offset="0%"
                    stopColor={s.colorCssVar}
                    stopOpacity={0.22}
                  />
                  <stop
                    offset="100%"
                    stopColor={s.colorCssVar}
                    stopOpacity={0}
                  />
                </linearGradient>
              ))}
            </defs>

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
                  x={geometry.padLeft - 6}
                  y={tick.y + 3}
                  textAnchor="end"
                  fill="var(--muted-foreground)"
                  fontSize={9.5}
                  fontFamily="var(--font-mono)"
                >
                  {formatTrendAxisTick(tick.value, metric)}
                </text>
              </g>
            ))}

            {/* 各引擎面积填充与平滑曲线 */}
            {geometry.series.map((s) => (
              <g key={s.harness}>
                <path
                  d={s.areaPath}
                  fill={`url(#${gradPrefix}-${s.harness})`}
                />
                <path
                  d={s.linePath}
                  fill="none"
                  stroke={s.colorCssVar}
                  strokeWidth={1.65}
                  strokeLinecap="round"
                  strokeLinejoin="round"
                />
              </g>
            ))}

            {/* 悬停垂直准星与高亮点 */}
            {hoveredDayIdx !== null && crosshairDay ? (
              <g>
                <line
                  x1={
                    daily.length === 1
                      ? geometry.padLeft + geometry.usableWidth / 2
                      : geometry.padLeft + hoveredDayIdx * geometry.stepX
                  }
                  x2={
                    daily.length === 1
                      ? geometry.padLeft + geometry.usableWidth / 2
                      : geometry.padLeft + hoveredDayIdx * geometry.stepX
                  }
                  y1={geometry.padTop}
                  y2={geometry.height - geometry.padBottom}
                  stroke="var(--ring)"
                  strokeDasharray="2.5 2.5"
                  strokeWidth={1}
                  strokeOpacity={0.7}
                />
                {geometry.series.map((s) => {
                  const pt = s.points[hoveredDayIdx];
                  if (!pt) return null;
                  return (
                    <circle
                      key={s.harness}
                      cx={pt.x}
                      cy={pt.y}
                      r={3.1}
                      fill={s.colorCssVar}
                      stroke="var(--paper)"
                      strokeWidth={1.5}
                    />
                  );
                })}
              </g>
            ) : null}

            {/* 不可见悬停命中列（支持单日精确探查） */}
            {daily.map((day, idx) => {
              const colWidth =
                daily.length > 1
                  ? geometry.usableWidth / (daily.length - 1)
                  : geometry.usableWidth;
              const centerX =
                daily.length === 1
                  ? geometry.padLeft + geometry.usableWidth / 2
                  : geometry.padLeft + idx * geometry.stepX;
              const rectX = Math.max(geometry.padLeft, centerX - colWidth / 2);
              return (
                <rect
                  key={day.date}
                  data-testid={`settings-usage-trend-col-${idx}`}
                  x={rectX}
                  y={geometry.padTop}
                  width={Math.max(12, colWidth)}
                  height={geometry.usableHeight}
                  fill="transparent"
                  onMouseEnter={() => {
                    setHoveredDayIdx(idx);
                  }}
                />
              );
            })}

            {/* X 轴起止与中点刻度 */}
            {geometry.xTickIndices.map((idx) => {
              const day = daily[idx];
              if (!day) return null;
              const x =
                daily.length === 1
                  ? geometry.padLeft + geometry.usableWidth / 2
                  : geometry.padLeft + idx * geometry.stepX;
              const anchor =
                daily.length === 1
                  ? 'middle'
                  : idx === 0
                    ? 'start'
                    : idx === daily.length - 1
                      ? 'end'
                      : 'middle';
              return (
                <text
                  key={`${day.date}-${idx}`}
                  x={x}
                  y={geometry.height - 5}
                  textAnchor={anchor}
                  fill="var(--muted-foreground)"
                  fontSize={9.5}
                  fontFamily="var(--font-mono)"
                >
                  {day.label}
                </text>
              );
            })}
          </svg>
        </div>
      )}

      {/* 底部引擎图例 */}
      {sortedProviders.length > 0 ? (
        <div className="mt-1.5 flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-muted-foreground">
          {sortedProviders.map((prov) => (
            <span
              key={prov.harness}
              className="inline-flex items-center gap-1.5"
            >
              <span
                aria-hidden="true"
                style={{
                  backgroundColor: settingsUsageHarnessColor(prov.harness),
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
