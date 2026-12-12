import { Folder } from 'lucide-react';
import { useEffect, useRef, type RefObject } from 'react';
import { createPortal } from 'react-dom';
import { toast } from 'sonner';

import { BotAvatar } from '@/components/bot-avatar';
import type { Bot } from '@/lib/api';

export type SidebarDragGhostData =
  | { kind: 'bot'; bot: Bot; displayName: string }
  | { kind: 'folder'; name: string };

export interface SidebarDragGhostProps {
  data: SidebarDragGhostData | null;
  ghostRef: RefObject<HTMLDivElement | null>;
}

/** 原生 Pointer Events 拖拽跟手 Ghost 胶囊（由指针回调直写 `translate3d` 实现 0ms 60fps 合成）。 */
export function SidebarDragGhost({ data, ghostRef }: SidebarDragGhostProps) {
  if (!data || typeof document === 'undefined') return null;

  return createPortal(
    <div
      ref={ghostRef}
      data-slot="sidebar-drag-ghost"
      aria-hidden="true"
      className="pointer-events-none fixed top-0 left-0 z-[9999] flex h-[34px] max-w-[220px] items-center gap-[7px] rounded-[8px] border border-border bg-popover pr-2.5 pl-[7px] text-[12.5px] font-medium text-popover-foreground shadow-md will-change-transform"
      style={{ transform: 'translate3d(-9999px, -9999px, 0)' }}
    >
      {data.kind === 'bot' ? (
        <>
          <BotAvatar
            botId={data.bot.id}
            icon={data.bot.icon}
            color={data.bot.color}
            avatar={data.bot.avatar_ref}
            name={data.displayName}
            size="xs"
            className="size-5 rounded-[5px]"
          />
          <span className="truncate">{data.displayName}</span>
        </>
      ) : (
        <>
          <Folder
            aria-hidden="true"
            className="size-3.5 shrink-0 text-muted-foreground"
            strokeWidth={1.75}
          />
          <span className="truncate">{data.name}</span>
        </>
      )}
    </div>,
    document.body,
  );
}

interface PauseableUndoToastProps {
  toastId: string | number;
  message: string;
  undoLabel: string;
  durationMs: number;
  onUndo: () => void | Promise<void>;
}

/** 支持指针悬停与窗口失焦自动暂停倒计时的 Sonner 撤销 Toast（4800ms）。 */
/** 解散文件夹后可悬停/失焦暂停倒计时的撤销 Toast 组件。 */
export function PauseableUndoToast({
  toastId,
  message,
  undoLabel,
  durationMs,
  onUndo,
}: PauseableUndoToastProps) {
  const remainingRef = useRef(durationMs);
  const startedAtRef = useRef<number | null>(null);
  const timerRef = useRef<number | null>(null);
  const hoveredRef = useRef(false);
  const blurredRef = useRef(false);
  const undoneRef = useRef(false);

  useEffect(() => {
    const clearTimer = () => {
      if (timerRef.current !== null) {
        window.clearTimeout(timerRef.current);
        timerRef.current = null;
      }
    };

    const pause = () => {
      if (startedAtRef.current !== null) {
        const elapsed = Date.now() - startedAtRef.current;
        remainingRef.current = Math.max(0, remainingRef.current - elapsed);
        startedAtRef.current = null;
      }
      clearTimer();
    };

    const resume = () => {
      if (hoveredRef.current || blurredRef.current || undoneRef.current) return;
      clearTimer();
      startedAtRef.current = Date.now();
      timerRef.current = window.setTimeout(() => {
        toast.dismiss(toastId);
      }, remainingRef.current);
    };

    const onBlur = () => {
      blurredRef.current = true;
      pause();
    };
    const onFocus = () => {
      blurredRef.current = false;
      resume();
    };

    window.addEventListener('blur', onBlur);
    window.addEventListener('focus', onFocus);
    resume();

    return () => {
      clearTimer();
      window.removeEventListener('blur', onBlur);
      window.removeEventListener('focus', onFocus);
    };
  }, [toastId]);

  const handlePointerEnter = () => {
    hoveredRef.current = true;
    if (startedAtRef.current !== null) {
      remainingRef.current = Math.max(
        0,
        remainingRef.current - (Date.now() - startedAtRef.current),
      );
      startedAtRef.current = null;
    }
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current);
      timerRef.current = null;
    }
  };

  const handlePointerLeave = () => {
    hoveredRef.current = false;
    if (blurredRef.current || undoneRef.current) return;
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current);
    }
    startedAtRef.current = Date.now();
    timerRef.current = window.setTimeout(() => {
      toast.dismiss(toastId);
    }, remainingRef.current);
  };

  return (
    <div
      data-slot="folder-undo-toast"
      data-testid="folder-ungroup-undo-toast"
      onPointerEnter={handlePointerEnter}
      onPointerLeave={handlePointerLeave}
      className="flex w-[320px] items-center justify-between gap-3 rounded-[8px] border border-border bg-popover px-3 py-2 text-[12.5px] text-popover-foreground shadow-md"
    >
      <span className="min-w-0 flex-1 truncate">{message}</span>
      <button
        type="button"
        data-testid="folder-ungroup-undo-btn"
        onClick={() => {
          if (undoneRef.current) return;
          undoneRef.current = true;
          toast.dismiss(toastId);
          void onUndo();
        }}
        className="shrink-0 rounded-[5px] border border-border bg-secondary px-2 py-1 text-[11.5px] font-medium text-foreground transition-colors hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring active:scale-95"
      >
        {undoLabel}
      </button>
    </div>
  );
}
