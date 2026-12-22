import { useState } from 'react';
import { toast } from 'sonner';

import { uncertainWhich, type DeliveryRow } from './delivery-text';

import { Button } from '@/components/ui/button';
import { useI18n } from '@/hooks/use-i18n';
import { describeError, isConflict } from '@/lib/errors';

export type ResolveAction = 'mark_sent' | 'resend';

/**
 * 一行不确定的投递：说明哪部分不确定，提醒请先在飞书中确认是否收到，再给两个按钮——
 * “确认已送达”（核对为已发出）和“重新发送”。操作失败时在按钮下面显示原因。
 */
export function ResolveActions({
  row,
  onResolve,
}: {
  row: DeliveryRow;
  onResolve: (action: ResolveAction) => Promise<void>;
}) {
  const { locale, pick } = useI18n();
  const [busy, setBusy] = useState<ResolveAction | null>(null);
  const [error, setError] = useState<string | null>(null);
  const run = async (action: ResolveAction) => {
    setBusy(action);
    setError(null);
    try {
      await onResolve(action);
    } catch (reason) {
      // 服务已经重读，这一行多半马上消失，所以原因用 toast 说。
      if (isConflict(reason)) {
        toast.error(
          pick({
            zh: '这条消息已经处理过了，不再需要核对，列表已更新。',
            en: 'This message was already handled; the list has been updated.',
          }),
        );
      } else {
        setError(describeError(reason, locale).text);
      }
    } finally {
      setBusy(null);
    }
  };
  const which = uncertainWhich(row, locale);
  return (
    <div className="flex flex-col gap-2 text-xs">
      <p className="text-muted-foreground">
        {pick({
          zh: `${which}发出时中断，不确定对方是否收到。请先在飞书中确认是否收到，再选择：`,
          en: `${which} was interrupted while sending. Check Feishu to see if it arrived, then choose:`,
        })}
      </p>
      <div className="flex flex-wrap items-center gap-2">
        <Button
          size="xs"
          variant="outline"
          disabled={busy !== null}
          onClick={() => void run('mark_sent')}
        >
          {pick({ zh: '确认已送达', en: 'Mark as sent' })}
        </Button>
        <Button
          size="xs"
          variant="outline"
          disabled={busy !== null}
          onClick={() => void run('resend')}
        >
          {pick({ zh: '重新发送', en: 'Resend' })}
        </Button>
      </div>
      {error && (
        <p role="alert" className="text-destructive">
          {error}
        </p>
      )}
    </div>
  );
}
