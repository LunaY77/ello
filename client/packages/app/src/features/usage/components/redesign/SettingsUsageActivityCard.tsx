import { useEffect, useMemo, useRef, useState } from 'react';

import {
  formatTokenCount,
  formatUsd,
  sanitizeNonNegativeInt,
} from './settings-usage-helpers';
import type {
  SettingsUsageActivityCalendar,
  SettingsUsageHeatmapCell,
} from './settings-usage-types';

import { useRedesignI18n } from '@/components/layouts/redesign';
import { cn } from '@/utils/cn';

export interface SettingsUsageActivityCardProps {
  readonly calendar: SettingsUsageActivityCalendar;
}

const MONTHS_EN = [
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

const MONTHS_ZH = [
  '1月',
  '2月',
  '3月',
  '4月',
  '5月',
  '6月',
  '7月',
  '8月',
  '9月',
  '10月',
  '11月',
  '12月',
] as const;

/** 单元格步距（px）：`10px` 格宽 + `3px` 间隙 = `13px`，用于月份刻度与热力列精确对齐。 */
const CELL_PITCH_PX = 13;

function heatmapCellStyle(level: SettingsUsageHeatmapCell['level']): {
  backgroundColor: string;
  boxShadow?: string;
} {
  switch (level) {
    case 0:
      return {
        backgroundColor: 'var(--usage-hm-empty-bg)',
        boxShadow: 'inset 0 0 0 1px var(--usage-hm-empty-ring)',
      };
    case 1:
      return {
        backgroundColor:
          'color-mix(in srgb, var(--success) 26%, var(--paper-inset))',
      };
    case 2:
      return {
        backgroundColor:
          'color-mix(in srgb, var(--success) 50%, var(--paper-inset))',
      };
    case 3:
      return {
        backgroundColor:
          'color-mix(in srgb, var(--success) 75%, var(--paper-inset))',
      };
    case 4:
      return {
        backgroundColor: 'var(--success)',
      };
  }
}

/**
 * 第 4 层左卡：44 周（308 天）活跃度热力图。
 *
 * 暗色防融边不变量：
 * - `level 0` 空格在 `--paper-inset` 卡片内使用独立混合背景与 `1px` 内描边，杜绝暗色融边；
 * - 窄屏下横向容器自带 `overflow-x-auto` 并默认滚动至最新右端，绝不引起整页横向滚动条；
 * - 支持悬停与键盘聚焦逐日读取精确日期、会话数、Token 与估算费用。
 */
export function SettingsUsageActivityCard({
  calendar,
}: SettingsUsageActivityCardProps) {
  const { locale, t, pick } = useRedesignI18n();
  const [hoveredCell, setHoveredCell] =
    useState<SettingsUsageHeatmapCell | null>(null);
  const scrollContainerRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    const node = scrollContainerRef.current;
    if (!node) return;
    if (node.scrollWidth > node.clientWidth) {
      node.scrollLeft = node.scrollWidth - node.clientWidth;
    }
  }, [calendar.weeks]);

  const columns = useMemo(() => {
    const cols: SettingsUsageHeatmapCell[][] = [];
    for (let w = 0; w < calendar.weeks; w += 1) {
      cols.push(calendar.cells.slice(w * 7, w * 7 + 7));
    }
    return cols;
  }, [calendar.cells, calendar.weeks]);

  const monthLabels = useMemo(() => {
    const names = locale === 'en' ? MONTHS_EN : MONTHS_ZH;
    const result: { weekIndex: number; label: string }[] = [];
    let lastMonth = -1;
    for (let w = 0; w < calendar.weeks; w += 1) {
      const firstCell = calendar.cells[w * 7];
      if (!firstCell) continue;
      if (firstCell.monthIndex !== lastMonth) {
        const prev = result[result.length - 1];
        if (!prev || w - prev.weekIndex >= 3) {
          result.push({
            weekIndex: w,
            label: names[firstCell.monthIndex] ?? '',
          });
        }
        lastMonth = firstCell.monthIndex;
      }
    }
    return result;
  }, [calendar.cells, calendar.weeks, locale]);

  const weekdayLabels =
    locale === 'en'
      ? ['', 'Mon', '', 'Wed', '', 'Fri', '']
      : ['', '一', '', '三', '', '五', ''];

  return (
    <section
      aria-label={t('usage.activityTitle')}
      data-testid="settings-usage-activity-card"
      className="flex min-w-0 flex-col rounded-[11px] border border-[var(--usage-inset-border)] bg-paper-inset px-[15px] py-[13px]"
    >
      <div className="mb-2.5 flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 flex-wrap items-baseline gap-2">
          <h2 className="text-[12.5px] font-semibold text-foreground">
            {t('usage.activityTitle')}
          </h2>
          {hoveredCell ? (
            <span
              data-testid="settings-usage-heatmap-readout"
              className="truncate font-mono text-[11px] text-muted-foreground tabular-nums"
            >
              {hoveredCell.date}
              {' · '}
              {sanitizeNonNegativeInt(hoveredCell.sessions) > 0 ||
              sanitizeNonNegativeInt(hoveredCell.tokens) > 0
                ? `${t('usage.sessionsCount', { n: sanitizeNonNegativeInt(hoveredCell.sessions) })} · ${formatTokenCount(hoveredCell.tokens)} · ${formatUsd(hoveredCell.costUsd)}`
                : t('usage.activityEmptyDay')}
            </span>
          ) : (
            <span className="truncate font-mono text-[11px] text-muted-foreground tabular-nums">
              {t('usage.activitySummary', {
                days: sanitizeNonNegativeInt(calendar.activeDays),
                streak: sanitizeNonNegativeInt(calendar.currentStreak),
              })}
            </span>
          )}
        </div>

        <div
          aria-hidden="true"
          className="flex shrink-0 items-center gap-1 text-[10.5px] text-muted-foreground"
        >
          <span>{t('usage.activityLess')}</span>
          <span className="inline-flex items-center gap-[3px]">
            {([0, 1, 2, 3, 4] as const).map((lvl) => (
              <span
                key={lvl}
                style={heatmapCellStyle(lvl)}
                className="size-[9px] rounded-[2px]"
              />
            ))}
          </span>
          <span>{t('usage.activityMore')}</span>
        </div>
      </div>

      {columns.length === 0 ? (
        <p className="py-6 text-center text-[12px] text-muted-foreground">
          {pick({ zh: '暂无活跃度记录', en: 'No activity recorded yet' })}
        </p>
      ) : (
        <div className="flex min-w-0 items-start gap-1.5">
          {/* 固定左侧星期纵轴（独立于横向滚动容器，右滚至最新日期时常驻清晰可见） */}
          <div
            aria-hidden="true"
            data-testid="settings-usage-heatmap-weekdays"
            className="flex w-6 shrink-0 flex-col gap-1.5"
          >
            <div className="h-3.5" />
            <div className="grid grid-rows-7 gap-[3px] text-right text-[9.5px] leading-[10px] text-muted-foreground">
              {weekdayLabels.map((label, idx) => (
                <span key={idx} className="h-[10px] leading-[10px]">
                  {label}
                </span>
              ))}
            </div>
          </div>

          {/* 独立横向滚动区：仅承载月份刻度轴与 44 周热力网格 */}
          <div
            ref={scrollContainerRef}
            data-testid="settings-usage-heatmap-scroll"
            className="min-w-0 flex-1 overflow-x-auto pb-1"
          >
            <div className="inline-flex flex-col gap-1.5">
              {/* 月份刻度轴（与第 0 周左缘 0px 精确对齐） */}
              <div
                style={{
                  width: `${Math.max(columns.length * CELL_PITCH_PX, 120)}px`,
                }}
                className="relative h-3.5 text-[10.5px] text-muted-foreground"
              >
                {monthLabels.map((item) => (
                  <span
                    key={`${item.weekIndex}-${item.label}`}
                    style={{ left: `${item.weekIndex * CELL_PITCH_PX}px` }}
                    className="absolute top-0 leading-none whitespace-nowrap"
                  >
                    {item.label}
                  </span>
                ))}
              </div>

              {/* 44 周网格 */}
              <div
                role="grid"
                aria-label={t('usage.activityTitle')}
                className="flex gap-[3px]"
              >
                {columns.map((week, wIdx) => (
                  <div
                    key={wIdx}
                    role="row"
                    className="grid grid-rows-7 gap-[3px]"
                  >
                    {week.map((cell) => {
                      const isHovered = hoveredCell?.date === cell.date;
                      const safeSessions = sanitizeNonNegativeInt(
                        cell.sessions,
                      );
                      const safeTokens = sanitizeNonNegativeInt(cell.tokens);
                      const daySummary =
                        safeSessions > 0 || safeTokens > 0
                          ? `${cell.date}: ${t('usage.sessionsCount', { n: safeSessions })}, ${formatTokenCount(safeTokens)}, ${formatUsd(cell.costUsd)}`
                          : `${cell.date}: ${t('usage.activityEmptyDay')}`;

                      return (
                        <button
                          key={cell.date}
                          type="button"
                          role="gridcell"
                          data-level={cell.level}
                          aria-label={daySummary}
                          title={daySummary}
                          onMouseEnter={() => {
                            setHoveredCell(cell);
                          }}
                          onMouseLeave={() => {
                            setHoveredCell((prev) =>
                              prev?.date === cell.date ? null : prev,
                            );
                          }}
                          onFocus={() => {
                            setHoveredCell(cell);
                          }}
                          onBlur={() => {
                            setHoveredCell((prev) =>
                              prev?.date === cell.date ? null : prev,
                            );
                          }}
                          style={heatmapCellStyle(cell.level)}
                          className={cn(
                            'size-[10px] rounded-[2px] outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-1 focus-visible:ring-offset-paper-inset',
                            isHovered && 'ring-1 ring-foreground/60',
                          )}
                        />
                      );
                    })}
                  </div>
                ))}
              </div>
            </div>
          </div>
        </div>
      )}
    </section>
  );
}
