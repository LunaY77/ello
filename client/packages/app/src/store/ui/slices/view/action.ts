import { setLruRecord } from '../../../utils/lru';
import type { UiStore } from '../../store';

import type { SliceCreator } from '@/store/types';

export const MAX_EXPANDED = 500;
export const MAX_SCROLL = 200;

export interface UiViewAction {
  setExpanded: (key: string, value: boolean) => void;
  setScroll: (key: string, top: number) => void;
}

export const createViewSlice: SliceCreator<UiStore, UiViewAction> = (set) => ({
  setExpanded: (key, value) => {
    set((state) => ({
      expanded: setLruRecord(state.expanded, key, value, MAX_EXPANDED),
    }));
  },
  setScroll: (key, top) => {
    set((state) => ({
      scroll: setLruRecord(state.scroll, key, top, MAX_SCROLL),
    }));
  },
});
