import { AlertTriangle, Clock, Send, XCircle } from 'lucide-react';

import {
  channelName,
  deliveryLabel,
  deliveryTone,
  type DeliveryRow,
} from './delivery-text';

import { useI18n } from '@/hooks/use-i18n';
import { useNow } from '@/hooks/use-now';
import { cn } from '@/utils/cn';

/** 投递状态的小标记：渠道加状态；已发出时是安静的灰色，需要留意的用警告色。 */
export function DeliveryMark({
  row,
  now: fixedNow,
  showChannel = true,
  className,
}: {
  row: DeliveryRow;
  now?: number;
  showChannel?: boolean;
  className?: string;
}) {
  const { locale } = useI18n();
  const liveNow = useNow(
    fixedNow === undefined && row.status === 'pending',
    30_000,
  );
  const now = fixedNow ?? liveNow;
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
      {showChannel ? `${channelName(row.channel, locale)} · ` : ''}
      {deliveryLabel(row, now, locale)}
    </span>
  );
}
