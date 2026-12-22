import { pickText, type Locale } from '@/lib/i18n';
import { channelName, timeOfDay } from '@/utils/format';

export { channelName };

/** 投递状态文案需要的字段；会话里的行与跨会话的行都满足。 */
export interface DeliveryRow {
  channel: string;
  status: 'pending' | 'sent' | 'uncertain' | 'dead' | 'cancelled';
  not_before: string;
  parts: { status: 'pending' | 'sending' | 'sent' | 'uncertain' | 'failed' }[];
}

export type DeliveryTone = 'ok' | 'wait' | 'warn' | 'bad';

/** 这行还在等免打扰时段过去：`not_before` 在现在之后。 */
export function isDeferred(row: DeliveryRow, now: number): boolean {
  return row.status === 'pending' && Date.parse(row.not_before) > now;
}

/** 状态的一句话：已发出、顺延到几点、失败、不确定。 */
export function deliveryLabel(
  row: DeliveryRow,
  now: number,
  locale: Locale = 'zh-CN',
): string {
  switch (row.status) {
    case 'sent':
      return pickText(locale, { zh: '已发出', en: 'Sent' });
    case 'pending':
      return isDeferred(row, now)
        ? pickText(locale, {
            zh: `顺延到 ${timeOfDay(row.not_before, locale)} 发出`,
            en: `Deferred until ${timeOfDay(row.not_before, locale)}`,
          })
        : pickText(locale, { zh: '等待发出', en: 'Pending' });
    case 'uncertain':
      return pickText(locale, {
        zh: '不确定是否送达',
        en: 'Delivery uncertain',
      });
    case 'dead':
      return pickText(locale, { zh: '发送失败', en: 'Failed to send' });
    case 'cancelled':
      return pickText(locale, { zh: '已取消', en: 'Cancelled' });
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
export function uncertainWhich(
  row: DeliveryRow,
  locale: Locale = 'zh-CN',
): string {
  if (row.parts.length <= 1) {
    return pickText(locale, { zh: '这条消息', en: 'This message' });
  }
  const parts = row.parts.flatMap((part, index) =>
    part.status === 'uncertain' ? [index + 1] : [],
  );
  if (!parts.length) {
    return pickText(locale, {
      zh: `这条消息（共 ${row.parts.length} 段）`,
      en: `This message (${row.parts.length} parts)`,
    });
  }
  return pickText(locale, {
    zh: `第 ${parts.join('、')} 段（共 ${row.parts.length} 段）`,
    en: `Part ${parts.join(', ')} of ${row.parts.length}`,
  });
}
