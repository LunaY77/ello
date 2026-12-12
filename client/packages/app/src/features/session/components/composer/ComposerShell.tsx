import type {
  DragEvent,
  KeyboardEvent,
  PointerEvent,
  ReactNode,
  RefObject,
} from 'react';

import { cn } from '@/utils/cn';

export interface ComposerFrameProps {
  flush?: boolean;
  disabled?: boolean;
  children: ReactNode;
}

/** 组合原语：Composer 外层居中宽度壳与禁用语义边界。 */
export function ComposerFrame({
  flush = false,
  disabled = false,
  children,
}: ComposerFrameProps) {
  return (
    <div
      className="ello-composer-shell @container w-full"
      aria-disabled={disabled || undefined}
      data-disabled={disabled ? 'true' : undefined}
    >
      <div
        className={cn(
          'ello-composer-inner mx-auto w-full',
          flush
            ? 'px-0'
            : 'ello-composer-inner--dock max-w-[calc(720rem/14+72rem/14)] px-9 pb-4 @max-[440px]:px-3 @max-[401px]:px-2',
        )}
      >
        {children}
      </div>
    </div>
  );
}

export interface ComposerCardProps {
  cardRef?: RefObject<HTMLDivElement | null>;
  focusModality: 'pointer' | 'keyboard';
  dragging?: boolean;
  disabled?: boolean;
  onPointerDownCapture?: (event: PointerEvent<HTMLDivElement>) => void;
  onKeyDownCapture?: (event: KeyboardEvent<HTMLDivElement>) => void;
  onDragEnter?: (event: DragEvent<HTMLDivElement>) => void;
  onDragOver?: (event: DragEvent<HTMLDivElement>) => void;
  onDragLeave?: (event: DragEvent<HTMLDivElement>) => void;
  onDrop?: (event: DragEvent<HTMLDivElement>) => void;
  children: ReactNode;
}

/** 组合原语：Composer 卡片容器（焦点模态追踪与可选文件拖拽高亮）。 */
export function ComposerCard({
  cardRef,
  focusModality,
  dragging = false,
  disabled = false,
  onPointerDownCapture,
  onKeyDownCapture,
  onDragEnter,
  onDragOver,
  onDragLeave,
  onDrop,
  children,
}: ComposerCardProps) {
  return (
    <div
      ref={cardRef}
      data-testid="composer-card"
      data-focus-modality={focusModality}
      onPointerDownCapture={onPointerDownCapture}
      onKeyDownCapture={onKeyDownCapture}
      onDragEnter={onDragEnter}
      onDragOver={onDragOver}
      onDragLeave={onDragLeave}
      onDrop={onDrop}
      className={cn(
        'ello-composer-card relative rounded-xl border border-border bg-card shadow-none transition-[border-color] duration-[120ms] hover:border-[var(--input)]',
        dragging && 'border-dashed border-ring',
        disabled && 'pointer-events-none opacity-60',
      )}
    >
      {children}
    </div>
  );
}

export interface ComposerToolbarProps {
  children: ReactNode;
}

/** 组合原语：Composer 底部工具栏槽位（由具体变体显式装配控件）。 */
export function ComposerToolbar({ children }: ComposerToolbarProps) {
  return (
    <div className="ello-composer-toolbar">
      <div className="ello-composer-toolbar-row flex items-center gap-1 px-2 pb-2">
        {children}
      </div>
    </div>
  );
}
