import type {
  Session,
  SessionWorkbenchMeta,
  WorkbenchBot,
  WorkbenchProject,
} from '@/lib/api';

export interface SidebarFilterState {
  unreadOnly: boolean;
  showArchived: boolean;
}

/** 获取会话展示标题；为空时回退到国际化缺省文案。 */
export function sessionDisplayTitle(
  session: Session,
  fallback: string,
): string {
  return session.title?.trim() || fallback;
}

/** 构造会话的 workbench 元数据（对尚未挂载 meta 的外部会话给出默认归属）。 */
export function resolveSessionMeta(
  session: Session,
  metaMap: Record<string, SessionWorkbenchMeta> | undefined,
  fallbackBotId: string | null,
): SessionWorkbenchMeta | null {
  const existing = metaMap?.[session.id];
  if (existing) return existing;
  if (session.id.startsWith('home-')) {
    return {
      sessionId: session.id,
      botId: session.id.slice('home-'.length),
      projectId: null,
      isHome: true,
      branch: 'master',
      pinned: false,
      unread: false,
      muted: false,
      archived: false,
      ctxTokens: 0,
      ctxPrevTokens: 0,
    };
  }
  if (!fallbackBotId) return null;
  return {
    sessionId: session.id,
    botId: fallbackBotId,
    projectId: null,
    isHome: false,
    branch: 'master',
    pinned: false,
    unread: false,
    muted: false,
    archived: false,
    ctxTokens: 0,
    ctxPrevTokens: 0,
  };
}

/** 置顶优先，其次按最近更新时间倒序。 */
export function sortSessions(
  sessions: readonly Session[],
  metaMap: Record<string, SessionWorkbenchMeta> | undefined,
): Session[] {
  return [...sessions].sort((a, b) => {
    const aPinned = metaMap?.[a.id]?.pinned ? 1 : 0;
    const bPinned = metaMap?.[b.id]?.pinned ? 1 : 0;
    if (aPinned !== bPinned) return bPinned - aPinned;
    if (a.updated_at === b.updated_at) return a.id.localeCompare(b.id);
    return a.updated_at < b.updated_at ? 1 : -1;
  });
}

/** 某个 Bot 下挂载的非主聊、未归档对话列表。 */
export function getBotConversations(
  botId: string,
  sessions: readonly Session[],
  metaMap: Record<string, SessionWorkbenchMeta> | undefined,
  fallbackBotId: string | null,
): Session[] {
  const matched = sessions.filter((session) => {
    if (session.parent_id !== null) return false;
    const meta = resolveSessionMeta(session, metaMap, fallbackBotId);
    if (!meta || meta.isHome || meta.archived) return false;
    return meta.botId === botId;
  });
  return sortSessions(matched, metaMap);
}

/** 某个项目下的对话列表，同步响应“只看未读 / 显示已归档”筛选器。 */
export function getProjectConversations(
  projectId: string,
  sessions: readonly Session[],
  metaMap: Record<string, SessionWorkbenchMeta> | undefined,
  filter: SidebarFilterState,
): Session[] {
  const matched = sessions.filter((session) => {
    if (session.parent_id !== null) return false;
    const meta = metaMap?.[session.id];
    if (!meta || meta.isHome || meta.projectId !== projectId) return false;
    if (!filter.showArchived && meta.archived) return false;
    if (filter.unreadOnly && !meta.unread) return false;
    return true;
  });
  return sortSessions(matched, metaMap);
}

export function findBot(
  bots: readonly WorkbenchBot[],
  botId: string | undefined,
): WorkbenchBot | undefined {
  if (!botId) return undefined;
  return bots.find((bot) => bot.id === botId);
}

export function findProject(
  projects: readonly WorkbenchProject[],
  projectId: string | null | undefined,
): WorkbenchProject | undefined {
  if (!projectId) return undefined;
  return projects.find((project) => project.id === projectId);
}
