import { computeProgressMetrics } from '../model/work-item-helpers';

import type { WorkItemProgressSummary } from '@/lib/api';
import { cn } from '@/utils/cn';

const RADIUS = 5.25;
const CIRCUMFERENCE = 2 * Math.PI * RADIUS;

export interface ProgressRingProps {
  progress: WorkItemProgressSummary;
  /** 仅用于 DND 降噪时弱化 needs_you 琥珀微点。 */
  mutedAttention?: boolean;
  className?: string;
}

/**
 * `14×14px` 微型聚合进度环（`r = 5.25`, `strokeWidth = 1.5`, `-rotate-90`）+ `tabular-nums` 分数。
 * `cancelled` 子项不计入分母；`progress.needs_you > 0` 时紧挂 `6px` 暖琥珀微点。
 */
export function ProgressRing({
  progress,
  mutedAttention = false,
  className,
}: ProgressRingProps) {
  const { done, denom, ratio, hasNeedsYou } = computeProgressMetrics(progress);
  const dashOffset = CIRCUMFERENCE * (1 - ratio);

  return (
    <span
      data-slot="work-item-progress"
      data-ratio={ratio.toFixed(4)}
      className={cn(
        'inline-flex shrink-0 items-center gap-1 text-[11px] text-muted-foreground',
        className,
      )}
    >
      <svg
        viewBox="0 0 14 14"
        width={14}
        height={14}
        fill="none"
        aria-hidden="true"
        className="shrink-0 -rotate-90"
      >
        <circle
          cx={7}
          cy={7}
          r={RADIUS}
          stroke="var(--border)"
          strokeWidth={1.5}
        />
        {ratio > 0 && (
          <circle
            data-slot="progress-ring-arc"
            cx={7}
            cy={7}
            r={RADIUS}
            stroke={ratio >= 1 ? 'var(--success)' : 'var(--foreground)'}
            strokeWidth={1.5}
            strokeLinecap="round"
            strokeDasharray={CIRCUMFERENCE}
            strokeDashoffset={dashOffset}
          />
        )}
      </svg>
      <span className="font-mono tabular-nums">
        {done}/{denom}
      </span>
      {hasNeedsYou && (
        <span
          data-slot="progress-needs-you-dot"
          aria-hidden="true"
          className={cn(
            'size-1.5 shrink-0 rounded-full',
            mutedAttention ? 'bg-muted-foreground' : 'bg-warning-dot',
          )}
        />
      )}
    </span>
  );
}
