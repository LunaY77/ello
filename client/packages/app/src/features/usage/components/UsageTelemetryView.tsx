import { Bot, Cpu, Info, Sparkles, Terminal } from 'lucide-react';
import { useId, useMemo, useState } from 'react';

import {
  formatShare,
  formatTokenCount,
  formatUsd,
  harnessAccentVar,
} from '../model/usage-data';
import type { UsageBreakdownMode, UsageReport } from '../model/usage-types';

import { UsageActivityHeatmap } from './UsageActivityHeatmap';

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import type { HarnessId } from '@/lib/api';
import { HARNESS_UI_META } from '@/lib/composer';
import { cn } from '@/utils/cn';

export interface UsageTelemetryViewProps {
  mode: 'cost' | 'tokens';
  report: UsageReport;
}

const CHART_W = 460;
const CHART_H = 184;
const PAD_LEFT = 48;
const PAD_RIGHT = 10;
const PAD_TOP = 14;
const PAD_BOTTOM = 24;

function ProviderIcon({ harness }: { harness: HarnessId }) {
  switch (harness) {
    case 'agy':
      return (
        <Sparkles aria-hidden className="size-3.5 shrink-0 text-primary" />
      );
    case 'claude':
      return <Cpu aria-hidden className="size-3.5 shrink-0 text-hl-num" />;
    case 'codex':
      return (
        <Terminal aria-hidden className="size-3.5 shrink-0 text-foreground" />
      );
    case 'native':
      return <Bot aria-hidden className="size-3.5 shrink-0 text-success" />;
  }
}

interface Pt {
  x: number;
  y: number;
}

/** Catmull-Rom 转平滑三次贝塞尔路径（对照 T3 Code 柔和峰谷曲线）。 */
function buildSmoothCurve(points: readonly Pt[]): string {
  if (points.length === 0) return '';
  const first = points[0];
  if (!first) return '';
  if (points.length === 1)
    return `M ${first.x.toFixed(1)} ${first.y.toFixed(1)}`;

  const parts: string[] = [`M ${first.x.toFixed(1)} ${first.y.toFixed(1)}`];
  for (let i = 0; i < points.length - 1; i++) {
    const p0 = points[Math.max(0, i - 1)] ?? first;
    const p1 = points[i] ?? first;
    const p2 = points[i + 1] ?? p1;
    const p3 = points[Math.min(points.length - 1, i + 2)] ?? p2;

    const cp1x = p1.x + (p2.x - p0.x) / 6;
    const cp1y = Math.min(
      CHART_H - PAD_BOTTOM,
      Math.max(PAD_TOP, p1.y + (p2.y - p0.y) / 6),
    );
    const cp2x = p2.x - (p3.x - p1.x) / 6;
    const cp2y = Math.min(
      CHART_H - PAD_BOTTOM,
      Math.max(PAD_TOP, p2.y - (p3.y - p1.y) / 6),
    );

    parts.push(
      `C ${cp1x.toFixed(1)} ${cp1y.toFixed(1)}, ${cp2x.toFixed(1)} ${cp2y.toFixed(1)}, ${p2.x.toFixed(1)} ${p2.y.toFixed(1)}`,
    );
  }
  return parts.join(' ');
}

function buildSmoothArea(points: readonly Pt[]): string {
  if (points.length === 0) return '';
  const first = points[0];
  const last = points[points.length - 1];
  if (!first || !last) return '';
  const line = buildSmoothCurve(points);
  const baseY = CHART_H - PAD_BOTTOM;
  return `${line} L ${last.x.toFixed(1)} ${baseY.toFixed(1)} L ${first.x.toFixed(1)} ${baseY.toFixed(1)} Z`;
}

