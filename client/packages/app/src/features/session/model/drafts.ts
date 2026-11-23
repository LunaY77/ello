import type { RecordLine } from '@/lib/api';
import type { Draft } from '@/store/shell';

/**
 * 要显示的草稿。草稿已经去掉之前，`/v1/changes` 可能先让 App 读到了这次输出的记录；
 * 这时记录和草稿会显示同一段内容，所以提前不显示它：草稿开始之后（`seq > baseline`）出现了
 * 同一个 `run_id` 的回答或推理记录，并且记录的文字以草稿的文字开头。只比 `run_id` 不够：
 * 同一次运行的上一次模型请求的记录可能晚于这份草稿才读到。不知道 `baseline` 时照常显示。
 */
export function visibleDrafts(
  drafts: readonly Draft[],
  records: readonly RecordLine[],
): readonly Draft[] {
  if (!drafts.length) return drafts;
  const shown = drafts.filter((draft) => !covered(draft, records));
  return shown.length === drafts.length ? drafts : shown;
}

function covered(draft: Draft, records: readonly RecordLine[]): boolean {
  if (draft.baseline === null) return false;
  const outputs: { kind: 'text' | 'reasoning'; text: string }[] = [];
  for (let index = records.length - 1; index >= 0; index--) {
    const line = records[index]!;
    if (line.seq <= draft.baseline) break;
    if (line.kind !== 'item' || line.data.meta.run_id !== draft.runId) continue;
    const { item } = line.data;
    if (item.type === 'message' && item.role === 'assistant')
      outputs.push({
        kind: 'text',
        text: item.content
          .map((part) => (part.type === 'output_text' ? part.text : ''))
          .join(''),
      });
    else if (item.type === 'reasoning')
      outputs.push({
        kind: 'reasoning',
        text: item.summary.map((part) => part.text).join('\n\n'),
      });
  }
  if (!outputs.length) return false;
  const items = draft.items.filter((item) => item.text.trim());
  if (!items.length) return true;
  return items.every((item) =>
    outputs.some(
      (output) =>
        output.kind === item.kind &&
        normalize(output.text).startsWith(normalize(item.text)),
    ),
  );
}

function normalize(text: string): string {
  return text.replace(/\s+/g, ' ').trim();
}
