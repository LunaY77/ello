import type { RecordLine } from '@/lib/api';
import type { StreamBuffer as Draft } from '@/store/stream-buffer';

/** 记录里的一项输出：回答或推理，`seq` 用来保证一条记录只算给一份草稿。 */
interface Output {
  seq: number;
  runId: string;
  kind: 'text' | 'reasoning';
  text: string;
}

/**
 * 要显示的草稿，按段替换。草稿去掉之前，`/v1/changes` 可能先让 App 读到了这次输出的记录；
 * 这时记录和草稿会显示同一段内容，所以已在记录里的那几段不再显示：草稿开始之后（`seq > baseline`）
 * 出现了同一个 `run_id`、同一种（回答或推理）的记录，并且记录的文字以这一段开头。只比 `run_id`
 * 不够：同一次运行的上一次模型请求的记录可能晚于这份草稿才读到。
 *
 * 一条记录只算给一份草稿：草稿按开始顺序认领记录，先认领的是更早的那一份。同一次运行里相邻两次
 * 请求的输出开头相同时，上一次请求的记录迟到，只会让上一份草稿（还没去掉）隐藏，新的草稿保留。
 * 上一份草稿已经因为一次成功的重读去掉、这次重读又读到了更晚才开始的草稿之后的记录，这种交错
 * 无法从记录判断归属，仍按开头匹配处理。不知道 `baseline` 时照常显示。
 * 全部段都已在记录里的草稿整份不显示；没有段被替换时返回原来的数组。
 */
export function visibleDrafts(
  drafts: readonly Draft[],
  records: readonly RecordLine[],
): readonly Draft[] {
  if (!drafts.length) return drafts;
  const outputs = outputsOf(records);
  const persistedToolCalls = toolCallsOf(records);
  const endedRuns = endedRunsOf(records);
  const claimed = new Set<number>();
  let changed = false;
  const shown: Draft[] = [];
  for (const draft of drafts) {
    const items = remaining(
      draft,
      outputs,
      persistedToolCalls,
      endedRuns,
      claimed,
    );
    if (items === draft.items) shown.push(draft);
    else {
      changed = true;
      if (items.length) shown.push({ ...draft, items });
    }
  }
  return changed ? shown : drafts;
}

interface PersistedToolCall {
  seq: number;
  runId: string;
  callId: string;
}

function toolCallsOf(records: readonly RecordLine[]): PersistedToolCall[] {
  const calls: PersistedToolCall[] = [];
  for (const line of records) {
    if (line.kind !== 'item') continue;
    const { item, meta } = line.data;
    if (item.type === 'function_call') {
      calls.push({ seq: line.seq, runId: meta.run_id, callId: item.call_id });
    }
  }
  return calls;
}

function endedRunsOf(records: readonly RecordLine[]): Set<string> {
  const ended = new Set<string>();
  for (const line of records) {
    if (line.kind === 'run.ended') ended.add(line.data.run_id);
  }
  return ended;
}

function outputsOf(records: readonly RecordLine[]): Output[] {
  const outputs: Output[] = [];
  for (const line of records) {
    if (line.kind !== 'item') continue;
    const { item, meta } = line.data;
    if (item.type === 'message' && item.role === 'assistant')
      outputs.push({
        seq: line.seq,
        runId: meta.run_id,
        kind: 'text',
        text: item.content
          .map((part) => (part.type === 'output_text' ? part.text : ''))
          .join(''),
      });
    else if (item.type === 'reasoning')
      outputs.push({
        seq: line.seq,
        runId: meta.run_id,
        kind: 'reasoning',
        text: item.summary.map((part) => part.text).join('\n\n'),
      });
  }
  return outputs;
}

/**
 * 草稿里还没出现在记录里的段；一段也没被替换时返回原来的 `items`。
 * 当草稿已结束（`ended === true`）且同 `runId` 已有落盘结果或 `run.ended` 时，整份草稿彻底退场，
 * 避免后端未落盘或改写思考摘要时在已落盘正文下方遗留孤儿 `reasoning` / `tool` 草稿。
 */
function remaining(
  draft: Draft,
  outputs: readonly Output[],
  persistedToolCalls: readonly PersistedToolCall[],
  endedRuns: ReadonlySet<string>,
  claimed: Set<number>,
): Draft['items'] {
  if (draft.ended && endedRuns.has(draft.runId)) {
    return [];
  }

  if (draft.baseline === null) {
    if (!draft.ended) {
      const sameRunTools = new Set(
        persistedToolCalls
          .filter((tc) => tc.runId === draft.runId)
          .map((tc) => tc.callId),
      );
      if (sameRunTools.size === 0) return draft.items;
      const kept = draft.items.filter(
        (item) => item.kind !== 'tool' || !sameRunTools.has(item.callId),
      );
      return kept.length === draft.items.length ? draft.items : kept;
    }
    const sameRun = outputs.filter((output) => output.runId === draft.runId);
    if (!sameRun.length) return draft.items;
    let matchedAny = false;
    for (const item of draft.items) {
      if (item.kind === 'tool') continue;
      if (!item.text.trim()) continue;
      const match = sameRun.find(
        (output) =>
          !claimed.has(output.seq) &&
          output.kind === item.kind &&
          normalize(output.text).startsWith(normalize(item.text)),
      );
      if (match) {
        claimed.add(match.seq);
        matchedAny = true;
      }
    }
    if (matchedAny || sameRun.some((output) => !claimed.has(output.seq))) {
      return [];
    }
    return draft.items;
  }

  const baseline = draft.baseline;
  const newer = outputs.filter(
    (output) => output.seq > baseline && output.runId === draft.runId,
  );
  const newerToolIds = new Set(
    persistedToolCalls
      .filter((tc) => tc.seq > baseline && tc.runId === draft.runId)
      .map((tc) => tc.callId),
  );
  if (!newer.length && newerToolIds.size === 0) return draft.items;

  let matchedAny = false;
  // 只有空白的段不显示任何东西：记录到了就一起去掉。
  const kept: Draft['items'][number][] = [];
  for (const item of draft.items) {
    if (item.kind === 'tool') {
      if (newerToolIds.has(item.callId)) {
        matchedAny = true;
      } else {
        kept.push(item);
      }
      continue;
    }
    if (!item.text.trim()) continue;
    const match = newer.find(
      (output) =>
        !claimed.has(output.seq) &&
        output.kind === item.kind &&
        normalize(output.text).startsWith(normalize(item.text)),
    );
    if (!match) {
      kept.push(item);
    } else {
      claimed.add(match.seq);
      matchedAny = true;
    }
  }

  if (
    draft.ended &&
    (matchedAny || newer.some((output) => !claimed.has(output.seq)))
  ) {
    return [];
  }
  return kept.length === draft.items.length ? draft.items : kept;
}

function normalize(text: string): string {
  return text.replace(/\s+/g, ' ').trim();
}
