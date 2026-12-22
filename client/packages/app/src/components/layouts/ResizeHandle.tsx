import { useRef, useState } from 'react';

import { useI18n } from '@/hooks/use-i18n';
import {
  RIGHT_PANEL_WIDTH,
  SIDEBAR_WIDTH,
  usePrefsActions,
  useRightPanelPrefs,
  useSidebarPrefs,
} from '@/store/prefs';
import { cn } from '@/utils/cn';

const STEP = 16;
const SHIFT_STEP = 48;

export interface ResizeHandleProps {
  /** 默认控制左侧栏；`right` 控制右侧辅助栏。 */
  side?: 'left' | 'right';
  /** 实时钳制后的当前列宽（用于 aria-valuenow 与拖拽起点）。 */
  effectiveWidth?: number;
  /** 实时最小宽度上限。 */
  minWidth?: number;
  /** 实时最大宽度上限。 */
  maxWidth?: number;
  /** 双击或按 Enter 恢复缺省宽度（左栏 252px，右栏 50/50）。 */
  onResetDefault?: () => void;
  onDraggingChange?: (dragging: boolean) => void;
}

/**
 * C06 无级 SplitPane 拖拽分隔线：
 * - 流内 `w-px bg-border` 独占列间 1px 竖线（防 2px 双边框）
 * - 左右各 7px 隐形热区（总 15px）
 * - Hover 200ms 延迟展开 3px 柔带，拖拽中/focus-visible 零延迟切至 bg-foreground/35
 * - 支持 ←/→（16px，Shift 48px）、Home/End、Enter 与双击复位
 */
export function ResizeHandle({
  side = 'left',
  effectiveWidth,
  minWidth,
  maxWidth,
  onResetDefault,
  onDraggingChange,
}: ResizeHandleProps) {
  const { pick } = useI18n();
  const isRight = side === 'right';
  const sidebarPrefs = useSidebarPrefs();
  const rightPanelPrefs = useRightPanelPrefs();
  const { setRightPanelWidth, setSidebarWidth } = usePrefsActions();
  const storedWidth = isRight ? rightPanelPrefs.width : sidebarPrefs.width;
  const setWidth = isRight ? setRightPanelWidth : setSidebarWidth;
  const bounds = isRight ? RIGHT_PANEL_WIDTH : SIDEBAR_WIDTH;
  const min = minWidth ?? bounds.min;
  const max = Math.max(min, maxWidth ?? bounds.max);
  const width = effectiveWidth ?? storedWidth;

  const [dragging, setDragging] = useState(false);
  const drag = useRef<{
    pointerId: number;
    x: number;
    width: number;
    scale: number;
  } | null>(null);

  const stopDrag = (pointerId?: number) => {
    if (!drag.current) return;
    if (
      pointerId !== undefined &&
      pointerId !== 0 &&
      drag.current.pointerId !== 0 &&
      drag.current.pointerId !== pointerId
    ) {
      return;
    }
    drag.current = null;
    setDragging(false);
    onDraggingChange?.(false);
  };

  const applyWidth = (next: number) => {
    setWidth(Math.min(max, Math.max(min, Math.round(next))));
  };

  const resetDefault = () => {
    if (onResetDefault) {
      onResetDefault();
    } else {
      setWidth(bounds.default);
    }
  };

  return (
    <div
      role="separator"
      aria-orientation="vertical"
      aria-label={
        isRight
          ? pick({ zh: '调整右侧栏宽度', en: 'Resize side panel' })
          : pick({ zh: '调整侧栏宽度', en: 'Resize sidebar' })
      }
      aria-valuemin={min}
      aria-valuemax={max}
      aria-valuenow={Math.round(width)}
      tabIndex={0}
      data-testid={isRight ? 'resize-handle-right' : 'resize-handle-left'}
      onKeyDown={(event) => {
        const delta = event.shiftKey ? SHIFT_STEP : STEP;
        if (event.key === 'ArrowLeft')
          applyWidth(isRight ? width + delta : width - delta);
        else if (event.key === 'ArrowRight')
          applyWidth(isRight ? width - delta : width + delta);
        else if (event.key === 'Home') applyWidth(min);
        else if (event.key === 'End') applyWidth(max);
        else if (event.key === 'Enter') resetDefault();
        else return;
        event.preventDefault();
      }}
      onDoubleClick={resetDefault}
      onPointerDown={(event) => {
        if (drag.current) return;
        const scale =
          14 /
          parseFloat(
            getComputedStyle(document.documentElement).fontSize || '14',
          );
        drag.current = {
          pointerId: event.pointerId,
          x: event.clientX,
          width,
          scale,
        };
        setDragging(true);
        onDraggingChange?.(true);
        event.currentTarget.setPointerCapture(event.pointerId);
      }}
      onPointerMove={(event) => {
        const start = drag.current;
        if (!start) return;
        if (
          event.pointerId !== 0 &&
          start.pointerId !== 0 &&
          event.pointerId !== start.pointerId
        ) {
          return;
        }
        const delta = (event.clientX - start.x) * start.scale;
        applyWidth(isRight ? start.width - delta : start.width + delta);
      }}
      onPointerUp={(event) => {
        stopDrag(event.pointerId);
      }}
      onPointerCancel={(event) => {
        stopDrag(event.pointerId);
      }}
      onLostPointerCapture={() => {
        stopDrag();
      }}
      className="group relative w-px shrink-0 bg-border outline-none"
    >
      {/* 15px 隐形抓取热区 */}
      <span
        aria-hidden
        className="absolute -inset-x-[7px] inset-y-0 z-20 cursor-col-resize"
      />
      {/* 居中 3px 引导带：精细指针 hover 180ms 延迟，拖拽中或 focus-visible 零延迟 */}
      <span
        aria-hidden
        className={cn(
          'pointer-events-none absolute inset-y-0 left-1/2 z-20 w-[3px] -translate-x-1/2 transition-opacity duration-[150ms] ease-[var(--ease-out)]',
          dragging
            ? 'bg-foreground/35 opacity-100 delay-0'
            : 'bg-foreground/20 opacity-0 group-focus-visible:bg-foreground/35 group-focus-visible:opacity-100 group-focus-visible:delay-0 pointer-hover:group-hover:opacity-100 pointer-hover:group-hover:delay-[180ms]',
        )}
      />
    </div>
  );
}
