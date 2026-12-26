import type { Step } from './step-types';

import type { RecordLine } from '@/lib/api';
import type {
  StreamBuffer as Draft,
  StreamBufferItem,
  StreamToolItem,
} from '@/store/stream-buffer';

/** 记录里的一项输出：回答或推理，`seq` 用来保证一条记录只算给一份草稿。 */
interface Output {
  seq: number;
  runId: string;
  kind: 'text' | 'reasoning';
  text: string;
  normalizedText: string;
}

interface PersistedToolCall {
  seq: number;
  runId: string;
  callId: string;
}

/**
 * 持久化记录的预计算草稿对账索引（仅在 `transcript.records` 变更时构建一次）：
 * - 按 `runId` 哈希分桶索引已落盘正文/推理与工具调用，避免每个流式 Token 重扫全量历史记录；
 * - 预先归一化输出文本，消除流式热路径上对历史长文本的重复空白折叠；
 * - 记录所有已落盘 `run.ended` 的 `runId`，用于终态草稿 O(1) 退场判定。
 */
export interface PersistedDraftIndex {
  readonly outputsByRunId: ReadonlyMap<string, readonly Output[]>;
  readonly toolCallsByRunId: ReadonlyMap<string, readonly PersistedToolCall[]>;
  readonly endedRuns: ReadonlySet<string>;
}

const EMPTY_OUTPUTS: readonly Output[] = [];
const EMPTY_TOOL_CALLS: readonly PersistedToolCall[] = [];

/**
 * 单遍 O(N) 扫描持久化记录并构建 `PersistedDraftIndex`，供 `visibleDraftsWithIndex` 在流式渲染期间 O(1) 查询。
 */
export function indexPersistedRecordsForDrafts(
  records: readonly RecordLine[],
): PersistedDraftIndex {
  const outputsByRunId = new Map<string, Output[]>();
  const toolCallsByRunId = new Map<string, PersistedToolCall[]>();
  const endedRuns = new Set<string>();

  for (const line of records) {
    if (line.kind === 'run.ended') {
      endedRuns.add(line.data.run_id);
      continue;
    }
    if (line.kind !== 'item') continue;
    const { item, meta } = line.data;
    const runId = meta.run_id;
    if (item.type === 'function_call') {
      const bucket = toolCallsByRunId.get(runId);
      const entry: PersistedToolCall = {
        seq: line.seq,
        runId,
        callId: item.call_id,
      };
      if (bucket) bucket.push(entry);
      else toolCallsByRunId.set(runId, [entry]);
    } else if (item.type === 'message' && item.role === 'assistant') {
      const text = item.content
        .map((part) => (part.type === 'output_text' ? part.text : ''))
        .join('');
      const bucket = outputsByRunId.get(runId);
      const entry: Output = {
        seq: line.seq,
        runId,
        kind: 'text',
        text,
        normalizedText: normalize(text),
      };
      if (bucket) bucket.push(entry);
      else outputsByRunId.set(runId, [entry]);
    } else if (item.type === 'reasoning') {
      const text = item.summary.map((part) => part.text).join('\n\n');
      const bucket = outputsByRunId.get(runId);
      const entry: Output = {
        seq: line.seq,
        runId,
        kind: 'reasoning',
        text,
        normalizedText: normalize(text),
      };
      if (bucket) bucket.push(entry);
      else outputsByRunId.set(runId, [entry]);
    }
  }

  return { outputsByRunId, toolCallsByRunId, endedRuns };
}

/**
 * 结合预构建的 `PersistedDraftIndex` 计算仍需展示的流式草稿，按段去重以避免与已落盘记录重复显示：
 * - 当持久化记录中已存在同 `runId` 的 `run.ended` 时，整份草稿立即退场；
 * - 已知 `baseline` 时，仅与 `seq > baseline` 且同 `runId` 的落盘输出按前缀与 `callId` 去重，
 *   且每条落盘记录仅允许被按序认领一次；
 * - 当 `baseline === null`（草稿开始前尚未加载基线记录）时：
 *   - 仍在流式输出中且携带已落盘 `tool` 锚点时，以最后一个已落盘工具 `call_id` 序号为界分段去重，
 *     无工具锚点时完整保留草稿；
 *   - 已封口（`ended === true`）且同 `runId` 已有落盘输出或工具记录时整份退场。
 * - 若没有任何草稿分段被剥离，直接返回原 `drafts` 引用以保持下游引用稳定。
 */
