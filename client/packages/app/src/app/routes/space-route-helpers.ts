import type { Bot, Session, Worktree } from '@/lib/api';
import { draftKey } from '@/store/composer-drafts';
import type { SpacePaneKey, SpaceTab } from '@/store/workbench';

export interface SessionRouteOwnership {
  botId: string | null;
  isHome: boolean;
  title: string | null;
}

/**
 * 解析 `/s/:sessionId` 路由的真实归属 Bot 与是否为主聊（Home）。
 * 当详情尚未返回且本地缓存也未命中时严格返回 `botId: null`（绝不回退 `bots[0]`），
 * 防止跨 Bot 切换首帧把 Bot B 的会话误塞进 Bot A 的 Space。
 */
export function resolveSessionRouteOwnership(params: {
  routeSessionId: string | null;
  routeSession:
    | Pick<Session, 'id' | 'bot_id' | 'session_kind' | 'title'>
    | null
    | undefined;
  cachedSessions: readonly Pick<
    Session,
    'id' | 'bot_id' | 'session_kind' | 'title'
  >[];
  bots: readonly Pick<Bot, 'id' | 'home_session_id'>[];
}): SessionRouteOwnership {
  const { routeSessionId, routeSession, cachedSessions, bots } = params;
  if (!routeSessionId) {
    return { botId: null, isHome: false, title: null };
  }
  const cachedSession =
    cachedSessions.find((s) => s.id === routeSessionId) ?? null;
  const homeMatchedBot =
    bots.find((b) => b.home_session_id === routeSessionId) ?? null;

  const botId =
    routeSession?.bot_id ?? cachedSession?.bot_id ?? homeMatchedBot?.id ?? null;
  const matchedBot = botId
    ? (bots.find((b) => b.id === botId) ?? homeMatchedBot)
    : homeMatchedBot;
  const isHome =
    routeSession?.session_kind === 'home' ||
    cachedSession?.session_kind === 'home' ||
    matchedBot?.home_session_id === routeSessionId;
  const title =
    routeSession?.title.trim() || cachedSession?.title.trim() || null;

  return { botId, isHome, title };
}

/**
 * 解析 Bot 文件标签（`CodeBrowserPanel`）的有效 worktreeId。
 * 严格遵循 F2 优先级：`session.worktree_id` → `session.project_id` 主 worktree → `bot.project_ids[0]` 主 worktree → `null`。
 * 严禁回退 `bootstrapWorktrees[0]`，确保未绑定工作目录的 Bot 展示「绑定工作目录」空态引导按钮。
 */
export function resolveCodeWorktreeId(params: {
  contextSession:
    Pick<Session, 'worktree_id' | 'project_id'> | null | undefined;
  botId: string | null;
  bots: readonly Pick<Bot, 'id' | 'project_ids'>[];
  bootstrapWorktrees: readonly Pick<
    Worktree,
    'id' | 'project_id' | 'is_primary'
  >[];
}): string | null {
  const { contextSession, botId, bots, bootstrapWorktrees } = params;
  if (contextSession?.worktree_id) return contextSession.worktree_id;

  const findPrimaryForProject = (projectId: string | null | undefined) => {
    if (!projectId) return null;
    const projectWts = bootstrapWorktrees.filter(
      (wt) => wt.project_id === projectId,
    );
    const primary = projectWts.find((wt) => wt.is_primary) ?? projectWts[0];
    return primary?.id ?? null;
  };

  const fromSessionProject = findPrimaryForProject(contextSession?.project_id);
  if (fromSessionProject) return fromSessionProject;

  const targetBot = botId ? bots.find((b) => b.id === botId) : undefined;
  return findPrimaryForProject(targetBot?.project_ids[0]) ?? null;
}

function resolveChatTabDraftKey(
  tab: SpaceTab | null,
  botId: string | null,
  homeSessionId: string | null,
): string | null {
  if (!tab) return null;
  if (tab.kind === 'draft') {
    return `draft:${tab.id}`;
  }
  if (tab.kind === 'session' && tab.sessionId) {
    return draftKey(tab.sessionId);
  }
  if (tab.kind === 'home') {
    if (homeSessionId) return draftKey(homeSessionId);
    const targetBotId = tab.botId ?? botId;
    return targetBotId ? `new:bot:${targetBotId}` : draftKey(null);
  }
  return null;
}

/**
 * 解析与工具标签页（如分屏 `BrowserTab`）配对的聊天输入框草稿存储键。
 * 优先绑定对侧分屏的活跃聊天标签（支持 `draft:${tab.id}`、已建库 `session` 及未建库 `home`），
 * 防止草稿子会话下分屏浏览器的批注与截图静默串台到 `Home` 标签页。
 */
export function resolveCompanionChatDraftKey(params: {
  pane: SpacePaneKey;
  primaryActiveTab: SpaceTab | null;
  secondaryActiveTab: SpaceTab | null;
  botId: string | null;
  homeSessionId: string | null;
  contextSessionId: string | null;
}): string {
  const {
    pane,
    primaryActiveTab,
    secondaryActiveTab,
    botId,
    homeSessionId,
    contextSessionId,
  } = params;
  const partnerTab =
    pane === 'secondary' ? primaryActiveTab : secondaryActiveTab;
  const partnerKey = resolveChatTabDraftKey(partnerTab, botId, homeSessionId);
  if (partnerKey) return partnerKey;

  const primaryKey = resolveChatTabDraftKey(
    primaryActiveTab,
    botId,
    homeSessionId,
  );
  if (primaryKey) return primaryKey;

  if (contextSessionId) return draftKey(contextSessionId);
  if (homeSessionId) return draftKey(homeSessionId);
  return botId ? `new:bot:${botId}` : draftKey(null);
}
