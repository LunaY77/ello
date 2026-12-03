import { Ban, CheckCircle2, Clock, ShieldQuestion } from 'lucide-react';

import { STATUS_TEXT, type ApprovalStatus } from '../model/status';

import { cn } from '@/utils/cn';

export function StatusBadge({ status }: { status: ApprovalStatus }) {
  return (
    <span
      className={cn(
        'inline-flex shrink-0 items-center gap-1 text-2xs',
        status === 'pending' && 'text-warning',
        status === 'rejected' && 'text-muted-foreground',
        status === 'ignored' && 'text-muted-foreground',
        status === 'expired' && 'text-muted-foreground',
        status === 'resolved' && 'text-foreground',
      )}
    >
      {status === 'pending' && (
        <ShieldQuestion aria-hidden className="size-3.5" />
      )}
      {status === 'rejected' && <Ban aria-hidden className="size-3.5" />}
      {(status === 'ignored' || status === 'expired') && (
        <Clock aria-hidden className="size-3.5" />
      )}
      {status === 'resolved' && (
        <CheckCircle2 aria-hidden className="size-3.5" />
      )}
      {STATUS_TEXT[status]}
    </span>
  );
}
