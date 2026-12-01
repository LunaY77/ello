import { useRef } from 'react';

import { RIGHT_PANEL_WIDTH, SIDEBAR_WIDTH, usePrefsStore } from '@/store/prefs';
import { cn } from '@/utils/cn';

const STEP = 16;

interface Props {
  /** 默认控制左侧栏；`right` 控制右侧辅助栏。 */
  side?: 'left' | 'right';
  onDraggingChange?: (dragging: boolean) => void;
}

/** 分隔线：拖动调整左右侧栏宽度；←/→ 每次 16px，Home/End 到最小/最大，双击恢复缺省。 */
export function ResizeHandle({ side = 'left', onDraggingChange }: Props) {
  const isRight = side === 'right';
  const width = usePrefsStore((state) =>
    isRight ? state.rightPanel.width : state.sidebar.width,
  );
  const setWidth = usePrefsStore((state) =>
    isRight ? state.setRightPanelWidth : state.setSidebarWidth,
  );
  const bounds = isRight ? RIGHT_PANEL_WIDTH : SIDEBAR_WIDTH;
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
      aria-label={isRight ? '调整右侧栏宽度' : '调整侧栏宽度'}
      aria-valuemin={bounds.min}
      aria-valuemax={bounds.max}
      aria-valuenow={width}
      tabIndex={0}
      onKeyDown={(event) => {
        if (event.key === 'ArrowLeft')
          setWidth(isRight ? width + STEP : width - STEP);
        else if (event.key === 'ArrowRight')
          setWidth(isRight ? width - STEP : width + STEP);
        else if (event.key === 'Home') setWidth(bounds.min);
        else if (event.key === 'End') setWidth(bounds.max);
        else return;
        event.preventDefault();
      }}
      onDoubleClick={() => {
        setWidth(bounds.default);
      }}
      onPointerDown={(event) => {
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
        if (!start) return;
        const delta = (event.clientX - start.x) * start.scale;
        setWidth(isRight ? start.width - delta : start.width + delta);
      }}
      onPointerUp={stopDrag}
      onPointerCancel={stopDrag}
      onLostPointerCapture={stopDrag}
      className={cn(
        'absolute inset-y-0 z-20 w-1.5 cursor-col-resize transition-colors outline-none hover:bg-ring/30 focus-visible:bg-ring/50',
        isRight
          ? 'left-0 border-l border-sidebar-border'
          : 'right-0 border-r border-sidebar-border',
      )}
    />
  );
}