/** 像素级复刻 T3 Code Usage 主视图（Cost / Tokens 双模式共用骨架 + GitHub 风格活跃度热力图）。 */
export function UsageTelemetryView({ mode, report }: UsageTelemetryViewProps) {
  const { t, pick } = useI18n();
  const gradPrefix = useId();
  const [breakdownMode, setBreakdownMode] = useState<UsageBreakdownMode>('bot');
  const [hoveredDayIdx, setHoveredDayIdx] = useState<number | null>(null);

  const isCost = mode === 'cost';
  const isProviderBreakdown = report.breakdownDimension === 'provider';

  const sortedProviders = useMemo(
    () =>
      [...report.providers].sort((a, b) =>
        isCost ? b.costUsd - a.costUsd : b.tokens - a.tokens,
      ),
    [report.providers, isCost],
  );

  const sortedModels = useMemo(
    () =>
      [...report.models].sort((a, b) => {
        if (isCost) {
          if (b.costUsd !== a.costUsd) return b.costUsd - a.costUsd;
        }
        const tokA =
          a.inputTokens +
          a.outputTokens +
          a.cacheReadTokens +
          a.cacheWriteTokens;
        const tokB =
          b.inputTokens +
          b.outputTokens +
          b.cacheReadTokens +
          b.cacheWriteTokens;
        return tokB - tokA;
      }),
    [report.models, isCost],
  );

  const sortedByModel = useMemo(
    () =>
      [...(report.byModel ?? [])].sort((a, b) => {
        if (isCost && b.costUsd !== a.costUsd) {
          return b.costUsd - a.costUsd;
        }
        const tokA =
          a.inputTokens +
          a.outputTokens +
          a.cacheReadTokens +
          a.cacheWriteTokens;
        const tokB =
          b.inputTokens +
          b.outputTokens +
          b.cacheReadTokens +
          b.cacheWriteTokens;
        return tokB - tokA;
      }),
    [report.byModel, isCost],
  );

  const hasModelBreakdown = sortedByModel.length > 0;
  const activeBreakdownMode: UsageBreakdownMode =
    breakdownMode === 'model' && !hasModelBreakdown ? 'bot' : breakdownMode;

  // Chart geometry
  const usableW = CHART_W - PAD_LEFT - PAD_RIGHT;
  const usableH = CHART_H - PAD_TOP - PAD_BOTTOM;
  const pointCount = report.daily.length;
  const stepX = pointCount > 1 ? usableW / (pointCount - 1) : 0;

  const maxSeriesVal = useMemo(() => {
    let max = 0;
    for (const day of report.daily) {
      for (const prov of sortedProviders) {
        const val = isCost
          ? (day.costByHarness[prov.harness] ?? 0)
          : (day.tokensByHarness[prov.harness] ?? 0);
        if (val > max) max = val;
      }
    }
    return max > 0 ? max * 1.12 : 1;
  }, [report.daily, sortedProviders, isCost]);

  const series = useMemo(
    () =>
      sortedProviders.map((prov) => {
        const pts: Pt[] = report.daily.map((day, idx) => {
          const val = isCost
            ? (day.costByHarness[prov.harness] ?? 0)
            : (day.tokensByHarness[prov.harness] ?? 0);
          return {
            x: PAD_LEFT + idx * stepX,
            y: CHART_H - PAD_BOTTOM - (val / maxSeriesVal) * usableH,
          };
        });
        return {
          harness: prov.harness,
          color: harnessAccentVar(prov.harness),
          points: pts,
          linePath: buildSmoothCurve(pts),
          areaPath: buildSmoothArea(pts),
        };
      }),
    [sortedProviders, report.daily, isCost, stepX, maxSeriesVal, usableH],
  );

  const yTicks = [1, 2 / 3, 1 / 3, 0].map((frac) => ({
    y: CHART_H - PAD_BOTTOM - frac * usableH,
    label:
      frac === 0
        ? '0'
        : isCost
          ? formatUsd(maxSeriesVal * frac)
          : formatTokenCount(Math.round(maxSeriesVal * frac)),
  }));

  const xTickIndices = useMemo(() => {
    if (pointCount === 0) return [];
    if (pointCount === 1) return [0];
    if (pointCount === 2) return [0, 1];
    return [0, Math.floor((pointCount - 1) / 2), pointCount - 1];
  }, [pointCount]);

  const activeDay =
    hoveredDayIdx !== null ? (report.daily[hoveredDayIdx] ?? null) : null;

  // Segmented bar items: use real backend provider cost share when netSpendUsd > 0,
  // or real integer token counts (NEVER client-fabricated per-token-type USD weights).
  const providerCostTotal =
    sortedProviders.reduce((sum, prov) => sum + prov.costUsd, 0) || 1;
  const showProviderCostBar =
    isCost && sortedProviders.length > 0 && report.netSpendUsd > 0;
  const tokenBarTotal = report.tokens.total || 1;
  const barSectionTitle = showProviderCostBar
    ? t('usage.costByProvider')
    : t('usage.tokensByType');

  const barSegments = showProviderCostBar
    ? sortedProviders.map((prov) => ({
        id: prov.harness,
        label: pick(HARNESS_UI_META[prov.harness].label),
        valueText: formatUsd(prov.costUsd),
        ratio: prov.costUsd / providerCostTotal,
        fill: harnessAccentVar(prov.harness),
      }))
    : [
        {
          id: 'input',
          label: t('usage.tokenInput'),
          valueText: formatTokenCount(report.tokens.input),
          ratio: report.tokens.input / tokenBarTotal,
          fill: 'color-mix(in srgb, var(--foreground) 58%, var(--background))',
        },
        {
          id: 'cacheRead',
          label: t('usage.tokenCacheRead'),
          valueText: formatTokenCount(report.tokens.cacheRead),
          ratio: report.tokens.cacheRead / tokenBarTotal,
          fill: 'color-mix(in srgb, var(--foreground) 32%, var(--background))',
        },
        {
          id: 'cacheWrite',
          label: t('usage.tokenCacheWrite'),
          valueText: formatTokenCount(report.tokens.cacheWrite),
          ratio: report.tokens.cacheWrite / tokenBarTotal,
          fill: 'color-mix(in srgb, var(--foreground) 44%, var(--background))',
        },
        {
          id: 'output',
          label: t('usage.tokenOutput'),
          valueText: formatTokenCount(report.tokens.output),
          ratio: report.tokens.output / tokenBarTotal,
          fill: 'var(--foreground)',
        },
      ];

  const dayRowsDesc = useMemo(
    () => [...report.daily].reverse(),
    [report.daily],
  );

  return (
    <div className="space-y-8">
      {/* 1. Hero Two-Column: Big Metric + Frameless Provider List | Smooth Daily Curve */}
      <div className="grid grid-cols-1 items-start gap-8 md:grid-cols-[minmax(0,38%)_minmax(0,62%)]">
        {/* Left: Hero figure + sessions + frameless providers */}
        <div className="min-w-0">
          <div className="text-[32px] leading-none font-semibold tracking-tight text-foreground tabular-nums">
            {isCost
              ? formatUsd(report.netSpendUsd)
              : formatTokenCount(report.tokens.total)}
          </div>
          <div className="mt-2 flex items-center gap-1.5 text-xs text-muted-foreground tabular-nums">
            <span>{t('usage.sessionsCount', { n: report.totalSessions })}</span>
            {isCost ? (
              <>
                <span aria-hidden>·</span>
                <span>{t('usage.apiEstimate')}</span>
                <Tooltip>
                  <TooltipTrigger asChild>
                    <button
                      type="button"
                      aria-label={t('usage.apiEstimate')}
                      className="inline-flex items-center text-muted-foreground transition-colors hover:text-foreground"
                    >
                      <Info aria-hidden className="size-3" />
                    </button>
                  </TooltipTrigger>
                  <TooltipContent side="bottom" className="max-w-60">
                    {t('usage.apiEstimateTip')}
                  </TooltipContent>
                </Tooltip>
              </>
            ) : null}
          </div>

          <div className="mt-6 space-y-4">
            {sortedProviders.map((prov) => (
              <div key={prov.harness} className="min-w-0">
                <div className="flex items-center justify-between gap-2 text-xs">
                  <div className="flex min-w-0 items-center gap-1.5">
                    <span
                      aria-hidden
                      style={{
                        backgroundColor: harnessAccentVar(prov.harness),
                      }}
                      className="size-1.5 shrink-0 rounded-full"
                    />
                    <ProviderIcon harness={prov.harness} />
                    <span className="truncate font-medium text-foreground">
                      {pick(HARNESS_UI_META[prov.harness].label)}
                    </span>
                    <span className="shrink-0 text-2xs text-muted-foreground tabular-nums">
                      {t('usage.sessionsCount', { n: prov.sessions })}
                    </span>
                  </div>
                  <span className="shrink-0 font-mono text-xs font-medium text-foreground tabular-nums">
                    {isCost
                      ? formatUsd(prov.costUsd)
                      : formatTokenCount(prov.tokens)}
                  </span>
                </div>
                <div className="mt-0.5 pl-4 text-2xs text-muted-foreground tabular-nums">
                  {isCost
                    ? `${t('usage.ofCost', { rate: formatShare(prov.costShare) })} · ${t('usage.tokensSuffix', { n: formatTokenCount(prov.tokens) })}`
                    : `${t('usage.ofTokens', { rate: formatShare(prov.tokenShare) })} · ${formatUsd(prov.costUsd)}`}
                </div>
              </div>
            ))}
          </div>
        </div>

        {/* Right: Smooth multi-provider daily area chart */}
        <div className="min-w-0">
          <div className="mb-2 flex items-center justify-between gap-2">
            <h3 className="text-xs font-medium text-foreground">
              {isCost ? t('usage.dailyCost') : t('usage.dailyTokens')}
            </h3>
            {activeDay ? (
              <span className="font-mono text-2xs text-muted-foreground tabular-nums">
                {activeDay.label}
                {' · '}
                {isCost
                  ? formatUsd(activeDay.costUsd)
                  : formatTokenCount(activeDay.tokens)}
              </span>
            ) : null}
          </div>

          <div
            className="relative"
            onMouseLeave={() => {
              setHoveredDayIdx(null);
            }}
          >
            <svg
              role="img"
              aria-label={
                isCost ? t('usage.dailyCost') : t('usage.dailyTokens')
              }
              viewBox={`0 0 ${CHART_W} ${CHART_H}`}
              className="h-44 w-full overflow-visible"
            >
              <defs>
                {series.map((s) => (
                  <linearGradient
                    key={s.harness}
                    id={`${gradPrefix}-${s.harness}`}
                    x1="0"
                    y1="0"
                    x2="0"
                    y2="1"
                  >
                    <stop offset="0%" stopColor={s.color} stopOpacity={0.22} />
                    <stop offset="100%" stopColor={s.color} stopOpacity={0} />
                  </linearGradient>
                ))}
              </defs>

              {/* Y-axis ticks & whisper-thin horizontal gridlines */}
              {yTicks.map((tick, i) => (
                <g key={i}>
                  <line
                    x1={PAD_LEFT}
                    x2={CHART_W - PAD_RIGHT}
                    y1={tick.y}
                    y2={tick.y}
                    stroke="var(--border)"
                    strokeOpacity={0.6}
                    strokeWidth={1}
                  />
                  <text
                    x={PAD_LEFT - 8}
                    y={tick.y + 3}
                    textAnchor="end"
                    fill="var(--muted-foreground)"
                    fontSize={9.5}
                    fontFamily="var(--font-mono)"
                  >
                    {tick.label}
                  </text>
                </g>
              ))}

              {/* Smooth provider area & curve */}
              {series.map((s) => (
                <g key={s.harness}>
                  <path
                    d={s.areaPath}
                    fill={`url(#${gradPrefix}-${s.harness})`}
                  />
                  <path
                    d={s.linePath}
                    fill="none"
                    stroke={s.color}
                    strokeWidth={1.6}
                    strokeLinecap="round"
                    strokeLinejoin="round"
                  />
                </g>
              ))}

              {/* Hover crosshair & active dots */}
              {hoveredDayIdx !== null && activeDay ? (
                <g>
                  <line
                    x1={PAD_LEFT + hoveredDayIdx * stepX}
                    x2={PAD_LEFT + hoveredDayIdx * stepX}
                    y1={PAD_TOP}
                    y2={CHART_H - PAD_BOTTOM}
                    stroke="var(--border)"
                    strokeDasharray="2 2"
                    strokeWidth={1}
                  />
                  {series.map((s) => {
                    const pt = s.points[hoveredDayIdx];
                    if (!pt) return null;
                    return (
                      <circle
                        key={s.harness}
                        cx={pt.x}
                        cy={pt.y}
                        r={3}
                        fill={s.color}
                        stroke="var(--background)"
                        strokeWidth={1.5}
                      />
                    );
                  })}
                </g>
              ) : null}

              {/* Invisible interactive vertical hover hit zones */}
              {report.daily.map((day, idx) => {
                const colW =
                  pointCount > 1 ? usableW / (pointCount - 1) : usableW;
                const x = Math.max(PAD_LEFT, PAD_LEFT + idx * stepX - colW / 2);
                return (
                  <rect
                    key={day.date}
                    x={x}
                    y={PAD_TOP}
                    width={Math.max(12, colW)}
                    height={usableH}
                    fill="transparent"
                    onMouseEnter={() => {
                      setHoveredDayIdx(idx);
                    }}
                  />
                );
              })}

              {/* X-axis start / middle / end ticks */}
              {xTickIndices.map((idx) => {
                const pt = report.daily[idx];
                if (!pt) return null;
                const anchor =
                  idx === 0
                    ? 'start'
                    : idx === pointCount - 1
                      ? 'end'
                      : 'middle';
                return (
                  <text
                    key={pt.date}
                    x={PAD_LEFT + idx * stepX}
                    y={CHART_H - 6}
                    textAnchor={anchor}
                    fill="var(--muted-foreground)"
                    fontSize={9.5}
                    fontFamily="var(--font-mono)"
                  >
                    {pt.label}
                  </text>
                );
              })}
            </svg>
          </div>
        </div>
      </div>

      {/* 2. GitHub-Style Contribution Activity Heatmap */}
      <UsageActivityHeatmap calendar={report.activity} />

      {/* 3. Flat Totals Strip (5 equal columns, zero boxed cards) */}
      <section aria-label={t('usage.totals')}>
        <h3 className="mb-3 text-xs font-medium text-foreground">
          {t('usage.totals')}
        </h3>
        <div className="grid grid-cols-2 gap-x-6 gap-y-3 sm:grid-cols-5">
          <div>
            <div className="text-2xs text-muted-foreground">
              {t('usage.processedTokens')}
            </div>
            <div className="mt-1 font-mono text-sm font-semibold text-foreground tabular-nums">
              {formatTokenCount(report.tokens.total)}
            </div>
          </div>
          <div>
            <div className="text-2xs text-muted-foreground">
              {t('usage.cachedInput')}
            </div>
            <div className="mt-1 font-mono text-sm font-semibold text-foreground tabular-nums">
              {formatTokenCount(report.tokens.cacheRead)}
            </div>
          </div>
          <div>
            <div className="text-2xs text-muted-foreground">
              {t('usage.uncachedInput')}
            </div>
            <div className="mt-1 font-mono text-sm font-semibold text-foreground tabular-nums">
              {formatTokenCount(report.tokens.input)}
            </div>
          </div>
          <div>
            <div className="text-2xs text-muted-foreground">
              {t('usage.tokenOutput')}
            </div>
            <div className="mt-1 font-mono text-sm font-semibold text-foreground tabular-nums">
              {formatTokenCount(report.tokens.output)}
            </div>
          </div>
          <div>
            <div className="text-2xs text-muted-foreground">
              {t('usage.cacheSavings')}
            </div>
            <div className="mt-1 font-mono text-sm font-semibold text-success tabular-nums">
              {formatUsd(report.cacheSavingsUsd)}
            </div>
          </div>
        </div>
      </section>

      {/* 4. Slim Segmented Bar (Real provider reference cost / Tokens by type) */}
      <section aria-label={barSectionTitle}>
        <h3 className="mb-2.5 text-xs font-medium text-foreground">
          {barSectionTitle}
        </h3>
        <div
          role="img"
          aria-label={barSectionTitle}
          className="flex h-2 w-full gap-px overflow-hidden rounded-full bg-muted"
        >
          {barSegments.map((seg) => (
            <div
              key={seg.id}
              style={{
                width: `${Math.max(seg.ratio * 100, seg.ratio > 0 ? 1.5 : 0)}%`,
                backgroundColor: seg.fill,
              }}
              className="h-full first:rounded-l-full last:rounded-r-full"
              title={`${seg.label}: ${seg.valueText}`}
            />
          ))}
        </div>
        <div className="mt-2.5 flex flex-wrap items-center gap-x-5 gap-y-1.5 text-2xs text-muted-foreground tabular-nums">
          {barSegments.map((seg) => (
            <span key={seg.id} className="inline-flex items-center gap-1.5">
              <span
                aria-hidden
                style={{ backgroundColor: seg.fill }}
                className="size-2 shrink-0 rounded-[2px]"
              />
              <span>{seg.label}</span>
              <span className="font-mono font-medium text-foreground">
                {seg.valueText}
              </span>
            </span>
          ))}
        </div>
      </section>

      {/* 5. Breakdown Ranking Table with Bot (or Provider) | Day toggle & inline proportional share bar */}
      <section aria-label={t('usage.breakdown')}>
        <div className="mb-3 flex items-center justify-between gap-2">
          <h3 className="text-xs font-medium text-foreground">
            {t('usage.breakdown')}
          </h3>
          <div
            role="group"
            aria-label={t('usage.breakdown')}
            className="inline-flex h-7 items-center rounded-md border border-border bg-muted/40 p-0.5 text-2xs"
          >
            <button
              type="button"
              aria-pressed={activeBreakdownMode === 'bot'}
              onClick={() => {
                setBreakdownMode('bot');
              }}
              className={cn(
                'h-6 rounded-sm px-2.5 font-medium transition-colors',
                activeBreakdownMode === 'bot'
                  ? 'bg-background text-foreground shadow-xs'
                  : 'text-muted-foreground hover:text-foreground',
              )}
            >
              {isProviderBreakdown
                ? t('usage.breakdownProvider')
                : t('usage.breakdownBot')}
            </button>
            {hasModelBreakdown ? (
              <button
                type="button"
                data-testid="usage-breakdown-model"
                aria-pressed={activeBreakdownMode === 'model'}
                onClick={() => {
                  setBreakdownMode('model');
                }}
                className={cn(
                  'h-6 rounded-sm px-2.5 font-medium transition-colors',
                  activeBreakdownMode === 'model'
                    ? 'bg-background text-foreground shadow-xs'
                    : 'text-muted-foreground hover:text-foreground',
                )}
              >
                {t('usage.breakdownModel')}
              </button>
            ) : null}
            <button
              type="button"
              aria-pressed={activeBreakdownMode === 'day'}
              onClick={() => {
                setBreakdownMode('day');
              }}
              className={cn(
                'h-6 rounded-sm px-2.5 font-medium transition-colors',
                activeBreakdownMode === 'day'
                  ? 'bg-background text-foreground shadow-xs'
                  : 'text-muted-foreground hover:text-foreground',
              )}
            >
              {t('usage.breakdownDay')}
            </button>
          </div>
        </div>

        <div className="overflow-x-auto">
          <table className="w-full border-collapse text-left text-xs">
            <thead>
              <tr className="border-b border-border/70 text-2xs text-muted-foreground">
                <th className="w-8 py-2 pr-2 font-normal">#</th>
                <th className="py-2 pr-3 font-normal">
                  {activeBreakdownMode === 'model'
                    ? t('usage.colModel')
                    : activeBreakdownMode === 'bot'
                      ? isProviderBreakdown
                        ? t('usage.colProvider')
                        : t('usage.colBot')
                      : t('usage.colDay')}
                </th>
                <th className="py-2 pl-3 text-right font-normal">
                  {t('usage.colCost')}
                </th>
                <th className="py-2 pl-4 text-right font-normal">
                  {t('usage.colShare')}
                </th>
                <th className="py-2 pl-4 text-right font-normal">
                  {t('usage.colTokens')}
                </th>
              </tr>
            </thead>
            <tbody className="divide-y divide-border/50">
              {activeBreakdownMode !== 'day'
                ? (activeBreakdownMode === 'model'
                    ? sortedByModel
                    : sortedModels
                  ).map((row, idx) => {
                    const rowTokens =
                      row.inputTokens +
                      row.outputTokens +
                      row.cacheReadTokens +
                      row.cacheWriteTokens;
                    const share = isCost
                      ? report.netSpendUsd > 0
                        ? row.costUsd / report.netSpendUsd
                        : 0
                      : report.tokens.total > 0
                        ? rowTokens / report.tokens.total
                        : 0;
                    const barWidthPct = Math.min(
                      100,
                      Math.max(share > 0 ? 3 : 0, Math.round(share * 100)),
                    );

                    return (
                      <tr key={row.id} className="hover:bg-accent/25">
                        <td className="py-2.5 pr-2 align-top font-mono text-2xs text-muted-foreground tabular-nums">
                          {idx + 1}
                        </td>
                        <td className="max-w-[340px] py-2.5 pr-3">
                          <div className="flex min-w-0 items-center gap-2">
                            <ProviderIcon harness={row.harness} />
                            <span className="truncate font-mono text-xs text-foreground">
                              {row.model}
                            </span>
                          </div>
                          {barWidthPct > 0 ? (
                            <div className="mt-1.5 h-[2px] w-full max-w-[240px] overflow-hidden rounded-full bg-transparent">
                              <div
                                style={{
                                  width: `${barWidthPct}%`,
                                  backgroundColor: harnessAccentVar(
                                    row.harness,
                                  ),
                                }}
                                className="h-full rounded-full"
                              />
                            </div>
                          ) : null}
                        </td>
                        <td className="py-2.5 pl-3 text-right align-top font-mono tabular-nums">
                          {row.unpriced ? (
                            <span className="text-muted-foreground">
                              {t('usage.unpriced')}
                            </span>
                          ) : (
                            <span className="font-medium text-foreground">
                              {formatUsd(row.costUsd)}
                            </span>
                          )}
                        </td>
                        <td className="py-2.5 pl-4 text-right align-top font-mono text-muted-foreground tabular-nums">
                          {row.unpriced && isCost ? '' : formatShare(share)}
                        </td>
                        <td className="py-2.5 pl-4 text-right align-top font-mono text-muted-foreground tabular-nums">
                          {formatTokenCount(rowTokens)}
                        </td>
                      </tr>
                    );
                  })
                : dayRowsDesc.map((day, idx) => {
                    const share = isCost
                      ? report.netSpendUsd > 0
                        ? day.costUsd / report.netSpendUsd
                        : 0
                      : report.tokens.total > 0
                        ? day.tokens / report.tokens.total
                        : 0;
                    const barWidthPct = Math.min(
                      100,
                      Math.max(share > 0 ? 3 : 0, Math.round(share * 100)),
                    );

                    return (
                      <tr key={day.date} className="hover:bg-accent/25">
                        <td className="py-2.5 pr-2 align-top font-mono text-2xs text-muted-foreground tabular-nums">
                          {idx + 1}
                        </td>
                        <td className="py-2.5 pr-3">
                          <div className="font-mono text-xs text-foreground">
                            {day.date}
                          </div>
                          {barWidthPct > 0 ? (
                            <div className="mt-1.5 h-[2px] w-full max-w-[240px] overflow-hidden rounded-full bg-transparent">
                              <div
                                style={{
                                  width: `${barWidthPct}%`,
                                  backgroundColor: 'var(--primary)',
                                }}
                                className="h-full rounded-full"
                              />
                            </div>
                          ) : null}
                        </td>
                        <td className="py-2.5 pl-3 text-right align-top font-mono font-medium text-foreground tabular-nums">
                          {formatUsd(day.costUsd)}
                        </td>
                        <td className="py-2.5 pl-4 text-right align-top font-mono text-muted-foreground tabular-nums">
                          {formatShare(share)}
                        </td>
                        <td className="py-2.5 pl-4 text-right align-top font-mono text-muted-foreground tabular-nums">
                          {formatTokenCount(day.tokens)}
                        </td>
                      </tr>
                    );
                  })}
            </tbody>
          </table>
        </div>
      </section>
    </div>
  );
}
