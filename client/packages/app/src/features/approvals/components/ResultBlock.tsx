import { approvalStatusOf } from '../model/status';

import { Folded } from './ActionDetail';

import type { InboxItem } from '@/lib/api';

export function ResultBlock({ approval }: { approval: InboxItem }) {
  const status = approvalStatusOf(approval);
  const note =
    approval.resolution &&
    typeof (approval.resolution as Record<string, unknown>).note === 'string'
      ? String((approval.resolution as Record<string, unknown>).note)
      : null;

  return (
    <div className="flex flex-col gap-1.5 text-xs">
      {status === 'rejected' && (
        <p className="text-muted-foreground">你拒绝了，没有执行。</p>
      )}
      {status === 'ignored' && (
        <p className="text-muted-foreground">已忽略此待办项。</p>
      )}
      {status === 'expired' && (
        <p className="text-muted-foreground">审批请求已过期。</p>
      )}
      {status === 'resolved' && (
        <p className="text-muted-foreground">已批准并继续执行。</p>
      )}
      {note && <Folded text={note} label="备注" />}
    </div>
  );
}
