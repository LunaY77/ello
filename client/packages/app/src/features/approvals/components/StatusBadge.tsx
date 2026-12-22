import { Ban, CheckCircle2, Clock, ShieldQuestion } from 'lucide-react';

import { approvalStatusKey, type ApprovalStatus } from '../model/status';

import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export function StatusBadge({ status }: { status: ApprovalStatus }) {
  const { t } = useI18n();
  return (
    <span
      className={cn(
        'inline-flex shrink-0 items-center gap-1 text-2xs whitespace-nowrap',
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
      {t(approvalStatusKey(status))}
    </span>
  );
}
