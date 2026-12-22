import type { DeckItemStatus } from './deck-types';

import { cn } from '@/utils/cn';

export interface DeckItemStatusIconProps {
  status: DeckItemStatus;
  className?: string;
}

/**
 * 一叠（Deck）专用 `10×10px` 五态几何状态图标（用于子任务、依赖项与右上角 `⋯` 状态菜单）：
 * - 严格遵守新版桌面视觉色相分工：琥珀（`--warning-dot`）仅表示 `needs_you`，
 *   冷蓝（`--running`）表示 `in_progress`，避免同屏出现「顶栏蓝 + 子任务/菜单琥珀」语义分裂。
 * - SVG 本体恒设 `aria-hidden="true"`，语义由邻近文本承载。
 */
export function DeckItemStatusIcon({
  status,
  className,
}: DeckItemStatusIconProps) {
  switch (status) {
    case 'needs_you':
      return (
        <svg
          data-slot="deck-item-status-icon"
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
          data-slot="deck-item-status-icon"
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
            stroke="var(--running)"
            strokeWidth={1.2}
          />
          <path d="M5 1.25 A3.75 3.75 0 0 1 5 8.75 Z" fill="var(--running)" />
        </svg>
      );

    case 'waiting':
      return (
        <svg
          data-slot="deck-item-status-icon"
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
          data-slot="deck-item-status-icon"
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

    case 'cancelled':
      return (
        <svg
          data-slot="deck-item-status-icon"
          data-status="cancelled"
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
