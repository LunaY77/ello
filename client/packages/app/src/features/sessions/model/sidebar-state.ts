import type { SidebarWorktree } from './workbench-worktrees';

import type { AvatarBadgeStatus } from '@/components/status';
import type {
  Bot,
  BotFolderView,
  InboxItem,
  Session,
  WorkItemView,
} from '@/lib/api';
import type { NotificationDnd, SidebarSortMode } from '@/store/prefs';

export interface BotAttentionSummary {
  needsYouCount: number;
  isRunning: boolean;
  unreadCount: number;
  lastActiveAt: string | null;
  latestPreview: string | null;
  avatarStatus: AvatarBadgeStatus;
  /** 最新待处理审批/问询标题（用于悬停提示，避免与 planned 工作项混淆）。 */
  pendingTitle?: string | null;
}

export interface ComputeBotAttentionOptions {
  /** 当前端会话列表已全量加载（无下一页分页）时，直接以实时会话列表为准计算未静音未读会话数。 */
  allSessionsLoaded?: boolean;
}

/** 文件夹折叠态聚合指标（仅统计组内当前未置顶 Bot，确保收起态与展开态 100% 一致）。 */
export interface BotFolderRollup {
  memberCount: number;
  runningCount: number;
  needsYouTotal: number;
  unmutedUnreadTotal: number;
  mutedUnreadTotal: number;
  hasActive: boolean;
}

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

function isActiveUnreadSession(session: Session): boolean {
  return !session.archived_at && !session.ephemeral && session.unread_count > 0;
}

/** 计算单个 Bot 在侧栏的注意力摘要（遵循 C03 优先级：Needs you > Running > Unread > Idle）。 */
export function computeBotAttention(
  bot: Bot,
  botSessions: readonly Session[],
  pendingInbox: readonly InboxItem[],
  dnd: NotificationDnd,
  needsYouWorkItems: readonly WorkItemView[] = [],
  options?: ComputeBotAttentionOptions,
): BotAttentionSummary {
  const botPendingInbox = pendingInbox.filter(
    (item) => item.state === 'pending' && item.bot_id === bot.id,
  );
  const inboxForBot = botPendingInbox.length;
  const pendingInboxIdSet = new Set(botPendingInbox.map((item) => item.id));
  const inboxLinkedWorkItemIds = new Set<string>();
  for (const inboxItem of botPendingInbox) {
    const rawItemId =
      inboxItem.payload.item_id ?? inboxItem.payload.work_item_id;
    if (typeof rawItemId === 'string' && rawItemId) {
      inboxLinkedWorkItemIds.add(rawItemId);
    }
  }

  const botNeedsYouItems = needsYouWorkItems.filter(
    (item) => item.status === 'needs_you' && item.owner_bot_id === bot.id,
  );
  const standaloneWorkItemCount = botNeedsYouItems.filter((item) => {
    if (inboxLinkedWorkItemIds.has(item.id)) return false;
    const itemInboxIds = item.pending_inbox_ids;
    if (itemInboxIds.some((id) => pendingInboxIdSet.has(id))) return false;
    if (
      botPendingInbox.length === 0 &&
      bot.runtime_summary.pending_inbox_count > 0 &&
      (item.pending_inbox_count > 0 || itemInboxIds.length > 0)
    ) {
      return false;
    }
    return true;
  }).length;

  const baseInboxCount = Math.max(
    bot.runtime_summary.pending_inbox_count,
    inboxForBot,
  );
  const waitingSessions = botSessions.filter(isSessionNeedsYou);
  const rawNeedsYou = Math.max(
    baseInboxCount + standaloneWorkItemCount,
    waitingSessions.length,
    botNeedsYouItems.length,
  );
  const p0Suppressed = dnd.enabled && !dnd.allowP0Bypass;
  const needsYouCount = p0Suppressed ? 0 : rawNeedsYou;
  const primaryPendingInbox = botPendingInbox[0] ?? null;
  const primaryNeedsYouItem = botNeedsYouItems[0] ?? null;
  const pendingTitle =
    needsYouCount > 0
      ? primaryPendingInbox?.title.trim() ||
        primaryNeedsYouItem?.title.trim() ||
        null
      : null;

  const isRunning =
    bot.runtime_summary.active_run_count > 0 ||
    botSessions.some(isSessionRunning);

  // 未读统一按「未静音未读会话数」统计（绝不混入单会话消息条数 unread_count）。
  const unmutedUnreadSessions = botSessions.filter(
    (s) => !s.muted && isActiveUnreadSession(s),
  ).length;
  const mutedUnreadSessions = botSessions.filter(
    (s) => s.muted && isActiveUnreadSession(s),
  ).length;
  const serverUnreadSessions = Math.max(
    0,
    bot.runtime_summary.unread_session_count,
  );
  const unreadCount =
    botSessions.length === 0
      ? serverUnreadSessions
      : options?.allSessionsLoaded
        ? unmutedUnreadSessions
        : Math.max(
            unmutedUnreadSessions,
            Math.max(0, serverUnreadSessions - mutedUnreadSessions),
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
    pendingTitle,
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
      return a.name.localeCompare(b.name);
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
      return a.name.localeCompare(b.name);
    });
  }

  // recent
  return copy.sort((a, b) => {
    const la = attentionByBot.get(a.id)?.lastActiveAt ?? a.updated_at;
    const lb = attentionByBot.get(b.id)?.lastActiveAt ?? b.updated_at;
    if (la !== lb) return la < lb ? 1 : -1;
    return a.name.localeCompare(b.name);
  });
}

