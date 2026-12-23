import { useMemo } from 'react';

import type {
  UsageProviderItem,
  UsageTrendMetric,
} from './usage-section-types';
import {
  computeBarWidthPercent,
  computeTokenMixSegments,
  formatShare,
  formatTokenCount,
  formatUsd,
  sanitizeNonNegativeInt,
  usageHarnessColor,
} from './usage-view-helpers';

import { useRedesignI18n } from '@/components/layouts/redesign';
import { HARNESS_UI_META } from '@/lib/composer';

export interface UsageProviderMixCardProps {
  readonly providers: readonly UsageProviderItem[];
  readonly tokens: {
    readonly input: number;
    readonly output: number;
    readonly cacheRead: number;
    readonly cacheWrite: number;
    readonly total: number;
  };
  readonly metric: UsageTrendMetric;
}

/**
 * 按引擎分布占比条与 4 类真实整型 Token 构成条卡片。
 *
 * 数据口径：
 * - 上半区按当前趋势指标（`cost` 或 `tokens`）展示各引擎汇总与占比条；
 * - 下半区直接消费后端整型 `cacheRead` / `input` / `output` / `cacheWrite`，不编造分项费用权重。
 */
export function UsageProviderMixCard({
  providers,
  tokens,
  metric,
}: UsageProviderMixCardProps) {
  const { locale, t, pick } = useRedesignI18n();

  const sortedProviders = useMemo(
    () =>
      [...providers].sort((a, b) =>
        metric === 'cost' ? b.costUsd - a.costUsd : b.tokens - a.tokens,
      ),
    [providers, metric],
  );

  const tokenMixSegments = useMemo(
    () => computeTokenMixSegments(tokens),
    [tokens],
  );

  const providerTitle = pick({ zh: '按引擎分布', en: 'By provider' });
  const providerCountLabel =
    locale === 'en'
      ? `${sortedProviders.length} ${sortedProviders.length === 1 ? 'provider' : 'providers'}`
      : `${sortedProviders.length} 个引擎`;
  const tokenMixTitle = pick({ zh: 'Token 构成', en: 'Token mix' });

  const segmentLabel = (
    id: 'cacheRead' | 'input' | 'output' | 'cacheWrite',
  ): string => {
    switch (id) {
      case 'cacheRead':
        return t('usage.tokenCacheRead');
      case 'input':
        return t('usage.uncachedInput');
      case 'output':
        return t('usage.tokenOutput');
      case 'cacheWrite':
        return t('usage.tokenCacheWrite');
    }
  };

  return (
    <section
      aria-label={providerTitle}
      data-testid="usage-provider-mix-card"
      className="flex min-w-0 flex-col justify-between rounded-[var(--radius-lg)] border border-[var(--usage-inset-border)] bg-paper-inset px-[15px] py-[13px]"
    >
      <div>
        <div className="mb-2.5 flex items-baseline justify-between gap-2">
          <h2 className="text-sm font-semibold text-foreground">
            {providerTitle}
          </h2>
          <span className="shrink-0 font-mono text-2xs text-muted-foreground tabular-nums">
            {providerCountLabel}
          </span>
        </div>

        {sortedProviders.length === 0 ? (
          <p className="py-4 text-xs text-muted-foreground">
            {pick({ zh: '暂无引擎用量数据', en: 'No provider usage data' })}
          </p>
        ) : (
          <div className="flex flex-col gap-[9px]">
            {sortedProviders.map((prov) => {
              const share =
                metric === 'cost' ? prov.costShare : prov.tokenShare;
              const widthPct = computeBarWidthPercent(share, 2);
              const accent = usageHarnessColor(prov.harness);
              const safeSessions = sanitizeNonNegativeInt(prov.sessions);
              const sessionsCompact =
                locale === 'en' ? `${safeSessions} sess` : `${safeSessions} 次`;
              return (
                <div key={prov.harness} className="flex min-w-0 flex-col gap-1">
                  <div className="flex items-center justify-between gap-2 text-xs">
                    <div className="flex min-w-0 items-center gap-1.5">
                      <span
                        aria-hidden="true"
                        style={{ backgroundColor: accent }}
                        className="size-[6px] shrink-0 rounded-full"
                      />
                      <span className="truncate font-medium text-foreground">
                        {pick(HARNESS_UI_META[prov.harness].label)}
                      </span>
                      <span className="shrink-0 text-2xs text-muted-foreground tabular-nums">
                        {sessionsCompact}
                      </span>
                    </div>
                    <div className="flex shrink-0 items-baseline gap-1.5 font-mono text-2xs tabular-nums">
                      <span className="font-medium text-foreground">
                        {metric === 'cost'
                          ? formatUsd(prov.costUsd)
                          : formatTokenCount(prov.tokens)}
                      </span>
                      <span className="text-muted-foreground">
                        {formatShare(share)}
                      </span>
                    </div>
                  </div>
                  <div className="h-[3.5px] w-full overflow-hidden rounded-full bg-[var(--usage-track-bg)]">
                    <div
                      style={{
                        transform: `scaleX(${(widthPct / 100).toFixed(4)})`,
                        backgroundColor: accent,
                      }}
                      className="h-full w-full origin-left rounded-full transition-transform duration-[220ms] ease-[var(--ease-out)] motion-reduce:transition-none"
                    />
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </div>

      {/* 4 类真实整型 Token 构成条 */}
      <div className="mt-3 border-t border-[var(--usage-inset-border)] pt-[11px]">
        <div className="flex items-baseline justify-between gap-2">
          <h2 className="text-sm font-semibold text-foreground">
            {tokenMixTitle}
          </h2>
          <span className="shrink-0 font-mono text-2xs text-muted-foreground tabular-nums">
            {formatTokenCount(tokens.total)}
          </span>
        </div>

        <div
          role="img"
          aria-label={tokenMixTitle}
          className="mt-2 flex h-[6px] w-full gap-[1.5px] overflow-hidden rounded-full bg-[var(--usage-track-bg)]"
        >
          {tokenMixSegments.map((seg) =>
            seg.tokens > 0 ? (
              <div
                key={seg.id}
                style={{
                  width: `${seg.widthPercent.toFixed(2)}%`,
                  backgroundColor: seg.fillCssVar,
                }}
                title={`${segmentLabel(seg.id)}: ${formatTokenCount(seg.tokens)} (${formatShare(seg.ratio)})`}
                className="h-full first:rounded-l-full last:rounded-r-full"
              />
            ) : null,
          )}
        </div>

        <div className="mt-2 grid grid-cols-2 gap-x-3 gap-y-1 text-2xs text-muted-foreground">
          {tokenMixSegments.map((seg) => (
            <div key={seg.id} className="flex min-w-0 items-center gap-1.5">
              <span
                aria-hidden="true"
                style={{ backgroundColor: seg.fillCssVar }}
                className="size-[7px] shrink-0 rounded-[calc(var(--radius-xs)*0.4)]"
              />
              <span className="truncate">{segmentLabel(seg.id)}</span>
              <span className="ml-auto shrink-0 font-mono font-medium text-foreground tabular-nums">
                {formatTokenCount(seg.tokens)}
              </span>
            </div>
          ))}
        </div>
      </div>
    </section>
  );
}
