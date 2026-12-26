import { matchRoutes, useLocation, type RouteObject } from 'react-router';

import { paths, routeHref, type BotRouteTab, type Route } from '@/config/paths';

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

/** 判断用户是否启用系统减动效偏好。 */
export function prefersReducedMotion(): boolean {
  return (
    typeof window !== 'undefined' &&
    typeof window.matchMedia === 'function' &&
    window.matchMedia('(prefers-reduced-motion: reduce)').matches
  );
}

/**
 * 渐进增强 `document.startViewTransition`：
 * 仅在浏览器支持且未开启 `prefers-reduced-motion: reduce` 时启用过渡，否则直接同步执行更新。
 * 对返回对象的 `ready` / `finished` / `updateCallbackDone` 三路 Promise 统一静默吸收中止拒绝（如快速连续变焦触发 `AbortError`），
 * 并以 `updated` 守卫防止 `startViewTransition` 同步抛错时重复执行 `update()`。
 */
export function runWithViewTransition(update: () => void): void {
  if (
    typeof document === 'undefined' ||
    prefersReducedMotion() ||
    typeof document.startViewTransition !== 'function'
  ) {
    update();
    return;
  }
  let updated = false;
  const runOnce = () => {
    if (updated) return;
    updated = true;
    update();
  };
  try {
    const transition = document.startViewTransition(() => {
      runOnce();
    }) as Partial<ViewTransition> | undefined;
    void transition?.ready?.catch(() => undefined);
    void transition?.finished?.catch(() => undefined);
    void transition?.updateCallbackDone?.catch(() => undefined);
  } catch {
    runOnce();
  }
}

/** hash 路由下的当前 path（不含 `#`）。 */
function currentPath(): string {
  if (typeof location === 'undefined') return '/';
  return location.hash.replace(/^#/, '') || '/';
}

/** 跳转到指定 href。 */
export function navigateTo(
  to: string,
  replace = false,
  state?: unknown,
  options?: { viewTransition?: boolean },
): void {
  if (currentPath() === to && state === undefined) return;
  const perform = () => {
    if (navigator) navigator(to, { replace, state });
    else if (typeof location !== 'undefined') location.hash = to;
  };
  if (options?.viewTransition) {
    runWithViewTransition(perform);
    return;
  }
  perform();
}

/** 带渐进式 View Transition 的导航封装（供三层变焦切换与删除后返回复用）。 */
export function navigateWithViewTransition(
  to: string,
  options?: { replace?: boolean; state?: unknown },
): void {
  navigateTo(to, options?.replace ?? false, options?.state, {
    viewTransition: true,
  });
}

/** 打开一个会话；sessionId 为 null 时打开首页所有 Bot 画布。 */
export function navigate(
  sessionId: string | null = null,
  replace = false,
): void {
  navigateTo(routeHref(sessionId), replace);
}

/** 打开一个 Bot 概览页（支持可选 `?tab=chats|items|about` 与 View Transition）。 */
export function navigateBot(
  botId: string,
  replaceOrOptions?:
    | boolean
    | { replace?: boolean; tab?: BotRouteTab; viewTransition?: boolean },
): void {
  if (typeof replaceOrOptions === 'boolean') {
    navigateTo(paths.bot.getHref(botId), replaceOrOptions);
    return;
  }
  navigateTo(
    paths.bot.getHref(botId, replaceOrOptions?.tab),
    replaceOrOptions?.replace ?? false,
    undefined,
    { viewTransition: replaceOrOptions?.viewTransition },
  );
}

const ROUTE_TABLE: RouteObject[] = [
  { id: 'root', path: paths.root.path },
  { id: 'newChat', path: paths.newChat.path },
  { id: 'bot', path: paths.bot.path },
  { id: 'session', path: paths.session.path },
  { id: 'missionControl', path: paths.missionControl.path },
  { id: 'automations', path: paths.automations.path },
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
    case 'session': {
      const sessionId = hit.params.sessionId;
      return sessionId ? { kind: 'session', sessionId, botId: null } : null;
    }
    case 'missionControl':
      return { kind: 'mission-control', sessionId: null, botId: null };
    case 'automations':
      return { kind: 'automations', sessionId: null, botId: null };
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
