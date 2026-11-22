import type { UiStore } from '../../store';

import type { Dialog } from './initial-state';

import type { StoreSetter } from '@/store/types';

export class UiOverlaysActionImpl {
  readonly #set: StoreSetter<UiStore>;

  constructor(set: StoreSetter<UiStore>) {
    this.#set = set;
  }

  openDialog = (dialog: Dialog): void => {
    this.#set({ dialog });
  };
}

export type UiOverlaysAction = Pick<
  UiOverlaysActionImpl,
  keyof UiOverlaysActionImpl
>;

export const createOverlaysSlice = (set: StoreSetter<UiStore>) =>
  new UiOverlaysActionImpl(set);
