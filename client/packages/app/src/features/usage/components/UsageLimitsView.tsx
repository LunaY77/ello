import { Clock } from 'lucide-react';

import type { UsageReport } from '../model/usage-types';

import { useI18n } from '@/hooks/use-i18n';
import { HARNESSES } from '@/lib/api';

export interface UsageLimitsViewProps {
  report: UsageReport;
}

/** Usage 限额视角（对照 T3 Code Limits）：扁平克制的订阅配额窗口进度条；无订阅窗口时呈现干净留白空态。 */
export function UsageLimitsView({ report }: UsageLimitsViewProps) {
  const { t, pick } = useI18n();

  if (report.limits.length === 0) {
    return (
      <div className="py-2 text-xs text-muted-foreground">
        {t('usage.limitsEmpty')}
      </div>
    );
  }

  return (
    <section aria-label={t('usage.limitsHeader')} className="space-y-4">
      <h3 className="text-xs font-medium text-foreground">
        {t('usage.limitsHeader')}
      </h3>

      <div className="divide-y divide-border/60 border-t border-border/60">
        {report.limits.map((limit) => {
          const pct = limit.usedPercent;
          const barColor =
            pct >= 95
              ? 'var(--destructive)'
              : pct >= 80
                ? 'var(--hl-num)'
                : 'var(--primary)';
          const windowLabel = pick(limit.windowLabel);
          const usedDetail = pick(limit.usedDetail);
          const resetsIn = pick(limit.resetsIn);

          return (
            <div key={limit.id} className="grid gap-2 py-4">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <span className="text-xs font-medium text-foreground">
                    {pick(HARNESSES[limit.harness].label)}
                  </span>
                  <span className="text-xs text-muted-foreground">
                    {windowLabel}
                  </span>
                </div>
                <span className="inline-flex items-center gap-1 font-mono text-2xs text-muted-foreground tabular-nums">
                  <Clock aria-hidden className="size-3" />
                  {t('usage.limitResets', { when: resetsIn })}
                </span>
              </div>

              <div className="grid gap-1.5">
                <div
                  role="progressbar"
                  aria-label={`${pick(HARNESSES[limit.harness].label)} ${windowLabel}`}
                  aria-valuemin={0}
                  aria-valuemax={100}
                  aria-valuenow={pct}
                  className="h-1.5 w-full overflow-hidden rounded-full bg-muted"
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
            </div>
          );
        })}
      </div>
    </section>
  );
}
