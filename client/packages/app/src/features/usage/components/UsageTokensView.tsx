import { formatPercent, formatTokenCount } from '../model/usage-data';
import type { UsageReport } from '../model/usage-types';

import { useI18n } from '@/hooks/use-i18n';

export interface UsageTokensViewProps {
  report: UsageReport;
}

/** Usage Tokens 视角：Input / Output / Cache read / Cache write 四分色占比条与分模型明细表。 */
export function UsageTokensView({ report }: UsageTokensViewProps) {
  const { t } = useI18n();
  const total = report.tokens.total || 1;

  const categories = [
    {
      id: 'cacheRead',
      label: t('usage.tokenCacheRead'),
      count: report.tokens.cacheRead,
      ratio: report.tokens.cacheRead / total,
      tokenVar: 'var(--success)',
      marker: '●',
    },
    {
      id: 'input',
      label: t('usage.tokenInput'),
      count: report.tokens.input,
      ratio: report.tokens.input / total,
      tokenVar: 'var(--primary)',
      marker: '■',
    },
    {
      id: 'cacheWrite',
      label: t('usage.tokenCacheWrite'),
      count: report.tokens.cacheWrite,
      ratio: report.tokens.cacheWrite / total,
      tokenVar: 'var(--hl-cls)',
      marker: '◆',
    },
    {
      id: 'output',
      label: t('usage.tokenOutput'),
      count: report.tokens.output,
      ratio: report.tokens.output / total,
      tokenVar: 'var(--running)',
      marker: '▲',
    },
  ] as const;

  return (
    <div className="grid gap-4">
      {/* 4-Category Proportional Stacked Bar */}
      <div className="rounded-lg border border-border bg-card p-4">
        <div className="mb-2 flex items-baseline justify-between gap-2">
          <h3 className="text-xs font-semibold text-foreground">
            {t('usage.tokenMix')}
          </h3>
          <span className="font-mono text-sm font-semibold text-foreground tabular-nums">
            {formatTokenCount(report.tokens.total)}
          </span>
        </div>

        <div
          role="img"
          aria-label={t('usage.tokenMix')}
          className="flex h-3 w-full overflow-hidden rounded-full bg-muted"
        >
          {categories.map((cat) => (
            <div
              key={cat.id}
              style={{
                width: `${Math.max(cat.ratio * 100, cat.count > 0 ? 1.5 : 0)}%`,
                backgroundColor: cat.tokenVar,
              }}
              className="h-full border-r border-card last:border-r-0"
              title={`${cat.label}: ${formatTokenCount(cat.count)} (${formatPercent(cat.ratio)})`}
            />
          ))}
        </div>

        {/* 4 Category Cards (label + distinct shape + count + share) */}
        <div className="mt-3.5 grid gap-2.5 sm:grid-cols-4">
          {categories.map((cat) => (
            <div
              key={cat.id}
              className="rounded-md border border-border bg-background/60 px-2.5 py-2"
            >
              <div className="flex items-center gap-1.5 text-2xs text-muted-foreground">
                <span
                  aria-hidden
                  style={{ color: cat.tokenVar }}
                  className="text-xs leading-none"
                >
                  {cat.marker}
                </span>
                <span className="truncate">{cat.label}</span>
              </div>
              <div className="mt-1 font-mono text-sm font-semibold text-foreground tabular-nums">
                {formatTokenCount(cat.count)}
              </div>
              <div className="font-mono text-2xs text-muted-foreground tabular-nums">
                {formatPercent(cat.ratio)}
              </div>
            </div>
          ))}
        </div>
      </div>

      {/* Detailed 4-category table by model */}
      <div className="overflow-x-auto rounded-lg border border-border bg-card">
        <table className="w-full border-collapse text-left text-xs">
          <thead>
            <tr className="border-b border-border bg-muted/40 text-muted-foreground">
              <th className="px-3 py-2 font-medium">{t('usage.colModel')}</th>
              <th className="px-3 py-2 text-right font-medium">
                {t('usage.tokenInput')}
              </th>
              <th className="px-3 py-2 text-right font-medium">
                {t('usage.tokenOutput')}
              </th>
              <th className="px-3 py-2 text-right font-medium">
                {t('usage.tokenCacheRead')}
              </th>
              <th className="px-3 py-2 text-right font-medium">
                {t('usage.tokenCacheWrite')}
              </th>
            </tr>
          </thead>
          <tbody className="divide-y divide-border">
            {report.models.map((row) => (
              <tr key={row.id} className="hover:bg-accent/30">
                <td className="max-w-52 truncate px-3 py-2 font-mono font-medium text-foreground">
                  {row.model}
                </td>
                <td className="px-3 py-2 text-right font-mono text-foreground tabular-nums">
                  {formatTokenCount(row.inputTokens)}
                </td>
                <td className="px-3 py-2 text-right font-mono text-foreground tabular-nums">
                  {formatTokenCount(row.outputTokens)}
                </td>
                <td className="px-3 py-2 text-right font-mono font-medium text-success tabular-nums">
                  {formatTokenCount(row.cacheReadTokens)}
                </td>
                <td className="px-3 py-2 text-right font-mono text-muted-foreground tabular-nums">
                  {formatTokenCount(row.cacheWriteTokens)}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}
