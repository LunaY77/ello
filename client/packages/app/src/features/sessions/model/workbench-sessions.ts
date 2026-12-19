import type { Bot, Project, Session } from '@/lib/api';
import type { BotSpaceLayout } from '@/store/workbench';

export interface SidebarFilterState {
  unreadOnly: boolean;
  showArchived: boolean;
}

export interface BotSidebarSessionsOptions {
  filter?: SidebarFilterState;
  /** 该 Bot 在工作区中打开的标签页布局（来自 `spacesByKey[botSpaceKey(botId)]`）。 */
  spaceLayout?: BotSpaceLayout | null;
  /** 当前路由激活的会话 ID（即便尚未写入 `spacesByKey` 也保持在左栏可见）。 */
  activeSessionId?: string | null;
  /** 当前旧分屏视图打开的会话 ID。 */
  splitSessionId?: string | null;
  /** 存在待处理非阻塞审批/问询（Inbox）的会话 ID 集合。 */
  pendingInboxSessionIds?: ReadonlySet<string>;
}

/**
 * 全端唯一 Bot 名称展示函数（无 `@` 前缀，无 `handle`/`display_name` 双轨）。
 */
export function botDisplayName(bot: Pick<Bot, 'name'>): string {
  return bot.name.trim().replace(/^@+/, '');
}

/** 获取会话展示标题；为空时回退到国际化缺省文案。 */
export function sessionDisplayTitle(
  session: Session,
  fallback: string,
): string {
  return session.title.trim() || fallback;
}

/** 会话是否已归档。 */
export function isSessionArchived(session: Session): boolean {
  return Boolean(session.archived_at);
}

/** 会话是否存在未读消息。 */
export function isSessionUnread(session: Session): boolean {
  return session.unread_count > 0;
}

/**
 * 会话当前是否处于“活跃需关注”状态：
 * 运行中（running / queued / waiting_for_peer）、等待确认（waiting_for_user）、
 * 存在未处理的非阻塞审批（pendingInbox），或仍有未读消息。
 */
export function isSessionLiveActive(
  session: Session,
  pendingInboxSessionIds?: ReadonlySet<string>,
): boolean {
  const status = session.active_run?.status;
  if (
    status === 'running' ||
    status === 'queued' ||
    status === 'waiting_for_peer' ||
    status === 'waiting_for_user'
  ) {
    return true;
  }
  if (pendingInboxSessionIds?.has(session.id)) {
    return true;
  }
  return session.unread_count > 0;
}

/** 收集 Bot 工作区左右分屏中所有当前打开的 `session` 标签页 ID。 */
export function collectOpenBotSessionIds(
  spaceLayout?: BotSpaceLayout | null,
): Set<string> {
  const ids = new Set<string>();
  if (!spaceLayout) return ids;
  for (const tab of spaceLayout.primary.tabs) {
    if (tab.kind === 'session' && tab.sessionId) {
      ids.add(tab.sessionId);
    }
  }
  for (const tab of spaceLayout.secondary?.tabs ?? []) {
    if (tab.kind === 'session' && tab.sessionId) {
      ids.add(tab.sessionId);
    }
  }
  return ids;
}

/** 收集 Bot 工作区右分屏（secondary pane）中打开的 `session` 标签页 ID，用于左栏极轻 `Columns2` 标识。 */
export function collectSecondaryBotSessionIds(
  spaceLayout?: BotSpaceLayout | null,
): Set<string> {
  const ids = new Set<string>();
  if (!spaceLayout?.secondary) return ids;
  for (const tab of spaceLayout.secondary.tabs) {
    if (tab.kind === 'session' && tab.sessionId) {
      ids.add(tab.sessionId);
    }
  }
  return ids;
}

/**
 * 解析其他 Bot 通过 `mail` / `handoff` / `swarm` 传入当前 Bot 会话时的源 Bot 纯名称（零 `@` 前缀）。
 * 仅当来源会话归属不同 Bot 时返回源 Bot 名称；无法解析或同 Bot 派生返回 `null`。
 */
export function resolveDelegationSourceBotName(
  session: Session,
  sessionsById: ReadonlyMap<string, Session>,
  botsById: ReadonlyMap<string, Bot>,
): string | null {
  const originSessionId =
    session.parent_session_id ?? session.forked_from_session_id ?? null;
  if (!originSessionId) return null;
  const originSession = sessionsById.get(originSessionId);
  if (!originSession) return null;
  if (!originSession.bot_id || originSession.bot_id === session.bot_id) {
    return null;
  }
  const originBot = botsById.get(originSession.bot_id);
  const rawName = originBot
    ? botDisplayName(originBot)
    : originSession.bot_name.trim().replace(/^@+/, '');
  return rawName || null;
}

/** 判断会话是否属于外部传入的委派/交接会话（用于左栏 `ArrowDownLeft` 图标识别）。 */
export function isIncomingDelegationSession(
  session: Session,
  delegationSourceBotName?: string | null,
): boolean {
  return (
    session.session_kind === 'delegation' || Boolean(delegationSourceBotName)
  );
}

/** 置顶优先，其次按最近更新时间倒序。 */
export function sortSessions(sessions: readonly Session[]): Session[] {
  return [...sessions].sort((a, b) => {
    const aPinned = a.pinned ? 1 : 0;
    const bPinned = b.pinned ? 1 : 0;
    if (aPinned !== bPinned) return bPinned - aPinned;
    if (a.updated_at === b.updated_at) return a.id.localeCompare(b.id);
    return a.updated_at < b.updated_at ? 1 : -1;
  });
}

