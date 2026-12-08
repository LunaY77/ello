import type { UiStore } from '../../store';

import type {
  AddProjectMode,
  BotDrillSection,
  CodeFlashRange,
  ComposerChip,
  MainTab,
  PanelTab,
  SplitViewState,
} from './initial-state';

import type { SliceCreator } from '@/store/types';

function moveItem<T>(
  list: readonly T[],
  fromIndex: number,
  toIndex: number,
): T[] {
  if (
    fromIndex < 0 ||
    toIndex < 0 ||
    fromIndex >= list.length ||
    toIndex >= list.length ||
    fromIndex === toIndex
  ) {
    return [...list];
  }
  const next = [...list];
  const [moved] = next.splice(fromIndex, 1);
  if (moved !== undefined) {
    next.splice(toIndex, 0, moved);
  }
  return next;
}

export interface UiWorkbenchAction {
  openMainTab: (tab: MainTab) => void;
  closeMainTab: (tabId: string) => void;
  setActiveMainTab: (tabId: string | null) => void;
  reorderMainTabs: (fromIndex: number, toIndex: number) => void;
  setRpMax: (maximized: boolean) => void;
  toggleRpMax: () => void;
  setActiveTab: (tabId: string) => void;
  selectItem: (itemId: string | null) => void;
  openPanelTab: (tab: PanelTab) => void;
  openNewTerminalTab: () => PanelTab;
  closePanelTab: (tabId: string, hasPinnedInfo?: boolean) => void;
  reorderRpTabs: (fromIndex: number, toIndex: number) => void;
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
  addComposerChip: (key: string, chip: ComposerChip) => void;
  removeComposerChip: (key: string, chipId: string) => void;
  clearComposerChips: (key: string, keepBot?: boolean) => void;
  requestMcUrgentJump: () => void;
  setPendingItemDetailId: (itemId: string | null) => void;
}

export const createWorkbenchSlice: SliceCreator<UiStore, UiWorkbenchAction> = (
  set,
) => ({
  openMainTab: (tab) => {
    set((state) => {
      const existing = state.mainTabs.find((item) => item.id === tab.id);
      if (existing) {
        const unchanged =
          existing.kind === tab.kind &&
          existing.title === tab.title &&
          existing.sessionId === tab.sessionId &&
          existing.botId === tab.botId;
        if (unchanged && state.activeMainTabId === tab.id) return state;
        const nextTabs = unchanged
          ? state.mainTabs
          : state.mainTabs.map((item) =>
              item.id === tab.id ? { ...item, ...tab } : item,
            );
        return { mainTabs: nextTabs, activeMainTabId: tab.id };
      }
      return {
        mainTabs: [...state.mainTabs, tab],
        activeMainTabId: tab.id,
      };
    });
  },
  closeMainTab: (tabId) => {
    set((state) => {
      const idx = state.mainTabs.findIndex((item) => item.id === tabId);
      if (idx < 0) return state;
      const nextTabs = state.mainTabs.filter((item) => item.id !== tabId);
      if (state.activeMainTabId !== tabId) return { mainTabs: nextTabs };
      const fallback = nextTabs[idx] ?? nextTabs[idx - 1] ?? null;
      return {
        mainTabs: nextTabs,
        activeMainTabId: fallback ? fallback.id : null,
      };
    });
  },
  setActiveMainTab: (activeMainTabId) => {
    set({ activeMainTabId });
  },
  reorderMainTabs: (fromIndex, toIndex) => {
    set((state) => ({
      mainTabs: moveItem(state.mainTabs, fromIndex, toIndex),
    }));
  },
  setRpMax: (rpMax) => {
    set({ rpMax });
  },
  toggleRpMax: () => {
    set((state) => ({ rpMax: !state.rpMax }));
  },
  setActiveTab: (tabId) => {
    set({ activeTab: tabId, botDrill: null });
  },
  selectItem: (selectedItemId) => {
    set({ selectedItemId });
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
  openNewTerminalTab: () => {
    let created: PanelTab = {
      id: 'terminal:1',
      kind: 'terminal',
      title: 'Terminal 1',
    };
    set((state) => {
      let maxSeq = 0;
      for (const tab of state.rpTabs) {
        if (tab.kind !== 'terminal') continue;
        const match = /^terminal:(\d+)$/.exec(tab.id);
        if (match?.[1]) {
          maxSeq = Math.max(maxSeq, Number.parseInt(match[1], 10));
        } else {
          maxSeq = Math.max(maxSeq, 1);
        }
      }
      const nextSeq = maxSeq + 1;
      created = {
        id: `terminal:${String(nextSeq)}`,
        kind: 'terminal',
        title: `Terminal ${String(nextSeq)}`,
      };
      return {
        rpTabs: [...state.rpTabs, created],
        activeTab: created.id,
        botDrill: null,
      };
    });
    return created;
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
  reorderRpTabs: (fromIndex, toIndex) => {
    set((state) => ({
      rpTabs: moveItem(state.rpTabs, fromIndex, toIndex),
    }));
  },
  openLauncher: () => {
    set({ activeTab: 'launcher', launcherQuery: '', botDrill: null });
  },
  setLauncherQuery: (launcherQuery) => {
    set({ launcherQuery });
  },
  setBotDrill: (botDrill) => {
    set((state) => {
      if (state.botDrill === botDrill) return state;
      return {
        botDrill,
        soulMode: botDrill === 'soul' ? 'read' : state.soulMode,
      };
    });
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
  requestMcUrgentJump: () => {
    set((state) => ({ mcUrgentJumpSeq: state.mcUrgentJumpSeq + 1 }));
  },
  setPendingItemDetailId: (pendingItemDetailId) => {
    set({ pendingItemDetailId });
  },
});
