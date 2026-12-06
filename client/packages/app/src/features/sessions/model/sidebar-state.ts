import type { SidebarWorktree } from './workbench-worktrees';

import type { AvatarBadgeStatus } from '@/components/status';
import type { Bot, InboxItem, Session } from '@/lib/api';
import type {
  NotificationDnd,
  SidebarSortMode,
  TeamFolder,
} from '@/store/prefs';

export interface BotAttentionSummary {
  needsYouCount: number;
  isRunning: boolean;
  unreadCount: number;
  lastActiveAt: string | null;
  latestPreview: string | null;
  avatarStatus: AvatarBadgeStatus;
}

export type FolderRollup =
  | { kind: 'needs_you'; count: number }
  | { kind: 'unread'; count: number; quiet: boolean }
  | { kind: 'muted'; count: number }
  | { kind: 'idle'; count: number };

const DEFAULT_VISIBLE_SESSIONS = 5;

function isSessionNeedsYou(session: Session): boolean {
  return session.active_run?.status === 'waiting_for_user';
}

function isSessionRunning(session: Session): boolean {
  const status = session.active_run?.status;
  return (
    status === 'running' || status === 'queued' || status === 'waiting_for_peer'
  );
}

/** 计算单个 Bot 在侧栏的注意力摘要（遵循 C03 优先级：Needs you > Running > Unread > Idle）。 */
export function computeBotAttention(
  bot: Bot,
  botSessions: readonly Session[],
  pendingInbox: readonly InboxItem[],
  dnd: NotificationDnd,
): BotAttentionSummary {
  const inboxForBot = pendingInbox.filter(
    (item) => item.state === 'pending' && item.bot_id === bot.id,
  ).length;
  const waitingSessions = botSessions.filter(isSessionNeedsYou).length;
  const rawNeedsYou = Math.max(
    bot.runtime_summary.pending_inbox_count,
    inboxForBot,
    waitingSessions,
  );
  const p0Suppressed = dnd.enabled && !dnd.allowP0Bypass;
  const needsYouCount = p0Suppressed ? 0 : rawNeedsYou;

  const isRunning =
    bot.runtime_summary.active_run_count > 0 ||
    botSessions.some(isSessionRunning);

  const sessionUnreadTotal = botSessions.reduce(
    (sum, s) => sum + (s.muted ? 0 : Math.max(0, s.unread_count)),
    0,
  );
  const unreadCount = Math.max(
    bot.runtime_summary.unread_session_count,
    sessionUnreadTotal,
  );

  let lastActiveAt: string | null = bot.runtime_summary.last_active_at ?? null;
  let latestPreview: string | null = null;
  for (const s of botSessions) {
    if (!lastActiveAt || s.updated_at > lastActiveAt) {
      lastActiveAt = s.updated_at;
      if (s.title.trim()) {
        latestPreview = s.title.trim();
      }
    }
  }

  const avatarStatus: AvatarBadgeStatus =
    needsYouCount > 0 ? 'needs_you' : isRunning ? 'running' : 'none';

  return {
    needsYouCount,
    isRunning,
    unreadCount,
    lastActiveAt,
    latestPreview,
    avatarStatus,
  };
}