/**
 * 左栏 Bot 下方应展示的非主会话列表（严格遵循 Owner 锁定的左栏 3 条展示规则）：
 * 1. 工作区已打开标签页：`spacesByKey`（主/副分屏）中打开的会话、当前路由会话或分屏会话；
 * 2. 活跃会话（含其他 Bot 通过 `mail`/`handoff`/`swarm` 传入的 `delegation` / `parent_session_id !== null`）：
 *    正在运行、等待用户确认、存在待处理审批或有未读消息；
 * 3. 已在工作区被点 `×` 关闭且非活跃的会话不进入左栏，退居右侧栏 `Chats` 历史面板。
 *    当用户显式开启“显示已归档”筛选器时，已归档会话亦予展示以响应筛选开关。
 */
export function getBotSidebarSessions(
  botId: string,
  sessions: readonly Session[],
  options: BotSidebarSessionsOptions = {},
): Session[] {
  const showArchived = options.filter?.showArchived ?? false;
  const unreadOnly = options.filter?.unreadOnly ?? false;
  const openSessionIds = collectOpenBotSessionIds(options.spaceLayout);

  const matched = sessions.filter((session) => {
    if (
      session.bot_id !== botId ||
      session.session_kind === 'home' ||
      session.session_kind === 'btw'
    ) {
      return false;
    }
    if (!showArchived && session.archived_at) return false;
    if (unreadOnly && session.unread_count <= 0) return false;

    // 规则 1：当前在工作区打开为标签页（或旧分屏路由）；
    // 仅当该 Bot 尚无工作区布局时才回退匹配 activeSessionId，
    // 避免用户切到 Draft/Terminal/Browser/File 后点 `×` 关闭非活跃会话标签，却因路由仍停留在 `/#/s/<sid>` 而滞留左栏。
    if (
      openSessionIds.has(session.id) ||
      (!options.spaceLayout && session.id === options.activeSessionId) ||
      session.id === options.splitSessionId
    ) {
      return true;
    }

    // 规则 2：活跃态会话（含跨 Bot 传入委派 Running / Needs you / Pending Inbox / Unread）
    if (isSessionLiveActive(session, options.pendingInboxSessionIds)) {
      return true;
    }

    // 用户主动开启“显示已归档”时展示已归档项
    if (showArchived && Boolean(session.archived_at)) {
      return true;
    }

    // 规则 3：未在工作区打开且非活跃 -> 退居右栏 Chats
    return false;
  });

  return sortSessions(matched);
}

/**
 * 某个 Bot 下可供行内轻搜检索的全部非主会话（含已关闭历史与传入委派会话），
 * 以便搜索时可命中不在当前工作区标签页里的历史会话。
 */
export function getBotSearchableSessions(
  botId: string,
  sessions: readonly Session[],
  filter?: SidebarFilterState,
): Session[] {
  const showArchived = filter?.showArchived ?? false;
  const unreadOnly = filter?.unreadOnly ?? false;
  const matched = sessions.filter((session) => {
    if (
      session.bot_id !== botId ||
      session.session_kind === 'home' ||
      session.session_kind === 'btw'
    ) {
      return false;
    }
    if (!showArchived && session.archived_at) return false;
    if (unreadOnly && session.unread_count <= 0) return false;
    return true;
  });
  return sortSessions(matched);
}

/** 某个 Bot 下挂载的非主聊、顶层会话列表；保留兼容给历史测试与调用方。 */
export function getBotConversations(
  botId: string,
  sessions: readonly Session[],
  filter?: SidebarFilterState,
): Session[] {
  const showArchived = filter?.showArchived ?? false;
  const unreadOnly = filter?.unreadOnly ?? false;
  const matched = sessions.filter((session) => {
    if (
      session.parent_session_id !== null ||
      session.session_kind === 'home' ||
      session.session_kind === 'btw' ||
      session.bot_id !== botId
    ) {
      return false;
    }
    if (!showArchived && session.archived_at) return false;
    if (unreadOnly && session.unread_count <= 0) return false;
    return true;
  });
  return sortSessions(matched);
}

/** 某个项目下的对话列表，同步响应“只看未读 / 显示已归档”筛选器。 */
export function getProjectConversations(
  projectId: string,
  sessions: readonly Session[],
  filter: SidebarFilterState,
): Session[] {
  const matched = sessions.filter((session) => {
    if (
      session.parent_session_id !== null ||
      session.session_kind === 'home' ||
      session.session_kind === 'btw' ||
      session.project_id !== projectId
    ) {
      return false;
    }
    if (!filter.showArchived && session.archived_at) return false;
    if (filter.unreadOnly && session.unread_count <= 0) return false;
    return true;
  });
  return sortSessions(matched);
}

export function findBot(
  bots: readonly Bot[],
  botId: string | null | undefined,
): Bot | undefined {
  if (!botId) return undefined;
  return bots.find((bot) => bot.id === botId);
}

export function findProject(
  projects: readonly Project[],
  projectId: string | null | undefined,
): Project | undefined {
  if (!projectId) return undefined;
  return projects.find((project) => project.id === projectId);
}
