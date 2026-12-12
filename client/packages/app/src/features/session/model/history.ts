import { eventInput } from './event-input';

import type { RecordLine } from '@/lib/api';

/** 已加载的记录里你说过的话（去掉事件头），旧的在前：输入框 ↑ 浏览用。 */
export function ownerHistory(records: readonly RecordLine[]): string[] {
  const out: string[] = [];
  for (const line of records) {
    if (line.kind !== 'item') continue;
    const { item, meta } = line.data;
    if (item.type !== 'message' || item.role !== 'user') continue;
    if (meta.input_id?.startsWith('resume:')) continue;
    const text =
      typeof item.content === 'string'
        ? item.content
        : item.content
            .map((part) => (part.type === 'input_text' ? part.text : ''))
            .join('\n');
    const input = eventInput(text, meta.event, line.source_kind);
    if (input.kind !== null && input.kind !== 'owner.message') continue;
    if (input.body.trim()) out.push(input.body);
  }
  return out;
}
