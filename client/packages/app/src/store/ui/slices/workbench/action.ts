import type { UiStore } from '../../store';

import type {
  AddProjectMode,
  BotDrillSection,
  CodeFlashRange,
  ComposerChip,
  PanelTab,
  SplitViewState,
} from './initial-state';
import { PTY_DRAWER_HEIGHT } from './initial-state';

import type { SliceCreator } from '@/store/types';
import { clamp } from '@/utils/clamp';

export interface UiWorkbenchAction {
  setActiveTab: (tabId: string) => void;
  openPanelTab: (tab: PanelTab) => void;
  closePanelTab: (tabId: string, hasPinnedInfo?: boolean) => void;
  openLauncher: () => void;
  setLauncherQuery: (query: string) => void;
  setBotDrill: (drill: BotDrillSection) => void;
  setSoulMode: (mode: 'read' | 'edit') => void;
  setCodeTreeOpen: (open: boolean) => void;
  toggleCodeTree: () => void;
  setCodeFlash: (flash: CodeFlashRange | null) => void;
  setSplit: (split: SplitViewState | null) => void;
  toggleUnreadFilter: () => void;
  toggleArchivedFilter: () => void;
  setAddProjectMode: (mode: AddProjectMode) => void;
  setPtyDrawerOpen: (open: boolean) => void;
  togglePtyDrawer: () => void;
  setPtyDrawerHeight: (height: number) => void;
  addComposerChip: (key: string, chip: ComposerChip) => void;
  removeComposerChip: (key: string, chipId: string) => void;
  clearComposerChips: (key: string, keepBot?: boolean) => void;
}

export const createWorkbenchSlice: SliceCreator<UiStore, UiWorkbenchAction> = (
  set,
) => ({
  setActiveTab: (tabId) => {
    set({ activeTab: tabId, botDrill: null });
  },
  openPanelTab: (tab) => {
    set((state) => {
      const exists = state.rpTabs.some((item) => item.id === tab.id);
      return {
        rpTabs: exists ? state.rpTabs : [...state.rpTabs, tab],
        activeTab: tab.id,
        botDrill: null,
      };
    });
  },
  closePanelTab: (tabId, hasPinnedInfo = true) => {
    set((state) => {
      const idx = state.rpTabs.findIndex((item) => item.id === tabId);
      if (idx < 0) return state;
      const nextTabs = state.rpTabs.filter((item) => item.id !== tabId);
      if (state.activeTab !== tabId) return { rpTabs: nextTabs };
      const fallback = nextTabs[idx] ?? nextTabs[idx - 1];
      return {
        rpTabs: nextTabs,
        activeTab: fallback ? fallback.id : hasPinnedInfo ? 'info' : 'launcher',
      };
    });
  },
  openLauncher: () => {
    set({ activeTab: 'launcher', launcherQuery: '', botDrill: null });
  },
  setLauncherQuery: (launcherQuery) => {
    set({ launcherQuery });
  },
  setBotDrill: (botDrill) => {
    set((state) => ({
      botDrill,
      soulMode: botDrill === 'soul' ? 'read' : state.soulMode,
    }));
  },
  setSoulMode: (soulMode) => {
    set({ soulMode });
  },
  setCodeTreeOpen: (codeTreeOpen) => {
    set({ codeTreeOpen });
  },
  toggleCodeTree: () => {
    set((state) => ({ codeTreeOpen: !state.codeTreeOpen }));
  },
  setCodeFlash: (codeFlash) => {
    set({ codeFlash });
  },
  setSplit: (split) => {
    set({ split });
  },
  toggleUnreadFilter: () => {
    set((state) => ({
      sidebarFilter: {
        ...state.sidebarFilter,
        unreadOnly: !state.sidebarFilter.unreadOnly,
      },
    }));
  },
  toggleArchivedFilter: () => {
    set((state) => ({
      sidebarFilter: {
        ...state.sidebarFilter,
        showArchived: !state.sidebarFilter.showArchived,
      },
    }));
  },
  setAddProjectMode: (addProjectMode) => {
    set({ addProjectMode });
  },
  setPtyDrawerOpen: (ptyDrawerOpen) => {
    set({ ptyDrawerOpen });
  },
  togglePtyDrawer: () => {
    set((state) => ({ ptyDrawerOpen: !state.ptyDrawerOpen }));
  },
  setPtyDrawerHeight: (height) => {
    set({
      ptyDrawerHeight: clamp(
        height,
        PTY_DRAWER_HEIGHT.min,
        PTY_DRAWER_HEIGHT.max,
      ),
    });
  },
  addComposerChip: (key, chip) => {
    set((state) => {
      const list = state.composerChips[key] ?? [];
      const filtered =
        chip.type === 'bot' ? list.filter((item) => item.type !== 'bot') : list;
      if (filtered.some((item) => item.id === chip.id)) {
        return {
          composerChips: { ...state.composerChips, [key]: filtered },
        };
      }
      const next =
        chip.type === 'bot' ? [chip, ...filtered] : [...filtered, chip];
      return { composerChips: { ...state.composerChips, [key]: next } };
    });
  },
  removeComposerChip: (key, chipId) => {
    set((state) => {
      const list = state.composerChips[key] ?? [];
      return {
        composerChips: {
          ...state.composerChips,
          [key]: list.filter((item) => item.id !== chipId),
        },
      };
    });
  },
  clearComposerChips: (key, keepBot = false) => {
    set((state) => {
      const list = state.composerChips[key] ?? [];
      return {
        composerChips: {
          ...state.composerChips,
          [key]: keepBot ? list.filter((item) => item.type === 'bot') : [],
        },
      };
    });
  },
});
