export type BotRouteTab = 'chats' | 'items' | 'about';

/** 全部路由的 path 与 href；新增路由时同时更新这里与 `app/AppRouter.tsx`。 */
export const paths = {
  /** 首页：所有 Bot 总览画布。 */
  root: {
    path: '/',
    getHref: () => '/',
  },
  /** 显式新建会话页（支持 `?botId=` 锁定归属 Bot，杜绝无归属空白会话）。 */
  newChat: {
    path: '/new',
    getHref: (botId?: string | null) =>
      botId ? `/new?botId=${encodeURIComponent(botId)}` : '/new',
  },
  /** 单 Bot 概览页（支持 `?tab=chats|items|about`）。 */
  bot: {
    path: '/b/:botId',
    getHref: (botId: string, tab?: BotRouteTab) => {
      const base = `/b/${encodeURIComponent(botId)}`;
      return tab && tab !== 'chats' ? `${base}?tab=${tab}` : base;
    },
  },
  /** 单会话工作台（含每会话分屏、旁问、委派观测与决策卡）。 */
  session: {
    path: '/s/:sessionId',
    getHref: (sessionId: string) => `/s/${encodeURIComponent(sessionId)}`,
  },
  /** 任务与待处理中心（Needs you）。 */
  missionControl: {
    path: '/mission-control',
    getHref: () => '/mission-control',
  },
  /** 自动化（定时、事件与一次性等待）页。 */
  automations: {
    path: '/automations',
    getHref: () => '/automations',
  },
  /** 连接器（QQ / 飞书）页。 */
  connectors: {
    path: '/connectors',
    getHref: () => '/connectors',
  },
  /** 全页设置路由（`/settings/:tab?`），统一承接 `⌘,`、`⌘U`、侧栏设置入口与状态诊断跳转。 */
  settings: {
    path: '/settings/:tab?',
    getHref: (tab?: string) =>
      tab ? `/settings/${encodeURIComponent(tab)}` : '/settings',
  },
} as const;

export type RouteKind =
  | 'home'
  | 'new'
  | 'bot'
  | 'session'
  | 'mission-control'
  | 'automations'
  | 'connectors'
  | 'settings';

export type Route = {
  kind: RouteKind;
  sessionId: string | null;
  botId: string | null;
  settingsTab?: string | null;
};

/** 是否属于 Bots 对话工作区路由。 */
export function isBotsWorkspaceRoute(kind: RouteKind | undefined): boolean {
  return (
    kind === undefined ||
    kind === 'home' ||
    kind === 'new' ||
    kind === 'bot' ||
    kind === 'session'
  );
}

/** 会话或首页的 href。 */
export function routeHref(sessionId: string | null = null): string {
  return sessionId === null
    ? paths.root.getHref()
    : paths.session.getHref(sessionId);
}
