import { createContext, useContext } from 'react';

/** 主区 header 左侧的侧栏按钮：侧栏收起时“展开侧栏”，窄屏时“打开会话列表”。 */
export interface ShellChrome {
  onExpandSidebar?: () => void;
  onOpenDrawer?: () => void;
  onToggleRightSheet?: () => void;
  rightSheetOpen?: boolean;
}

export const ShellChromeContext = createContext<ShellChrome>({});

export function useShellChrome(): ShellChrome {
  return useContext(ShellChromeContext);
}

/**
 * w-0 inert 保活上下文：当 Bots 对话工作区处于非激活保活态时为 `false`。
 * 所有对话区内 `window.addEventListener('keydown', ...)` 必须检查 `usePaneActive()` 早退。
 */
export const PaneActiveContext = createContext<boolean>(true);

export function usePaneActive(): boolean {
  return useContext(PaneActiveContext);
}

/** Top Chrome 36px 单层槽位：非对话页的 PageHeader 与右侧面板的 Tab 栏经 Portal 直接挂载。 */
export interface TopChromeSlots {
  pageHeaderSlot: HTMLDivElement | null;
  rightHeaderSlot: HTMLDivElement | null;
  /** 当前处于 Bots 对话工作区路由。 */
  isBotsRoute: boolean;
  /** 窄屏（<768px）下右栏走 Sheet 抽屉，不在 Top Chrome 挂槽位。 */
  narrow: boolean;
}

export const TopChromeSlotsContext = createContext<TopChromeSlots>({
  pageHeaderSlot: null,
  rightHeaderSlot: null,
  isBotsRoute: true,
  narrow: false,
});

export function useTopChromeSlots(): TopChromeSlots {
  return useContext(TopChromeSlotsContext);
}
