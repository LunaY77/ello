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
  /** 记忆：记忆列表、指令、整理的记录各是一页；一条记忆和新建各有自己的页。 */
  memory: {
    path: '/memory',
    tabPath: '/memory/:tab',
    topicPath: '/memory/topic/:name',
    newPath: '/memory/new',
    getHref: (tab: MemoryTab = 'topics') => `/memory/${tab}`,
    getTopicHref: (name: string) => `/memory/topic/${encodeURIComponent(name)}`,
    getNewHref: () => '/memory/new',
  },
  /** 审批：等主人回答的工具调用，和回答过的历史。 */
  approvals: {
    path: '/approvals',
    getHref: () => '/approvals',
  },
} as const;

export const MEMORY_TABS = ['topics', 'instructions', 'dream'] as const;
export type MemoryTab = (typeof MEMORY_TABS)[number];

export function isMemoryTab(value: string | undefined): value is MemoryTab {
  return (MEMORY_TABS as readonly string[]).includes(value ?? '');
}

export const ACTIVITY_TABS = ['runs', 'timers', 'messages'] as const;
export type ActivityTab = (typeof ACTIVITY_TABS)[number];

export function isActivityTab(value: string | undefined): value is ActivityTab {
  return (ACTIVITY_TABS as readonly string[]).includes(value ?? '');
}

/**
 * 当前路由：一个会话（`sessionId`）、新会话（`sessionId` 为 null），“进行中的事”的某一页（`activity`），记忆的页面（`memory`），或审批页（`approvals`）。
 * 路由是它的唯一事实源。
 */
export type Route = {
  sessionId: string | null;
  activity?: ActivityTab;
  /** 在记忆的某一页、一条记忆或新建页。 */
  memory?: true;
  /** 在审批页。 */
  approvals?: true;
};

/** 一个路由 path（不含 `#`）解析为 Route；不认识的 path 为 null。 */
export function parseRoute(pathname: string): Route | null {
  if (pathname === '/' || pathname === '') return { sessionId: null };
  if (/^\/approvals\/?$/.test(pathname))
    return { sessionId: null, approvals: true };
  const activity = /^\/activity\/([^/]+)\/?$/.exec(pathname);
  if (activity?.[1]) {
    const tab = decodeURIComponent(activity[1]);
    return isActivityTab(tab) ? { sessionId: null, activity: tab } : null;
  }
  if (
    pathname === paths.memory.newPath ||
    /^\/memory\/topic\/[^/]+\/?$/.test(pathname)
  )
    return { sessionId: null, memory: true };
  const memory = /^\/memory\/([^/]+)\/?$/.exec(pathname);
  if (memory?.[1])
    return isMemoryTab(decodeURIComponent(memory[1]))
      ? { sessionId: null, memory: true }
      : null;
  const match = /^\/s\/([^/]+)\/?$/.exec(pathname);
  if (!match?.[1]) return null;
  return { sessionId: decodeURIComponent(match[1]) };
}

/** 会话或新会话的 href。 */
export function routeHref(sessionId: string | null = null): string {
  return sessionId === null
    ? paths.root.getHref()
    : paths.session.getHref(sessionId);
}
