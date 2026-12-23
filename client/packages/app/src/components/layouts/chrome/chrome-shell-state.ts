import { create } from 'zustand';

interface ChromeShellState {
  /** 侧栏当前是否处于悬停临时展开态（非持久化，用于同帧同步 `LiveAppSidebar` 与 `LiveTopBar`）。 */
  hoverPeek: boolean;
  setHoverPeek: (hoverPeek: boolean) => void;
  reset: () => void;
}

/**
 * 桌面主外壳瞬时同步 Store：
 * 与持久化的 `prefs.sidebar.collapsed` 配合，让并列挂载的 `LiveAppSidebar` 与 `LiveTopBar`
 * 在同一渲染帧内同步派生 `SidebarVisualState`，杜绝出现双 `ToggleSidebarButton`。
 */
const useChromeShellStore = create<ChromeShellState>()((set) => ({
  hoverPeek: false,
  setHoverPeek: (hoverPeek) => {
    set((state) => (state.hoverPeek === hoverPeek ? state : { hoverPeek }));
  },
  reset: () => {
    set({ hoverPeek: false });
  },
}));

export const useChromeHoverPeek = (): boolean =>
  useChromeShellStore((state) => state.hoverPeek);

export const setChromeHoverPeek = (hoverPeek: boolean): void => {
  useChromeShellStore.getState().setHoverPeek(hoverPeek);
};

export const resetChromeHoverPeek = (): void => {
  useChromeShellStore.getState().reset();
};
