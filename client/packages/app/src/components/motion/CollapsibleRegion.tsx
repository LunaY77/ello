import { useEffect, useState, type ReactNode } from 'react';

import { cn } from '@/utils/cn';

const COLLAPSE_UNMOUNT_MS = 170;

export interface CollapsibleRegionProps {
  /** 是否处于展开态。 */
  open: boolean;
  /** 外层容器可选 id（配合 trigger 的 `aria-controls`）。 */
  id?: string;
  /** 可选 `data-slot` 标识，便于测试与样式定位。 */
  slot?: string;
  /** 可选 `data-testid`。 */
  testId?: string;
  /** 是否在收起态保持子节点挂载（默认 false：首次展开时挂载、收起过渡结束后卸载，避免大量折叠态隐形 DOM）。 */
  keepMounted?: boolean;
  /** 附加到外层 CSS Grid 轨道容器的类名。 */
  className?: string;
  /** 附加到内层 `overflow-hidden` 裁剪容器的类名。 */
  innerClassName?: string;
  children: ReactNode;
}

/**
 * 统一 60fps CSS Grid `0fr -> 1fr` 平滑折叠原语：
 * - 外层 Grid 轨道常驻，展开 `200ms var(--ease-out)`、收起 `150ms var(--ease-out)`（非对称收起更干脆），杜绝 `max-height` 黑客；
 * - 收起态自动挂 `inert` 与 `invisible`，阻断键盘 Tab 落入隐藏子元素，收起过渡结束后按需卸载子节点以减少空闲 DOM；
 * - 严格遵守 `prefers-reduced-motion: reduce` 零过渡降级。
 */
export function CollapsibleRegion({
  open,
  id,
  slot,
  testId,
  keepMounted = false,
  className,
  innerClassName,
  children,
}: CollapsibleRegionProps) {
  const [rendered, setRendered] = useState(open || keepMounted);

  useEffect(() => {
    if (open || keepMounted) {
      setRendered(true);
      return;
    }
    const timer = window.setTimeout(() => {
      setRendered(false);
    }, COLLAPSE_UNMOUNT_MS);
    return () => {
      window.clearTimeout(timer);
    };
  }, [keepMounted, open]);

  return (
    <div
      id={id}
      inert={!open}
      data-slot={slot}
      data-testid={testId}
      data-open={open ? 'true' : 'false'}
      onTransitionEnd={(event) => {
        if (
          !open &&
          !keepMounted &&
          event.target === event.currentTarget &&
          event.propertyName === 'grid-template-rows'
        ) {
          setRendered(false);
        }
      }}
      className={cn(
        'grid transition-[grid-template-rows] ease-[var(--ease-out)] motion-reduce:transition-none',
        open
          ? 'grid-rows-[1fr] duration-[200ms]'
          : 'grid-rows-[0fr] duration-[150ms]',
        className,
      )}
    >
      <div
        className={cn(
          'min-h-0 overflow-hidden transition-[opacity,visibility] duration-[150ms] ease-[var(--ease-out)] motion-reduce:transition-none',
          open
            ? 'visible opacity-100'
            : 'pointer-events-none invisible opacity-0',
          innerClassName,
        )}
      >
        {open || rendered ? children : null}
      </div>
    </div>
  );
}
