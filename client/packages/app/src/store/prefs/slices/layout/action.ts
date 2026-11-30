import type { PrefsStore } from '../../store';

import { RIGHT_PANEL_WIDTH, SIDEBAR_WIDTH } from './initial-state';

import type { SliceCreator } from '@/store/types';
import { clamp } from '@/utils/clamp';

export interface PrefsLayoutAction {
  /** 越界钳制到 200..420。 */
  setSidebarWidth: (width: number) => void;
  toggleSidebar: () => void;
  /** 越界钳制到 320..820。 */
  setRightPanelWidth: (width: number) => void;
  setRightPanelOpen: (open: boolean) => void;
  toggleRightPanel: () => void;
  setRightPanelMaximized: (maximized: boolean) => void;
  toggleRightPanelMaximized: () => void;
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
  setRightPanelWidth: (width) => {
    set((state) => ({
      rightPanel: {
        ...state.rightPanel,
        width: clamp(width, RIGHT_PANEL_WIDTH.min, RIGHT_PANEL_WIDTH.max),
      },
    }));
  },
  setRightPanelOpen: (open) => {
    set((state) => ({
      rightPanel: {
        ...state.rightPanel,
        open,
        maximized: open ? state.rightPanel.maximized : false,
      },
    }));
  },
  toggleRightPanel: () => {
    set((state) => {
      const nextOpen = !state.rightPanel.open;
      return {
        rightPanel: {
          ...state.rightPanel,
          open: nextOpen,
          maximized: nextOpen ? state.rightPanel.maximized : false,
        },
      };
    });
  },
  setRightPanelMaximized: (maximized) => {
    set((state) => ({
      rightPanel: {
        ...state.rightPanel,
        open: maximized ? true : state.rightPanel.open,
        maximized,
      },
    }));
  },
  toggleRightPanelMaximized: () => {
    set((state) => {
      const nextMax = !state.rightPanel.maximized;
      return {
        rightPanel: {
          ...state.rightPanel,
          open: nextMax ? true : state.rightPanel.open,
          maximized: nextMax,
        },
      };
    });
  },
});
