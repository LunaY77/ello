import type { PrefsStore } from '../../store';

import type { SavedConnection } from './initial-state';

import type { SliceCreator } from '@/store/types';

export interface PrefsConnectionAction {
  saveConnection: (connection: SavedConnection | null) => void;
}

export const createConnectionSlice: SliceCreator<
  PrefsStore,
  PrefsConnectionAction
> = (set) => ({
  saveConnection: (connection) => {
    set({ connection });
  },
});
