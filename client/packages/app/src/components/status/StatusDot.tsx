import { STATUS_TEXT, type RunStatus } from './status-text';

import { cn } from '@/utils/cn';

export type StatusDotValue = RunStatus | 'needs_you';

const STATUS_DOT_LABEL: Record<StatusDotValue, string> = {
  ...STATUS_TEXT,
  needs_you: '待处理',
};

/** 极克制 6px 状态点：运行中为静蓝呼吸点，Needs you 为暖琥珀点，空闲不显示。读屏读出等价文字。 */
export function StatusDot({
  status,
  className,
}: {
  status: StatusDotValue;
  className?: string;
}) {
  if (status === 'idle') return null;
  const label = STATUS_DOT_LABEL[status];
  return (
    <span
      data-slot="status-dot"
      data-status={status}
      className={cn('relative inline-flex size-1.5 shrink-0', className)}
      title={label}
    >
      <span
        aria-hidden="true"
        className={cn(
          'size-1.5 rounded-full',
          status === 'running' && 'animate-breathe bg-running',
          status === 'needs_you' && 'bg-warning-dot',
          status === 'failed' && 'bg-destructive',
          status === 'interrupted' && 'bg-warning',
        )}
      />
      <span className="sr-only">{label}</span>
    </span>
  );
}
