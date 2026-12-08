import type { Bot, Project, Session } from '@/lib/api';

export interface SidebarFilterState {
  unreadOnly: boolean;
  showArchived: boolean;
}

/**
 * R3.5.6 全局去强制 `@` 前缀：
 * 一律按用户实际所起名称展示（display_name 优先，回退 handle），绝不在代码层强拼 `'@' + handle`。
 */
export function botDisplayName(
  bot: Pick<Bot, 'display_name' | 'handle'>,
): string {
  return bot.display_name.trim() || bot.handle;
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

/** 某个 Bot 下挂载的非主聊、顶层会话列表；可选响应“只看未读 / 显示已归档”筛选器。 */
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
