import type { Bot, Session, Worktree } from '@/lib/api';
import { draftKey } from '@/store/composer-drafts';
import type {
  BotSpaceLayout,
  SpacePaneKey,
  SpaceTab,
  SpaceTabKind,
} from '@/store/workbench';

const TOOL_TAB_KINDS: ReadonlySet<SpaceTabKind> = new Set([
  'launcher',
  'file',
  'terminal',
  'browser',
  'fork',
  'context',
]);

function hasBoundWorkspace(
  session: Pick<Session, 'worktree_id' | 'project_id'> | undefined,
): boolean {
  return Boolean(session?.worktree_id || session?.project_id);
}

/**
 * 解析当前 Bot Space 工作区的有效上下文会话 ID（供 `NewTabLauncher` / `CodeBrowserPanel` /
 * `TerminalTab` / `BrowserTab` 继承已绑定的子会话工作区，避免主栏切到启动器或工具标签后误回退至未绑定 Home）。
 *
 * 优先级：
 * 1. 当前聚焦标签为 `session` → 直接返回 `focused.sessionId`；
 * 2. 当前聚焦标签为工具标签（`launcher` / `file` / `terminal` / `browser` / `fork`）：
 *    a. 工具标签自身携带的 `sessionId`；
 *    b. 沿 `returnTabId` 链（最多 4 跳）追溯源标签（命中 `session` 立即返回；命中已绑定工作区的 `home` 返回 `homeSessionId`）；
 *    c. 对侧分屏当前激活标签（`session` 或携带 `sessionId` 的工具标签）；
 *    d. 当前 Space 最近一次激活且仍打开着的 `session` 标签（`lastActiveSessionId`）；
 *    e. 从右到左回溯当前分屏与对侧分屏已打开的 `session` 标签，优先命中已绑定工作区的子会话，其次取最近打开的子会话；
 * 3. 非工具标签但主栏激活为 `session` → 返回 `primaryActiveTab.sessionId`；
 * 4. 最终回退 `homeSessionId`。
 */
