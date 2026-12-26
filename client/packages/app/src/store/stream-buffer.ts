import { create } from 'zustand';

import {
  extractProblemDetail,
  type ErrorOrigin,
  type SessionStreamEvent,
  type StreamKind,
} from '@/lib/api';

/** 流式工具调用状态。 */
export type StreamToolOutcome =
  'running' | 'ok' | 'failed' | 'cancelled' | 'interrupted';

/** 流式缓冲里的一条实时工具调用轨迹。 */
export interface StreamToolItem {
  kind: 'tool';
  callId: string;
  name: string;
  displayTitle: string;
  argumentsSummary: string;
  outputSummary: string;
  outcome: StreamToolOutcome;
  startedAt: string;
  finishedAt: string | null;
}

/** 流式缓冲里的一段增量输出（回答正文、推理摘要或实时工具调用）。 */
export type StreamBufferItem =
  | {
      kind: StreamKind;
      itemIndex: number;
      text: string;
    }
  | StreamToolItem;

/** 单次运行通过 SSE 上报的失败记录（完整透传扁平 RFC 9457 `ProblemDetail` 字段）。 */
export interface StreamRunError {
  runId: string;
  code: string | null;
  message: string;
  origin?: ErrorOrigin | null;
  retryable?: boolean | null;
  retryAfterSeconds?: number | null;
  hint?: string | null;
  requestId?: string | null;
  traceId?: string | null;
  details?: Record<string, string> | null;
  at: string;
  seq: number;
}

/**
 * AI 实时流式响应缓冲（与用户输入草稿 `ComposerDraft` 彻底隔离，终结同名 `Draft` 冲突）。
 * - `ended`：收到终态事件，内容已落盘；等新一轮记录重读成功后清退；
 * - `baseline`：流式开始时已加载记录的 `lastSeq`（空记录为 -1，未加载为 null）。
 */
export interface StreamBuffer {
  id: number;
  runId: string;
  items: readonly StreamBufferItem[];
  ended: boolean;
  baseline: number | null;
}

export const EMPTY_STREAM_BUFFERS: readonly StreamBuffer[] = [];
export const EMPTY_STREAM_RUN_ERRORS: readonly StreamRunError[] = [];

export interface StreamBufferState {
  /** key 为会话 ID；按开始顺序排列，最多末尾一份未结束。 */
  buffers: Record<string, readonly StreamBuffer[]>;
  /** key 为会话 ID；按发生顺序保存流式错误，与落盘 `run.ended(failed)` 按 `runId` 去重。 */
  runErrors: Record<string, readonly StreamRunError[]>;
}

export interface StreamBufferActions {
  applyStreamEvent: (
    sessionId: string,
    event: SessionStreamEvent,
    baseline: number | null,
  ) => void;
  dropOpenBuffer: (sessionId: string) => void;
  dropBuffers: (
    sessionId: string,
    ids: readonly number[],
    lastSeq?: number | null,
  ) => void;
  clearBuffers: (sessionId?: string) => void;
}

type StreamBufferStore = StreamBufferState & { actions: StreamBufferActions };

const TERMINAL_RUN_STATES = new Set([
  'completed',
  'failed',
  'cancelled',
  'interrupted',
]);

/**
 * 允许按屏幕刷新率合帧的高频流式增量事件集合。
 * 终态与高优先级控制事件（如 `run.state`、`error`、`approval.requested`、`tool.started`、`tool.finished`）
 * 不进入延迟等待，而是立即同步冲刷整条待处理队列，保证严格 FIFO 顺序与零终态延迟。
 */
const BATCHED_DELTA_EVENTS = new Set<SessionStreamEvent['event']>([
  'text.delta',
  'thinking.delta',
  'tool.delta',
]);

interface QueuedStreamEvent {
  sessionId: string;
  event: SessionStreamEvent;
  baseline: number | null;
}

const MAX_TOOL_SUMMARY_CHARS = 240;

function compactText(raw: string, maxChars = MAX_TOOL_SUMMARY_CHARS): string {
  const normalized = raw.replace(/\s+/g, ' ').trim();
  if (normalized.length <= maxChars) return normalized;
  return `${normalized.slice(0, maxChars - 1)}…`;
}

