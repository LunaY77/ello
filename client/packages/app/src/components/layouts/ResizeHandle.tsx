import { useRef } from 'react';

import { SIDEBAR_WIDTH, usePrefsStore } from '@/store/prefs';

const STEP = 16;

/** 侧栏分隔线：拖动在 220–400px 之间调整；←/→ 每次 16px，Home/End 到最小/最大，双击恢复缺省。 */
export function ResizeHandle({
  onDraggingChange,
}: {
  onDraggingChange?: (dragging: boolean) => void;
}) {
  const width = usePrefsStore((state) => state.sidebar.width);
  const setWidth = usePrefsStore((state) => state.setSidebarWidth);
  const drag = useRef<{ x: number; width: number; scale: number } | null>(null);
  const stopDrag = () => {
    if (!drag.current) return;
    drag.current = null;
    onDraggingChange?.(false);
  };
  return (
    <div
      role="separator"
      aria-orientation="vertical"
      aria-label="调整侧栏宽度"
      aria-valuemin={SIDEBAR_WIDTH.min}
      aria-valuemax={SIDEBAR_WIDTH.max}
      aria-valuenow={width}
      tabIndex={0}
      onKeyDown={(event) => {
        if (event.key === 'ArrowLeft') setWidth(width - STEP);
        else if (event.key === 'ArrowRight') setWidth(width + STEP);
        else if (event.key === 'Home') setWidth(SIDEBAR_WIDTH.min);
        else if (event.key === 'End') setWidth(SIDEBAR_WIDTH.max);
        else return;
        event.preventDefault();
      }}
      onDoubleClick={() => {
        setWidth(SIDEBAR_WIDTH.default);
      }}
      onPointerDown={(event) => {
        // 宽度以 14px 根字号为基准存储：拖动的屏幕像素按当前根字号换算。
        const scale =
          14 /
          parseFloat(
            getComputedStyle(document.documentElement).fontSize || '14',
          );
        drag.current = { x: event.clientX, width, scale };
        onDraggingChange?.(true);
        event.currentTarget.setPointerCapture(event.pointerId);
      }}
      onPointerMove={(event) => {
        const start = drag.current;
        if (start)
          setWidth(start.width + (event.clientX - start.x) * start.scale);
      }}
      onPointerUp={stopDrag}
      onPointerCancel={stopDrag}
      onLostPointerCapture={stopDrag}
      className="absolute inset-y-0 right-0 z-10 w-1 cursor-col-resize border-r border-sidebar-border transition-colors outline-none hover:bg-ring/20 focus-visible:bg-ring/40"
    />
  );
}
