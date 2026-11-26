import { matchRoutes, useLocation, type RouteObject } from 'react-router';

import {
  isActivityTab,
  isMemoryTab,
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

const ROUTE_TABLE: RouteObject[] = [
  { id: 'root', path: paths.root.path },
  { id: 'session', path: paths.session.path },
  { id: 'activity-tab', path: paths.activity.tabPath },
  { id: 'memory-new', path: paths.memory.newPath },
  { id: 'memory-topic', path: paths.memory.topicPath },
  { id: 'memory-tab', path: paths.memory.tabPath },
  { id: 'approvals', path: paths.approvals.path },
];

/** 使用 React Router 原生 `matchRoutes` 解析当前路由。 */
export function useRoute(): Route | null {
  const { pathname } = useLocation();
  const matches = matchRoutes(ROUTE_TABLE, pathname);
  const hit = matches?.[matches.length - 1];
  if (!hit) return null;
  switch (hit.route.id) {
    case 'root':
      return { sessionId: null };
    case 'session': {
      const sessionId = hit.params.sessionId;
      return sessionId ? { sessionId } : null;
    }
    case 'activity-tab': {
      const tab = hit.params.tab;
      return isActivityTab(tab) ? { sessionId: null, activity: tab } : null;
    }
    case 'memory-new':
    case 'memory-topic':
      return { sessionId: null, memory: true };
    case 'memory-tab':
      return isMemoryTab(hit.params.tab)
        ? { sessionId: null, memory: true }
        : null;
    case 'approvals':
      return { sessionId: null, approvals: true };
    default:
      return null;
  }
}