function summarizeUnknown(value: unknown): string {
  if (typeof value === 'string') return compactText(value);
  if (typeof value === 'number' || typeof value === 'boolean') {
    return String(value);
  }
  if (!value || typeof value !== 'object') return '';
  if (Array.isArray(value)) {
    const joined = value
      .map((entry) => summarizeUnknown(entry))
      .filter(Boolean)
      .join(', ');
    return compactText(joined);
  }
  const obj = value as Record<string, unknown>;
  for (const key of [
    'command',
    'cmd',
    'file_path',
    'path',
    'pattern',
    'query',
    'url',
    'text',
    'summary',
  ]) {
    const picked = obj[key];
    if (typeof picked === 'string' && picked.trim()) {
      return compactText(picked);
    }
  }
  try {
    return compactText(JSON.stringify(obj));
  } catch {
    return '';
  }
}

function extractToolArgsSummary(payload: Record<string, unknown>): string {
  for (const key of [
    'display_subtitle',
    'subtitle',
    'command',
    'path',
    'file_path',
    'arguments',
    'input',
  ]) {
    if (key in payload && payload[key] !== null && payload[key] !== undefined) {
      const text = summarizeUnknown(payload[key]);
      if (text) return text;
    }
  }
  return '';
}

function extractToolOutputSummary(payload: Record<string, unknown>): string {
  for (const key of [
    'summary',
    'output',
    'content',
    'delta',
    'text',
    'chunk',
  ]) {
    if (key in payload && payload[key] !== null && payload[key] !== undefined) {
      const text = summarizeUnknown(payload[key]);
      if (text) return text;
    }
  }
  return '';
}

function normalizeToolOutcome(raw: unknown): StreamToolOutcome {
  if (typeof raw !== 'string') return 'ok';
  const lowered = raw.toLowerCase();
  if (lowered === 'failed' || lowered === 'error') return 'failed';
  if (lowered === 'cancelled' || lowered === 'canceled') return 'cancelled';
  if (lowered === 'interrupted') return 'interrupted';
  return 'ok';
}

/**
 * 将增量文本/思考合并到当前阶段（最近一次工具调用之后）的匹配分段中；
 * 若中间已隔着 `tool` 块或后端推进了新的 `itemIndex`，则开启新分段，绝不跨工具倒灌回顶部旧块。
 */
function appendText(
  items: readonly StreamBufferItem[],
  kind: StreamKind,
  itemIndex: number,
  text: string,
): StreamBufferItem[] {
  let lastToolIndex = -1;
  for (let i = items.length - 1; i >= 0; i -= 1) {
    if (items[i]?.kind === 'tool') {
      lastToolIndex = i;
      break;
    }
  }
  let index = -1;
  for (let i = lastToolIndex + 1; i < items.length; i += 1) {
    const item = items[i];
    if (item && item.kind === kind && item.itemIndex === itemIndex) {
      index = i;
      break;
    }
  }
  if (index < 0) {
    return [...items, { kind, itemIndex, text }];
  }
  return items.map((item, at) =>
    at === index && item.kind !== 'tool'
      ? { ...item, text: item.text + text }
      : item,
  );
}

function upsertToolItem(
  items: readonly StreamBufferItem[],
  nextItem: StreamToolItem,
): StreamBufferItem[] {
  const index = items.findIndex(
    (item) => item.kind === 'tool' && item.callId === nextItem.callId,
  );
  if (index < 0) return [...items, nextItem];
  return items.map((item, at) => (at === index ? nextItem : item));
}

function updateToolItem(
  items: readonly StreamBufferItem[],
  callId: string,
  updater: (prev: StreamToolItem | null) => StreamToolItem,
): StreamBufferItem[] {
  const index = items.findIndex(
    (item) => item.kind === 'tool' && item.callId === callId,
  );
  if (index < 0) return [...items, updater(null)];
  return items.map((item, at) =>
    at === index && item.kind === 'tool' ? updater(item) : item,
  );
}

function upsertRunError(
  existing: readonly StreamRunError[],
  incoming: StreamRunError,
): readonly StreamRunError[] {
  const idx = existing.findIndex((entry) => entry.runId === incoming.runId);
  if (idx < 0) return [...existing, incoming];
  const prev = existing[idx];
  if (!prev) return [...existing, incoming];
  const merged: StreamRunError = {
    runId: incoming.runId,
    code: incoming.code ?? prev.code,
    message: incoming.message || prev.message,
    origin: incoming.origin ?? prev.origin ?? null,
    retryable: incoming.retryable ?? prev.retryable ?? null,
    retryAfterSeconds:
      incoming.retryAfterSeconds ?? prev.retryAfterSeconds ?? null,
    hint: incoming.hint ?? prev.hint ?? null,
    requestId: incoming.requestId ?? prev.requestId ?? null,
    traceId: incoming.traceId ?? prev.traceId ?? null,
    details: incoming.details ?? prev.details ?? null,
    at: incoming.at || prev.at,
    seq: Math.max(prev.seq, incoming.seq),
  };
  return existing.map((entry, at) => (at === idx ? merged : entry));
}

