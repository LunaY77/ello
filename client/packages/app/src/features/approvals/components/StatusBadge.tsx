import { Ban, CircleAlert, Clock, ShieldQuestion } from 'lucide-react';

import { STATUS_TEXT } from '../model/status';

import { Breathing } from '@/components/status';
import type { ApprovalStatus } from '@/lib/api';
import { cn } from '@/utils/cn';

/**
 * 审批状态：图标加人话。`executed` 只表示执行器处理完了这一行，做没做成要看执行结果，
 * 所以它不画成功的对勾。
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
      )}
    >
      {status === 'pending' && (
        <ShieldQuestion aria-hidden className="size-3.5" />
      )}
      {status === 'denied' && <Ban aria-hidden className="size-3.5" />}
      {status === 'allowed' && <Clock aria-hidden className="size-3.5" />}
      {status === 'executing' && <Breathing />}
      {status === 'uncertain' && (
        <CircleAlert aria-hidden className="size-3.5" />
      )}
      {STATUS_TEXT[status]}
    </span>
  );
}
