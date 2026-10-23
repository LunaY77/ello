import type { UiStore } from '../../store';

import type { Draft, DraftParams } from './initial-state';

import type { StoreSetter } from '@/store/types';

export class UiDraftsActionImpl {
  readonly #set: StoreSetter<UiStore>;

  constructor(set: StoreSetter<UiStore>) {
    this.#set = set;
  }

  setDraft = (key: string, draft: Draft): void => {
    this.#set((state) => ({ drafts: { ...state.drafts, [key]: draft } }));
  };

  setDraftParams = (
    connectionId: string,
    params: Partial<DraftParams>,
  ): void => {
    this.#set((state) => ({
      draftParams: {
        ...state.draftParams,
        [connectionId]: {
          model: null,
          effort: null,
          ...state.draftParams[connectionId],
          ...params,
        },
      },
    }));
  };

  setDraftCwd = (connectionId: string, cwd: string | null): void => {
    this.#set((state) => ({
      draftCwd: { ...state.draftCwd, [connectionId]: cwd },
    }));
  };
}

export type UiDraftsAction = Pick<UiDraftsActionImpl, keyof UiDraftsActionImpl>;

export const createDraftsSlice = (set: StoreSetter<UiStore>) =>
  new UiDraftsActionImpl(set);
