import { create } from 'zustand';

import {
  DEFAULT_RP_TABS,
  getPrefsActions,
  getPrefsState,
  hydrateWorkbenchTabs,
  sanitizePanelTabs,
  subscribePrefs,
  VALID_PANEL_TAB_KINDS,
  WORKBENCH_TABS_STORAGE_KEY,
  type PanelTab,
  type PanelTabKind,
} from './prefs';

import { setLruRecord } from '@/utils/lru';

export {
  DEFAULT_RP_TABS,
  hydrateWorkbenchTabs,
  sanitizePanelTabs,
  VALID_PANEL_TAB_KINDS,
  WORKBENCH_TABS_STORAGE_KEY,
  type PanelTab,
  type PanelTabKind,
};

export const MAX_EXPANDED = 500;
export const MAX_SCROLL = 200;

export type MainTabKind = 'session' | 'bot' | 'group' | 'new';

export interface MainTab {
  id: string;
  kind: MainTabKind;
  sessionId?: string;
  botId?: string;
  groupId?: string;
  title: string;
}

export type AddProjectMode = 'browse' | 'clone' | 'create';

export type BotDrillSection =
  | 'agent'
  | 'perm'
  | 'computer'
  | 'connectors'
  | 'projects'
  | 'who_can_ask'
  | 'tools'
  | 'skills'
  | 'soul'
  | 'memory'
  | null;

export interface SplitViewState {
  sessionId: string;
  direction: 'right' | 'down';
}

export interface CodeFlashRange {
  file: string;
  start: number;
  end: number;
}

export interface WorkbenchState {
  mainTabs: MainTab[];
  activeMainTabId: string | null;
  rpMax: boolean;
  /** 右侧工作台标签页（变更时同步通过 `prefs.ts` 落盘，彻底消除刷新丢失）。 */
  rpTabs: PanelTab[];
  activeTab: string;
  selectedItemId: string | null;
  botDrill: BotDrillSection;
  soulMode: 'read' | 'edit';
  launcherQuery: string;
  codeTreeOpen: boolean;
  codeFlash: CodeFlashRange | null;
  split: SplitViewState | null;
  sidebarFilter: { unreadOnly: boolean; showArchived: boolean };
  addProjectMode: AddProjectMode;
  /** ⌘⇧U 全局急跳 Mission Control 待拍板事项序列号。 */
  mcUrgentJumpSeq: number;
  /** 从 Mission Control 跳转单会话时，待右栏自动定位打开的 WorkItem ID。 */
  pendingItemDetailId: string | null;
  /** 视图展开记忆（有界 LRU，上限 500）。 */
  expanded: Record<string, boolean>;
  /** 会话滚动位置记忆（有界 LRU，上限 200）。 */
  scroll: Record<string, number>;
}

export interface WorkbenchActions {
  openMainTab: (tab: MainTab) => void;
  closeMainTab: (tabId: string) => void;
  setActiveMainTab: (tabId: string | null) => void;
  reorderMainTabs: (fromIndex: number, toIndex: number) => void;
  setRpMax: (maximized: boolean) => void;
  toggleRpMax: () => void;
  setActiveTab: (tabId: string) => void;
  selectItem: (itemId: string | null) => void;
  setRpTabs: (tabs: PanelTab[]) => void;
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
  requestMcUrgentJump: () => void;
  setPendingItemDetailId: (itemId: string | null) => void;
  setExpanded: (key: string, value: boolean) => void;
  setScroll: (key: string, top: number) => void;
}

type WorkbenchStore = WorkbenchState & { actions: WorkbenchActions };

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
  if (moved !== undefined) next.splice(toIndex, 0, moved);
  return next;
}

function persistRpTabs(tabs: PanelTab[]): void {
  getPrefsActions().setWorkbenchTabs(tabs);
}

function createInitialWorkbenchState(): WorkbenchState {
  return {
    mainTabs: [],
    activeMainTabId: null,
    rpMax: false,
    rpTabs: [...getPrefsState().workbenchTabs],
    activeTab: 'info',
    selectedItemId: null,
    botDrill: null,
    soulMode: 'read',
    launcherQuery: '',
    codeTreeOpen: false,
    codeFlash: null,
    split: null,
    sidebarFilter: { unreadOnly: false, showArchived: false },
    addProjectMode: 'browse',
    mcUrgentJumpSeq: 0,
    pendingItemDetailId: null,
    expanded: {},
    scroll: {},
  };
}

