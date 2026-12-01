import type { PrefsStore } from '../../store';

import { FONT_SIZE, type Accent, type Theme } from './initial-state';

import type { Locale } from '@/lib/i18n';
import type { SliceCreator } from '@/store/types';
import { clamp } from '@/utils/clamp';

export interface PrefsAppearanceAction {
  setTheme: (theme: Theme) => void;
  setAccent: (accent: Accent) => void;
  setLocale: (locale: Locale) => void;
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
  setAccent: (accent) => {
    set({ accent });
  },
  setLocale: (locale) => {
    set({ locale });
  },
  setFontSize: (size) => {
    set({ fontSize: clamp(size, FONT_SIZE.min, FONT_SIZE.max) });
  },
});
