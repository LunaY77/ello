import { Minimize2 } from 'lucide-react';
import { useRef, useState } from 'react';

import { Button } from '@/components/ui/button';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import { useI18n } from '@/hooks/use-i18n';
import type { ContextBreakdown } from '@/lib/api';
import {
  computeExactContextStats,
  formatCompactTokens,
  formatExactContextPct,
  formatExactTokens,
  formatMaxTokensLabel,
} from '@/lib/composer';
import { cn } from '@/utils/cn';

const RING_RADIUS = 6;
const RING_CIRCUMFERENCE = 2 * Math.PI * RING_RADIUS;

export interface ContextPopoverProps {
  /** 当前已用上下文（精确整型 Token 数）。 */
  ctxTokens: number;
  /** 上一条回复后的快照值（精确整型 Token 数），运行中展示且绝不归零。 */
  ctxPrevTokens: number;
  /** 上下文窗口大小（精确整型 Token 数）。 */
  ctxWindow?: number;
  /** 是否正在运行/流式输出。 */
  running: boolean;
  /** 可选精确整型 7 行明细（直连 v2 后端 `session.context.breakdown`）。 */
  breakdown?: ContextBreakdown | null;
  compacting?: boolean;
  onCompact?: () => void;
  /** 仅用于 Storybook/测试默认展开浮层。 */
  defaultOpen?: boolean;
}

/**
 * 双态精确整型 Context 进度环与 7 行明细弹层：
 * 空闲展示 7 行精确整型分布并保留 Ello 内嵌 `Compact` 按钮；流式运行中保留上一轮非零快照。
 */
export function ContextPopover({
  ctxTokens,
  ctxPrevTokens,
  ctxWindow,
  running,
  breakdown,
  compacting = false,
  onCompact,
  defaultOpen = false,
}: ContextPopoverProps) {
  const { t } = useI18n();
  const [open, setOpen] = useState(defaultOpen);
  const lastNonZeroRef = useRef(0);

  const candidateNonZero = Math.max(
    Math.round(Math.max(0, ctxTokens)),
    Math.round(Math.max(0, ctxPrevTokens)),
  );
  if (candidateNonZero > 0) {
    lastNonZeroRef.current = candidateNonZero;
  }

  const stats = computeExactContextStats({
    tokens: ctxTokens,
    prevTokens: ctxPrevTokens,
    window: ctxWindow,
    running,
    breakdown,
    lastNonZeroTokens: lastNonZeroRef.current,
  });

  const dashOffset = RING_CIRCUMFERENCE * (1 - stats.usedPct / 100);
  const compactTotal = formatCompactTokens(stats.totalTokens);
  const maxLabel = formatMaxTokensLabel(stats.maxTokens);
  const summaryLabel = `${t('ctx.title')} ${compactTotal}/${maxLabel}`;

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button
          type="button"
          aria-label={summaryLabel}
          className="flex size-7 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors duration-[120ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
        >
          <svg
            viewBox="0 0 16 16"
            aria-hidden="true"
            className="size-4 -rotate-90"
          >
            <circle
              cx="8"
              cy="8"
              r={RING_RADIUS}
              fill="none"
              strokeWidth="2"
              className="stroke-border"
            />
            <circle
              cx="8"
              cy="8"
              r={RING_RADIUS}
              fill="none"
              strokeWidth="2"
              strokeLinecap="round"
              strokeDasharray={RING_CIRCUMFERENCE.toFixed(2)}
              strokeDashoffset={dashOffset.toFixed(2)}
              className={cn(
                'transition-[stroke-dashoffset] duration-300',
                stats.hot ? 'stroke-destructive' : 'stroke-primary',
              )}
            />
          </svg>
        </button>
      </PopoverTrigger>
      <PopoverContent side="top" align="end" className="w-[292px] p-3">
        <div className="flex items-baseline justify-between gap-2 text-xs">
          <span className="font-medium text-foreground">{t('ctx.title')}</span>
          <span
            data-testid="context-total-summary"
            className="font-mono text-xs text-muted-foreground tabular-nums"
          >
            {compactTotal}/{maxLabel}
          </span>
        </div>

        <div
          role="progressbar"
          aria-label={t('ctx.title')}
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={Number(stats.usedPct.toFixed(1))}
          className="mt-2 h-1.5 w-full overflow-hidden rounded-full bg-muted"
        >
          <div
            className={cn(
              'h-full rounded-full transition-[width] duration-300',
              stats.hot ? 'bg-destructive' : 'bg-primary',
            )}
            style={{ width: `${Math.max(1, stats.usedPct).toFixed(2)}%` }}
          />
        </div>

        {running ? (
          <div className="mt-2.5 flex flex-col gap-1">
            <p className="text-xs text-muted-foreground">
              {t('ctx.estimated')}
            </p>
            <p
              data-testid="context-streaming-exact"
              className="font-mono text-2xs text-foreground tabular-nums"
            >
              {formatExactTokens(stats.totalTokens)} /{' '}
              {formatExactTokens(stats.maxTokens)}
            </p>
          </div>
        ) : (
          <>
            <dl className="mt-2.5 flex flex-col gap-1 text-xs">
              {stats.rows.map((row) => (
                <div
                  key={row.key}
                  className="flex items-center justify-between gap-2"
                >
                  <dt className="truncate text-muted-foreground">
                    {t(row.key)}
                  </dt>
                  <dd className="flex shrink-0 items-center gap-2 font-mono text-2xs tabular-nums">
                    <span className="text-foreground">
                      {formatExactTokens(row.tokens)}
                    </span>
                    <span className="w-10 text-right text-muted-foreground">
                      {formatExactContextPct(row.pct)}
                    </span>
                  </dd>
                </div>
              ))}
            </dl>
            {onCompact && (
              <div className="mt-3 border-t border-border pt-2.5">
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={compacting}
                  onClick={onCompact}
                  className="h-7 w-full gap-1.5 text-xs"
                >
                  <Minimize2 aria-hidden className="size-3.5" />
                  <span>{t('ctx.compact')}</span>
                </Button>
              </div>
            )}
          </>
        )}
      </PopoverContent>
    </Popover>
  );
}
