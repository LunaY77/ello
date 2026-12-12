import {
  memo,
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from 'react';

import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface TurnRailItem {
  key: string;
  entryIndex: number;
  turnNumber: number;
  /** 首行单行加粗展示的用户提问纯文本。 */
  preview: string;
  /** 下方最多 2 行展示的助手回答纯文本摘要（剥离 Markdown 符号，尚无回复时为空）。 */
  assistantSummary?: string;
  /** 本轮正在流式运行且尚无正文输出时为 true（悬停卡片显示运行态副文案）。 */
  running?: boolean;
}

export interface TurnRailProps {
  items: readonly TurnRailItem[];
  activeIndex: number;
  onJump: (item: TurnRailItem) => void;
}

/**
 * 右侧居中轮次速跳短刻度轨（冻结规范 §2，1:1 对标 Orca）：
 * - 仅在 `items.length >= 2` 时显示；
 * - 刻度条宽 `12px`（默认）/ `16px`（当前轮）/ `20px`（悬停或聚焦），高 `2.5px`；
 * - 悬停弹出 `w-[280px]` 两段式只读预览卡（首行加粗用户提问 + 下方 3 行助手回答摘要，零「第 X / Y 轮」冗余序号），
 *   相邻刻度连续扫过 `0ms` 瞬切，视口上下自动防裁切钳制。
 */
export const TurnRail = memo(function TurnRail({
  items,
  activeIndex,
  onJump,
}: TurnRailProps) {
  const { t, pick } = useI18n();
  const navRef = useRef<HTMLElement>(null);
  const cardRef = useRef<HTMLDivElement>(null);
  const tickRefs = useRef<Map<number, HTMLButtonElement>>(new Map());
  const [hoveredIdx, setHoveredIdx] = useState<number | null>(null);
  const [cardTop, setCardTop] = useState<number>(0);

  const hoveredItem =
    hoveredIdx !== null && hoveredIdx >= 0 && hoveredIdx < items.length
      ? (items[hoveredIdx] ?? null)
      : null;

  const updateCardPosition = useCallback((idx: number) => {
    const navEl = navRef.current;
    const tickEl = tickRefs.current.get(idx);
    if (!navEl || !tickEl) return;
    const navRect = navEl.getBoundingClientRect();
    const tickRect = tickEl.getBoundingClientRect();
    const cardHeight = cardRef.current?.offsetHeight || 96;
    const tickCenterRelative = tickRect.top - navRect.top + tickRect.height / 2;
    let desiredTop = tickCenterRelative - cardHeight / 2;

    // 视口上下边界钳制（距可视区顶/底至少 12px）
    const viewportHeight =
      typeof window !== 'undefined' ? window.innerHeight : 900;
    const minTop = 12 - navRect.top;
    const maxTop = viewportHeight - 12 - cardHeight - navRect.top;
    if (maxTop >= minTop) {
      desiredTop = Math.min(maxTop, Math.max(minTop, desiredTop));
    }
    setCardTop(Math.round(desiredTop));
  }, []);

  useLayoutEffect(() => {
    if (hoveredIdx === null) return;
    updateCardPosition(hoveredIdx);
  }, [hoveredIdx, items.length, updateCardPosition]);

  useEffect(() => {
    if (hoveredIdx !== null && hoveredIdx >= items.length) {
      setHoveredIdx(null);
    }
  }, [hoveredIdx, items.length]);

  if (items.length < 2) return null;

  const compactTicks = items.length > 24;

  return (
    <nav
      ref={navRef}
      aria-label={t('rail.label')}
      data-testid="turn-rail"
      onMouseLeave={() => {
        setHoveredIdx(null);
      }}
      className="pointer-events-auto absolute top-1/2 right-2 z-20 hidden -translate-y-1/2 flex-col items-center py-1 @[440px]:flex"
    >
      <div className="flex max-h-[60vh] [scrollbar-width:none] flex-col items-center overflow-y-auto [&::-webkit-scrollbar]:hidden">
        {items.map((item, idx) => {
          const isActive = idx === activeIndex;
          const isHovered = idx === hoveredIdx;
          return (
            <button
              key={item.key}
              ref={(el) => {
                if (el) {
                  tickRefs.current.set(idx, el);
                } else {
                  tickRefs.current.delete(idx);
                }
              }}
              type="button"
              data-testid={`turn-rail-tick-${idx}`}
              data-active={isActive ? 'true' : 'false'}
              aria-label={item.preview}
              aria-current={isActive ? 'step' : undefined}
              onMouseEnter={() => {
                setHoveredIdx(idx);
              }}
              onFocus={() => {
                setHoveredIdx(idx);
              }}
              onBlur={() => {
                setHoveredIdx((prev) => (prev === idx ? null : prev));
              }}
              onClick={() => {
                onJump(item);
              }}
              className={cn(
                'group/tick flex w-6 cursor-pointer items-center justify-center rounded-[4px] bg-transparent focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none',
                compactTicks ? 'h-2' : 'h-3',
              )}
            >
              <span
                aria-hidden
                className={cn(
                  'block h-[2.5px] rounded-full transition-[width,background-color] duration-[120ms] ease-[var(--ease-out)]',
                  isHovered
                    ? 'w-5 bg-foreground'
                    : isActive
                      ? 'w-4 bg-foreground/70'
                      : 'pointer-hover:group-hover/tick:w-5 pointer-hover:group-hover/tick:bg-foreground w-3 bg-muted-foreground/35 dark:bg-muted-foreground/45',
                )}
              />
            </button>
          );
        })}
      </div>

      {hoveredItem && (
        <div
          ref={cardRef}
          role="tooltip"
          data-testid="turn-rail-preview-card"
          data-reduced-motion="fade"
          style={{ top: `${cardTop}px` }}
          className="pointer-events-none absolute right-[calc(100%+10px)] w-[288px] max-w-[calc(100vw-64px)] origin-right animate-in rounded-[10px] border border-border bg-popover px-3.5 py-2.5 shadow-md duration-[125ms] ease-[var(--ease-out)] fade-in-0 slide-in-from-right-1 zoom-in-98"
        >
          <div className="truncate text-xs leading-[18px] font-medium text-foreground">
            {hoveredItem.preview}
          </div>
          {hoveredItem.assistantSummary ? (
            <div
              data-testid="turn-rail-assistant-summary"
              className="mt-1 line-clamp-2 text-xs leading-[17px] font-normal text-muted-foreground"
            >
              {hoveredItem.assistantSummary}
            </div>
          ) : hoveredItem.running ? (
            <div
              data-testid="turn-rail-assistant-summary"
              className="mt-1 text-xs leading-[17px] font-normal text-running"
            >
              {pick({ zh: '正在回复…', en: 'Replying…' })}
            </div>
          ) : null}
        </div>
      )}
    </nav>
  );
});
