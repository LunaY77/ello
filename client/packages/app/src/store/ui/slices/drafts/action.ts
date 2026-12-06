import { setLruRecord } from '../../../utils/lru';
import type { UiStore } from '../../store';

import {
  EMPTY_DRAFT,
  type BrowserElementComment,
  type Draft,
} from './initial-state';

import type { SliceCreator } from '@/store/types';

export const MAX_DRAFTS = 100;

export interface ClearDraftOptions {
  /** 保留附件的 blob ObjectURL（例如消息移入待发队列时，由队列继续持有所有权）。 */
  preserveObjectUrls?: boolean;
}

export interface UiDraftsAction {
  setDraft: (key: string, draft: Draft) => void;
  clearDraft: (key: string, options?: ClearDraftOptions) => void;
  addBrowserComment: (key: string, comment: BrowserElementComment) => void;
  updateBrowserComment: (
    key: string,
    commentId: string,
    comment: string,
  ) => void;
  removeBrowserComment: (key: string, commentId: string) => void;
  clearBrowserComments: (key: string) => void;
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
  clearDraft: (key, options) => {
    set((state) => {
      const { [key]: removed, ...drafts } = state.drafts;
      if (!options?.preserveObjectUrls) {
        revokeUnusedUrls(removed, undefined);
      }
      return { drafts };
    });
  },
  addBrowserComment: (key, comment) => {
    set((state) => {
      const current = state.drafts[key] ?? EMPTY_DRAFT;
      const existing = current.browserComments ?? [];
      const next: Draft = {
        ...current,
        browserComments: [...existing, comment],
      };
      return {
        drafts: setLruRecord(state.drafts, key, next, MAX_DRAFTS, (evicted) => {
          revokeUnusedUrls(evicted, undefined);
        }),
      };
    });
  },
  updateBrowserComment: (key, commentId, nextComment) => {
    set((state) => {
      const current = state.drafts[key];
      if (!current) return state;
      const trimmed = nextComment.trim();
      if (!trimmed) return state;
      const existing = current.browserComments ?? [];
      const nextComments = existing.map((item) =>
        item.id === commentId ? { ...item, comment: trimmed } : item,
      );
      const next: Draft = {
        ...current,
        browserComments: nextComments,
      };
      return {
        drafts: setLruRecord(state.drafts, key, next, MAX_DRAFTS),
      };
    });
  },
  removeBrowserComment: (key, commentId) => {
    set((state) => {
      const current = state.drafts[key];
      if (!current) return state;
      const existing = current.browserComments ?? [];
      const nextComments = existing.filter((item) => item.id !== commentId);
      const next: Draft = {
        ...current,
        browserComments: nextComments,
      };
      return {
        drafts: setLruRecord(state.drafts, key, next, MAX_DRAFTS),
      };
    });
  },
  clearBrowserComments: (key) => {
    set((state) => {
      const current = state.drafts[key];
      if (!current) return state;
      const next: Draft = {
        ...current,
        browserComments: [],
      };
      return {
        drafts: setLruRecord(state.drafts, key, next, MAX_DRAFTS),
      };
    });
  },
});
