import { approvalStatusOf } from '../model/status';

import { Folded } from './ActionDetail';

import { useI18n } from '@/hooks/use-i18n';
import type { InboxItem } from '@/lib/api';

export function ResultBlock({ approval }: { approval: InboxItem }) {
  const { t, pick } = useI18n();
  const status = approvalStatusOf(approval);
  const note =
    approval.resolution &&
    typeof (approval.resolution as Record<string, unknown>).note === 'string'
      ? String((approval.resolution as Record<string, unknown>).note)
      : null;

  return (
    <div className="flex flex-col gap-1.5 text-xs">
      {status === 'rejected' && (
        <p className="text-muted-foreground">
          {pick({
            zh: '你拒绝了，没有执行。',
            en: 'You rejected this request; it was not executed.',
          })}
        </p>
      )}
      {status === 'ignored' && (
        <p className="text-muted-foreground">
          {pick({
            zh: '已忽略此待办项。',
            en: 'This item was ignored.',
          })}
        </p>
      )}
      {status === 'expired' && (
        <p className="text-muted-foreground">
          {pick({
            zh: '审批请求已过期。',
            en: 'This approval request has expired.',
          })}
        </p>
      )}
      {status === 'resolved' && (
        <p className="text-muted-foreground">
          {pick({
            zh: '已批准并继续执行。',
            en: 'Approved and execution resumed.',
          })}
        </p>
      )}
      {note && <Folded text={note} label={t('approval.note')} />}
    </div>
  );
}
