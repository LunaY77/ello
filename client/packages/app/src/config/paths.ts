/** 全部路由的 path 与 href；新增路由时同时更新这里与 `app/AppRouter.tsx`。 */
export const paths = {
  /** 首页：冷启动恢复入口或极净起始画布。 */
  root: {
    path: '/',
    getHref: () => '/',
  },
  /** 显式新建画布路由（永不触发冷启动自动恢复重定向）。 */
  newChat: {
    path: '/new',
    getHref: () => '/new',
  },
  /** Bot 主聊页（右侧面板默认打开 Bot 信息）。 */
  bot: {
    path: '/b/:botId',
    getHref: (botId: string) => `/b/${encodeURIComponent(botId)}`,
  },
  /** Bot 群聊房间页（本地 Mock 群聊室，为 BE-Wave 3 /v1/bot-groups 预留路由）。 */
  group: {
    path: '/g/:groupId',
    getHref: (groupId: string) => `/g/${encodeURIComponent(groupId)}`,
  },
  /** 项目/Bot 对话页。 */
  session: {
    path: '/s/:sessionId',
    getHref: (sessionId: string) => `/s/${encodeURIComponent(sessionId)}`,
  },
  /** 任务与待处理中心（Needs you）。 */
  missionControl: {
    path: '/mission-control',
    getHref: () => '/mission-control',
  },
  /** 工作流（定时任务）页。 */
  workflows: {
    path: '/workflows',
    getHref: () => '/workflows',
  },
  /** 连接器（QQ / 飞书）页。 */
  connectors: {
    path: '/connectors',
    getHref: () => '/connectors',
  },
  /** 全页设置路由（`/settings/:tab?`），统一承接 `⌘,`、`AppRail`、`More → Skills` 与状态诊断跳转。 */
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
  | 'group'
  | 'session'
  | 'mission-control'
  | 'workflows'
  | 'connectors'
  | 'settings';

export type Route = {
  kind: RouteKind;
  sessionId: string | null;
  botId: string | null;
  groupId?: string | null;
  settingsTab?: string | null;
};

/** 是否属于 Bots 对话工作区路由。 */
export function isBotsWorkspaceRoute(kind: RouteKind | undefined): boolean {
  return (
    kind === undefined ||
    kind === 'home' ||
    kind === 'new' ||
    kind === 'bot' ||
    kind === 'group' ||
    kind === 'session'
  );
}

/** 会话或首页的 href。 */
export function routeHref(sessionId: string | null = null): string {
  return sessionId === null
    ? paths.root.getHref()
    : paths.session.getHref(sessionId);
}
