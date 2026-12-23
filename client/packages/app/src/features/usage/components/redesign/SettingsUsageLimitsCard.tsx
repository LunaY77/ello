import {
  formatLimitWindowLabel,
  formatTokenCount,
  limitToneBarCssVar,
  resolveLimitTone,
  sanitizeNonNegativeNumber,
} from './settings-usage-helpers';
import type { SettingsUsageLimitItem } from './settings-usage-types';

import { useRedesignI18n } from '@/components/layouts/redesign';
import { HARNESS_UI_META } from '@/lib/composer';
import { cn } from '@/utils/cn';

export interface SettingsUsageLimitsCardProps {
  readonly limits: readonly SettingsUsageLimitItem[];
}

/**
 * 第 4 层右卡：并发与订阅限额（直接消费 `GET /v1/usage` `limits`）。
 *
 * 视觉红线：
 * - 进度条仅使用 `5px` 细轨与 GPU `scaleX` 过渡（零大面积琥珀铺底）；
 * - 暗色进度轨道走 `--usage-track-bg` 防融边；
 * - `80–89%` 使用 `--warning-dot` 进度条与 `--warning` 数值文字，`>=90%` 使用 `--destructive`。
 */
export function SettingsUsageLimitsCard({
  limits,
}: SettingsUsageLimitsCardProps) {
  const { locale, t, pick } = useRedesignI18n();
  const cardTitle = pick({ zh: '并发与订阅限额', en: 'Concurrency & limits' });

  return (
    <section
      aria-label={cardTitle}
      data-testid="settings-usage-limits-card"
      className="flex min-w-0 flex-col rounded-[11px] border border-[var(--usage-inset-border)] bg-paper-inset px-[15px] py-[13px]"
    >
      <div className="mb-2.5 flex items-baseline justify-between gap-2">
        <h2 className="text-[12.5px] font-semibold text-foreground">
          {cardTitle}
        </h2>
      </div>

      {limits.length === 0 ? (
        <p
          data-testid="settings-usage-limits-empty"
          className="py-3 text-[12px] text-muted-foreground"
        >
          {t('usage.limitsEmpty')}
        </p>
      ) : (
        <div className="flex flex-col gap-[11px]">
          {limits.map((item) => {
            const pct = Math.min(
              100,
              Math.max(
                0,
                Math.round(sanitizeNonNegativeNumber(item.usedPercent)),
              ),
            );
            const tone = resolveLimitTone(item);
            const barColor = limitToneBarCssVar(tone);
            const isQuotaPercent = item.unit === 'quota_percent';
            const isConcurrentRuns = item.unit === 'concurrent_runs';

            const titleText =
              item.harness === null
                ? pick({ zh: '全局并发上限', en: 'Global concurrency limit' })
                : pick(HARNESS_UI_META[item.harness].label);

            const formattedWindowLabel = formatLimitWindowLabel(
              item,
              titleText,
              locale,
            );
            const showWindowLabel = formattedWindowLabel.length > 0;

            const resetText =
              isConcurrentRuns && (!item.resetsIn || item.resetsIn === '—')
                ? pick({ zh: '实时槽位', en: 'Live slots' })
                : t('usage.limitResets', { when: item.resetsIn || '—' });

            const localizedUnit = isConcurrentRuns
              ? pick({ zh: '并发任务', en: 'concurrent runs' })
              : isQuotaPercent
                ? '%'
                : item.unit;

            const detailText = isQuotaPercent
              ? pick({
                  zh: `已用 ${pct}% · 剩余 ${Math.max(0, 100 - pct)}%`,
                  en: `Used ${pct}% · ${Math.max(0, 100 - pct)}% remaining`,
                })
              : `${formatTokenCount(item.used)} / ${formatTokenCount(item.limit)}${localizedUnit ? ` ${localizedUnit}` : ''}`;

            const ariaBarLabel = showWindowLabel
              ? `${titleText} ${formattedWindowLabel}`
              : titleText;

            return (
              <div
                key={item.id}
                data-testid={`settings-usage-limit-${item.id}`}
                className="flex min-w-0 flex-col gap-[5px]"
              >
                <div className="flex items-baseline justify-between gap-2 text-[12px]">
                  <div className="min-w-0 truncate">
                    <span className="font-medium text-foreground">
                      {titleText}
                    </span>
                    {showWindowLabel ? (
                      <span className="ml-1 text-[11px] text-muted-foreground">
                        {formattedWindowLabel}
                      </span>
                    ) : null}
                  </div>
                  <span className="shrink-0 font-mono text-[10.5px] whitespace-nowrap text-muted-foreground tabular-nums">
                    {resetText}
                  </span>
                </div>

                <div
                  role="progressbar"
                  aria-label={ariaBarLabel}
                  aria-valuemin={0}
                  aria-valuemax={100}
                  aria-valuenow={pct}
                  className="h-[5px] w-full overflow-hidden rounded-full bg-[var(--usage-track-bg)]"
                >
                  <div
                    style={{
                      transform: `scaleX(${(pct / 100).toFixed(4)})`,
                      backgroundColor: barColor,
                    }}
                    className="h-full w-full origin-left rounded-full transition-transform duration-[220ms] ease-[var(--ease-out)] motion-reduce:transition-none"
                  />
                </div>

                <div className="flex items-center justify-between gap-2 text-[11px] text-muted-foreground tabular-nums">
                  <span className="truncate">{detailText}</span>
                  <span
                    className={cn(
                      'shrink-0 font-mono font-semibold',
                      tone === 'warning'
                        ? 'text-warning'
                        : tone === 'destructive'
                          ? 'text-destructive'
                          : 'text-foreground',
                    )}
                  >
                    {pct}%
                  </span>
                </div>
              </div>
            );
          })}
        </div>
      )}
    </section>
  );
}