/** 按 Recent / Activity / Manual 排序 Bot 列表。 */
export function sortBots(
  bots: readonly Bot[],
  mode: SidebarSortMode,
  manualOrder: readonly string[],
  attentionByBot: ReadonlyMap<string, BotAttentionSummary>,
): Bot[] {
  const copy = [...bots];
  if (mode === 'manual') {
    const rank = new Map<string, number>();
    manualOrder.forEach((id, idx) => rank.set(id, idx));
    return copy.sort((a, b) => {
      const ra = rank.get(a.id);
      const rb = rank.get(b.id);
      if (ra !== undefined && rb !== undefined) return ra - rb;
      if (ra !== undefined) return -1;
      if (rb !== undefined) return 1;
      return a.handle.localeCompare(b.handle);
    });
  }

  if (mode === 'activity') {
    const tierOf = (bot: Bot): number => {
      const attn = attentionByBot.get(bot.id);
      if (!attn) return 3;
      if (attn.needsYouCount > 0) return 0;
      if (attn.isRunning) return 1;
      if (!bot.muted && attn.unreadCount > 0) return 2;
      return 3;
    };
    return copy.sort((a, b) => {
      const ta = tierOf(a);
      const tb = tierOf(b);
      if (ta !== tb) return ta - tb;
      const la = attentionByBot.get(a.id)?.lastActiveAt ?? a.updated_at;
      const lb = attentionByBot.get(b.id)?.lastActiveAt ?? b.updated_at;
      if (la !== lb) return la < lb ? 1 : -1;
      return a.handle.localeCompare(b.handle);
    });
  }

  // recent
  return copy.sort((a, b) => {
    const la = attentionByBot.get(a.id)?.lastActiveAt ?? a.updated_at;
    const lb = attentionByBot.get(b.id)?.lastActiveAt ?? b.updated_at;
    if (la !== lb) return la < lb ? 1 : -1;
    return a.handle.localeCompare(b.handle);
  });
}

/**
 * 折叠单个 Bot 下的会话列表：默认前 5 条；
 * Needs you、running、当前选中与已置顶会话永远豁免折叠。
 */
export function partitionBotSessions(
  sessions: readonly Session[],
  activeSessionId: string | null,
  maxVisible = DEFAULT_VISIBLE_SESSIONS,
): { visible: Session[]; older: Session[] } {
  const exemptIds = new Set<string>();
  for (const s of sessions) {
    if (
      s.pinned ||
      s.id === activeSessionId ||
      isSessionNeedsYou(s) ||
      isSessionRunning(s)
    ) {
      exemptIds.add(s.id);
    }
  }

  const visible: Session[] = [];
  const older: Session[] = [];
  let nonExemptCount = 0;

  for (const s of sessions) {
    if (exemptIds.has(s.id)) {
      visible.push(s);
    } else if (visible.length < maxVisible && nonExemptCount < maxVisible) {
      visible.push(s);
      nonExemptCount += 1;
    } else {
      older.push(s);
    }
  }
  return { visible, older };
}

/** 子执行器 Worktree 折叠分组：已休眠或已完工（kanban_status === 'done'）收拢进 finished。 */
export function partitionBotWorktrees<T extends SidebarWorktree>(
  worktrees: readonly T[],
): { active: T[]; finished: T[] } {
  const active: T[] = [];
  const finished: T[] = [];
  for (const wt of worktrees) {
    if (wt.sleep_state === 'sleeping' || wt.kanban_status === 'done') {
      finished.push(wt);
    } else {
      active.push(wt);
    }
  }
  return { active, finished };
}

/** TeamFolder 折叠态优先级冒泡聚合：Needs you > 未静音未读 > 静音 > 静默。 */
export function computeFolderRollup(
  folder: TeamFolder,
  botsById: ReadonlyMap<string, Bot>,
  attentionByBot: ReadonlyMap<string, BotAttentionSummary>,
  isFolderMuted: boolean,
  dnd: NotificationDnd,
): FolderRollup {
  const folderBots = folder.botIds
    .map((id) => botsById.get(id))
    .filter((b): b is Bot => b !== undefined);

  let totalNeedsYou = 0;
  let totalUnread = 0;
  let unmutedUnread = 0;

  for (const bot of folderBots) {
    const attn = attentionByBot.get(bot.id);
    if (!attn) continue;
    totalNeedsYou += attn.needsYouCount;
    totalUnread += attn.unreadCount;
    if (!bot.muted) {
      unmutedUnread += attn.unreadCount;
    }
  }

  if (totalNeedsYou > 0) {
    return { kind: 'needs_you', count: totalNeedsYou };
  }
  if (isFolderMuted) {
    return { kind: 'muted', count: totalUnread };
  }
  if (unmutedUnread > 0) {
    return { kind: 'unread', count: unmutedUnread, quiet: dnd.enabled };
  }
  return { kind: 'idle', count: folderBots.length };
}