export function visibleDraftsWithIndex(
  drafts: readonly Draft[],
  index: PersistedDraftIndex,
): readonly Draft[] {
  if (!drafts.length) return drafts;
  const claimed = new Set<number>();
  let changed = false;
  const shown: Draft[] = [];
  for (const draft of drafts) {
    const items = remaining(draft, index, claimed);
    if (items === draft.items) shown.push(draft);
    else {
      changed = true;
      if (items.length) shown.push({ ...draft, items });
    }
  }
  return changed ? shown : drafts;
}

/**
 * 便捷入口：直接基于 `records` 过滤仍需展示的流式草稿。
 * 高频渲染路径应先按 `[records]` 缓存 `indexPersistedRecordsForDrafts(records)` 再调用 `visibleDraftsWithIndex`。
 */
export function visibleDrafts(
  drafts: readonly Draft[],
  records: readonly RecordLine[],
): readonly Draft[] {
  if (!drafts.length) return drafts;
  return visibleDraftsWithIndex(
    drafts,
    indexPersistedRecordsForDrafts(records),
  );
}

/**
 * 草稿里还没出现在记录里的段；一段也没被替换时返回原来的 `items`。
 * - 只要持久化记录里已出现该 `runId` 的终态 `run.ended`，无论本地 SSE 是否漏收终态事件，整份草稿立即彻底退场；
 * - 当草稿已结束（`ended === true`）且同 `runId` 已有落盘结果或工具记录时，整份草稿彻底退场，
 *   避免后端未落盘或改写思考摘要时在已落盘正文下方遗留孤儿 `reasoning` / `tool` 草稿。
 */
function remaining(
  draft: Draft,
  index: PersistedDraftIndex,
  claimed: Set<number>,
): Draft['items'] {
  if (index.endedRuns.has(draft.runId)) {
    return [];
  }

  const sameRunOutputs = index.outputsByRunId.get(draft.runId) ?? EMPTY_OUTPUTS;
  const sameRunTools =
    index.toolCallsByRunId.get(draft.runId) ?? EMPTY_TOOL_CALLS;

  if (draft.baseline === null) {
    if (!draft.ended) {
      if (sameRunTools.length === 0) return draft.items;
      const sameRunToolSeqById = new Map<string, number>();
      for (const tc of sameRunTools) {
        const prev = sameRunToolSeqById.get(tc.callId);
        if (prev === undefined || tc.seq > prev) {
          sameRunToolSeqById.set(tc.callId, tc.seq);
        }
      }
      // 只有当草稿自身携带至少一个已落盘 tool（唯一 call_id 证实与持久化记录存在重叠）时，
      // 才基于该锚点序号前后安全去重已落盘 reasoning / text，绝不破坏无工具草稿的基线隔离语义。
      let lastMatchedToolIdx = -1;
      let maxMatchedToolSeq = -1;
      for (let idx = 0; idx < draft.items.length; idx += 1) {
        const item = draft.items[idx];
        if (item?.kind !== 'tool') continue;
        const seq = sameRunToolSeqById.get(item.callId);
        if (seq !== undefined) {
          lastMatchedToolIdx = idx;
          if (seq > maxMatchedToolSeq) maxMatchedToolSeq = seq;
        }
      }
      if (lastMatchedToolIdx < 0) return draft.items;

      const kept: Draft['items'][number][] = [];
      for (let idx = 0; idx < draft.items.length; idx += 1) {
        const item = draft.items[idx];
        if (!item) continue;
        if (item.kind === 'tool') {
          if (!sameRunToolSeqById.has(item.callId)) {
            kept.push(item);
          }
          continue;
        }
        if (!item.text.trim()) continue;
        // 位于最后一个已落盘工具之前的段只与 seq < maxMatchedToolSeq 的落盘输出比对，
        // 位于其后的新阶段段只与 seq > maxMatchedToolSeq 的落盘输出比对，避免误删后续同前缀思考/正文。
        const normItem = normalize(item.text);
        const match = sameRunOutputs.find(
          (output) =>
            !claimed.has(output.seq) &&
            output.kind === item.kind &&
            (idx < lastMatchedToolIdx
              ? output.seq < maxMatchedToolSeq
              : output.seq > maxMatchedToolSeq) &&
            output.normalizedText.startsWith(normItem),
        );
        if (match) {
          claimed.add(match.seq);
        } else {
          kept.push(item);
        }
      }
      return kept.length === draft.items.length ? draft.items : kept;
    }
    if (!sameRunOutputs.length && !sameRunTools.length) return draft.items;
    let matchedAny = sameRunTools.length > 0;
    for (const item of draft.items) {
      if (item.kind === 'tool') continue;
      if (!item.text.trim()) continue;
      const normItem = normalize(item.text);
      const match = sameRunOutputs.find(
        (output) =>
          !claimed.has(output.seq) &&
          output.kind === item.kind &&
          output.normalizedText.startsWith(normItem),
      );
      if (match) {
        claimed.add(match.seq);
        matchedAny = true;
      }
    }
    if (
      matchedAny ||
      sameRunOutputs.some((output) => !claimed.has(output.seq))
    ) {
      return [];
    }
    return draft.items;
  }

  const baseline = draft.baseline;
  const newer = sameRunOutputs.filter((output) => output.seq > baseline);
  const newerToolIds = new Set<string>();
  for (const tc of sameRunTools) {
    if (tc.seq > baseline) {
      newerToolIds.add(tc.callId);
    }
  }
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
    const normItem = normalize(item.text);
    const match = newer.find(
      (output) =>
        !claimed.has(output.seq) &&
        output.kind === item.kind &&
        output.normalizedText.startsWith(normItem),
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
    (matchedAny ||
      newer.some((output) => !claimed.has(output.seq)) ||
      newerToolIds.size > 0)
  ) {
    return [];
  }
  return kept.length === draft.items.length ? draft.items : kept;
}

