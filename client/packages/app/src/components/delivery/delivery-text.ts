import { timeOfDay } from '@/utils/format';

/** 投递状态文案需要的字段；会话里的行与跨会话的行都满足。 */
export interface DeliveryRow {
  channel: string;
  status: 'pending' | 'sent' | 'uncertain' | 'dead' | 'cancelled';
  not_before: string;
  parts: { status: 'pending' | 'sending' | 'sent' | 'uncertain' | 'failed' }[];
}

export type DeliveryTone = 'ok' | 'wait' | 'warn' | 'bad';

export function channelName(channel: string): string {
  if (channel === 'app') return 'App';
  if (channel === 'feishu') return '飞书';
  return channel;
}

/** 这行还在等安静时段过去：`not_before` 在现在之后。 */
export function isDeferred(row: DeliveryRow, now: number): boolean {
  return row.status === 'pending' && Date.parse(row.not_before) > now;
}

/** 状态的一句话：已发出、顺延到几点、失败、不确定。 */
export function deliveryLabel(row: DeliveryRow, now: number): string {
  switch (row.status) {
    case 'sent':
      return '已发出';
    case 'pending':
      return isDeferred(row, now)
        ? `顺延到 ${timeOfDay(row.not_before)} 发出`
        : '等待发出';
    case 'uncertain':
      return '不确定是否送达';
    case 'dead':
      return '发送失败';
    case 'cancelled':
      return '已取消';
  }
}

export function deliveryTone(row: DeliveryRow): DeliveryTone {
  if (row.status === 'sent') return 'ok';
  if (row.status === 'pending') return 'wait';
  if (row.status === 'uncertain') return 'warn';
  if (row.status === 'dead') return 'bad';
  return 'wait';
}

/** 不确定的是哪一段：只有一段时是“这条消息”，多段时列出第几段。 */
export function uncertainWhich(row: DeliveryRow): string {
  if (row.parts.length <= 1) return '这条消息';
  const parts = row.parts.flatMap((part, index) =>
    part.status === 'uncertain' ? [index + 1] : [],
  );
  if (!parts.length) return `这条消息（共 ${row.parts.length} 段）`;
  return `第 ${parts.join('、')} 段（共 ${row.parts.length} 段）`;
}
