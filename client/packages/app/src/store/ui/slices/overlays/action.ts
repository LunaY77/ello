import type { UiStore } from '../../store';

import type { Dialog } from './initial-state';

import type { StoreSetter } from '@/store/types';

export class UiOverlaysActionImpl {
  readonly #set: StoreSetter<UiStore>;

  constructor(set: StoreSetter<UiStore>) {
    this.#set = set;
  }

  /** 记下打开前的焦点元素，关闭时归还。 */
  openPalette = (page?: 'sessions'): void => {
    this.#set({
      palette: {
        open: true,
        returnFocus:
          document.activeElement instanceof HTMLElement
            ? document.activeElement
            : null,
        initialPage: page ?? null,
      },
    });
  };

  closePalette = (): void => {
    this.#set((state) => ({
      palette: { ...state.palette, open: false, initialPage: null },
      dismissedAt: Date.now(),
    }));
  };

  openDialog = (dialog: Dialog): void => {
    this.#set(
      dialog === null ? { dialog, dismissedAt: Date.now() } : { dialog },
    );
  };

  markDismissed = (): void => {
    this.#set({ dismissedAt: Date.now() });
  };
}

export type UiOverlaysAction = Pick<
  UiOverlaysActionImpl,
  keyof UiOverlaysActionImpl
>;

export const createOverlaysSlice = (set: StoreSetter<UiStore>) =>
  new UiOverlaysActionImpl(set);
