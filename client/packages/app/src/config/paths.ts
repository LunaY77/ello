/** 全部路由的 path 与 href；新增路由时同时更新这里与 `app/AppRouter.tsx`。 */
export const paths = {
  /** 新会话：输入框里写第一句。 */
  root: {
    path: '/',
    getHref: () => '/',
  },
  session: {
    path: '/s/:sessionId',
    getHref: (sessionId: string) => `/s/${encodeURIComponent(sessionId)}`,
  },
} as const;

/** 当前会话；sessionId 为 null 时是新会话。路由是它的唯一事实源。 */
export type Route = { sessionId: string | null };

/** 一个路由 path（不含 `#`）解析为 Route；不认识的 path 为 null。 */
export function parseRoute(pathname: string): Route | null {
  if (pathname === '/' || pathname === '') return { sessionId: null };
  const match = /^\/s\/([^/]+)\/?$/.exec(pathname);
  if (!match) return null;
  return { sessionId: decodeURIComponent(match[1]!) };
}

/** 会话或新会话的 href。 */
export function routeHref(sessionId: string | null = null): string {
  return sessionId === null
    ? paths.root.getHref()
    : paths.session.getHref(sessionId);
}
