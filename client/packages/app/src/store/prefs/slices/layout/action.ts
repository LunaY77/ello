import type { PrefsStore } from '../../store';

import { SIDEBAR_WIDTH } from './initial-state';

import type { SliceCreator } from '@/store/types';
import { clamp } from '@/utils/clamp';

export interface PrefsLayoutAction {
  /** 越界钳制到 220..400。 */
  setSidebarWidth: (width: number) => void;
  toggleSidebar: () => void;
}

export const createLayoutSlice: SliceCreator<PrefsStore, PrefsLayoutAction> = (
  set,
) => ({
  setSidebarWidth: (width) => {
    set((state) => ({
      sidebar: {
        ...state.sidebar,
        width: clamp(width, SIDEBAR_WIDTH.min, SIDEBAR_WIDTH.max),
      },
    }));
  },
  toggleSidebar: () => {
    set((state) => ({
      sidebar: { ...state.sidebar, collapsed: !state.sidebar.collapsed },
    }));
  },
});