export interface DraftAnchorTurn {
  key: string;
  steps: readonly Step[];
}

export interface DraftPlacement {
  /** 按 `turn.key` 锚定、应紧随对应轮次之后渲染的草稿列表。 */
  afterTurn: Map<string, Draft[]>;
  /** 未命中任何既有轮次、归属最新待落地轮次的尾部草稿列表。 */
  tail: Draft[];
}

function stepSeqOf(step: Step): number | null {
  if ('seq' in step && typeof step.seq === 'number') return step.seq;
  const parsed = Number.parseInt(step.key, 10);
  return Number.isFinite(parsed) && String(parsed) === step.key ? parsed : null;
}

/**
 * 将仍需展示的流式草稿按归属锚定到对应轮次之后，杜绝早于最新用户消息（如「继续」）的旧草稿
 * 错位跑到对话最末尾：
 * 1. 优先按 `draft.runId` 精确匹配包含该 `run.started`/`run.ended` 的轮次；
 * 2. 若未命中 `runId` 且草稿已结束/非当前活跃运行且带有 `baseline`，且其后已出现 `minSeq > baseline` 的新轮次，
 *    锚定到最后一个 `minSeq <= baseline` 的历史轮次；
 * 3. 其余（如刚启动尚未落盘 `run.started` 的最新流式草稿）归入 `tail` 放于末尾。
 */
