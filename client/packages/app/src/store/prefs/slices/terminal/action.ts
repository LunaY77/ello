import type { PrefsStore } from '../../store';

import {
  DEFAULT_TERMINAL_PREFS,
  TERMINAL_FONT_SIZE,
  TERMINAL_SCROLLBACK,
  type TerminalPrefs,
} from './initial-state';

import type { SliceCreator } from '@/store/types';
import { clamp } from '@/utils/clamp';

export interface PrefsTerminalAction {
  setTerminalPrefs: (patch: Partial<TerminalPrefs>) => void;
  resetTerminalPrefs: () => void;
}

export const createTerminalSlice: SliceCreator<
  PrefsStore,
  PrefsTerminalAction
> = (set) => ({
  setTerminalPrefs: (patch) => {
    set((state) => {
      const next: TerminalPrefs = { ...state.terminal, ...patch };
      if (
        typeof patch.fontSize === 'number' &&
        Number.isFinite(patch.fontSize)
      ) {
        next.fontSize = Math.round(
          clamp(patch.fontSize, TERMINAL_FONT_SIZE.min, TERMINAL_FONT_SIZE.max),
        );
      }
      if (
        typeof patch.scrollback === 'number' &&
        Number.isFinite(patch.scrollback)
      ) {
        next.scrollback = Math.round(
          clamp(
            patch.scrollback,
            TERMINAL_SCROLLBACK.min,
            TERMINAL_SCROLLBACK.max,
          ),
        );
      }
      return { terminal: next };
    });
  },
  resetTerminalPrefs: () => {
    set({ terminal: { ...DEFAULT_TERMINAL_PREFS } });
  },
});
