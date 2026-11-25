import { Ban, CircleAlert, CircleX, Clock, ShieldQuestion } from 'lucide-react';

import { STATUS_TEXT } from '../model/status';

import { Breathing } from '@/components/status';
import type { ApprovalStatus } from '@/lib/api';
import { cn } from '@/utils/cn';

/**
 * 审批状态：图标加人话。`failed` 标示执行失败；`executed` 表示执行器运行结束，不画成功对勾。
 */
export function StatusBadge({ status }: { status: ApprovalStatus }) {
  return (
    <span
      className={cn(
        'inline-flex shrink-0 items-center gap-1 text-2xs',
        status === 'pending' && 'text-warning',
        status === 'uncertain' && 'text-warning',
        status === 'denied' && 'text-muted-foreground',
        status === 'allowed' && 'text-muted-foreground',
        status === 'executing' && 'text-success',
        status === 'executed' && 'text-foreground',
        status === 'failed' && 'text-destructive',
      )}
    >
      {status === 'pending' && (
        <ShieldQuestion aria-hidden className="size-3.5" />
      )}
      {status === 'denied' && <Ban aria-hidden className="size-3.5" />}
      {status === 'allowed' && <Clock aria-hidden className="size-3.5" />}
      {status === 'executing' && <Breathing />}
      {status === 'failed' && <CircleX aria-hidden className="size-3.5" />}
      {status === 'uncertain' && (
        <CircleAlert aria-hidden className="size-3.5" />
      )}
      {STATUS_TEXT[status]}
    </span>
  );
}
