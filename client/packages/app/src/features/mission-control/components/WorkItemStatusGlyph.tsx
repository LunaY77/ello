import { isTerminalWorkItemStatus } from '../model/work-item-helpers';

import { BotItemStatusIcon } from '@/components/status';
import type { WorkItemStatus } from '@/lib/api';
import { cn } from '@/utils/cn';

export interface WorkItemStatusGlyphProps {
  status: WorkItemStatus;
  pendingInboxCount?: number;
  /** DND 且关闭 allowP0Bypass 时，将 Needs you 强调色降噪至中性色。 */
  mutedAttention?: boolean;
  className?: string;
}

/**
 * 6 态后端 `WorkItemStatus` → `10×10px` 精确几何图标映射：
 * - 非终态 + `pending_inbox_count > 0`：统一覆写为 `Needs you` 暖琥珀双层靶心环；
 * - `planned`：静态中性空心灰环（`cx=5 cy=5 r=3.75 strokeWidth=1.25 stroke="var(--muted-foreground)"`），绝不落入旋转蓝弧；
 * - 其余状态直接复用 Batch 1 `BotItemStatusIcon`。
 */
export function WorkItemStatusGlyph({
  status,
  pendingInboxCount = 0,
  mutedAttention = false,
  className,
}: WorkItemStatusGlyphProps) {
  const isNeedsAttention =
    !isTerminalWorkItemStatus(status) &&
    (status === 'needs_you' || pendingInboxCount > 0);

  if (isNeedsAttention) {
    if (mutedAttention) {
      return (
        <svg
          data-slot="work-item-status-icon"
          data-status="needs_you_muted"
          viewBox="0 0 10 10"
          width={10}
          height={10}
          fill="none"
          strokeLinecap="round"
          strokeLinejoin="round"
          aria-hidden="true"
          className={cn('shrink-0', className)}
        >
          <circle
            cx={5}
            cy={5}
            r={3.75}
            stroke="var(--muted-foreground)"
            strokeWidth={1.4}
          />
          <circle cx={5} cy={5} r={1.5} fill="var(--muted-foreground)" />
        </svg>
      );
    }
    return <BotItemStatusIcon status="needs_you" className={className} />;
  }

  if (status === 'planned') {
    return (
      <svg
        data-slot="work-item-status-planned"
        data-status="planned"
        viewBox="0 0 10 10"
        width={10}
        height={10}
        fill="none"
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
        className={cn('shrink-0', className)}
      >
        <circle
          cx={5}
          cy={5}
          r={3.75}
          stroke="var(--muted-foreground)"
          strokeWidth={1.25}
        />
      </svg>
    );
  }

  if (status === 'cancelled') {
    return <BotItemStatusIcon status="canceled" className={className} />;
  }

  return <BotItemStatusIcon status={status} className={className} />;
}
