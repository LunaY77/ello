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
  /** 进行中的事：运行、定时器、主动消息，各是一页。 */
  activity: {
    path: '/activity',
    tabPath: '/activity/:tab',
    getHref: (tab: ActivityTab = 'runs') => `/activity/${tab}`,
  },
} as const;

export const ACTIVITY_TABS = ['runs', 'timers', 'messages'] as const;
export type ActivityTab = (typeof ACTIVITY_TABS)[number];

export function isActivityTab(value: string | undefined): value is ActivityTab {
  return (ACTIVITY_TABS as readonly string[]).includes(value ?? '');
}

/**
 * 当前路由：一个会话（`sessionId`）、新会话（`sessionId` 为 null），或“进行中的事”的某一页（`activity`）。
 * 路由是它的唯一事实源。
 */
export type Route = { sessionId: string | null; activity?: ActivityTab };

/** 一个路由 path（不含 `#`）解析为 Route；不认识的 path 为 null。 */
export function parseRoute(pathname: string): Route | null {
  if (pathname === '/' || pathname === '') return { sessionId: null };
  const activity = /^\/activity\/([^/]+)\/?$/.exec(pathname);
  if (activity) {
    const tab = decodeURIComponent(activity[1]!);
    return isActivityTab(tab) ? { sessionId: null, activity: tab } : null;
  }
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
