import type { ShellStore } from '../../store';

import { EMPTY_DRAFTS, type Draft, type DraftItem } from './initial-state';

import type { StreamEvent, StreamItem } from '@/lib/api';
import type { SliceCreator } from '@/store/types';

export interface ShellDraftsAction {
  applyStreamEvent: (
    sessionId: string,
    event: StreamEvent,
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

function draftItem(item: StreamItem): DraftItem {
  return { kind: item.kind, itemIndex: item.item_index, text: item.text };
}

function append(
  items: readonly DraftItem[],
  delta: Extract<StreamEvent, { event: 'delta' }>,
): DraftItem[] {
  const index = items.findIndex(
    (item) => item.kind === delta.kind && item.itemIndex === delta.item_index,
  );
  if (index < 0)
    return [
      ...items,
      { kind: delta.kind, itemIndex: delta.item_index, text: delta.text },
    ];
  return items.map((item, at) =>
    at === index ? { ...item, text: item.text + delta.text } : item,
  );
}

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
        const fresh = (items: readonly DraftItem[]): Draft => ({
          id: nextDraftId++,
          runId: event.run_id,
          items,
          ended: false,
          baseline,
        });
        let next: readonly Draft[];
        switch (event.event) {
          case 'full': {
            const items = event.items
              .map(draftItem)
              .filter((item) => item.text);
            const same = open?.runId === event.run_id ? open : null;
            if (!items.length) next = closed;
            else if (same) next = [...closed, { ...same, items }];
            else next = [...closed, fresh(items)];
            break;
          }
          case 'delta': {
            if (!event.text) return {};
            const target = open?.runId === event.run_id ? open : fresh([]);
            next = [
              ...closed,
              { ...target, items: append(target.items, event) },
            ];
            break;
          }
          case 'discard':
            if (open?.runId !== event.run_id) return {};
            next = closed;
            break;
          case 'end':
            if (open?.runId !== event.run_id) return {};
            next = [...closed, { ...open, ended: true }];
            break;
        }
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
