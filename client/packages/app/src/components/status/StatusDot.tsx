import { runStatusText, type RunStatus } from './status-text';

import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export type StatusDotValue = RunStatus | 'needs_you';

/** 极克制 6px 状态点：运行中为静蓝呼吸点，Needs you 为暖琥珀点，空闲不显示。读屏读出等价文字。 */
export function StatusDot({
  status,
  className,
}: {
  status: StatusDotValue;
  className?: string;
}) {
  const { locale } = useI18n();
  if (status === 'idle') return null;
  const label = runStatusText(status, locale);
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
