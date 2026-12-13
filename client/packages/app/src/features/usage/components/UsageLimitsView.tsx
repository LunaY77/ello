import { Clock } from 'lucide-react';

import type { UsageReport } from '../model/usage-types';

import { useI18n } from '@/hooks/use-i18n';
import { HARNESS_UI_META } from '@/lib/composer';
import { formatTokenCount } from '@/utils/format';

function formatLimitUnit(
  unit: string | undefined,
  pick: (labels: { zh: string; en: string }) => string,
): string {
  if (!unit) return '';
  if (unit === 'concurrent_runs') {
    return pick({ zh: '并发任务', en: 'concurrent runs' });
  }
  if (unit === 'quota_percent') {
    return '%';
  }
  return unit;
}

export interface UsageLimitsViewProps {
  report: UsageReport;
}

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
          const pct = Math.min(100, Math.max(0, Math.round(limit.usedPercent)));
          const isQuotaPercent = limit.unit === 'quota_percent';
          const barColor = isQuotaPercent
            ? pct >= 90
              ? 'var(--destructive)'
              : pct >= 80
                ? 'var(--warning-dot)'
                : 'var(--success)'
            : pct >= 95
              ? 'var(--destructive)'
              : pct >= 80
                ? 'var(--hl-num)'
                : 'var(--primary)';
          const harnessLabel =
            limit.harness === null
              ? pick({ zh: '全局并发上限', en: 'Global concurrency limit' })
              : pick(HARNESS_UI_META[limit.harness].label);
          const localizedUnit = formatLimitUnit(limit.unit, pick);
          const usedDetailText = isQuotaPercent
            ? pick({
                zh: `已用 ${pct}% · 剩余 ${Math.max(0, 100 - pct)}%`,
                en: `Used ${pct}% · ${Math.max(0, 100 - pct)}% remaining`,
              })
            : typeof limit.used === 'number' && typeof limit.limit === 'number'
              ? `${formatTokenCount(limit.used)} / ${formatTokenCount(limit.limit)}${localizedUnit ? ` ${localizedUnit}` : ''}`
              : limit.usedDetail.replace(
                  /\bconcurrent_runs\b/g,
                  pick({ zh: '并发任务', en: 'concurrent runs' }),
                );

          return (
            <div key={limit.id} className="grid gap-2 py-4">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <span className="text-xs font-medium text-foreground">
                    {harnessLabel}
                  </span>
                  <span className="text-xs text-muted-foreground">
                    {limit.windowLabel}
                  </span>
                </div>
                <span className="inline-flex items-center gap-1 font-mono text-2xs text-muted-foreground tabular-nums">
                  <Clock aria-hidden className="size-3" />
                  {t('usage.limitResets', { when: limit.resetsIn })}
                </span>
              </div>

              <div className="grid gap-1.5">
                <div
                  role="progressbar"
                  aria-label={`${harnessLabel} ${limit.windowLabel}`}
                  aria-valuemin={0}
                  aria-valuemax={100}
                  aria-valuenow={pct}
                  className="h-1.5 w-full overflow-hidden rounded-full bg-muted"
                >
                  <div
                    style={{
                      transform: `scaleX(${(Math.min(100, Math.max(0, pct)) / 100).toFixed(4)})`,
                      backgroundColor: barColor,
                    }}
                    className="h-full w-full origin-left rounded-full transition-transform duration-[220ms] ease-[var(--ease-out)] motion-reduce:transition-none"
                  />
                </div>
                <div className="flex items-center justify-between text-2xs text-muted-foreground tabular-nums">
                  <span>{usedDetailText}</span>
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
