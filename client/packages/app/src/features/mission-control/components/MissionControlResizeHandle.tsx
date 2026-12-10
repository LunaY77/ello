import { useRef, useState } from 'react';

import { useI18n } from '@/hooks/use-i18n';
import {
  MC_DRAWER_WIDTH,
  useMcDrawerWidth,
  usePrefsActions,
} from '@/store/prefs';
import { cn } from '@/utils/cn';

const STEP = 16;
const SHIFT_STEP = 48;

export interface MissionControlResizeHandleProps {
  effectiveWidth: number;
  minWidth?: number;
  maxWidth?: number;
  onDraggingChange?: (dragging: boolean) => void;
}

/**
 * Mission Control 右侧详情抽屉无级拖拽分隔线（对齐 C06 `ResizeHandle` 视觉与键盘无障碍规范）：
 * - 流内 `w-px bg-border` 独占列间 1px 竖线（防双边框）；
 * - 左右各 7px 隐形热区（总 15px），支持 Pointer 拖拽、←/→（16px / Shift 48px）、Home/End、Enter 与双击复位至 380px。
 */
export function MissionControlResizeHandle({
  effectiveWidth,
  minWidth = MC_DRAWER_WIDTH.min,
  maxWidth = MC_DRAWER_WIDTH.max,
  onDraggingChange,
}: MissionControlResizeHandleProps) {
  const { pick } = useI18n();
  const storedWidth = useMcDrawerWidth();
  const { setMcDrawerWidth } = usePrefsActions();
  const min = minWidth;
  const max = Math.max(min, maxWidth);
  const width = effectiveWidth || storedWidth;

  const [dragging, setDragging] = useState(false);
  const drag = useRef<{ x: number; width: number; scale: number } | null>(null);

  const stopDrag = () => {
    if (!drag.current) return;
    drag.current = null;
    setDragging(false);
    onDraggingChange?.(false);
  };

  const applyWidth = (next: number) => {
    setMcDrawerWidth(Math.min(max, Math.max(min, Math.round(next))));
  };

  const resetDefault = () => {
    setMcDrawerWidth(MC_DRAWER_WIDTH.default);
  };

  return (
    <div
      role="separator"
      aria-orientation="vertical"
      aria-label={pick({
        zh: '调整工作项详情抽屉宽度',
        en: 'Resize item detail drawer width',
      })}
      aria-valuemin={min}
      aria-valuemax={max}
      aria-valuenow={Math.round(width)}
      tabIndex={0}
      data-testid="mc-drawer-resize-handle"
      onKeyDown={(event) => {
        const delta = event.shiftKey ? SHIFT_STEP : STEP;
        if (event.key === 'ArrowLeft') applyWidth(width + delta);
        else if (event.key === 'ArrowRight') applyWidth(width - delta);
        else if (event.key === 'Home') applyWidth(min);
        else if (event.key === 'End') applyWidth(max);
        else if (event.key === 'Enter') resetDefault();
        else return;
        event.preventDefault();
      }}
      onDoubleClick={resetDefault}
      onPointerDown={(event) => {
        const scale =
          14 /
          parseFloat(
            getComputedStyle(document.documentElement).fontSize || '14',
          );
        drag.current = { x: event.clientX, width, scale };
        setDragging(true);
        onDraggingChange?.(true);
        if (typeof event.currentTarget.setPointerCapture === 'function') {
          try {
            event.currentTarget.setPointerCapture(event.pointerId);
          } catch {
            // Ignore synthetic test environments without active pointer id.
          }
        }
      }}
      onPointerMove={(event) => {
        const start = drag.current;
        if (!start) return;
        const delta = (event.clientX - start.x) * start.scale;
        applyWidth(start.width - delta);
      }}
      onPointerUp={stopDrag}
      onPointerCancel={stopDrag}
      onLostPointerCapture={stopDrag}
      className="group relative w-px shrink-0 bg-border outline-none"
    >
      <span
        aria-hidden="true"
        className="absolute -inset-x-[7px] inset-y-0 z-20 cursor-col-resize"
      />
      <span
        aria-hidden="true"
        className={cn(
          'pointer-events-none absolute inset-y-0 left-1/2 z-20 w-[3px] -translate-x-1/2 transition-opacity duration-150',
          dragging
            ? 'bg-foreground/35 opacity-100 delay-0'
            : 'bg-foreground/20 opacity-0 group-hover:opacity-100 group-hover:delay-200 group-focus-visible:bg-foreground/35 group-focus-visible:opacity-100 group-focus-visible:delay-0',
        )}
      />
    </div>
  );
}
