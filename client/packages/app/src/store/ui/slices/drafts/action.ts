import { setLruRecord } from '../../../utils/lru';
import type { UiStore } from '../../store';

import type { Draft } from './initial-state';

import type { SliceCreator } from '@/store/types';

export const MAX_DRAFTS = 100;

export interface UiDraftsAction {
  setDraft: (key: string, draft: Draft) => void;
  clearDraft: (key: string) => void;
}

function revokeUnusedUrls(
  previous: Draft | undefined,
  next: Draft | undefined,
): void {
  if (!previous || typeof URL.revokeObjectURL !== 'function') return;
  const keep = new Set(next?.attachments.map((item) => item.url) ?? []);
  for (const item of previous.attachments) {
    if (item.url.startsWith('blob:') && !keep.has(item.url)) {
      URL.revokeObjectURL(item.url);
    }
  }
}

export const createDraftsSlice: SliceCreator<UiStore, UiDraftsAction> = (
  set,
) => ({
  setDraft: (key, draft) => {
    set((state) => {
      revokeUnusedUrls(state.drafts[key], draft);
      return {
        drafts: setLruRecord(
          state.drafts,
          key,
          draft,
          MAX_DRAFTS,
          (evicted) => {
            revokeUnusedUrls(evicted, undefined);
          },
        ),
      };
    });
  },
  clearDraft: (key) => {
    set((state) => {
      const { [key]: removed, ...drafts } = state.drafts;
      revokeUnusedUrls(removed, undefined);
      return { drafts };
    });
  },
});