function extractStringField(
  payload: Record<string, unknown>,
  keys: readonly string[],
): string {
  for (const key of keys) {
    const val = payload[key];
    if (typeof val === 'string' && val.trim()) return val.trim();
  }
  return '';
}

function extractDeltaText(payload: Record<string, unknown>): string {
  if (typeof payload.delta === 'string') return payload.delta;
  if (typeof payload.text === 'string') return payload.text;
  return '';
}

function extractItemIndex(payload: Record<string, unknown>): number {
  if (
    typeof payload.item_index === 'number' &&
    Number.isInteger(payload.item_index) &&
    payload.item_index >= 0
  ) {
    return payload.item_index;
  }
  return 0;
}

let nextBufferId = 1;
let pendingQueue: QueuedStreamEvent[] = [];
let flushRafId: number | null = null;

function cancelScheduledFlush(): void {
  if (flushRafId === null) return;
  const id = flushRafId;
  flushRafId = null;
  if (typeof globalThis.cancelAnimationFrame === 'function') {
    globalThis.cancelAnimationFrame(id);
  }
}

/**
 * 将同一渲染帧内积累的多条 SSE 事件一次性归约为单个 Zustand 状态补丁（copy-on-write），
 * 避免每条高频 `text.delta` / `thinking.delta` / `tool.delta` 独立触发一次 Store 广播与组件重渲染。
 * 若整批事件未产生任何实质状态变化，返回 `null` 以跳过无意义通知。
 */
