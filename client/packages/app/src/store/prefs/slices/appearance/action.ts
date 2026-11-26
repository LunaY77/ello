import type { PrefsStore } from '../../store';

import { FONT_SIZE, type Theme } from './initial-state';

import type { SliceCreator } from '@/store/types';
import { clamp } from '@/utils/clamp';

export interface PrefsAppearanceAction {
  setTheme: (theme: Theme) => void;
  /** 越界钳制到 12..18。 */
  setFontSize: (size: number) => void;
}

export const createAppearanceSlice: SliceCreator<
  PrefsStore,
  PrefsAppearanceAction
> = (set) => ({
  setTheme: (theme) => {
    set({ theme });
  },
  setFontSize: (size) => {
    set({ fontSize: clamp(size, FONT_SIZE.min, FONT_SIZE.max) });
  },
});
