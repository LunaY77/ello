import { useLocation } from 'react-router';

import {
  parseRoute,
  paths,
  routeHref,
  type ActivityTab,
  type Route,
} from '@/config/paths';

type Navigate = (to: string, options?: { replace?: boolean }) => void;

let navigator: Navigate | null = null;

/** 路由树挂载时登记 router 的 navigate；React 之外的代码（快捷键）经它导航。 */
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

/** 打开一个会话；sessionId 为 null 时是新会话。 */
export function navigate(
  sessionId: string | null = null,
  replace = false,
): void {
  const to = routeHref(sessionId);
  if (currentPath() === to) return;
  if (navigator) navigator(to, { replace });
  else location.hash = to;
}

/** 打开“进行中的事”的某一页。 */
export function navigateActivity(tab: ActivityTab = 'runs'): void {
  const to = paths.activity.getHref(tab);
  if (currentPath() === to) return;
  if (navigator) navigator(to);
  else location.hash = to;
}

/** 组件中读取当前路由。 */
export function useRoute(): Route | null {
  return parseRoute(useLocation().pathname);
}
