import { useEffect, useRef } from 'react';

import { cn } from '@/utils/cn';

interface Props {
  initial: string;
  /** 保存为修剪后的文本；取消或为空时为 null。 */
  onDone: (value: string | null) => void;
  label: string;
  maxLength?: number;
  className?: string;
}

/** 原地编辑：预填并全选，↩ 保存，esc 取消，失焦保存。 */
export function InlineEdit({
  initial,
  onDone,
  label,
  maxLength = 80,
  className,
}: Props) {
  const ref = useRef<HTMLInputElement>(null);
  const done = useRef(false);
  useEffect(() => {
    ref.current?.focus();
    ref.current?.select();
  }, []);
  const finish = (value: string | null) => {
    if (done.current) return;
    done.current = true;
    onDone(value === null ? null : value.trim() || null);
  };
  return (
    <input
      ref={ref}
      aria-label={label}
      defaultValue={initial}
      maxLength={maxLength}
      onKeyDown={(event) => {
        if (event.nativeEvent.isComposing) return;
        if (event.key === 'Enter') finish(event.currentTarget.value);
        if (event.key === 'Escape') {
          event.stopPropagation();
          finish(null);
        }
      }}
      onBlur={(event) => {
        finish(event.currentTarget.value);
      }}
      className={cn(
        'h-8 w-full rounded-md border border-ring bg-background px-3 text-sm outline-none',
        className,
      )}
    />
  );
}
