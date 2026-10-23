import { STATUS_TEXT, type RunStatus } from './status-text';

import { cn } from '@/utils/cn';

/** 状态点：运行中为呼吸点，其余为实心点；空闲不显示。读屏读出等价文字。 */
export function StatusDot({
  status,
  className,
}: {
  status: RunStatus;
  className?: string;
}) {
  if (status === 'idle') return null;
  return (
    <span
      className={cn('relative inline-flex size-1.5 shrink-0', className)}
      title={STATUS_TEXT[status]}
    >
      <span
        aria-hidden
        className={cn(
          'size-1.5 rounded-full',
          status === 'running' && 'animate-breathe bg-success',
          status === 'queued' && 'bg-muted-foreground',
          status === 'failed' && 'bg-destructive',
          status === 'interrupted' && 'bg-warning',
        )}
      />
      <span className="sr-only">{STATUS_TEXT[status]}</span>
    </span>
  );
}
