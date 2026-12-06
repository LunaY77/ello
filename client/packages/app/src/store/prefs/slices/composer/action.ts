import type { PrefsStore } from '../../store';

import type { SendKeyMode } from './initial-state';

import type { SliceCreator } from '@/store/types';

export interface PrefsComposerAction {
  setSendKeyMode: (mode: SendKeyMode) => void;
}

export const createComposerSlice: SliceCreator<
  PrefsStore,
  PrefsComposerAction
> = (set) => ({
  setSendKeyMode: (sendKeyMode) => {
    set((state) => ({
      composer: { ...state.composer, sendKeyMode },
    }));
  },
});