/**
 * 折叠单个 Bot 下的会话列表：默认前 5 条；
 * Needs you、running、当前选中、工作区已打开标签页与已置顶会话永远豁免折叠。
 */
export function partitionBotSessions(
  sessions: readonly Session[],
  activeSessionId: string | null,
  maxVisible = DEFAULT_VISIBLE_SESSIONS,
  pendingSessionIds?: ReadonlySet<string>,
  alwaysVisibleSessionIds?: ReadonlySet<string>,
): { visible: Session[]; older: Session[] } {
  const exemptIds = new Set<string>();
  for (const s of sessions) {
    if (
      s.pinned ||
      s.id === activeSessionId ||
      isSessionNeedsYou(s) ||
      isSessionRunning(s) ||
      Boolean(pendingSessionIds?.has(s.id)) ||
      Boolean(alwaysVisibleSessionIds?.has(s.id))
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

/** BotFolder 折叠态聚合指标（仅统计当前未置顶成员，支持运行呼吸点、Needs you 琥珀计数、未读与静音降噪）。 */
export function computeFolderRollup(
  unpinnedFolderBots: readonly Bot[],
  attentionByBot: ReadonlyMap<string, BotAttentionSummary>,
  dnd: NotificationDnd,
  activeBotId: string | null = null,
): BotFolderRollup {
  let runningCount = 0;
  let needsYouTotal = 0;
  let unmutedUnreadTotal = 0;
  let mutedUnreadTotal = 0;
  let hasActive = false;

  for (const bot of unpinnedFolderBots) {
    if (activeBotId && bot.id === activeBotId) {
      hasActive = true;
    }
    const attn = attentionByBot.get(bot.id);
    if (!attn) continue;
    if (attn.isRunning) {
      runningCount += 1;
    }
    needsYouTotal += attn.needsYouCount;
    if (attn.unreadCount > 0) {
      if (dnd.enabled || bot.muted) {
        mutedUnreadTotal += attn.unreadCount;
      } else {
        unmutedUnreadTotal += attn.unreadCount;
      }
    }
  }

  return {
    memberCount: unpinnedFolderBots.length,
    runningCount,
    needsYouTotal,
    unmutedUnreadTotal,
    mutedUnreadTotal,
    hasActive,
  };
}

export interface SidebarSearchMatch {
  active: boolean;
  matchedBotIds: Set<string>;
  matchedFolderIds: Set<string>;
  matchedSessionIdsByBot: Map<string, Set<string>>;
  forceExpandedFolderIds: Set<string>;
  forceExpandedBotIds: Set<string>;
  forceExpandedOlderBotIds: Set<string>;
}

/**
 * 行内轻搜：同时模糊匹配 Bot 名称 / role、文件夹名称与旗下全部会话标题（含旧会话）。
 * 返回需临时展开的文件夹 / Bot / 旧会话集合，清空后不覆写持久态。
 */
export function filterSidebarByQuery(
  bots: readonly Bot[],
  sessionsByBot: ReadonlyMap<string, readonly Session[]>,
  folders: readonly BotFolderView[],
  rawQuery: string,
  activeSessionId: string | null,
): SidebarSearchMatch {
  const q = rawQuery.trim().toLowerCase();
  if (!q) {
    return {
      active: false,
      matchedBotIds: new Set(bots.map((b) => b.id)),
      matchedFolderIds: new Set(folders.map((f) => f.id)),
      matchedSessionIdsByBot: new Map(),
      forceExpandedFolderIds: new Set(),
      forceExpandedBotIds: new Set(),
      forceExpandedOlderBotIds: new Set(),
    };
  }

  const matchedBotIds = new Set<string>();
  const matchedFolderIds = new Set<string>();
  const matchedSessionIdsByBot = new Map<string, Set<string>>();
  const forceExpandedBotIds = new Set<string>();
  const forceExpandedOlderBotIds = new Set<string>();

  for (const bot of bots) {
    const botHay = `${bot.name} ${bot.role}`.toLowerCase();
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
    const nameHit = folder.name.toLowerCase().includes(q);
    const memberBots = bots.filter((b) => b.folder_id === folder.id);
    const memberHit = memberBots.some((b) => matchedBotIds.has(b.id));
    if (nameHit || memberHit) {
      matchedFolderIds.add(folder.id);
      forceExpandedFolderIds.add(folder.id);
      if (nameHit) {
        for (const bot of memberBots) {
          matchedBotIds.add(bot.id);
        }
      }
    }
  }

  return {
    active: true,
    matchedBotIds,
    matchedFolderIds,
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
