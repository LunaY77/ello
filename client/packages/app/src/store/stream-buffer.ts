import { create } from 'zustand';

import type { SessionStreamEvent, StreamKind } from '@/lib/api';

/** 流式缓冲里的一段增量输出（回答正文或推理摘要）。 */
export interface StreamBufferItem {
  kind: StreamKind;
  itemIndex: number;
  text: string;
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

export interface StreamBufferState {
  /** key 为会话 ID；按开始顺序排列，最多末尾一份未结束。 */
  buffers: Record<string, readonly StreamBuffer[]>;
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

function appendText(
  items: readonly StreamBufferItem[],
  kind: StreamKind,
  itemIndex: number,
  text: string,
): StreamBufferItem[] {
  const index = items.findIndex(
    (item) => item.kind === kind && item.itemIndex === itemIndex,
  );
  if (index < 0) {
    return [...items, { kind, itemIndex, text }];
  }
  return items.map((item, at) =>
    at === index ? { ...item, text: item.text + text } : item,
  );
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

/** AI 流式响应缓冲 Store（私有不裸导出）。 */
const useStreamBufferStore = create<StreamBufferStore>()((set) => ({
  buffers: {},
  actions: {
    applyStreamEvent: (sessionId, event, baseline) => {
      set((state) => {
        const buffers = state.buffers[sessionId] ?? EMPTY_STREAM_BUFFERS;
        const last = buffers.at(-1);
        const open = last?.ended === false ? last : null;
        const closed = open ? buffers.slice(0, -1) : buffers;
        const runId = event.run_id ?? open?.runId ?? `run_${event.seq}`;

        const fresh = (items: readonly StreamBufferItem[]): StreamBuffer => ({
          id: nextBufferId++,
          runId,
          items,
          ended: false,
          baseline,
        });

        let next: readonly StreamBuffer[] | null = null;
        switch (event.event) {
          case 'text.delta': {
            const text = extractDeltaText(event.payload);
            if (!text) return {};
            const itemIndex = extractItemIndex(event.payload);
            const target = open?.runId === runId ? open : fresh([]);
            next = [
              ...closed,
              {
                ...target,
                items: appendText(target.items, 'text', itemIndex, text),
              },
            ];
            break;
          }
          case 'thinking.delta': {
            const text = extractDeltaText(event.payload);
            if (!text) return {};
            const itemIndex = extractItemIndex(event.payload);
            const target = open?.runId === runId ? open : fresh([]);
            next = [
              ...closed,
              {
                ...target,
                items: appendText(target.items, 'reasoning', itemIndex, text),
              },
            ];
            break;
          }
          case 'run.state': {
            const status =
              typeof event.payload.status === 'string'
                ? event.payload.status
                : '';
            if (TERMINAL_RUN_STATES.has(status) && open) {
              next = [...closed, { ...open, ended: true }];
            }
            break;
          }
          case 'error': {
            if (open) {
              next = [...closed, { ...open, ended: true }];
            }
            break;
          }
          default:
            return {};
        }

        if (!next) return {};
        return { buffers: { ...state.buffers, [sessionId]: next } };
      });
    },

    dropOpenBuffer: (sessionId) => {
      set((state) => {
        const buffers = state.buffers[sessionId];
        const last = buffers?.at(-1);
        if (!buffers?.length || !last || last.ended) return {};
        return {
          buffers: { ...state.buffers, [sessionId]: buffers.slice(0, -1) },
        };
      });
    },

    dropBuffers: (sessionId, ids, lastSeq = -1) => {
      if (!ids.length) return;
      set((state) => {
        const buffers = state.buffers[sessionId];
        if (!buffers) return {};
        const kept = buffers.filter((buffer) => !ids.includes(buffer.id));
        if (kept.length === buffers.length) return {};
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
      set((state) => {
        if (sessionId === undefined) return { buffers: {} };
        if (!(sessionId in state.buffers)) return {};
        const { [sessionId]: _removed, ...buffers } = state.buffers;
        return { buffers };
      });
    },
  },
}));

// ---- 原子 Selector Hooks（TkDodo 范式） ----
export const useStreamBuffers = (sessionId: string) =>
  useStreamBufferStore((s) => s.buffers[sessionId] ?? EMPTY_STREAM_BUFFERS);
export const useStreamBufferActions = () =>
  useStreamBufferStore((s) => s.actions);

export const getStreamBufferState = (): StreamBufferStore =>
  useStreamBufferStore.getState();
export const getStreamBufferActions = (): StreamBufferActions =>
  useStreamBufferStore.getState().actions;
export const resetStreamBufferState = () => {
  useStreamBufferStore.setState({ buffers: {} });
};
