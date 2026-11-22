import type { PrefsStore } from '../../store';

import type { SavedConnection } from './initial-state';

import type { StoreSetter } from '@/store/types';

export class PrefsConnectionActionImpl {
  readonly #set: StoreSetter<PrefsStore>;

  constructor(set: StoreSetter<PrefsStore>) {
    this.#set = set;
  }

  saveConnection = (connection: SavedConnection | null): void => {
    this.#set({ connection });
  };
}

export type PrefsConnectionAction = Pick<
  PrefsConnectionActionImpl,
  keyof PrefsConnectionActionImpl
>;

export const createConnectionSlice = (set: StoreSetter<PrefsStore>) =>
  new PrefsConnectionActionImpl(set);