function reduceStreamEventBatch(
  state: StreamBufferState,
  batch: readonly QueuedStreamEvent[],
): Partial<StreamBufferState> | null {
  let nextBuffersMap: Record<string, readonly StreamBuffer[]> | null = null;
  let nextErrorsMap: Record<string, readonly StreamRunError[]> | null = null;

  for (const { sessionId, event, baseline } of batch) {
    const buffers =
      (nextBuffersMap ?? state.buffers)[sessionId] ?? EMPTY_STREAM_BUFFERS;
    const existingErrors =
      (nextErrorsMap ?? state.runErrors)[sessionId] ?? EMPTY_STREAM_RUN_ERRORS;
    const last = buffers.at(-1);
    const open = last?.ended === false ? last : null;
    const closed = open ? buffers.slice(0, -1) : buffers;
    const runId = event.run_id ?? open?.runId ?? `run_${event.seq}`;
    // 若新 runId 的事件到达而上一轮缓冲尚未收到终态事件，先把旧缓冲平稳封口（ended: true）保留归属原轮次，
    // 避免新旧轮次内容串味，待对应持久化记录或 run.ended 到达后自动退场。
    const priorBuffers =
      open && open.runId !== runId
        ? [...closed, { ...open, ended: true }]
        : closed;

    const fresh = (items: readonly StreamBufferItem[]): StreamBuffer => ({
      id: nextBufferId++,
      runId,
      items,
      ended: false,
      baseline,
    });

    let next: readonly StreamBuffer[] | null = null;
    let nextErrors: readonly StreamRunError[] | null = null;

    switch (event.event) {
      case 'text.delta': {
        const text = extractDeltaText(event.payload);
        if (!text) continue;
        const itemIndex = extractItemIndex(event.payload);
        const target = open?.runId === runId ? open : fresh([]);
        next = [
          ...priorBuffers,
          {
            ...target,
            items: appendText(target.items, 'text', itemIndex, text),
          },
        ];
        break;
      }
      case 'thinking.delta': {
        const text = extractDeltaText(event.payload);
        if (!text) continue;
        const itemIndex = extractItemIndex(event.payload);
        const target = open?.runId === runId ? open : fresh([]);
        next = [
          ...priorBuffers,
          {
            ...target,
            items: appendText(target.items, 'reasoning', itemIndex, text),
          },
        ];
        break;
      }
      case 'tool.started': {
        const callId =
          extractStringField(event.payload, ['call_id', 'id']) ||
          `tool_${event.seq}`;
        const name =
          extractStringField(event.payload, ['name', 'tool']) || 'tool';
        const displayTitle =
          extractStringField(event.payload, ['display_title', 'title']) || name;
        const argumentsSummary = extractToolArgsSummary(event.payload);
        const target = open?.runId === runId ? open : fresh([]);
        next = [
          ...priorBuffers,
          {
            ...target,
            items: upsertToolItem(target.items, {
              kind: 'tool',
              callId,
              name,
              displayTitle,
              argumentsSummary,
              outputSummary: '',
              outcome: 'running',
              startedAt: event.at,
              finishedAt: null,
            }),
          },
        ];
        break;
      }
      case 'tool.delta': {
        const callId =
          extractStringField(event.payload, ['call_id', 'id']) ||
          `tool_${event.seq}`;
        const deltaText = extractToolOutputSummary(event.payload);
        if (!deltaText) continue;
        const name =
          extractStringField(event.payload, ['name', 'tool']) || 'tool';
        const target = open?.runId === runId ? open : fresh([]);
        next = [
          ...priorBuffers,
          {
            ...target,
            items: updateToolItem(target.items, callId, (prev) => ({
              kind: 'tool',
              callId,
              name: prev?.name ?? name,
              displayTitle: prev?.displayTitle ?? name,
              argumentsSummary: prev?.argumentsSummary ?? '',
              outputSummary: compactText(
                prev?.outputSummary
                  ? `${prev.outputSummary} ${deltaText}`
                  : deltaText,
              ),
              outcome: prev?.outcome ?? 'running',
              startedAt: prev?.startedAt ?? event.at,
              finishedAt: prev?.finishedAt ?? null,
            })),
          },
        ];
        break;
      }
      case 'tool.finished': {
        const callId =
          extractStringField(event.payload, ['call_id', 'id']) ||
          `tool_${event.seq}`;
        const name =
          extractStringField(event.payload, ['name', 'tool']) || 'tool';
        const outcome = normalizeToolOutcome(event.payload.outcome);
        const outputSummary = extractToolOutputSummary(event.payload);
        const target = open?.runId === runId ? open : fresh([]);
        next = [
          ...priorBuffers,
          {
            ...target,
            items: updateToolItem(target.items, callId, (prev) => ({
              kind: 'tool',
              callId,
              name: prev?.name ?? name,
              displayTitle: prev?.displayTitle ?? name,
              argumentsSummary: prev?.argumentsSummary ?? '',
              outputSummary: outputSummary || prev?.outputSummary || '',
              outcome,
              startedAt: prev?.startedAt ?? event.at,
              finishedAt: event.at,
            })),
          },
        ];
        break;
      }
      case 'run.state': {
        const status = extractStringField(event.payload, ['status', 'state']);
        if (status === 'running' || status === 'queued') {
          if (open && open.runId !== runId) {
            next = [...closed, { ...open, ended: true }];
          }
          if (existingErrors.some((entry) => entry.runId === runId)) {
            nextErrors = existingErrors.filter(
              (entry) => entry.runId !== runId,
            );
          }
        } else if (TERMINAL_RUN_STATES.has(status)) {
          if (open && (!event.run_id || open.runId === runId)) {
            next = [...closed, { ...open, ended: true }];
          }
          if (status === 'failed') {
            const problem = extractProblemDetail(event.payload);
            const alreadyRecorded = existingErrors.some(
              (entry) => entry.runId === runId,
            );
            if (problem || !alreadyRecorded) {
              nextErrors = upsertRunError(existingErrors, {
                runId,
                code:
                  problem?.code ??
                  (alreadyRecorded ? null : 'common.internal_error'),
                message: problem?.detail ?? '',
                origin: problem?.origin ?? null,
                retryable: problem?.retryable ?? null,
                retryAfterSeconds: problem?.retryAfterSeconds ?? null,
                hint: problem?.hint ?? null,
                requestId: problem?.requestId ?? null,
                traceId: problem?.traceId ?? null,
                details: problem?.details ?? null,
                at: event.at,
                seq: event.seq,
              });
            }
          }
        }
        break;
      }
      case 'error': {
        if (open && (!event.run_id || open.runId === runId)) {
          next = [...closed, { ...open, ended: true }];
        }
        const problem = extractProblemDetail(event.payload);
        nextErrors = upsertRunError(existingErrors, {
          runId,
          code: problem?.code ?? 'common.internal_error',
          message: problem?.detail ?? '',
          origin: problem?.origin ?? null,
          retryable: problem?.retryable ?? null,
          retryAfterSeconds: problem?.retryAfterSeconds ?? null,
          hint: problem?.hint ?? null,
          requestId: problem?.requestId ?? null,
          traceId: problem?.traceId ?? null,
          details: problem?.details ?? null,
          at: event.at,
          seq: event.seq,
        });
        break;
      }
      default:
        continue;
    }

    if (next) {
      nextBuffersMap ??= { ...state.buffers };
      nextBuffersMap[sessionId] = next;
    }
    if (nextErrors) {
      nextErrorsMap ??= { ...state.runErrors };
      nextErrorsMap[sessionId] = nextErrors;
    }
  }

  if (!nextBuffersMap && !nextErrorsMap) return null;
  return {
    ...(nextBuffersMap ? { buffers: nextBuffersMap } : {}),
    ...(nextErrorsMap ? { runErrors: nextErrorsMap } : {}),
  };
}

