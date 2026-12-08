import type { BotItemStatus } from './status-text';

import { cn } from '@/utils/cn';

export interface BotItemStatusIconProps {
  status: BotItemStatus;
  className?: string;
}

/**
 * `10×10px` 六态精准几何状态图标（供 ItemChip / Bot Home / ItemDetail / Mission Control 复用）。
 * 语义由邻近文本或调用方 `sr-only` 提供，SVG 本体恒设 `aria-hidden="true"`。
 */
export function BotItemStatusIcon({
  status,
  className,
}: BotItemStatusIconProps) {
  switch (status) {
    case 'planned':
      return (
        <svg
          data-slot="bot-item-status-icon"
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
            strokeDasharray="2.1 2.0"
          />
        </svg>
      );

    case 'needs_you':
      return (
        <svg
          data-slot="bot-item-status-icon"
          data-status="needs_you"
          viewBox="0 0 10 10"
          width={10}
          height={10}
          fill="none"
          aria-hidden="true"
          className={cn('shrink-0', className)}
        >
          <circle cx={5} cy={5} r={3.85} fill="var(--warning-dot)" />
        </svg>
      );

    case 'in_progress':
      return (
        <svg
          data-slot="bot-item-status-icon"
          data-status="in_progress"
          viewBox="0 0 10 10"
          width={10}
          height={10}
          fill="none"
          aria-hidden="true"
          className={cn('shrink-0', className)}
        >
          <circle
            cx={5}
            cy={5}
            r={3.75}
            stroke="var(--warning-dot)"
            strokeWidth={1.2}
          />
          <path
            d="M5 1.25 A3.75 3.75 0 0 1 5 8.75 Z"
            fill="var(--warning-dot)"
          />
        </svg>
      );

    case 'waiting':
      return (
        <svg
          data-slot="bot-item-status-icon"
          data-status="waiting"
          viewBox="0 0 10 10"
          width={10}
          height={10}
          fill="none"
          aria-hidden="true"
          className={cn('shrink-0', className)}
        >
          <circle
            cx={5}
            cy={5}
            r={3.75}
            stroke="var(--muted-foreground)"
            strokeWidth={1.2}
          />
          <path
            d="M1.5 5 A3.5 3.5 0 0 0 8.5 5 Z"
            fill="var(--muted-foreground)"
            opacity={0.55}
          />
        </svg>
      );

    case 'done':
      return (
        <svg
          data-slot="bot-item-status-icon"
          data-status="done"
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
            r={4.1}
            fill="color-mix(in srgb, var(--success) 14%, transparent)"
            stroke="var(--success)"
            strokeWidth={1.0}
          />
          <path
            d="M3.1 5.2 L4.4 6.5 L7.0 3.7"
            stroke="var(--success)"
            strokeWidth={1.35}
          />
        </svg>
      );

    case 'canceled':
      return (
        <svg
          data-slot="bot-item-status-icon"
          data-status="canceled"
          viewBox="0 0 10 10"
          width={10}
          height={10}
          fill="none"
          strokeLinecap="round"
          strokeLinejoin="round"
          aria-hidden="true"
          className={cn('shrink-0 opacity-65', className)}
        >
          <circle
            cx={5}
            cy={5}
            r={3.75}
            stroke="var(--muted-foreground)"
            strokeWidth={1.2}
          />
          <path
            d="M3.1 6.9 L6.9 3.1"
            stroke="var(--muted-foreground)"
            strokeWidth={1.2}
          />
        </svg>
      );
  }
}
