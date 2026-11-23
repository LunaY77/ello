import type { RecordLine } from '@/lib/api';
import type { Draft } from '@/store/shell';

/**
 * 要显示的草稿，按段替换。草稿去掉之前，`/v1/changes` 可能先让 App 读到了这次输出的记录；
 * 这时记录和草稿会显示同一段内容，所以已在记录里的那几段不再显示：草稿开始之后（`seq > baseline`）
 * 出现了同一个 `run_id`、同一种（回答或推理）的记录，并且记录的文字以这一段开头。只比 `run_id`
 * 不够：同一次运行的上一次模型请求的记录可能晚于这份草稿才读到。不知道 `baseline` 时照常显示。
 * 全部段都已在记录里的草稿整份不显示；没有段被替换时返回原来的数组。
 */
export function visibleDrafts(
  drafts: readonly Draft[],
  records: readonly RecordLine[],
): readonly Draft[] {
  if (!drafts.length) return drafts;
  let changed = false;
  const shown: Draft[] = [];
  for (const draft of drafts) {
    const items = remaining(draft, records);
    if (items === draft.items) shown.push(draft);
    else {
      changed = true;
      if (items.length) shown.push({ ...draft, items });
    }
  }
  return changed ? shown : drafts;
}

/** 草稿里还没出现在记录里的段；一段也没被替换时返回原来的 `items`。 */
function remaining(
  draft: Draft,
  records: readonly RecordLine[],
): Draft['items'] {
  if (draft.baseline === null) return draft.items;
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
  if (!outputs.length) return draft.items;
  // 只有空白的段不显示任何东西：记录到了就一起去掉。
  const kept = draft.items.filter(
    (item) =>
      item.text.trim() &&
      !outputs.some(
        (output) =>
          output.kind === item.kind &&
          normalize(output.text).startsWith(normalize(item.text)),
      ),
  );
  return kept.length === draft.items.length ? draft.items : kept;
}

function normalize(text: string): string {
  return text.replace(/\s+/g, ' ').trim();
}
