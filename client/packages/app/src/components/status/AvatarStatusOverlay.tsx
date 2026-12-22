import type { ReactNode } from 'react';

import { avatarBadgeText, type AvatarBadgeStatus } from './status-text';

import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export type AvatarStatusSize = 'xs' | 'sm' | 'md' | 'lg';

const CONCAVE_MASK_CLASS: Record<'md' | 'lg', string> = {
  // md (32px): 8px dot at right:0 bottom:0 -> center (100% - 4px, 100% - 4px), 2px gap (5.5px -> 6.5px)
  md: '[mask-image:radial-gradient(circle_at_calc(100%-4px)_calc(100%-4px),transparent_5.5px,black_6.5px)] [-webkit-mask-image:radial-gradient(circle_at_calc(100%-4px)_calc(100%-4px),transparent_5.5px,black_6.5px)]',
  // lg (48px): 10px dot at right:0 bottom:0 -> center (100% - 5px, 100% - 5px), 2px gap (6.5px -> 7.5px)
  lg: '[mask-image:radial-gradient(circle_at_calc(100%-5px)_calc(100%-5px),transparent_6.5px,black_7.5px)] [-webkit-mask-image:radial-gradient(circle_at_calc(100%-5px)_calc(100%-5px),transparent_6.5px,black_7.5px)]',
};

function badgeToneClass(status: Exclude<AvatarBadgeStatus, 'none'>): string {
  switch (status) {
    case 'needs_you':
      return 'bg-warning-dot';
    case 'running':
      return 'animate-breathe bg-running';
    case 'failed':
      return 'bg-destructive';
  }
}

export interface AvatarStatusOverlayProps {
  size: AvatarStatusSize;
  status?: AvatarBadgeStatus;
  /** P0 (needs_you) 与 running 在 DND 下默认保持可见。 */
  dnd?: boolean;
  className?: string;
  children: ReactNode;
}

/**
 * 头像状态角标容器：
 * - `md (32px)` / `lg (48px)`：使用严格同心 `mask-image` 挖出 2px 透明缝隙，真实透出父行底色；
 * - `xs (18px)` / `sm (22px)`：严禁覆盖头像，状态点作为相邻 flex sibling (`gap-1.5`) 排布。
 */
export function AvatarStatusOverlay({
  size,
  status = 'none',
  className,
  children,
}: AvatarStatusOverlayProps) {
  const { locale } = useI18n();
  if (status === 'none') {
    return (
      <span
        data-slot="avatar-status-overlay"
        data-size={size}
        data-status="none"
        className={cn('inline-flex shrink-0 items-center', className)}
      >
        {children}
      </span>
    );
  }

  const label = avatarBadgeText(status, locale);

  if (size === 'xs' || size === 'sm') {
    return (
      <span
        data-slot="avatar-status-overlay"
        data-size={size}
        data-status={status}
        data-layout="sibling"
        className={cn('inline-flex shrink-0 items-center gap-1.5', className)}
      >
        {children}
        <span
          aria-hidden="true"
          data-slot="avatar-status-dot"
          className={cn(
            'size-1.5 shrink-0 rounded-full',
            badgeToneClass(status),
          )}
        />
        <span className="sr-only">{label}</span>
      </span>
    );
  }

  const dotSizeClass = size === 'md' ? 'size-2' : 'size-2.5';

  return (
    <span
      data-slot="avatar-status-overlay"
      data-size={size}
      data-status={status}
      data-layout="masked-corner"
      className={cn('relative inline-flex shrink-0', className)}
    >
      <span
        data-slot="avatar-mask-layer"
        className={cn('inline-flex', CONCAVE_MASK_CLASS[size])}
      >
        {children}
      </span>
      <span
        aria-hidden="true"
        data-slot="avatar-status-dot"
        className={cn(
          'pointer-events-none absolute right-0 bottom-0 rounded-full',
          dotSizeClass,
          badgeToneClass(status),
        )}
      />
      <span className="sr-only">{label}</span>
    </span>
  );
}