export function resolveWorkspaceContextSessionId(params: {
  layout: BotSpaceLayout;
  primaryActiveTab: SpaceTab | null;
  secondaryActiveTab: SpaceTab | null;
  lastActiveSessionId: string | null;
  homeSessionId: string | null;
  cachedSessions?: readonly Pick<
    Session,
    'id' | 'worktree_id' | 'project_id'
  >[];
}): string | null {
  const {
    layout,
    primaryActiveTab,
    secondaryActiveTab,
    lastActiveSessionId,
    homeSessionId,
    cachedSessions = [],
  } = params;

  const isSecondaryFocused =
    layout.focusedPane === 'secondary' && secondaryActiveTab !== null;
  const focused = isSecondaryFocused ? secondaryActiveTab : primaryActiveTab;
  const otherActive = isSecondaryFocused
    ? primaryActiveTab
    : secondaryActiveTab;

  if (focused?.kind === 'session' && focused.sessionId) {
    return focused.sessionId;
  }
  // 未物化的新建子会话草稿标签严格返回 null，绝不回退至 homeSessionId，避免分屏代码批注或工具动作错绑进 Home 会话。
  if (focused?.kind === 'draft') {
    return null;
  }

  if (focused && TOOL_TAB_KINDS.has(focused.kind)) {
    // 分屏对侧当前激活的是未物化草稿子会话时，工具标签必须与其保持草稿态隔离，不回退到已有 Home 或其他旧会话。
    if (otherActive?.kind === 'draft') {
      return null;
    }
    // 右分屏文件查看器标签（kind === 'file'）在分屏配对场景下始终跟随对侧当前激活的主对话上下文，
    // 避免首次从 Home 打开文件后切到新建已物化侧聊时，点击代码分屏导致批注仍回落到旧的 focused.sessionId。
    if (focused.kind === 'file') {
      if (otherActive?.kind === 'session' && otherActive.sessionId) {
        return otherActive.sessionId;
      }
      if (otherActive?.kind === 'home') {
        return homeSessionId;
      }
    }
    if (focused.sessionId) {
      return focused.sessionId;
    }

    const sessionById = new Map(cachedSessions.map((s) => [s.id, s]));
    const primaryTabs = layout.primary.tabs;
    const secondaryTabs = layout.secondary?.tabs ?? [];
    const allTabs = [...primaryTabs, ...secondaryTabs];
    const tabById = new Map(allTabs.map((tab) => [tab.id, tab]));

    // Follow returnTabId chain (up to 4 hops) back to the originating session tab
    let cursorReturnId = focused.returnTabId;
    const visited = new Set<string>([focused.id]);
    for (let hop = 0; hop < 4 && cursorReturnId; hop += 1) {
      if (visited.has(cursorReturnId)) break;
      visited.add(cursorReturnId);
      const origin = tabById.get(cursorReturnId);
      if (!origin) break;
      if (origin.kind === 'draft') {
        return null;
      }
      if (origin.kind === 'session' && origin.sessionId) {
        return origin.sessionId;
      }
      if (origin.sessionId) {
        return origin.sessionId;
      }
      if (origin.kind === 'home') {
        if (
          homeSessionId &&
          hasBoundWorkspace(sessionById.get(homeSessionId))
        ) {
          return homeSessionId;
        }
        break;
      }
      cursorReturnId = origin.returnTabId;
    }

    // Opposite pane active tab (classic split-pane companion chat)
    if (otherActive?.kind === 'session' && otherActive.sessionId) {
      return otherActive.sessionId;
    }
    if (otherActive?.sessionId) {
      return otherActive.sessionId;
    }

    // Most recently active open session tab in this space
    const openSessionTabsCurrentFirst = isSecondaryFocused
      ? [...[...secondaryTabs].reverse(), ...[...primaryTabs].reverse()]
      : [...[...primaryTabs].reverse(), ...[...secondaryTabs].reverse()];
    const openSessionIds = openSessionTabsCurrentFirst
      .filter((tab): tab is SpaceTab & { sessionId: string } =>
        Boolean(tab.kind === 'session' && tab.sessionId),
      )
      .map((tab) => tab.sessionId);

    if (lastActiveSessionId && openSessionIds.includes(lastActiveSessionId)) {
      return lastActiveSessionId;
    }

    // Prefer an open child session with an explicitly bound worktree/project
    const boundOpenSessionId = openSessionIds.find((sid) =>
      hasBoundWorkspace(sessionById.get(sid)),
    );
    if (boundOpenSessionId) {
      return boundOpenSessionId;
    }

    // Fall back to the most recently opened session tab before Home
    if (openSessionIds[0]) {
      return openSessionIds[0];
    }

    return homeSessionId;
  }

  if (primaryActiveTab?.kind === 'draft') {
    return null;
  }
  if (primaryActiveTab?.kind === 'session' && primaryActiveTab.sessionId) {
    return primaryActiveTab.sessionId;
  }
  return homeSessionId;
}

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
 * 解析会话的文件作用域根优先级清单：
 * - 已绑定工作树的会话：`[worktree:<id>, bot_workspace:<bot_id>, session_scratch:<session_id>]`（保留自身 bot_workspace）；
 * - 未绑定工作树的 Home Chat：`[bot_workspace:<bot_id>, session_scratch:<session_id>]`（严禁静默回退无关的 `bot.project_ids[0]`）。
 */
export function resolveSessionFileScopeRoots(params: {
  contextSession:
    | (Pick<Session, 'worktree_id' | 'project_id'> &
        Partial<Pick<Session, 'id' | 'session_kind'>>)
    | null
    | undefined;
  botId: string | null;
  bootstrapWorktrees: readonly Pick<
    Worktree,
    'id' | 'project_id' | 'is_primary'
  >[];
}): string[] {
  const { contextSession, botId, bootstrapWorktrees } = params;
  const roots: string[] = [];

  if (contextSession?.worktree_id) {
    roots.push(`worktree:${contextSession.worktree_id}`);
  } else if (contextSession?.project_id) {
    const projectWts = bootstrapWorktrees.filter(
      (wt) => wt.project_id === contextSession.project_id,
    );
    const primary = projectWts.find((wt) => wt.is_primary) ?? projectWts[0];
    if (primary?.id) {
      roots.push(`worktree:${primary.id}`);
    }
  }

  if (botId) {
    roots.push(`bot_workspace:${botId}`);
  }
  if (contextSession?.id) {
    roots.push(`session_scratch:${contextSession.id}`);
  }
  return roots;
}

