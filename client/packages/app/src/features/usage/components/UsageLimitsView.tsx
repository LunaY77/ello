import { Clock, Gauge } from 'lucide-react';

import type { UsageReport } from '../model/usage-types';

import { useI18n } from '@/hooks/use-i18n';
import { HARNESSES } from '@/lib/api';

export interface UsageLimitsViewProps {
  report: UsageReport;
}

/** Usage 限额视角：按 Harness 展示实时订阅配额窗口水位、倒计时与按量计费透明提示。 */
export function UsageLimitsView({ report }: UsageLimitsViewProps) {
  const { t, pick } = useI18n();

  return (
    <div className="grid gap-3">
      <div className="flex items-center gap-2 text-xs font-semibold text-foreground">
        <Gauge aria-hidden className="size-3.5 text-muted-foreground" />
        <h3>{t('usage.limitsHeader')}</h3>
      </div>

      <div className="divide-y divide-border overflow-hidden rounded-lg border border-border bg-card">
        {report.limits.map((limit) => {
          const pct = limit.usedPercent;
          const barColor =
            pct === null
              ? 'var(--muted-foreground)'
              : pct >= 95
                ? 'var(--destructive)'
                : pct >= 80
                  ? 'var(--hl-num)'
                  : 'var(--primary)';

          const windowLabel = pick(limit.windowLabel);
          const usedDetail = pick(limit.usedDetail);
          const resetsIn = limit.resetsIn ? pick(limit.resetsIn) : null;

          return (
            <div key={limit.id} className="grid gap-2 px-3.5 py-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <span className="text-sm font-medium text-foreground">
                    {pick(HARNESSES[limit.harness].label)}
                  </span>
                  <span className="text-xs text-muted-foreground">
                    {windowLabel}
                  </span>
                </div>
                {resetsIn ? (
                  <span className="inline-flex items-center gap-1 font-mono text-2xs text-muted-foreground tabular-nums">
                    <Clock aria-hidden className="size-3" />
                    {t('usage.limitResets', { when: resetsIn })}
                  </span>
                ) : (
                  <span className="text-2xs text-muted-foreground">
                    {t('usage.limitUnlimited')}
                  </span>
                )}
              </div>

              {pct !== null ? (
                <div className="grid gap-1">
                  <div
                    role="progressbar"
                    aria-label={`${pick(HARNESSES[limit.harness].label)} ${windowLabel}`}
                    aria-valuemin={0}
                    aria-valuemax={100}
                    aria-valuenow={pct}
                    className="h-2 w-full overflow-hidden rounded-full bg-muted"
                  >
                    <div
                      style={{
                        width: `${Math.min(100, Math.max(0, pct))}%`,
                        backgroundColor: barColor,
                      }}
                      className="h-full rounded-full transition-[width] duration-200 ease-out"
                    />
                  </div>
                  <div className="flex items-center justify-between text-2xs text-muted-foreground tabular-nums">
                    <span>{usedDetail}</span>
                    <span className="font-mono font-medium text-foreground">
                      {pct}%
                    </span>
                  </div>
                </div>
              ) : (
                <p className="text-xs text-muted-foreground">{usedDetail}</p>
              )}
            </div>
          );
        })}
      </div>
    </div>
  );
}
