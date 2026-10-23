import { useLocation } from 'react-router';

import { parseRoute, routeHref, type Route } from '@/config/paths';

type Navigate = (to: string, options?: { replace?: boolean }) => void;

let navigator: Navigate | null = null;

/** 路由树挂载时登记 router 的 navigate；React 之外的代码（命令宿主、快捷键）经它导航。 */
export function registerNavigator(navigate: Navigate): () => void {
  navigator = navigate;
  return () => {
    if (navigator === navigate) navigator = null;
  };
}

/** hash 路由下的当前 path（不含 `#`）。 */
function currentPath(): string {
  return location.hash.replace(/^#/, '') || '/';
}

/** 打开一个会话（sessionId 为 null 时是该连接的草稿）。 */
export function navigate(
  connectionId: string,
  sessionId: string | null = null,
  replace = false,
): void {
  const to = routeHref(connectionId, sessionId);
  if (currentPath() === to) return;
  if (navigator) navigator(to, { replace });
  else location.hash = to;
}

export function navigatePath(to: string, replace = false): void {
  if (navigator) navigator(to, { replace });
  else location.hash = to;
}

/** React 之外读取当前路由。 */
export function currentRoute(): Route {
  return parseRoute(currentPath());
}

/** 组件中读取当前路由。 */
export function useRoute(): Route {
  return parseRoute(useLocation().pathname);
}