/**
 * 解析 Bot 文件标签（`CodeBrowserPanel`）的有效 worktreeId。
 * - 已绑定工作树或项目的会话：`session.worktree_id` → `session.project_id` 主 worktree；
 * - 未绑定工作树的 Home Chat（`session_kind === 'home'`）：严格返回 `null`，绝不静默回退到无关的 `bot.project_ids[0]`；
 * - 其余非 Home 上下文：回退 `bot.project_ids[0]` 主 worktree → `null`（绝不回退 `bootstrapWorktrees[0]`）。
 */
export function resolveCodeWorktreeId(params: {
  contextSession:
    | (Pick<Session, 'worktree_id' | 'project_id'> &
        Partial<Pick<Session, 'id' | 'session_kind'>>)
    | null
    | undefined;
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

  // 未绑定工作树的 Home Chat 严禁静默回退到无关的 bot.project_ids[0] Git Worktree。
  if (contextSession?.session_kind === 'home') {
    return null;
  }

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
  allTabs?: readonly SpaceTab[];
  botId: string | null;
  homeSessionId: string | null;
  contextSessionId: string | null;
}): string {
  const {
    pane,
    primaryActiveTab,
    secondaryActiveTab,
    allTabs = [],
    botId,
    homeSessionId,
    contextSessionId,
  } = params;
  const selfTab = pane === 'secondary' ? secondaryActiveTab : primaryActiveTab;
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

  // 单栏模式下从草稿子会话打开的工具标签（沿 returnTabId 回溯）保持绑定原草稿键。
  if (selfTab?.returnTabId && allTabs.length > 0) {
    const tabById = new Map(allTabs.map((t) => [t.id, t]));
    let cursor: string | undefined = selfTab.returnTabId;
    const visited = new Set<string>([selfTab.id]);
    for (let hop = 0; hop < 4 && cursor; hop += 1) {
      if (visited.has(cursor)) break;
      visited.add(cursor);
      const origin = tabById.get(cursor);
      if (!origin) break;
      const originKey = resolveChatTabDraftKey(origin, botId, homeSessionId);
      if (originKey) return originKey;
      cursor = origin.returnTabId;
    }
  }

  if (contextSessionId) return draftKey(contextSessionId);
  if (homeSessionId) return draftKey(homeSessionId);
  return botId ? `new:bot:${botId}` : draftKey(null);
}

/**
 * 解析单个标签页应绑定的上下文会话 ID。
 * - 草稿标签（`draft`）以及与草稿子会话配对的工具分屏标签（`file`/`browser`，`companionDraftKey` 以 `draft:` 开头）
 *   严格返回 `null`，避免草稿态批注或工具动作污染 `Home` 会话；
 * - 文件查看器标签（`file`）始终跟随当前工作区激活主对话上下文 `contextSessionId`，
 *   不优先取首次打开文件时固化在 `tab.sessionId` 上的旧会话 ID（避免从 `Home` 开文件后切到已物化侧聊时批注仍发回 `Home`）；
 * - 其余工具标签优先保留自身 `tab.sessionId`，缺失时回退 `contextSessionId`。
 */
export function resolveTabContextSessionId(params: {
  tab: Pick<SpaceTab, 'kind' | 'sessionId'>;
  contextSessionId: string | null;
  companionDraftKey: string;
}): string | null {
  const { tab, contextSessionId, companionDraftKey } = params;
  const isCompanionDraftTool =
    (tab.kind === 'file' || tab.kind === 'browser') &&
    companionDraftKey.startsWith('draft:');
  if (tab.kind === 'draft' || isCompanionDraftTool) {
    return null;
  }
  if (tab.kind === 'file') {
    return contextSessionId;
  }
  return tab.sessionId ?? contextSessionId;
}
