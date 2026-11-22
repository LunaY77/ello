import type { PrefsStore } from '../../store';

import { SIDEBAR_WIDTH } from './initial-state';

import type { StoreSetter } from '@/store/types';
import { clamp } from '@/utils/clamp';

export class PrefsLayoutActionImpl {
  readonly #set: StoreSetter<PrefsStore>;

  constructor(set: StoreSetter<PrefsStore>) {
    this.#set = set;
  }

  /** 越界钳制到 220..400。 */
  setSidebarWidth = (width: number): void => {
    this.#set((state) => ({
      sidebar: {
        ...state.sidebar,
        width: clamp(width, SIDEBAR_WIDTH.min, SIDEBAR_WIDTH.max),
      },
    }));
  };

  toggleSidebar = (): void => {
    this.#set((state) => ({
      sidebar: { ...state.sidebar, collapsed: !state.sidebar.collapsed },
    }));
  };
}

export type PrefsLayoutAction = Pick<
  PrefsLayoutActionImpl,
  keyof PrefsLayoutActionImpl
>;

export const createLayoutSlice = (set: StoreSetter<PrefsStore>) =>
  new PrefsLayoutActionImpl(set);
