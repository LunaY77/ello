import { createContext, useContext } from 'react';

/** 主区 header 左侧的侧栏按钮：侧栏收起时“展开侧栏”，窄屏时“打开会话列表”。 */
export interface ShellChrome {
  onExpandSidebar?: () => void;
  onOpenDrawer?: () => void;
}

export const ShellChromeContext = createContext<ShellChrome>({});

export function useShellChrome(): ShellChrome {
  return useContext(ShellChromeContext);
}
