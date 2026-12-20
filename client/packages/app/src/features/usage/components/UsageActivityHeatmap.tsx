import { useMemo, useState } from 'react';

import { formatTokenCount, formatUsd } from '../model/usage-data';
import type {
  UsageActivityCalendar,
  UsageActivityCell,
} from '../model/usage-types';

import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface UsageActivityHeatmapProps {
  calendar: UsageActivityCalendar;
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

function levelBackground(level: UsageActivityCell['level']): string {
  switch (level) {
    case 0:
      return 'var(--muted)';
    case 1:
      return 'color-mix(in srgb, var(--success) 24%, var(--muted))';
    case 2:
      return 'color-mix(in srgb, var(--success) 48%, var(--muted))';
    case 3:
      return 'color-mix(in srgb, var(--success) 74%, var(--muted))';
    case 4:
      return 'var(--success)';
  }
}

/** GitHub 风格 Contribution 活跃度热力图（7 行 × 44 周 / 308 天），全语义 Token 驱动，支持悬停与键盘聚焦单日详情。 */
export function UsageActivityHeatmap({ calendar }: UsageActivityHeatmapProps) {
  const { locale, t } = useI18n();
  const [hoveredCell, setHoveredCell] = useState<UsageActivityCell | null>(
    null,
  );

  const monthLabels = useMemo(() => {
    const names = locale === 'en' ? MONTHS_EN : MONTHS_ZH;
    const result: { weekIndex: number; label: string }[] = [];
    let lastMonth = -1;
    for (let w = 0; w < calendar.weeks; w++) {
      const firstCell = calendar.cells[w * 7];
      if (!firstCell) continue;
      if (firstCell.monthIndex !== lastMonth) {
        // Avoid crowding two month labels within 2 columns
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

  const columns = useMemo(() => {
    const cols: UsageActivityCell[][] = [];
    for (let w = 0; w < calendar.weeks; w++) {
      cols.push(calendar.cells.slice(w * 7, w * 7 + 7));
    }
    return cols;
  }, [calendar.cells, calendar.weeks]);

  const weekdayLabels =
    locale === 'en'
      ? ['', 'Mon', '', 'Wed', '', 'Fri', '']
      : ['', '一', '', '三', '', '五', ''];

  return (
    <section aria-label={t('usage.activityTitle')} className="space-y-2.5">
      {/* Header row: title + hover readout (or active/streak summary) + Less/More scale */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 flex-wrap items-center gap-2.5">
          <h3 className="text-xs font-medium text-foreground">
            {t('usage.activityTitle')}
          </h3>
          {hoveredCell ? (
            <span className="truncate font-mono text-2xs text-muted-foreground tabular-nums">
              {hoveredCell.date}
              {' · '}
              {hoveredCell.sessions > 0
                ? `${t('usage.sessionsCount', { n: hoveredCell.sessions })} · ${formatTokenCount(hoveredCell.tokens)} · ${formatUsd(hoveredCell.costUsd)}`
                : t('usage.activityEmptyDay')}
            </span>
          ) : (
            <span className="text-2xs text-muted-foreground tabular-nums">
              {t('usage.activitySummary', {
                days: calendar.activeDays,
                streak: calendar.currentStreak,
              })}
            </span>
          )}
        </div>

        <div
          aria-hidden
          className="flex shrink-0 items-center gap-1.5 text-2xs text-muted-foreground"
        >
          <span>{t('usage.activityLess')}</span>
          <span className="inline-flex items-center gap-[3px]">
            {([0, 1, 2, 3, 4] as const).map((lvl) => (
              <span
                key={lvl}
                style={{ backgroundColor: levelBackground(lvl) }}
                className={cn(
                  'size-2.5 rounded-[2px]',
                  lvl === 0 && 'ring-1 ring-border/50 ring-inset',
                )}
              />
            ))}
          </span>
          <span>{t('usage.activityMore')}</span>
        </div>
      </div>

      {/* Scroll-safe Contribution Matrix */}
      <div className="overflow-x-auto pb-1">
        <div className="inline-flex flex-col gap-1.5">
          {/* Month axis */}
          <div className="relative ml-7 h-3.5 text-2xs text-muted-foreground">
            {monthLabels.map((item) => (
              <span
                key={`${item.weekIndex}-${item.label}`}
                style={{ left: `${item.weekIndex * 15}px` }}
                className="absolute top-0 leading-none whitespace-nowrap"
              >
                {item.label}
              </span>
            ))}
          </div>

          {/* Weekday axis + 36 week columns × 7 day rows */}
          <div className="flex items-start gap-2">
            <div
              aria-hidden
              className="grid w-5 shrink-0 grid-rows-7 gap-[3px] text-right text-2xs leading-3 text-muted-foreground"
            >
              {weekdayLabels.map((lbl, idx) => (
                <span key={idx} className="h-3 leading-3">
                  {lbl}
                </span>
              ))}
            </div>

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
                    const daySummary =
                      cell.sessions > 0
                        ? `${cell.date}: ${t('usage.sessionsCount', { n: cell.sessions })}, ${formatTokenCount(cell.tokens)}, ${formatUsd(cell.costUsd)}`
                        : `${cell.date}: ${t('usage.activityEmptyDay')}`;
                    return (
                      <button
                        key={cell.date}
                        type="button"
                        role="gridcell"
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
                        style={{ backgroundColor: levelBackground(cell.level) }}
                        className={cn(
                          'size-3 rounded-[2.5px] transition-opacity outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-1 focus-visible:ring-offset-background',
                          cell.level === 0 &&
                            'ring-1 ring-border/45 ring-inset',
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
    </section>
  );
}
