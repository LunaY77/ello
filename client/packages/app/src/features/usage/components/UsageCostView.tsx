import { Sparkles } from 'lucide-react';
import { useState } from 'react';

import {
  formatPercent,
  formatTokenCount,
  formatUsd,
} from '../model/usage-data';
import type { UsageReport } from '../model/usage-types';

import { useI18n } from '@/hooks/use-i18n';
import { HARNESSES } from '@/lib/api';
import { cn } from '@/utils/cn';

export interface UsageCostViewProps {
  report: UsageReport;
}

const CHART_W = 560;
const CHART_H = 156;
const PAD_X = 18;
const PAD_Y = 16;

function buildPath(values: readonly number[], maxVal: number): string {
  if (values.length === 0) return '';
  const safeMax = maxVal > 0 ? maxVal : 1;
  const usableW = CHART_W - PAD_X * 2;
  const usableH = CHART_H - PAD_Y * 2;
  const step = values.length > 1 ? usableW / (values.length - 1) : 0;

  return values
    .map((val, idx) => {
      const x = PAD_X + idx * step;
      const y = CHART_H - PAD_Y - (val / safeMax) * usableH;
      return `${idx === 0 ? 'M' : 'L'} ${x.toFixed(1)} ${y.toFixed(1)}`;
    })
    .join(' ');
}

function buildArea(values: readonly number[], maxVal: number): string {
  if (values.length === 0) return '';
  const line = buildPath(values, maxVal);
  const usableW = CHART_W - PAD_X * 2;
  const lastX = values.length > 1 ? PAD_X + usableW : PAD_X;
  const baseY = CHART_H - PAD_Y;
  return `${line} L ${lastX.toFixed(1)} ${baseY.toFixed(1)} L ${PAD_X.toFixed(1)} ${baseY.toFixed(1)} Z`;
}

