import { matchRoutes, useLocation, type RouteObject } from 'react-router';

import { paths, routeHref, type Route } from '@/config/paths';

type Navigate = (
  to: string,
  options?: { replace?: boolean; state?: unknown },
) => void;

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

/** 跳转到指定 href。 */
export function navigateTo(to: string, replace = false, state?: unknown): void {
  if (currentPath() === to && state === undefined) return;
  if (navigator) navigator(to, { replace, state });
  else location.hash = to;
}

/** 打开一个会话；sessionId 为 null 时打开显式新建画布或首页。 */
export function navigate(
  sessionId: string | null = null,
  replace = false,
): void {
  navigateTo(routeHref(sessionId), replace);
}

/** 打开一个 Bot 主聊页。 */
export function navigateBot(botId: string, replace = false): void {
  navigateTo(paths.bot.getHref(botId), replace);
}

/** 打开一个 Bot 群聊房间页。 */
export function navigateGroup(groupId: string, replace = false): void {
  navigateTo(paths.group.getHref(groupId), replace);
}

const ROUTE_TABLE: RouteObject[] = [
  { id: 'root', path: paths.root.path },
  { id: 'newChat', path: paths.newChat.path },
  { id: 'bot', path: paths.bot.path },
  { id: 'group', path: paths.group.path },
  { id: 'session', path: paths.session.path },
  { id: 'missionControl', path: paths.missionControl.path },
  { id: 'workflows', path: paths.workflows.path },
  { id: 'connectors', path: paths.connectors.path },
  { id: 'settings', path: paths.settings.path },
];

/** 使用 React Router 原生 `matchRoutes` 解析当前路由。 */
export function useRoute(): Route | null {
  const { pathname } = useLocation();
  const matches = matchRoutes(ROUTE_TABLE, pathname);
  const hit = matches?.[matches.length - 1];
  if (!hit) return null;
  switch (hit.route.id) {
    case 'root':
      return { kind: 'home', sessionId: null, botId: null };
    case 'newChat':
      return { kind: 'new', sessionId: null, botId: null };
    case 'bot': {
      const botId = hit.params.botId;
      return botId ? { kind: 'bot', sessionId: null, botId } : null;
    }
    case 'group': {
      const groupId = hit.params.groupId;
      return groupId
        ? { kind: 'group', sessionId: null, botId: null, groupId }
        : null;
    }
    case 'session': {
      const sessionId = hit.params.sessionId;
      return sessionId ? { kind: 'session', sessionId, botId: null } : null;
    }
    case 'missionControl':
      return { kind: 'mission-control', sessionId: null, botId: null };
    case 'workflows':
      return { kind: 'workflows', sessionId: null, botId: null };
    case 'connectors':
      return { kind: 'connectors', sessionId: null, botId: null };
    case 'settings':
      return {
        kind: 'settings',
        sessionId: null,
        botId: null,
        settingsTab: hit.params.tab ?? null,
      };
    default:
      return null;
  }
}
