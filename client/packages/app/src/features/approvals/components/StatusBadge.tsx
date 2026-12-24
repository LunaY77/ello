import { Ban, CheckCircle2, Clock, ShieldQuestion } from 'lucide-react';

import { approvalStatusKey, type ApprovalStatus } from '../model/status';

import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export function StatusBadge({ status }: { status: ApprovalStatus }) {
  const { t } = useI18n();
  const isApproved = status === 'resolved' || status === 'approved';
  const isRejectedOrCancelled = status === 'rejected' || status === 'cancelled';
  return (
    <span
      className={cn(
        'inline-flex shrink-0 items-center gap-1 text-2xs whitespace-nowrap',
        status === 'pending' && 'text-warning',
        isRejectedOrCancelled && 'text-muted-foreground',
        (status === 'ignored' ||
          status === 'expired' ||
          status === 'superseded') &&
          'text-muted-foreground',
        isApproved && 'text-foreground',
      )}
    >
      {status === 'pending' && (
        <ShieldQuestion aria-hidden className="size-3.5" />
      )}
      {isRejectedOrCancelled && <Ban aria-hidden className="size-3.5" />}
      {(status === 'ignored' ||
        status === 'expired' ||
        status === 'superseded') && <Clock aria-hidden className="size-3.5" />}
      {isApproved && <CheckCircle2 aria-hidden className="size-3.5" />}
      {t(approvalStatusKey(status))}
    </span>
  );
}
