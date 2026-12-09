import type { PrefsStore } from '../../store';

import {
  RIGHT_PANEL_WIDTH,
  SIDEBAR_WIDTH,
  type SidebarSortMode,
  type TeamFolder,
} from './initial-state';

import type { SliceCreator } from '@/store/types';
import { clamp } from '@/utils/clamp';

export interface PrefsLayoutAction {
  /** 越界钳制到 200..360。 */
  setSidebarWidth: (width: number) => void;
  setSidebarCollapsed: (collapsed: boolean) => void;
  toggleSidebar: () => void;
  /** 越界钳制到 320..760。 */
  setRightPanelWidth: (width: number) => void;
  setRightPanelOpen: (open: boolean) => void;
  toggleRightPanel: () => void;
  setRightPanelMaximized: (maximized: boolean) => void;
  toggleRightPanelMaximized: () => void;
  setLastActiveRoute: (route: string | null) => void;
  setSidebarSort: (sort: SidebarSortMode) => void;
  setPinnedBotIds: (ids: string[]) => void;
  togglePinnedBot: (botId: string) => void;
  setManualBotOrder: (order: string[]) => void;
  setCollapsedGroupIds: (ids: string[]) => void;
  setGroupCollapsed: (groupId: string, collapsed: boolean) => void;
  toggleGroupCollapsed: (groupId: string) => void;
  setTeamFolders: (folders: TeamFolder[]) => void;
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
  setSidebarCollapsed: (collapsed) => {
    set((state) => ({
      sidebar: { ...state.sidebar, collapsed },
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
  setLastActiveRoute: (lastActiveRoute) => {
    set((state) =>
      state.lastActiveRoute === lastActiveRoute ? state : { lastActiveRoute },
    );
  },
  setSidebarSort: (sidebarSort) => {
    set({ sidebarSort });
  },
  setPinnedBotIds: (pinnedBotIds) => {
    set({ pinnedBotIds });
  },
  togglePinnedBot: (botId) => {
    set((state) => {
      const exists = state.pinnedBotIds.includes(botId);
      return {
        pinnedBotIds: exists
          ? state.pinnedBotIds.filter((id) => id !== botId)
          : [...state.pinnedBotIds, botId],
      };
    });
  },
  setManualBotOrder: (manualBotOrder) => {
    set({ manualBotOrder });
  },
  setCollapsedGroupIds: (collapsedGroupIds) => {
    set({ collapsedGroupIds });
  },
  setGroupCollapsed: (groupId, collapsed) => {
    set((state) => {
      const exists = state.collapsedGroupIds.includes(groupId);
      if (collapsed === exists) return state;
      return {
        collapsedGroupIds: collapsed
          ? [...state.collapsedGroupIds, groupId]
          : state.collapsedGroupIds.filter((id) => id !== groupId),
      };
    });
  },
  toggleGroupCollapsed: (groupId) => {
    set((state) => {
      const exists = state.collapsedGroupIds.includes(groupId);
      return {
        collapsedGroupIds: exists
          ? state.collapsedGroupIds.filter((id) => id !== groupId)
          : [...state.collapsedGroupIds, groupId],
      };
    });
  },
  setTeamFolders: (teamFolders) => {
    set({ teamFolders });
  },
});
