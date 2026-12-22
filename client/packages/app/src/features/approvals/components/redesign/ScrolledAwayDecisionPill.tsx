import { ArrowDown } from 'lucide-react';

import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface ScrolledAwayDecisionPillProps {
  /** 当前会话滚动视野下方仍有几条待决 `Needs you` 提问；`<= 0` 时不渲染。 */
  count: number;
  /** 是否可见（通常由 `IntersectionObserver` 驱动，滚回决策卡视野时淡出）。 */
  visible?: boolean;
  /** 点击胶囊平滑滚回最近一条内联决策卡并轻聚焦。 */
  onJump: () => void;
  className?: string;
}

/**
 * 滚离视野独立悬浮锚定胶囊（`32px` 高，`rounded-full`，严禁拼入 `SessionComposer` 外框）：
 * - 当用户上翻较早历史记录导致内联决策卡滚出底部视口时，独立居中悬浮于 Composer 上方；
 * - 仅使用 `bg-popover` + `border-border` + `shadow-md` 与 `6px` 琥珀点，零大面积琥珀铺底。
 */
export function ScrolledAwayDecisionPill({
  count,
  visible = true,
  onJump,
  className,
}: ScrolledAwayDecisionPillProps) {
  const { pick } = useI18n();

  if (count <= 0 || !visible) return null;

  const label =
    count === 1
      ? pick({
          zh: '1 条待你决定 · 跳回提问',
          en: '1 waiting · Jump to question',
        })
      : pick({
          zh: `${count} 条待你决定 · 跳回最近提问`,
          en: `${count} waiting · Jump to latest`,
        });

  return (
    <button
      type="button"
      data-testid="scrolled-away-decision-pill"
      onClick={onJump}
      className={cn(
        'ello-press ello-enter-chip inline-flex h-[32px] max-w-full cursor-pointer items-center gap-2 rounded-full border border-border bg-popover px-3 text-[12px] font-medium whitespace-nowrap text-popover-foreground shadow-md transition-colors hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring',
        className,
      )}
    >
      <span
        aria-hidden
        className="size-[6px] shrink-0 rounded-full bg-warning-dot"
      />
      <span className="truncate tabular-nums">{label}</span>
      <ArrowDown
        aria-hidden
        className="size-[13px] shrink-0 text-muted-foreground"
      />
    </button>
  );
}
