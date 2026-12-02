import { memo } from 'react';

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface TurnRailItem {
  key: string;
  entryIndex: number;
  turnNumber: number;
  preview: string;
}

export interface TurnRailProps {
  items: readonly TurnRailItem[];
  activeIndex: number;
  onJump: (item: TurnRailItem) => void;
}

/**
 * 极简纵向轮次速跳标尺（FE-P1-2）：
 * 贴合对话区右侧留白边缘，以细横杠标记每一轮用户提问，悬停预览原文，点击平滑跳转定位。
 */
export const TurnRail = memo(function TurnRail({
  items,
  activeIndex,
  onJump,
}: TurnRailProps) {
  const { t } = useI18n();

  if (items.length === 0) return null;

  return (
    <nav
      aria-label={t('rail.label')}
      data-testid="turn-rail"
      className="pointer-events-auto absolute top-1/2 right-1.5 z-10 hidden max-h-[60%] -translate-y-1/2 flex-col items-end gap-0.5 overflow-y-auto py-1 @[440px]:flex"
    >
      {items.map((item, idx) => {
        const isActive = idx === activeIndex;
        const label = t('rail.turnOf', {
          index: item.turnNumber,
          total: items.length,
        });
        return (
          <Tooltip key={item.key}>
            <TooltipTrigger asChild>
              <button
                type="button"
                aria-label={`${label}: ${item.preview}`}
                aria-current={isActive ? 'step' : undefined}
                onClick={() => {
                  onJump(item);
                }}
                className="group/tick flex h-4 w-6 cursor-pointer items-center justify-end pr-1 focus-visible:outline-2 focus-visible:outline-ring"
              >
                <span
                  aria-hidden
                  className={cn(
                    'block h-[2px] rounded-full transition-[width,background-color] duration-[150ms]',
                    isActive
                      ? 'w-4 bg-foreground'
                      : 'w-2.5 bg-muted-foreground/35 group-hover/tick:w-3.5 group-hover/tick:bg-foreground/75',
                  )}
                />
              </button>
            </TooltipTrigger>
            <TooltipContent side="left" className="max-w-[240px]">
              <div className="text-2xs font-medium text-foreground">
                {label}
              </div>
              <div className="mt-0.5 line-clamp-2 text-2xs text-muted-foreground">
                {item.preview}
              </div>
            </TooltipContent>
          </Tooltip>
        );
      })}
    </nav>
  );
});