export function placeDrafts(
  turns: readonly DraftAnchorTurn[],
  drafts: readonly Draft[],
  runningRunId: string | null = null,
): DraftPlacement {
  const afterTurn = new Map<string, Draft[]>();
  const tail: Draft[] = [];
  if (drafts.length === 0) {
    return { afterTurn, tail };
  }
  if (turns.length === 0) {
    return { afterTurn, tail: [...drafts] };
  }

  const turnMeta = turns.map((turn) => {
    const runIds = new Set<string>();
    let minSeq: number | null = null;
    for (const step of turn.steps) {
      if (step.kind === 'run.started' || step.kind === 'run.ended') {
        runIds.add(step.runId);
      } else if (
        (step.kind === 'reasoning' ||
          step.kind === 'tools' ||
          step.kind === 'text') &&
        step.runId
      ) {
        runIds.add(step.runId);
      }
      const seq = stepSeqOf(step);
      if (seq !== null && (minSeq === null || seq < minSeq)) {
        minSeq = seq;
      }
    }
    return { key: turn.key, runIds, minSeq };
  });

  const appendToTurn = (turnKey: string, draft: Draft) => {
    const bucket = afterTurn.get(turnKey);
    if (bucket) bucket.push(draft);
    else afterTurn.set(turnKey, [draft]);
  };

  for (let i = 0; i < drafts.length; i += 1) {
    const draft = drafts[i];
    if (!draft) continue;

    // 1. 精确匹配 runId
    let matchedKey: string | null = null;
    for (let t = turnMeta.length - 1; t >= 0; t -= 1) {
      const meta = turnMeta[t];
      if (meta?.runIds.has(draft.runId)) {
        matchedKey = meta.key;
        break;
      }
    }
    if (matchedKey !== null) {
      appendToTurn(matchedKey, draft);
      continue;
    }

    // 2. 旧草稿按 baseline 锚定回其发起时的历史轮次，避免越过新用户消息掉到队尾
    const hasLaterDraft = i < drafts.length - 1;
    const isStaleRun =
      draft.ended ||
      hasLaterDraft ||
      (runningRunId !== null && draft.runId !== runningRunId);

    if (isStaleRun && draft.baseline !== null && draft.baseline >= 0) {
      const baseline = draft.baseline;
      let anchorIdx = -1;
      for (let t = 0; t < turnMeta.length; t += 1) {
        const minSeq = turnMeta[t]?.minSeq;
        if (minSeq !== null && minSeq !== undefined && minSeq <= baseline) {
          anchorIdx = t;
        }
      }
      const hasNewerTurnAfterAnchor =
        anchorIdx >= 0 &&
        turnMeta
          .slice(anchorIdx + 1)
          .some((meta) => meta.minSeq !== null && meta.minSeq > baseline);
      const anchorKey = anchorIdx >= 0 ? turnMeta[anchorIdx]?.key : undefined;
      if (hasNewerTurnAfterAnchor && anchorKey) {
        appendToTurn(anchorKey, draft);
        continue;
      }
    }

    tail.push(draft);
  }

  return { afterTurn, tail };
}

export type DraftSegment =
  | { kind: 'reasoning'; key: string; itemIndex: number; text: string }
  | { kind: 'text'; key: string; itemIndex: number; text: string }
  | { kind: 'tools'; key: string; tools: StreamToolItem[] };

/**
 * 将流式草稿按真实阶段到达顺序分段（相邻工具调用归并为同一段 `StreamingToolTrace`）：
 * - 仅在当前阶段（相邻工具屏障之间）内保证同 `itemIndex` 的 `reasoning` 紧贴对应 `text` 上方；
 * - 一旦跨过 `tool` 块立即重置阶段映射，严禁把后一阶段的思考/正文强行拉回顶部旧块；
 * - 为每个阶段的分段分配唯一稳定 `key`，避免多阶段同 `itemIndex` 造成 React key 冲突。
 */
export function segmentDraftItems(
  items: readonly StreamBufferItem[],
): DraftSegment[] {
  const ordered: StreamBufferItem[] = [];
  let textPositions = new Map<number, number>();
  for (const item of items) {
    if (item.kind === 'tool') {
      textPositions = new Map();
      ordered.push(item);
      continue;
    }
    if (item.kind === 'reasoning') {
      const sameIndexTextAt = textPositions.get(item.itemIndex);
      if (sameIndexTextAt !== undefined) {
        ordered.splice(sameIndexTextAt, 0, item);
        for (const [idx, pos] of textPositions) {
          if (pos >= sameIndexTextAt) textPositions.set(idx, pos + 1);
        }
        continue;
      }
    }
    if (item.kind === 'text' && !textPositions.has(item.itemIndex)) {
      textPositions.set(item.itemIndex, ordered.length);
    }
    ordered.push(item);
  }

  const segments: DraftSegment[] = [];
  let phase = 0;
  let inTools = false;
  const kindCountInPhase = new Map<string, number>();

  for (const item of ordered) {
    if (item.kind === 'tool') {
      const prev = segments.at(-1);
      if (prev?.kind === 'tools') {
        prev.tools.push(item);
      } else {
        if (!inTools && segments.length > 0) {
          phase += 1;
          kindCountInPhase.clear();
        }
        inTools = true;
        segments.push({
          kind: 'tools',
          key: `tools:${item.callId}`,
          tools: [item],
        });
      }
    } else {
      if (inTools) {
        phase += 1;
        inTools = false;
        kindCountInPhase.clear();
      }
      const bucket = `${item.kind}:${item.itemIndex}`;
      const occurrence = kindCountInPhase.get(bucket) ?? 0;
      kindCountInPhase.set(bucket, occurrence + 1);
      segments.push({
        ...item,
        key: `${item.kind}:${phase}:${item.itemIndex}:${occurrence}`,
      });
    }
  }
  return segments;
}

function normalize(text: string): string {
  return text.replace(/\s+/g, ' ').trim();
}
