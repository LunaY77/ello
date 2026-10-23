import type { PrefsStore } from '../../store';

import { FONT_SIZE, type Theme } from './initial-state';

import type { StoreSetter } from '@/store/types';
import { clamp } from '@/utils/clamp';

export class PrefsAppearanceActionImpl {
  readonly #set: StoreSetter<PrefsStore>;

  constructor(set: StoreSetter<PrefsStore>) {
    this.#set = set;
  }

  setTheme = (theme: Theme): void => {
    this.#set({ theme });
  };

  /** 越界钳制到 12..18。 */
  setFontSize = (size: number): void => {
    this.#set({ fontSize: clamp(size, FONT_SIZE.min, FONT_SIZE.max) });
  };
}

export type PrefsAppearanceAction = Pick<
  PrefsAppearanceActionImpl,
  keyof PrefsAppearanceActionImpl
>;

export const createAppearanceSlice = (set: StoreSetter<PrefsStore>) =>
  new PrefsAppearanceActionImpl(set);