/**
 * 同步冲刷待合并的流式增量队列（合并为至多一次 Zustand `setState`）。
 * 可由 `rAF` 帧回调、高优先级/终态事件、清理动作或单测显式触发。
 */
export function flushStreamBufferQueue(): void {
  cancelScheduledFlush();
  if (pendingQueue.length === 0) return;
  const batch = pendingQueue;
  pendingQueue = [];
  const patch = reduceStreamEventBatch(useStreamBufferStore.getState(), batch);
  if (patch) {
    useStreamBufferStore.setState(patch);
  }
}

/** AI 流式响应缓冲 Store（私有不裸导出）。 */
const useStreamBufferStore = create<StreamBufferStore>()((set) => ({
  buffers: {},
  runErrors: {},
  actions: {
    applyStreamEvent: (sessionId, event, baseline) => {
      pendingQueue.push({ sessionId, event, baseline });
      const canBatch =
        BATCHED_DELTA_EVENTS.has(event.event) &&
        typeof globalThis.requestAnimationFrame === 'function';
      if (!canBatch) {
        flushStreamBufferQueue();
        return;
      }
      if (flushRafId === null) {
        flushRafId = globalThis.requestAnimationFrame(() => {
          flushRafId = null;
          flushStreamBufferQueue();
        });
      }
    },

    dropOpenBuffer: (sessionId) => {
      flushStreamBufferQueue();
      set((state) => {
        const buffers = state.buffers[sessionId];
        const last = buffers?.at(-1);
        if (!buffers?.length || !last || last.ended) return state;
        return {
          buffers: { ...state.buffers, [sessionId]: buffers.slice(0, -1) },
        };
      });
    },

    dropBuffers: (sessionId, ids, lastSeq = -1) => {
      if (!ids.length) return;
      flushStreamBufferQueue();
      set((state) => {
        const buffers = state.buffers[sessionId];
        if (!buffers) return state;
        const kept = buffers.filter((buffer) => !ids.includes(buffer.id));
        if (kept.length === buffers.length) return state;
        const last = lastSeq ?? -1;
        const next = kept.map((buffer) =>
          buffer.baseline !== null && buffer.baseline >= last
            ? buffer
            : { ...buffer, baseline: last },
        );
        return { buffers: { ...state.buffers, [sessionId]: next } };
      });
    },

    clearBuffers: (sessionId) => {
      if (sessionId === undefined) {
        pendingQueue = [];
        cancelScheduledFlush();
      } else if (pendingQueue.length > 0) {
        pendingQueue = pendingQueue.filter(
          (entry) => entry.sessionId !== sessionId,
        );
        if (pendingQueue.length === 0) {
          cancelScheduledFlush();
        }
      }
      set((state) => {
        if (sessionId === undefined) return { buffers: {}, runErrors: {} };
        const hasBuf = sessionId in state.buffers;
        const hasErr = sessionId in state.runErrors;
        if (!hasBuf && !hasErr) return state;
        const { [sessionId]: _removedBuf, ...buffers } = state.buffers;
        const { [sessionId]: _removedErr, ...runErrors } = state.runErrors;
        return { buffers, runErrors };
      });
    },
  },
}));

// ---- 原子 Selector Hooks（TkDodo 范式） ----
export const useStreamBuffers = (sessionId: string) =>
  useStreamBufferStore((s) => s.buffers[sessionId] ?? EMPTY_STREAM_BUFFERS);
export const useStreamRunErrors = (sessionId: string) =>
  useStreamBufferStore(
    (s) => s.runErrors[sessionId] ?? EMPTY_STREAM_RUN_ERRORS,
  );
export const useStreamBufferActions = () =>
  useStreamBufferStore((s) => s.actions);

export const getStreamBufferState = (): StreamBufferStore =>
  useStreamBufferStore.getState();
export const getStreamBufferActions = (): StreamBufferActions =>
  useStreamBufferStore.getState().actions;
export const resetStreamBufferState = () => {
  pendingQueue = [];
  cancelScheduledFlush();
  useStreamBufferStore.setState({ buffers: {}, runErrors: {} });
};