export interface SidebarSearchMatch {
  active: boolean;
  matchedBotIds: Set<string>;
  matchedSessionIdsByBot: Map<string, Set<string>>;
  forceExpandedFolderIds: Set<string>;
  forceExpandedBotIds: Set<string>;
  forceExpandedOlderBotIds: Set<string>;
}

/**
 * 行内轻搜：同时模糊匹配 Bot 名称/@handle/role 与旗下全部会话标题（含旧会话）。
 * 返回需临时展开的文件夹/Bot/旧会话集合，清空后不覆写持久态。
 */
export function filterSidebarByQuery(
  bots: readonly Bot[],
  sessionsByBot: ReadonlyMap<string, readonly Session[]>,
  folders: readonly TeamFolder[],
  rawQuery: string,
  activeSessionId: string | null,
): SidebarSearchMatch {
  const q = rawQuery.trim().toLowerCase();
  if (!q) {
    return {
      active: false,
      matchedBotIds: new Set(bots.map((b) => b.id)),
      matchedSessionIdsByBot: new Map(),
      forceExpandedFolderIds: new Set(),
      forceExpandedBotIds: new Set(),
      forceExpandedOlderBotIds: new Set(),
    };
  }

  const matchedBotIds = new Set<string>();
  const matchedSessionIdsByBot = new Map<string, Set<string>>();
  const forceExpandedBotIds = new Set<string>();
  const forceExpandedOlderBotIds = new Set<string>();

  for (const bot of bots) {
    const botHay =
      `@${bot.handle} ${bot.display_name} ${bot.role}`.toLowerCase();
    const botHit = botHay.includes(q);
    const botSessions = sessionsByBot.get(bot.id) ?? [];
    const { older } = partitionBotSessions(botSessions, activeSessionId);
    const olderIds = new Set(older.map((s) => s.id));

    const hitSessionIds = new Set<string>();
    let hitOlder = false;
    for (const s of botSessions) {
      const hay = `${s.title} ${s.branch ?? ''}`.toLowerCase();
      if (hay.includes(q)) {
        hitSessionIds.add(s.id);
        if (olderIds.has(s.id)) {
          hitOlder = true;
        }
      }
    }

    if (botHit || hitSessionIds.size > 0) {
      matchedBotIds.add(bot.id);
      if (hitSessionIds.size > 0) {
        matchedSessionIdsByBot.set(bot.id, hitSessionIds);
        forceExpandedBotIds.add(bot.id);
        if (hitOlder) {
          forceExpandedOlderBotIds.add(bot.id);
        }
      }
    }
  }

  const forceExpandedFolderIds = new Set<string>();
  for (const folder of folders) {
    if (
      folder.name.toLowerCase().includes(q) ||
      folder.botIds.some((id) => matchedBotIds.has(id))
    ) {
      forceExpandedFolderIds.add(folder.id);
    }
  }

  return {
    active: true,
    matchedBotIds,
    matchedSessionIdsByBot,
    forceExpandedFolderIds,
    forceExpandedBotIds,
    forceExpandedOlderBotIds,
  };
}

/** 同级容器拖拽重排。 */
export function reorderIds(
  ids: readonly string[],
  draggedId: string,
  targetId: string,
  position: 'before' | 'after',
): string[] {
  if (draggedId === targetId) return [...ids];
  const filtered = ids.filter((id) => id !== draggedId);
  const targetIndex = filtered.indexOf(targetId);
  if (targetIndex === -1) return [...ids];
  const insertAt = position === 'after' ? targetIndex + 1 : targetIndex;
  filtered.splice(insertAt, 0, draggedId);
  return filtered;
}

/** 键盘 ⌥↑ / ⌥↓ 在同级容器内移位。 */
export function moveIdByDelta(
  ids: readonly string[],
  id: string,
  delta: -1 | 1,
): string[] {
  const idx = ids.indexOf(id);
  if (idx === -1) return [...ids];
  const nextIdx = idx + delta;
  if (nextIdx < 0 || nextIdx >= ids.length) return [...ids];
  const copy = [...ids];
  const [moved] = copy.splice(idx, 1);
  if (moved !== undefined) {
    copy.splice(nextIdx, 0, moved);
  }
  return copy;
}
