import { memo } from 'react';

import type { OutboxRow } from '../../model/outbox-placement';

import { Markdown } from './Markdown';

import { DeliveryMark, ResolveActions } from '@/components/delivery';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

/**
 * 对话里的一行待发送队列：
 * - 主动消息（`proactive`）是 Ello 没等你开口、主动发的，显示成一张“Ello 主动发给你”的卡片，带渠道与投递状态；
 * - 其余（回复、通知）的文字已经在对话里，只在没有发出时留一行小标记；
 * - 不确定的行在提供回调时显示“确认已送达”“重新发送”两个按钮。
 */
export const OutboxItem = memo(function OutboxItem({
  row,
  now,
  onResolve,
}: {
  row: OutboxRow;
  now: number;
  onResolve?: (
    id: string | number,
    action: 'mark_sent' | 'resend',
  ) => Promise<void>;
}) {
  const { pick } = useI18n();
  const proactive = row.kind === 'proactive';
  if (!proactive && row.status === 'sent') return null;
  const resolve =
    row.status === 'uncertain' && onResolve ? (
      <ResolveActions
        row={row}
        onResolve={async (action) => {
          await onResolve(row.id, action);
        }}
      />
    ) : null;
  if (!proactive)
    return (
      <div className="flex flex-col gap-2 text-xs">
        <DeliveryMark row={row} now={now} />
        {resolve}
      </div>
    );
  const proactiveHeading = pick({
    zh: 'Ello 主动发给你',
    en: 'Message from Ello',
  });
  return (
    <section
      aria-label={proactiveHeading}
      className={cn(
        'flex flex-col gap-2 rounded-xl border border-border bg-card px-4 py-3',
        row.status === 'uncertain' && 'border-warning/50',
        row.status === 'dead' && 'border-destructive/40',
      )}
    >
      <div className="flex items-center gap-2 text-2xs text-muted-foreground">
        <span className="font-medium">{proactiveHeading}</span>
        <span aria-hidden>·</span>
        <DeliveryMark row={row} now={now} />
      </div>
      <div className="text-base leading-[1.6]">
        <Markdown text={row.text} streaming={false} />
      </div>
      {row.status === 'dead' && row.error && (
        <p className="text-xs text-destructive">{row.error}</p>
      )}
      {resolve}
    </section>
  );
});
