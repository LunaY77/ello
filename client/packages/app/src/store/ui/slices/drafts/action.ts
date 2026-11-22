import type { UiStore } from '../../store';

import type { Draft } from './initial-state';

import type { StoreSetter } from '@/store/types';

export class UiDraftsActionImpl {
  readonly #set: StoreSetter<UiStore>;

  constructor(set: StoreSetter<UiStore>) {
    this.#set = set;
  }

  setDraft = (key: string, draft: Draft): void => {
    this.#set((state) => ({ drafts: { ...state.drafts, [key]: draft } }));
  };

  clearDraft = (key: string): void => {
    this.#set((state) => {
      const { [key]: _removed, ...drafts } = state.drafts;
      return { drafts };
    });
  };
}

export type UiDraftsAction = Pick<UiDraftsActionImpl, keyof UiDraftsActionImpl>;

export const createDraftsSlice = (set: StoreSetter<UiStore>) =>
  new UiDraftsActionImpl(set);
