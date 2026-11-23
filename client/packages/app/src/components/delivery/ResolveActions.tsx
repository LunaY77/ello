import { useState } from 'react';

import { uncertainWhich, type DeliveryRow } from './delivery-text';

import { Button } from '@/components/ui/button';
import type { ResolveAction } from '@/lib/api';
import { describeError } from '@/lib/errors';

/**
 * 一行不确定的投递：说明哪部分不确定，提醒先去飞书看一眼，再给两个按钮——
 * “已经发出了”（核对为已发出）和“重新发送”。操作失败时在按钮下面显示原因。
 */
export function ResolveActions({
  row,
  onResolve,
}: {
  row: DeliveryRow;
  onResolve(action: ResolveAction): Promise<void>;
}) {
  const [busy, setBusy] = useState<ResolveAction | null>(null);
  const [error, setError] = useState<string | null>(null);
  const run = async (action: ResolveAction) => {
    setBusy(action);
    setError(null);
    try {
      await onResolve(action);
    } catch (reason) {
      setError(describeError(reason).text);
    } finally {
      setBusy(null);
    }
  };
  return (
    <div className="flex flex-col gap-2 text-xs">
      <p className="text-muted-foreground">
        {uncertainWhich(row)}
        发出时断了，不知道对方收到没有。先去飞书看一眼，再选：
      </p>
      <div className="flex flex-wrap items-center gap-2">
        <Button
          size="xs"
          variant="outline"
          disabled={busy !== null}
          onClick={() => void run('mark_sent')}
        >
          已经发出了
        </Button>
        <Button
          size="xs"
          variant="outline"
          disabled={busy !== null}
          onClick={() => void run('resend')}
        >
          重新发送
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