/** 工作台内存态 Store（私有不裸导出），为后续 Bot Spaces v2 保持清晰单一边界。 */
const useWorkbenchStore = create<WorkbenchStore>()((set, get) => ({
  ...createInitialWorkbenchState(),
  actions: {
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
    setRpTabs: (tabs) => {
      const sanitized = sanitizePanelTabs(tabs);
      persistRpTabs(sanitized);
      set({ rpTabs: sanitized });
    },
    openPanelTab: (tab) => {
      const prevTabs = get().rpTabs;
      const exists = prevTabs.some((item) => item.id === tab.id);
      const nextTabs = exists ? prevTabs : [...prevTabs, tab];
      set({ rpTabs: nextTabs, activeTab: tab.id, botDrill: null });
      if (!exists) persistRpTabs(nextTabs);
    },
    openNewTerminalTab: () => {
      let created: PanelTab = {
        id: 'terminal:1',
        kind: 'terminal',
        title: 'Terminal 1',
      };
      let nextTabsToPersist: PanelTab[] = [];
      set((state) => {
        let maxSeq = 0;
        for (const tab of state.rpTabs) {
          if (tab.kind !== 'terminal') continue;
          const match = /^terminal:(\d+)$/.exec(tab.id);
          maxSeq = match?.[1]
            ? Math.max(maxSeq, Number.parseInt(match[1], 10))
            : Math.max(maxSeq, 1);
        }
        const nextSeq = maxSeq + 1;
        created = {
          id: `terminal:${String(nextSeq)}`,
          kind: 'terminal',
          title: `Terminal ${String(nextSeq)}`,
        };
        nextTabsToPersist = [...state.rpTabs, created];
        return {
          rpTabs: nextTabsToPersist,
          activeTab: created.id,
          botDrill: null,
        };
      });
      persistRpTabs(nextTabsToPersist);
      return created;
    },
    closePanelTab: (tabId, hasPinnedInfo = true) => {
      const state = get();
      const idx = state.rpTabs.findIndex((item) => item.id === tabId);
      if (idx < 0) return;
      const nextTabs = state.rpTabs.filter((item) => item.id !== tabId);
      if (state.activeTab !== tabId) {
        set({ rpTabs: nextTabs });
      } else {
        const fallback = nextTabs[idx] ?? nextTabs[idx - 1];
        set({
          rpTabs: nextTabs,
          activeTab: fallback
            ? fallback.id
            : hasPinnedInfo
              ? 'info'
              : 'launcher',
        });
      }
      persistRpTabs(nextTabs);
    },
    reorderRpTabs: (fromIndex, toIndex) => {
      const nextTabs = moveItem(get().rpTabs, fromIndex, toIndex);
      set({ rpTabs: nextTabs });
      persistRpTabs(nextTabs);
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
    requestMcUrgentJump: () => {
      set((state) => ({ mcUrgentJumpSeq: state.mcUrgentJumpSeq + 1 }));
    },
    setPendingItemDetailId: (pendingItemDetailId) => {
      set({ pendingItemDetailId });
    },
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
  },
}));

// 当 `prefs` 从 localStorage 完成 rehydrate 或外部更新时，保持 `workbench.rpTabs` 自动对齐。
subscribePrefs((state, prevState) => {
  if (state.workbenchTabs !== prevState.workbenchTabs) {
    useWorkbenchStore.setState({ rpTabs: [...state.workbenchTabs] });
  }
});

// ---- 原子 Selector Hooks（TkDodo 范式） ----
export const useMainTabs = () => useWorkbenchStore((s) => s.mainTabs);
export const useActiveMainTabId = () =>
  useWorkbenchStore((s) => s.activeMainTabId);
export const useRpMax = () => useWorkbenchStore((s) => s.rpMax);
export const useRpTabs = () => useWorkbenchStore((s) => s.rpTabs);
export const useActiveTab = () => useWorkbenchStore((s) => s.activeTab);
export const useSelectedItemId = () =>
  useWorkbenchStore((s) => s.selectedItemId);
export const useBotDrill = () => useWorkbenchStore((s) => s.botDrill);
export const useSoulMode = () => useWorkbenchStore((s) => s.soulMode);
export const useLauncherQuery = () => useWorkbenchStore((s) => s.launcherQuery);
export const useCodeTreeOpen = () => useWorkbenchStore((s) => s.codeTreeOpen);
export const useCodeFlash = () => useWorkbenchStore((s) => s.codeFlash);
export const useSplitView = () => useWorkbenchStore((s) => s.split);
export const useSidebarFilter = () => useWorkbenchStore((s) => s.sidebarFilter);
export const useAddProjectMode = () =>
  useWorkbenchStore((s) => s.addProjectMode);
export const useMcUrgentJumpSeq = () =>
  useWorkbenchStore((s) => s.mcUrgentJumpSeq);
export const usePendingItemDetailId = () =>
  useWorkbenchStore((s) => s.pendingItemDetailId);
export const useExpanded = (key: string) =>
  useWorkbenchStore((s) => s.expanded[key]);
export const useScrollPosition = (key: string) =>
  useWorkbenchStore((s) => s.scroll[key]);
export const useWorkbenchActions = () => useWorkbenchStore((s) => s.actions);

export const getWorkbenchState = (): WorkbenchStore =>
  useWorkbenchStore.getState();
export const getWorkbenchActions = (): WorkbenchActions =>
  useWorkbenchStore.getState().actions;
export const patchWorkbenchState = (patch: Partial<WorkbenchState>) => {
  useWorkbenchStore.setState(patch);
};
export const resetWorkbenchState = () => {
  useWorkbenchStore.setState(createInitialWorkbenchState());
};
