import { Minimize2 } from 'lucide-react';
import { useState } from 'react';

import {
  computeContextStats,
  formatContextK,
  formatContextPct,
} from '../../model/context-stats';

import { Button } from '@/components/ui/button';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

const RING_RADIUS = 6;
const RING_CIRCUMFERENCE = 2 * Math.PI * RING_RADIUS;

export interface ContextPopoverProps {
  /** 当前已用上下文（单位：k tokens）。 */
  ctxTokens: number;
  /** 上一条回复后的估算值（单位：k tokens），运行中展示。 */
  ctxPrevTokens: number;
  /** 是否正在运行/流式输出。 */
  running: boolean;
  compacting?: boolean;
  onCompact?: () => void;
  /** 仅用于 Storybook/测试默认展开浮层。 */
  defaultOpen?: boolean;
}

/** Orca 双态上下文进度环与浮层：空闲展示 7 行明细与压缩历史，运行中仅展示上一条估算提示。 */
export function ContextPopover({
  ctxTokens,
  ctxPrevTokens,
  running,
  compacting = false,
  onCompact,
  defaultOpen = false,
}: ContextPopoverProps) {
  const { t } = useI18n();
  const [open, setOpen] = useState(defaultOpen);
  const stats = computeContextStats(ctxTokens, ctxPrevTokens, running);
  const dashOffset = RING_CIRCUMFERENCE * (1 - stats.usedPct / 100);
  const summaryLabel = `${t('ctx.title')} ${formatContextK(stats.tok)}/1M`;

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button
          type="button"
          aria-label={summaryLabel}
          className="flex size-7 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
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
      <PopoverContent side="top" align="end" className="w-[256px] p-3">
        <div className="flex items-center justify-between gap-2 text-xs">
          <span className="font-medium text-foreground">{t('ctx.title')}</span>
          <span className="text-muted-foreground tabular-nums">
            {formatContextK(stats.tok)}/1M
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
          <p className="mt-2.5 text-xs text-muted-foreground">
            {t('ctx.estimated')}
          </p>
        ) : (
          <>
            <dl className="mt-2.5 flex flex-col gap-1 text-xs">
              {stats.rows.map((row) => (
                <div
                  key={row.key}
                  className="flex items-center justify-between gap-2"
                >
                  <dt className="text-muted-foreground">{t(row.key)}</dt>
                  <dd className="text-foreground tabular-nums">
                    {formatContextPct(row.pct)}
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