/** Usage 费用视角：突出 Prompt Cache 节省金额、无障碍双线日趋势图与分模型费用表。 */
export function UsageCostView({ report }: UsageCostViewProps) {
  const { t, pick } = useI18n();
  const [selectedIdx, setSelectedIdx] = useState<number>(
    Math.max(0, report.daily.length - 1),
  );

  const clampedIdx = Math.min(
    selectedIdx,
    Math.max(0, report.daily.length - 1),
  );
  const activePoint = report.daily[clampedIdx] ?? null;

  const maxY = report.daily.reduce(
    (max, pt) => Math.max(max, pt.netUsd, pt.cacheSavingsUsd),
    0,
  );
  const netValues = report.daily.map((pt) => pt.netUsd);
  const savedValues = report.daily.map((pt) => pt.cacheSavingsUsd);

  const effectivePerMillion =
    report.tokens.total > 0
      ? (report.netSpendUsd / report.tokens.total) * 1_000_000
      : 0;

  const usableW = CHART_W - PAD_X * 2;
  const usableH = CHART_H - PAD_Y * 2;
  const stepX =
    report.daily.length > 1 ? usableW / (report.daily.length - 1) : 0;

  return (
    <div className="grid gap-4">
      {/* Summary strip: Prompt Cache Savings as unmistakable hero focal metric */}
      <div className="grid gap-3 sm:grid-cols-3">
        <div
          className="rounded-lg border border-border p-3.5"
          style={{
            backgroundColor:
              'color-mix(in srgb, var(--success) 8%, var(--card))',
          }}
        >
          <div className="flex items-center gap-1.5 text-xs font-medium text-muted-foreground">
            <Sparkles aria-hidden className="size-3.5 text-success" />
            <span>{t('usage.cacheSavings')}</span>
          </div>
          <div className="mt-1.5 text-2xl font-semibold tracking-tight text-success tabular-nums">
            {formatUsd(report.cacheSavingsUsd)}
          </div>
          <div className="mt-1 text-2xs text-muted-foreground tabular-nums">
            {t('usage.cacheHitRate', {
              rate: formatPercent(report.cacheHitRate),
            })}
          </div>
        </div>

        <div className="rounded-lg border border-border bg-card p-3.5">
          <div className="text-xs font-medium text-muted-foreground">
            {t('usage.netSpend')}
          </div>
          <div className="mt-1.5 text-2xl font-semibold tracking-tight text-foreground tabular-nums">
            {formatUsd(report.netSpendUsd)}
          </div>
          <div className="mt-1 text-2xs text-muted-foreground tabular-nums">
            {t('usage.grossSpend', {
              amount: formatUsd(report.grossSpendUsd),
            })}
          </div>
        </div>

        <div className="rounded-lg border border-border bg-card p-3.5">
          <div className="text-xs font-medium text-muted-foreground">
            {t('usage.effectiveRate')}
          </div>
          <div className="mt-1.5 text-2xl font-semibold tracking-tight text-foreground tabular-nums">
            {formatUsd(effectivePerMillion)}
          </div>
          <div className="mt-1 text-2xs text-muted-foreground tabular-nums">
            {t('usage.runsCount', { n: report.totalRuns })} ·{' '}
            {formatTokenCount(report.tokens.total)}
          </div>
        </div>
      </div>

      {/* Daily Spend & Cache Savings SVG Trend Chart */}
      <div className="rounded-lg border border-border bg-card p-3.5">
        <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-xs font-semibold text-foreground">
            {t('usage.dailyTrend')}
          </h3>
          <div className="flex items-center gap-3 text-2xs text-muted-foreground">
            <span className="inline-flex items-center gap-1.5">
              <span aria-hidden className="h-0.5 w-4 rounded-full bg-primary" />
              <span>{t('usage.seriesNet')}</span>
            </span>
            <span className="inline-flex items-center gap-1.5">
              <span
                aria-hidden
                className="h-0.5 w-4 border-t-2 border-dashed border-success"
              />
              <span>{t('usage.seriesSaved')}</span>
            </span>
          </div>
        </div>

        {activePoint ? (
          <div className="mb-2 flex flex-wrap items-center gap-3 text-xs tabular-nums">
            <span className="font-mono font-medium text-foreground">
              {activePoint.date}
            </span>
            <span className="text-primary">
              {t('usage.netSpend')}: {formatUsd(activePoint.netUsd)}
            </span>
            <span className="text-success">
              {t('usage.cacheSavings')}:{' '}
              {formatUsd(activePoint.cacheSavingsUsd)}
            </span>
          </div>
        ) : null}

        <svg
          role="img"
          aria-label={t('usage.dailyTrend')}
          viewBox={`0 0 ${CHART_W} ${CHART_H}`}
          className="h-36 w-full overflow-visible"
        >
          {/* Subtle horizontal reference lines */}
          {[0.25, 0.5, 0.75, 1].map((frac) => {
            const y = CHART_H - PAD_Y - frac * usableH;
            return (
              <line
                key={frac}
                x1={PAD_X}
                x2={CHART_W - PAD_X}
                y1={y}
                y2={y}
                stroke="var(--border)"
                strokeWidth={1}
                strokeDasharray="2 3"
              />
            );
          })}

          {/* Cache Savings dashed area + curve */}
          <path
            d={buildArea(savedValues, maxY)}
            style={{
              fill: 'color-mix(in srgb, var(--success) 14%, transparent)',
            }}
          />
          <path
            d={buildPath(savedValues, maxY)}
            fill="none"
            stroke="var(--success)"
            strokeWidth={2}
            strokeDasharray="5 3"
            strokeLinecap="round"
            strokeLinejoin="round"
          />

          {/* Net Spend solid area + curve */}
          <path
            d={buildArea(netValues, maxY)}
            style={{
              fill: 'color-mix(in srgb, var(--primary) 16%, transparent)',
            }}
          />
          <path
            d={buildPath(netValues, maxY)}
            fill="none"
            stroke="var(--primary)"
            strokeWidth={2}
            strokeLinecap="round"
            strokeLinejoin="round"
          />

          {/* Active point indicators */}
          {activePoint ? (
            <>
              <circle
                cx={PAD_X + clampedIdx * stepX}
                cy={
                  CHART_H -
                  PAD_Y -
                  (activePoint.cacheSavingsUsd / (maxY || 1)) * usableH
                }
                r={3.5}
                fill="var(--success)"
                stroke="var(--card)"
                strokeWidth={1.5}
              />
              <circle
                cx={PAD_X + clampedIdx * stepX}
                cy={
                  CHART_H - PAD_Y - (activePoint.netUsd / (maxY || 1)) * usableH
                }
                r={3.5}
                fill="var(--primary)"
                stroke="var(--card)"
                strokeWidth={1.5}
              />
            </>
          ) : null}
        </svg>

        {/* Keyboard-accessible day selector strip */}
        <div className="mt-1.5 grid grid-flow-col gap-1">
          {report.daily.map((pt, idx) => (
            <button
              key={pt.date}
              type="button"
              aria-pressed={idx === clampedIdx}
              onMouseEnter={() => {
                setSelectedIdx(idx);
              }}
              onFocus={() => {
                setSelectedIdx(idx);
              }}
              onClick={() => {
                setSelectedIdx(idx);
              }}
              className={cn(
                'rounded px-1 py-0.5 text-center font-mono text-2xs tabular-nums transition-colors focus-visible:outline-2 focus-visible:outline-ring',
                idx === clampedIdx
                  ? 'bg-accent font-medium text-foreground'
                  : 'text-muted-foreground hover:bg-accent/50 hover:text-foreground',
              )}
            >
              {pt.date}
            </button>
          ))}
        </div>
      </div>

      {/* Per-Model breakdown table */}
      <div className="overflow-x-auto rounded-lg border border-border bg-card">
        <table className="w-full border-collapse text-left text-xs">
          <thead>
            <tr className="border-b border-border bg-muted/40 text-muted-foreground">
              <th className="px-3 py-2 font-medium">{t('usage.colModel')}</th>
              <th className="px-3 py-2 font-medium">{t('usage.colHarness')}</th>
              <th className="px-3 py-2 text-right font-medium">
                {t('usage.colNet')}
              </th>
              <th className="px-3 py-2 text-right font-medium">
                {t('usage.colSaved')}
              </th>
              <th className="px-3 py-2 text-right font-medium">
                {t('usage.colTokens')}
              </th>
            </tr>
          </thead>
          <tbody className="divide-y divide-border">
            {report.models.map((row) => {
              const rowTokens =
                row.inputTokens +
                row.outputTokens +
                row.cacheReadTokens +
                row.cacheWriteTokens;
              return (
                <tr key={row.id} className="hover:bg-accent/30">
                  <td className="max-w-52 truncate px-3 py-2 font-mono font-medium text-foreground">
                    {row.model}
                  </td>
                  <td className="px-3 py-2 text-muted-foreground">
                    {pick(HARNESSES[row.harness].label)} · @{row.botId}
                  </td>
                  <td className="px-3 py-2 text-right font-mono text-foreground tabular-nums">
                    {formatUsd(row.netUsd)}
                  </td>
                  <td className="px-3 py-2 text-right font-mono font-medium text-success tabular-nums">
                    {formatUsd(row.cacheSavingsUsd)}
                  </td>
                  <td className="px-3 py-2 text-right font-mono text-muted-foreground tabular-nums">
                    {formatTokenCount(rowTokens)}
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
    </div>
  );
}
