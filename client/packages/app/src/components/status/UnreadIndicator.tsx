import { BellOff } from 'lucide-react';

import { formatUnreadCount } from './status-text';

import { cn } from '@/utils/cn';

/**
 * Tier 1 (P0) 折叠态聚合淡底细签（`TeamFolder` 折叠态 / `BotRow` 无副行退化态）。
 * DND 开启时 P0 默认穿透保持暖琥珀可见。
 */
export function NeedsYouBadge({
  count,
  label,
  className,
}: {
  count?: number;
  label?: string;
  className?: string;
}) {
  const display =
    label ?? (typeof count === 'number' ? formatUnreadCount(count) : '');
  if (!display) return null;

  return (
    <span
      data-slot="needs-you-badge"
      className={cn(
        'inline-flex h-[18px] shrink-0 items-center gap-1 rounded-[5px] bg-[var(--warning-surface)] px-1.5 text-[11px] font-medium text-[var(--warning)] tabular-nums',
        className,
      )}
    >
      <span
        aria-hidden="true"
        className="size-1.5 shrink-0 rounded-full bg-warning-dot"
      />
      <span>{display}</span>
    </span>
  );
}

/**
 * Tier 2（未静音未读）与 Tier 3（静音未读 / DND 降噪）极克制微数字基元。
 * - Tier 2：纯单色高对比微数字（去红噪、无实心球）；
 * - Tier 3 或 DND 开启：降噪为雾灰微数字 + 11px 极细 `BellOff`。
 */
export function UnreadCount({
  count,
  muted = false,
  dnd = false,
  className,
}: {
  count: number;
  muted?: boolean;
  dnd?: boolean;
  className?: string;
}) {
  const formatted = formatUnreadCount(count);
  if (!formatted) return null;

  const isQuiet = muted || dnd;

  return (
    <span
      data-slot="unread-count"
      data-tier={isQuiet ? 'tier-3' : 'tier-2'}
      className={cn(
        'inline-flex shrink-0 items-center gap-1 text-[11px] tabular-nums',
        isQuiet
          ? 'font-normal text-muted-foreground'
          : 'font-medium text-foreground/80',
        className,
      )}
    >
      {isQuiet && (
        <BellOff
          aria-hidden="true"
          strokeWidth={1.75}
          className="size-[11px] shrink-0"
        />
      )}
      <span>{formatted}</span>
    </span>
  );
}
