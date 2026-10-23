/** 全部路由的 path 与 href；新增路由时同时更新这里与 `app/AppRouter.tsx`。 */
export const paths = {
  root: {
    path: '/',
    getHref: () => '/',
  },
  login: {
    path: '/login',
    getHref: () => '/login',
  },
  connection: {
    /** 该连接的新会话草稿。 */
    path: '/c/:connectionId',
    getHref: (connectionId: string) => `/c/${encodeURIComponent(connectionId)}`,
  },
  session: {
    path: '/c/:connectionId/s/:sessionId',
    getHref: (connectionId: string, sessionId: string) =>
      `/c/${encodeURIComponent(connectionId)}/s/${encodeURIComponent(sessionId)}`,
  },
} as const;

/** 当前连接与当前会话；sessionId 为 null 时是草稿。路由是它们的唯一事实源。 */
export type Route = { connectionId: string; sessionId: string | null } | null;

/** 一个路由 path（不含 `#`）解析为 Route。 */
export function parseRoute(pathname: string): Route {
  const match = /^\/c\/([^/]+)(?:\/s\/([^/]+))?\/?$/.exec(pathname);
  if (!match) return null;
  return {
    connectionId: decodeURIComponent(match[1]!),
    sessionId: match[2] ? decodeURIComponent(match[2]) : null,
  };
}

/** 会话或草稿的 href。 */
export function routeHref(
  connectionId: string,
  sessionId: string | null = null,
): string {
  return sessionId === null
    ? paths.connection.getHref(connectionId)
    : paths.session.getHref(connectionId, sessionId);
}
