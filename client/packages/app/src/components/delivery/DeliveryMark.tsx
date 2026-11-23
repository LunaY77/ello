import { AlertTriangle, Clock, Send, XCircle } from 'lucide-react';

import {
  channelName,
  deliveryLabel,
  deliveryTone,
  type DeliveryRow,
} from './delivery-text';

import { cn } from '@/utils/cn';

/** 投递状态的小标记：渠道加状态；已发出时是安静的灰色，需要留意的用警告色。 */
export function DeliveryMark({
  row,
  now,
  showChannel = true,
  className,
}: {
  row: DeliveryRow;
  now: number;
  showChannel?: boolean;
  className?: string;
}) {
  const tone = deliveryTone(row);
  const Icon =
    tone === 'bad'
      ? XCircle
      : tone === 'warn'
        ? AlertTriangle
        : tone === 'wait'
          ? Clock
          : Send;
  return (
    <span
      className={cn(
        'inline-flex items-center gap-1 text-2xs text-muted-foreground [&_svg]:size-3 [&_svg]:shrink-0',
        tone === 'warn' && 'text-warning',
        tone === 'bad' && 'text-destructive',
        className,
      )}
    >
      <Icon aria-hidden />
      {showChannel ? `${channelName(row.channel)} · ` : ''}
      {deliveryLabel(row, now)}
    </span>
  );
}
