import type { UiStore } from '../../store';

import type { StoreSetter } from '@/store/types';

export class UiViewActionImpl {
  readonly #set: StoreSetter<UiStore>;

  constructor(set: StoreSetter<UiStore>) {
    this.#set = set;
  }

  setExpanded = (key: string, value: boolean): void => {
    this.#set((state) => ({ expanded: { ...state.expanded, [key]: value } }));
  };

  setScroll = (key: string, top: number): void => {
    this.#set((state) => ({ scroll: { ...state.scroll, [key]: top } }));
  };
}

export type UiViewAction = Pick<UiViewActionImpl, keyof UiViewActionImpl>;

export const createViewSlice = (set: StoreSetter<UiStore>) =>
  new UiViewActionImpl(set);
