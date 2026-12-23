import { createContext, useContext } from 'react';

/**
 * 保活上下文：当会话工作台处于后台 `w-0 h-0 inert` 保活态时为 `false`。
 * 所有对话与浏览器容器内监听全局快捷键或同步原生视口边界的组件必须检查 `usePaneActive()` 早退。
 */
export const PaneActiveContext = createContext<boolean>(true);

export function usePaneActive(): boolean {
  return useContext(PaneActiveContext);
}
