import type { ShellStore } from '../../store';

import { EMPTY_DRAFTS, type Draft, type DraftItem } from './initial-state';

import type { SessionStreamEvent, StreamKind } from '@/lib/api';
import type { SliceCreator } from '@/store/types';

export interface ShellDraftsAction {
  applyStreamEvent: (
    sessionId: string,
    event: SessionStreamEvent,
    baseline: number | null,
  ) => void;
  dropOpenDraft: (sessionId: string) => void;
  dropDrafts: (
    sessionId: string,
    ids: readonly number[],
    lastSeq?: number | null,
  ) => void;
  clearDrafts: (sessionId?: string) => void;
}

function appendText(
  items: readonly DraftItem[],
  kind: StreamKind,
  itemIndex: number,
  text: string,
): DraftItem[] {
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

const TERMINAL_RUN_STATES = new Set([
  'completed',
  'failed',
  'cancelled',
  'interrupted',
]);

export const createDraftsSlice: SliceCreator<ShellStore, ShellDraftsAction> = (
  set,
) => {
  let nextDraftId = 1;

  return {
    applyStreamEvent: (sessionId, event, baseline) => {
      set((state) => {
        const drafts = state.drafts[sessionId] ?? EMPTY_DRAFTS;
        const last = drafts.at(-1);
        const open = last?.ended === false ? last : null;
        const closed = open ? drafts.slice(0, -1) : drafts;
        const runId = event.run_id ?? open?.runId ?? `run_${event.seq}`;

        const fresh = (items: readonly DraftItem[]): Draft => ({
          id: nextDraftId++,
          runId,
          items,
          ended: false,
          baseline,
        });

        let next: readonly Draft[] | null = null;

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
        return { drafts: { ...state.drafts, [sessionId]: next } };
      });
    },

    dropOpenDraft: (sessionId) => {
      set((state) => {
        const drafts = state.drafts[sessionId];
        const last = drafts?.at(-1);
        if (!drafts?.length || !last || last.ended) return {};
        return {
          drafts: { ...state.drafts, [sessionId]: drafts.slice(0, -1) },
        };
      });
    },

    dropDrafts: (sessionId, ids, lastSeq = -1) => {
      if (!ids.length) return;
      set((state) => {
        const drafts = state.drafts[sessionId];
        if (!drafts) return {};
        const kept = drafts.filter((draft) => !ids.includes(draft.id));
        if (kept.length === drafts.length) return {};
        const last = lastSeq ?? -1;
        const next = kept.map((draft) =>
          draft.baseline !== null && draft.baseline >= last
            ? draft
            : { ...draft, baseline: last },
        );
        return { drafts: { ...state.drafts, [sessionId]: next } };
      });
    },

    clearDrafts: (sessionId) => {
      set((state) => {
        if (sessionId === undefined) return { drafts: {} };
        if (!(sessionId in state.drafts)) return {};
        const { [sessionId]: _removed, ...drafts } = state.drafts;
        return { drafts };
      });
    },
  };
};
