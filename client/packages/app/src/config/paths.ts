/** 全部路由的 path 与 href；新增路由时同时更新这里与 `app/AppRouter.tsx`。 */
export const paths = {
  /** 首页：待办 Inbox 与 @Bot 派单台。 */
  root: {
    path: '/',
    getHref: () => '/',
  },
  /** Bot 主聊页（右侧面板默认打开 Bot 信息）。 */
  bot: {
    path: '/b/:botId',
    getHref: (botId: string) => `/b/${encodeURIComponent(botId)}`,
  },
  /** 项目/Bot 对话页。 */
  session: {
    path: '/s/:sessionId',
    getHref: (sessionId: string) => `/s/${encodeURIComponent(sessionId)}`,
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
} as const;

export type Route = {
  kind: 'home' | 'bot' | 'session' | 'workflows' | 'connectors';
  sessionId: string | null;
  botId: string | null;
};

/** 会话或首页的 href。 */
export function routeHref(sessionId: string | null = null): string {
  return sessionId === null
    ? paths.root.getHref()
    : paths.session.getHref(sessionId);
}
