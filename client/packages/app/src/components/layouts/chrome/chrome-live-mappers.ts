import {
  formatBotDisplayName,
  MAX_VISIBLE_LIVE_SESSIONS,
  type BotGroup,
  type HostStatus,
  type NeedsYouItem,
  type SidebarBot,
  type SidebarBotSession,
  type SidebarBotStatus,
  type TopBarBot,
  type TopBarGlobalPage,
  type TopBarSession,
  type ZoomLevel,
} from './chrome-types';

import {
  getAvatarHueSync,
  sanitizeAvatarStorageRef,
} from '@/components/bot-avatar';
import type { Route } from '@/config/paths';
import type {
  Bot,
  BotDetail,
  BotFolderView,
  InboxItem,
  Session,
  WorkItemView,
} from '@/lib/api';
import type { Locale } from '@/lib/i18n';
import type { ConnectionPhase } from '@/store/connection';
import { elapsed, relativeTime } from '@/utils/format';

const INBOX_ID_PREFIX_RE = /^inb[_-]/i;

/**
 * 清洗并校验 Bot `avatar_ref` 载荷，统一委托 `avatar-ref.ts` 白名单校验，
 * 防御 SVG XSS、`javascript:`、`vbscript:`、`blob:`、三斜杠畸形 URL、含凭据 URL、
 * 非回环明文 HTTP 与特殊字符上下文逃逸载荷。
 */
export function sanitizeChromeAvatarRef(
  avatarRef: string | null | undefined,
): string | null {
  return sanitizeAvatarStorageRef(avatarRef);
}

function nonEmptyTrimmed(value: string | null | undefined): string | null {
  if (typeof value !== 'string') return null;
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed : null;
}

/** 提取 `payload.work_item_id` 或 `payload.item_id` 中的真实工作项 ID，排除 `inb_*` 并防止原型链误命中。 */
export function extractLinkedWorkItemId(
  payload: Record<string, unknown> | null | undefined,
): string | null {
  if (!payload || typeof payload !== 'object') return null;
  for (const key of ['work_item_id', 'item_id'] as const) {
    if (!Object.hasOwn(payload, key)) continue;
    const raw = typeof payload[key] === 'string' ? payload[key].trim() : '';
    if (raw && !INBOX_ID_PREFIX_RE.test(raw)) {
      return raw;
    }
  }
  return null;
}

/** 解析工作项的权威等待起点（`waiting_since ?? created_at`，绝不使用普通评论 `updated_at`）。 */
function resolveWaitingSince(
  item: Pick<WorkItemView, 'waiting_since' | 'created_at'>,
): string {
  const candidate = nonEmptyTrimmed(item.waiting_since);
  if (candidate && Number.isFinite(Date.parse(candidate))) {
    return candidate;
  }
  return item.created_at;
}

function parseTimestampMs(iso: string): number {
  const ms = Date.parse(iso);
  return Number.isFinite(ms) ? ms : Number.POSITIVE_INFINITY;
}

function compareIsoAsc(a: string, b: string): number {
  const ta = parseTimestampMs(a);
  const tb = parseTimestampMs(b);
  if (ta !== tb) return ta - tb;
  return a.localeCompare(b);
}

/** 单条去重排序后的实时待办投影记录。 */
export interface ProjectedAttentionSummary {
  items: readonly NeedsYouItem[];
  totalCount: number;
  countByBotId: ReadonlyMap<string, number>;
  firstTitleByBotId: ReadonlyMap<string, string>;
  attentionSessionIds: ReadonlySet<string>;
  workItemQueueOrder: readonly string[];
}

/**
 * 合并 `GET /v1/items?status=needs_you` 与 `GET /v1/inbox?state=pending`：
 * - 按 `work_item_id` 严格去重，避免同一决策项在工作项与 Inbox 重复计数；
 * - 按等待最久排前（`waiting_since ?? created_at` 升序）输出 `NeedsYouItem[]` 与按 Bot 分组计数；
 * - 全程剥离 Bot 名称前导 `@`。
 */
export function projectChromeAttention(params: {
  needsYouWorkItems: readonly WorkItemView[];
  pendingInbox: readonly InboxItem[];
  botsById: ReadonlyMap<string, Pick<Bot, 'id' | 'name' | 'avatar_ref'>>;
  nowMs: number;
  locale: Locale;
  activeWorkItemId?: string | null;
}): ProjectedAttentionSummary {
  const {
    needsYouWorkItems,
    pendingInbox,
    botsById,
    nowMs,
    locale,
    activeWorkItemId = null,
  } = params;

  const workItemById = new Map<string, WorkItemView>();
  const workItemIdByInboxId = new Map<string, string>();
  for (const wi of needsYouWorkItems) {
    if (wi.status !== 'needs_you' || workItemById.has(wi.id)) continue;
    workItemById.set(wi.id, wi);
    for (const inboxId of wi.pending_inbox_ids) {
      if (inboxId) workItemIdByInboxId.set(inboxId, wi.id);
    }
  }

  const linkedChoicesByWorkItemId = new Map<string, InboxItem[]>();
  const standaloneInboxes: InboxItem[] = [];
  const seenInboxIds = new Set<string>();

  for (const inbox of pendingInbox) {
    if (inbox.state !== 'pending' || seenInboxIds.has(inbox.id)) continue;
    seenInboxIds.add(inbox.id);

    const payloadItemId = extractLinkedWorkItemId(inbox.payload);
    const matchedWorkItemId =
      (payloadItemId && workItemById.has(payloadItemId)
        ? payloadItemId
        : null) ??
      workItemIdByInboxId.get(inbox.id) ??
      null;

    if (
      inbox.kind === 'choice' &&
      matchedWorkItemId &&
      workItemById.has(matchedWorkItemId)
    ) {
      const list = linkedChoicesByWorkItemId.get(matchedWorkItemId) ?? [];
      list.push(inbox);
      linkedChoicesByWorkItemId.set(matchedWorkItemId, list);
    } else {
      standaloneInboxes.push(inbox);
    }
  }

  interface RawEntry {
    id: string;
    deckTargetId: string;
    title: string;
    botId: string;
    botName: string;
    botAvatar: string | null;
    waitingSince: string;
    workItemId: string | null;
    inboxId: string | null;
    sessionId: string | null;
    linkedSessionIds: string[];
  }

  const rawEntries: RawEntry[] = [];

  for (const wi of workItemById.values()) {
    const linkedChoices = [
      ...(linkedChoicesByWorkItemId.get(wi.id) ?? []),
    ].sort((a, b) => compareIsoAsc(a.created_at, b.created_at));
    const ownerBot = botsById.get(wi.owner_bot_id);

    if (linkedChoices.length <= 1) {
      const primaryInbox = linkedChoices[0] ?? null;
      const effectiveBotId = primaryInbox?.bot_id || wi.owner_bot_id;
      const bot = botsById.get(effectiveBotId) ?? ownerBot;
      const botName = formatBotDisplayName(
        bot?.name ||
          (effectiveBotId === wi.owner_bot_id
            ? wi.owner_bot_name
            : effectiveBotId) ||
          effectiveBotId,
      );
      const title =
        nonEmptyTrimmed(wi.title) ??
        nonEmptyTrimmed(primaryInbox?.title) ??
        nonEmptyTrimmed(primaryInbox?.summary) ??
        (locale === 'en' ? 'Needs your decision' : '等你确认');
      const linkedSessionIds = linkedChoices
        .map((entry) => entry.session_id)
        .filter((sid): sid is string => Boolean(sid));
      if (wi.session_id) linkedSessionIds.push(wi.session_id);

      rawEntries.push({
        id: `work_item:${wi.id}`,
        deckTargetId: wi.id,
        title,
        botId: effectiveBotId,
        botName,
        botAvatar: sanitizeChromeAvatarRef(bot?.avatar_ref),
        waitingSince: resolveWaitingSince(wi),
        workItemId: wi.id,
        inboxId: primaryInbox?.id ?? wi.pending_inbox_ids[0] ?? null,
        sessionId: primaryInbox?.session_id ?? wi.session_id ?? null,
        linkedSessionIds,
      });
      continue;
    }

    for (const choice of linkedChoices) {
      const effectiveBotId = choice.bot_id || wi.owner_bot_id;
      const bot = botsById.get(effectiveBotId) ?? ownerBot;
      const linkedSessionIds: string[] = [];
      if (choice.session_id) linkedSessionIds.push(choice.session_id);
      if (wi.session_id) linkedSessionIds.push(wi.session_id);
      rawEntries.push({
        id: `inbox:${choice.id}`,
        deckTargetId: `inbox:${choice.id}`,
        title:
          nonEmptyTrimmed(choice.title) ??
          nonEmptyTrimmed(choice.summary) ??
          nonEmptyTrimmed(wi.title) ??
          (locale === 'en' ? 'Needs your decision' : '等你确认'),
        botId: effectiveBotId,
        botName: formatBotDisplayName(
          bot?.name ||
            (effectiveBotId === wi.owner_bot_id
              ? wi.owner_bot_name
              : effectiveBotId) ||
            effectiveBotId,
        ),
        botAvatar: sanitizeChromeAvatarRef(bot?.avatar_ref),
        waitingSince: choice.created_at,
        workItemId: wi.id,
        inboxId: choice.id,
        sessionId: choice.session_id ?? wi.session_id ?? null,
        linkedSessionIds,
      });
    }
  }

  for (const inbox of standaloneInboxes) {
    const bot = botsById.get(inbox.bot_id);
    const linkedItemId = extractLinkedWorkItemId(inbox.payload);
    rawEntries.push({
      id: `inbox:${inbox.id}`,
      deckTargetId: `inbox:${inbox.id}`,
      title:
        nonEmptyTrimmed(inbox.title) ??
        nonEmptyTrimmed(inbox.summary) ??
        (locale === 'en' ? 'Approval required' : '需要审批'),
      botId: inbox.bot_id,
      botName: formatBotDisplayName(bot?.name || inbox.bot_id),
      botAvatar: sanitizeChromeAvatarRef(bot?.avatar_ref),
      waitingSince: inbox.created_at,
      workItemId: linkedItemId,
      inboxId: inbox.id,
      sessionId: inbox.session_id ?? null,
      linkedSessionIds: inbox.session_id ? [inbox.session_id] : [],
    });
  }

  rawEntries.sort((a, b) => {
    const cmp = compareIsoAsc(a.waitingSince, b.waitingSince);
    return cmp !== 0 ? cmp : a.id.localeCompare(b.id);
  });

  const countByBotId = new Map<string, number>();
  const firstTitleByBotId = new Map<string, string>();
  const attentionSessionIds = new Set<string>();
  const workItemQueueOrder: string[] = [];

  const items: NeedsYouItem[] = rawEntries.map((entry) => {
    countByBotId.set(entry.botId, (countByBotId.get(entry.botId) ?? 0) + 1);
    if (!firstTitleByBotId.has(entry.botId)) {
      firstTitleByBotId.set(entry.botId, entry.title);
    }
    for (const sid of entry.linkedSessionIds) {
      attentionSessionIds.add(sid);
    }
    if (
      entry.deckTargetId &&
      !workItemQueueOrder.includes(entry.deckTargetId)
    ) {
      workItemQueueOrder.push(entry.deckTargetId);
    }

    const sinceMs = Date.parse(entry.waitingSince);
    const waitingMinutes = Number.isFinite(sinceMs)
      ? Math.max(0, (nowMs - sinceMs) / 60_000)
      : 0;
    const durationText =
      elapsed(entry.waitingSince, nowMs, locale) ||
      (locale === 'en' ? '< 1m' : '不到 1 分钟');

    return {
      id: entry.id,
      title: entry.title,
      botId: entry.botId,
      botName: entry.botName,
      botAvatar: entry.botAvatar,
      waitingDuration: durationText,
      waitingMinutes,
      workItemId: entry.workItemId,
      inboxId: entry.inboxId,
      sessionId: entry.sessionId,
      active: Boolean(
        activeWorkItemId &&
        (entry.deckTargetId === activeWorkItemId ||
          entry.workItemId === activeWorkItemId),
      ),
    };
  });

  return {
    items,
    totalCount: items.length,
    countByBotId,
    firstTitleByBotId,
    attentionSessionIds,
    workItemQueueOrder,
  };
}

function isSessionRunningStatus(session: Session): boolean {
  const status = session.active_run?.status;
  return (
    status === 'running' || status === 'queued' || status === 'waiting_for_peer'
  );
}

function isSessionNeedsYouStatus(session: Session): boolean {
  return session.active_run?.status === 'waiting_for_user';
}

function isSessionFailedStatus(session: Session): boolean {
  return session.active_run?.status === 'failed';
}

function deriveSessionVisualStatus(
  session: Session,
  attentionSessionIds: ReadonlySet<string>,
): SidebarBotStatus {
  if (isSessionNeedsYouStatus(session) || attentionSessionIds.has(session.id)) {
    return 'needs_you';
  }
  if (isSessionRunningStatus(session)) return 'running';
  if (isSessionFailedStatus(session)) return 'failed';
  return 'idle';
}

/** 单个 Bot 在左侧栏的活态会话投影结果（含露出列表、溢出条数与运行统计）。 */
export interface ProjectedBotLiveSessions {
  /** 露出展示的活态会话列表（硬上限 `MAX_VISIBLE_LIVE_SESSIONS = 3`）。 */
  visibleSessions: SidebarBotSession[];
  /** 超出露出上限的其余活态会话条数。 */
  overflowCount: number;
  /** 该 Bot 全部活态会话总数。 */
  totalLiveCount: number;
  /** 该 Bot 当前运行中会话总数。 */
  runningCount: number;
}

/** 解析跨 Bot 委派/交接投递会话的来源 Bot 纯名（零 `@` 前缀）。 */
export function resolveSessionOriginBotName(
  session: Session,
  sessionsById: ReadonlyMap<string, Session>,
  botsById: ReadonlyMap<string, Pick<Bot, 'id' | 'name'>>,
): string | null {
  if (session.origin_bot_id && session.origin_bot_id !== session.bot_id) {
    const originBot = botsById.get(session.origin_bot_id);
    const raw = originBot?.name || session.origin_bot_name || '';
    const cleaned = formatBotDisplayName(raw);
    if (cleaned) return cleaned;
  }
  const explicitOriginName = nonEmptyTrimmed(session.origin_bot_name);
  if (
    explicitOriginName &&
    (!session.origin_bot_id || session.origin_bot_id !== session.bot_id)
  ) {
    const cleaned = formatBotDisplayName(explicitOriginName);
    if (cleaned && cleaned !== formatBotDisplayName(session.bot_name)) {
      return cleaned;
    }
  }
  const originSessionId =
    session.parent_session_id ?? session.forked_from_session_id ?? null;
  if (!originSessionId) return null;
  const originSession = sessionsById.get(originSessionId);
  if (!originSession || !originSession.bot_id) return null;
  if (originSession.bot_id === session.bot_id) return null;
  const originBot = botsById.get(originSession.bot_id);
  const cleaned = formatBotDisplayName(
    originBot?.name || originSession.bot_name || '',
  );
  return cleaned || null;
}

/**
 * 按智能活跃摘要规则筛选并排序某个 Bot 的活态会话：
 * 1. 仅自动露出当前打开（`session.id === activeSessionId`）、`Needs you`（含 `attentionSessionIds`）
 *    与运行中（`isSessionRunningStatus`）三类活态会话；静默历史、已结束 Swarm 与普通未读收进 `/b/:botId`；
 * 2. 严格按 `active` > `needs_you` > `running` > `updated_at DESC` 排序；
 * 3. 单 Bot 露出硬上限 `MAX_VISIBLE_LIVE_SESSIONS = 3`，超出条数通过 `overflowCount` 透传。
 */
export function projectBotLiveSessions(params: {
  botId: string;
  sessions: readonly Session[];
  sessionsById: ReadonlyMap<string, Session>;
  botsById: ReadonlyMap<string, Pick<Bot, 'id' | 'name'>>;
  activeSessionId: string | null;
  attentionSessionIds: ReadonlySet<string>;
  locale: Locale;
}): ProjectedBotLiveSessions {
  const {
    botId,
    sessions,
    sessionsById,
    botsById,
    activeSessionId,
    attentionSessionIds,
    locale,
  } = params;

  const matched: Session[] = [];
  let runningCount = 0;

  for (const session of sessions) {
    if (
      session.bot_id !== botId ||
      session.session_kind === 'btw' ||
      session.archived_at ||
      session.ephemeral
    ) {
      continue;
    }

    const isActive = activeSessionId !== null && session.id === activeSessionId;
    const isNeedsYou =
      isSessionNeedsYouStatus(session) || attentionSessionIds.has(session.id);
    const isRunning = isSessionRunningStatus(session);

    if (isRunning) {
      runningCount += 1;
    }

    if (isActive || isNeedsYou || isRunning) {
      matched.push(session);
    }
  }

  const rankOf = (session: Session): number => {
    if (activeSessionId !== null && session.id === activeSessionId) return 0;
    if (
      isSessionNeedsYouStatus(session) ||
      attentionSessionIds.has(session.id)
    ) {
      return 1;
    }
    if (isSessionRunningStatus(session)) return 2;
    return 3;
  };

  matched.sort((a, b) => {
    const rankDiff = rankOf(a) - rankOf(b);
    if (rankDiff !== 0) return rankDiff;
    if (a.updated_at !== b.updated_at) {
      return a.updated_at < b.updated_at ? 1 : -1;
    }
    return a.id.localeCompare(b.id);
  });

  const fallbackTitle = locale === 'en' ? 'Untitled chat' : '未命名会话';
  const visible = matched.slice(0, MAX_VISIBLE_LIVE_SESSIONS);

  const visibleSessions: SidebarBotSession[] = visible.map((session) => ({
    id: session.id,
    title: session.title.trim() || fallbackTitle,
    status: deriveSessionVisualStatus(session, attentionSessionIds),
    unread: !session.muted && session.unread_count > 0,
    delegatedFromBotName: resolveSessionOriginBotName(
      session,
      sessionsById,
      botsById,
    ),
    active: activeSessionId === session.id,
  }));

  return {
    visibleSessions,
    overflowCount: Math.max(0, matched.length - MAX_VISIBLE_LIVE_SESSIONS),
    totalLiveCount: matched.length,
    runningCount,
  };
}

/**
 * 计算点击侧栏 Bot 行一步直达的目标会话 ID：
 * 1. 优先进入该 Bot 当前露出的首位活态会话（active / needs_you / running）；
 * 2. 否则挑选最近更新且含历史消息的非归档非旁问会话；
 * 3. 若尚无任何历史消息，直达其 `home_session_id`（干净新对话输入态）；
 * 4. 兜底返回最近非归档会话，或 `null`（交由上层走 `/new?bot=<id>`）。
 */
export function resolveBotDirectSessionId(
  bot: Pick<Bot, 'id' | 'home_session_id'>,
  botSessions: readonly Session[],
  activeSessions: readonly SidebarBotSession[],
): string | null {
  if (activeSessions.length > 0 && activeSessions[0]?.id) {
    return activeSessions[0].id;
  }
  const candidates = botSessions.filter(
    (s) => !s.archived_at && !s.ephemeral && s.session_kind !== 'btw',
  );
  const sortByRecent = (a: Session, b: Session): number => {
    if (a.updated_at !== b.updated_at) {
      return a.updated_at < b.updated_at ? 1 : -1;
    }
    return a.id.localeCompare(b.id);
  };
  const withMessages = candidates
    .filter((s) => s.latest_seq > 0 || Boolean(s.last_message_preview.trim()))
    .sort(sortByRecent);
  if (withMessages[0]?.id) {
    return withMessages[0].id;
  }
  const homeId = nonEmptyTrimmed(bot.home_session_id);
  if (homeId) {
    return homeId;
  }
  const anySorted = [...candidates].sort(sortByRecent);
  return anySorted[0]?.id ?? null;
}

/** 返回单 Bot 在左侧栏露出展示的活态会话列表（硬上限 3 条）。 */
export function projectActiveBotSessions(params: {
  botId: string;
  sessions: readonly Session[];
  sessionsById: ReadonlyMap<string, Session>;
  botsById: ReadonlyMap<string, Pick<Bot, 'id' | 'name'>>;
  activeSessionId: string | null;
  attentionSessionIds: ReadonlySet<string>;
  locale: Locale;
}): SidebarBotSession[] {
  return projectBotLiveSessions(params).visibleSessions;
}

/**
 * 将实时 Bots、Bot 文件夹、Sessions 与 Attention 投影为 `AppSidebar` 所需的分组与未分组列表。
 */
export function projectSidebarWorkspace(params: {
  bots: readonly Bot[];
  folders: readonly BotFolderView[];
  sessions: readonly Session[];
  attention: ProjectedAttentionSummary;
  collapsedFolderIds: readonly string[];
  activeSessionId: string | null;
  nowMs: number;
  locale: Locale;
  allSessionsLoaded: boolean;
  attentionLoaded: boolean;
}): {
  ungroupedBots: SidebarBot[];
  groups: BotGroup[];
  totalUnreadCount: number;
} {
  const {
    bots,
    folders,
    sessions,
    attention,
    collapsedFolderIds,
    activeSessionId,
    nowMs,
    locale,
    allSessionsLoaded,
    attentionLoaded,
  } = params;

  const activeBots = bots.filter((bot) => !bot.archived_at);
  const botsById = new Map<string, Bot>(activeBots.map((b) => [b.id, b]));
  const sessionsById = new Map<string, Session>(sessions.map((s) => [s.id, s]));
  const sessionsByBotId = new Map<string, Session[]>();
  for (const session of sessions) {
    if (session.archived_at || session.ephemeral) continue;
    const list = sessionsByBotId.get(session.bot_id) ?? [];
    list.push(session);
    sessionsByBotId.set(session.bot_id, list);
  }

  let totalUnreadCount = 0;

  const toSidebarBot = (bot: Bot): SidebarBot => {
    const botSessions = sessionsByBotId.get(bot.id) ?? [];
    const liveSummary = projectBotLiveSessions({
      botId: bot.id,
      sessions: botSessions,
      sessionsById,
      botsById,
      activeSessionId,
      attentionSessionIds: attention.attentionSessionIds,
      locale,
    });
    const activeSessions = liveSummary.visibleSessions;
    const visibleBotSessionCount = botSessions.filter(
      (s) => s.session_kind !== 'btw',
    ).length;
    const totalSessionCount = Math.max(
      visibleBotSessionCount,
      Math.max(0, bot.runtime_summary.session_count),
    );

    const attentionCount = attention.countByBotId.get(bot.id) ?? 0;
    const fallbackPending = attentionLoaded
      ? 0
      : Math.max(0, bot.runtime_summary.pending_inbox_count);
    const waitingRunCount = botSessions.filter(isSessionNeedsYouStatus).length;
    const pendingCount = Math.max(
      attentionCount,
      fallbackPending,
      waitingRunCount,
    );

    const isRunning =
      bot.runtime_summary.active_run_count > 0 ||
      botSessions.some(isSessionRunningStatus);
    const hasFailed = botSessions.some(isSessionFailedStatus);
    const status: SidebarBotStatus =
      pendingCount > 0
        ? 'needs_you'
        : isRunning
          ? 'running'
          : hasFailed
            ? 'failed'
            : 'idle';

    const unmutedUnreadSessions = botSessions.filter(
      (s) => !s.muted && s.unread_count > 0,
    ).length;
    const mutedUnreadSessions = botSessions.filter(
      (s) => s.muted && s.unread_count > 0,
    ).length;
    const serverUnread = Math.max(0, bot.runtime_summary.unread_session_count);
    const rawUnread = allSessionsLoaded
      ? unmutedUnreadSessions
      : botSessions.length === 0
        ? serverUnread
        : Math.max(
            unmutedUnreadSessions,
            Math.max(0, serverUnread - mutedUnreadSessions),
          );
    const unreadCount = bot.muted ? 0 : rawUnread;
    totalUnreadCount += unreadCount;

    let latestTimestamp: string | null =
      bot.runtime_summary.last_active_at ?? null;
    let latestSession: Session | null = null;
    for (const s of botSessions) {
      if (!latestTimestamp || s.updated_at > latestTimestamp) {
        latestTimestamp = s.updated_at;
        latestSession = s;
      } else if (!latestSession || s.updated_at > latestSession.updated_at) {
        latestSession = s;
      }
    }

    const firstDelegated = activeSessions.find((s) =>
      Boolean(s.delegatedFromBotName),
    );
    const attentionTitle = attention.firstTitleByBotId.get(bot.id);
    let lastSummary: string | undefined;
    if (attentionTitle) {
      lastSummary = attentionTitle;
    } else if (firstDelegated && firstDelegated.delegatedFromBotName) {
      const delegatedTitle =
        typeof firstDelegated.title === 'string'
          ? firstDelegated.title
          : locale === 'en'
            ? firstDelegated.title.en
            : firstDelegated.title.zh;
      lastSummary =
        locale === 'en'
          ? `from ${firstDelegated.delegatedFromBotName} · ${delegatedTitle}`
          : `来自 ${firstDelegated.delegatedFromBotName} · ${delegatedTitle}`;
    } else if (latestSession?.last_message_preview.trim()) {
      lastSummary = latestSession.last_message_preview.trim();
    } else if (latestSession?.title.trim()) {
      lastSummary = latestSession.title.trim();
    } else if (bot.role.trim()) {
      lastSummary = bot.role.trim();
    }

    const lastActivityTime = latestTimestamp
      ? relativeTime(latestTimestamp, nowMs, locale)
      : undefined;
    const sanitizedAvatar = sanitizeChromeAvatarRef(bot.avatar_ref);
    const syncedHue = getAvatarHueSync(sanitizedAvatar, bot.id);
    const latestSessionId = resolveBotDirectSessionId(
      bot,
      botSessions,
      activeSessions,
    );

    return {
      id: bot.id,
      name: formatBotDisplayName(bot.name),
      avatar: sanitizedAvatar,
      lastSummary,
      lastActivityTime,
      status,
      activeRunCount: Math.max(0, bot.runtime_summary.active_run_count),
      pendingCount,
      unreadCount,
      unread: unreadCount > 0,
      groupId: bot.folder_id ?? null,
      latestSessionId,
      homeSessionId: nonEmptyTrimmed(bot.home_session_id),
      activeSessions: activeSessions.length > 0 ? activeSessions : undefined,
      overflowCount: liveSummary.overflowCount,
      totalLiveSessionCount: liveSummary.totalLiveCount,
      runningSessionCount: liveSummary.runningCount,
      totalSessionCount,
      botHue: syncedHue?.hue,
      botChroma: syncedHue?.chroma,
    };
  };

  const sortedFolders = [...folders].sort(
    (a, b) => a.position - b.position || a.id.localeCompare(b.id),
  );
  const folderIdSet = new Set(sortedFolders.map((f) => f.id));
  const collapsedSet = new Set(collapsedFolderIds);

  const botsByFolderId = new Map<string, Bot[]>();
  const rawUngrouped: Bot[] = [];

  for (const bot of activeBots) {
    if (bot.folder_id && folderIdSet.has(bot.folder_id)) {
      const list = botsByFolderId.get(bot.folder_id) ?? [];
      list.push(bot);
      botsByFolderId.set(bot.folder_id, list);
    } else {
      rawUngrouped.push(bot);
    }
  }

  const sortBotsByActivity = (list: readonly Bot[]): SidebarBot[] => {
    const projected = list.map((bot) => ({
      bot,
      view: toSidebarBot(bot),
      lastAt: bot.runtime_summary.last_active_at ?? bot.updated_at,
    }));
    projected.sort((a, b) => {
      if (a.bot.folder_position !== b.bot.folder_position) {
        return a.bot.folder_position - b.bot.folder_position;
      }
      if (a.lastAt !== b.lastAt) {
        return a.lastAt < b.lastAt ? 1 : -1;
      }
      return a.view.name.localeCompare(b.view.name);
    });
    return projected.map((entry) => entry.view);
  };

  const ungroupedBots = sortBotsByActivity(rawUngrouped);
  const groups: BotGroup[] = sortedFolders.map((folder) => ({
    id: folder.id,
    name: folder.name,
    collapsed: collapsedSet.has(folder.id),
    bots: sortBotsByActivity(botsByFolderId.get(folder.id) ?? []),
  }));

  return { ungroupedBots, groups, totalUnreadCount };
}

/** 将连接状态机映射为底部主机切换器展示态。 */
export function mapConnectionPhaseToHostStatus(
  phase: ConnectionPhase,
): HostStatus {
  if (phase === 'live') return 'online';
  if (phase === 'connecting') return 'reconnecting';
  return 'offline';
}

/** 结合当前路由与控制面数据推导顶栏面包屑（`all-bots` / `global-page` / `bot-sessions` / `session`）。 */
export function projectTopBarRoute(params: {
  route: Route | null;
  bots: readonly Bot[];
  sessions: readonly Session[];
  routeSession?: Session | null;
  routeBot?: BotDetail | null;
  zoomLevelOverride?: ZoomLevel;
  locale: Locale;
}): {
  zoomLevel: ZoomLevel;
  activeBot: TopBarBot | null;
  activeSession: TopBarSession | null;
  globalPage: TopBarGlobalPage | null;
} {
  const {
    route,
    bots,
    sessions,
    routeSession = null,
    routeBot = null,
    zoomLevelOverride,
    locale,
  } = params;

  const botsById = new Map<string, Bot>(bots.map((b) => [b.id, b]));
  const sessionsById = new Map<string, Session>(sessions.map((s) => [s.id, s]));

  const countBotSessions = (
    botId: string,
    bot: Pick<Bot, 'runtime_summary'> | null,
  ): number => {
    const visibleCount = sessions.filter(
      (s) =>
        s.bot_id === botId &&
        !s.archived_at &&
        !s.ephemeral &&
        s.session_kind !== 'btw',
    ).length;
    const summaryCount = Math.max(0, bot?.runtime_summary.session_count ?? 0);
    return Math.max(visibleCount, summaryCount);
  };

  const resolveSource = (session: Session): string | null => {
    const originBot = resolveSessionOriginBotName(
      session,
      sessionsById,
      botsById,
    );
    if (originBot) return originBot;
    const automationName = nonEmptyTrimmed(session.origin_automation_name);
    if (automationName) return automationName;
    if (session.origin_automation_id) {
      return locale === 'en' ? 'Schedule' : '定时任务';
    }
    return null;
  };

  if (route?.kind === 'session' && route.sessionId) {
    const session = routeSession ?? sessionsById.get(route.sessionId) ?? null;
    const ownerBotId =
      session?.bot_id ??
      bots.find((b) => b.home_session_id === route.sessionId)?.id ??
      null;
    const bot = (ownerBotId ? botsById.get(ownerBotId) : null) ?? routeBot;
    const fallbackBotName = session?.bot_name
      ? formatBotDisplayName(session.bot_name)
      : '';
    const activeBot: TopBarBot | null = bot
      ? {
          id: bot.id,
          name: formatBotDisplayName(bot.name),
          avatar: sanitizeChromeAvatarRef(bot.avatar_ref),
          sessionCount: countBotSessions(bot.id, bot),
        }
      : ownerBotId && fallbackBotName
        ? {
            id: ownerBotId,
            name: fallbackBotName,
            avatar: null,
            sessionCount: countBotSessions(ownerBotId, null),
          }
        : null;

    const fallbackSessionTitle =
      session?.session_kind === 'home'
        ? locale === 'en'
          ? 'Home Chat'
          : '主对话'
        : locale === 'en'
          ? 'Session'
          : '会话';

    const activeSession: TopBarSession = {
      id: route.sessionId,
      title: session?.title.trim() || fallbackSessionTitle,
      source: session ? resolveSource(session) : null,
    };

    return {
      zoomLevel: zoomLevelOverride ?? 'session',
      activeBot,
      activeSession,
      globalPage: null,
    };
  }

  if (route?.kind === 'bot' && route.botId) {
    const bot = botsById.get(route.botId) ?? routeBot;
    const activeBot: TopBarBot | null = bot
      ? {
          id: bot.id,
          name: formatBotDisplayName(bot.name),
          avatar: sanitizeChromeAvatarRef(bot.avatar_ref),
          sessionCount: countBotSessions(bot.id, bot),
        }
      : null;
    const homeSession = bot?.home_session_id
      ? (sessionsById.get(bot.home_session_id) ?? null)
      : (sessions.find(
          (s) =>
            s.bot_id === route.botId &&
            s.session_kind === 'home' &&
            !s.archived_at,
        ) ?? null);
    const zoomLevel: ZoomLevel = zoomLevelOverride ?? 'bot-sessions';
    const activeSession: TopBarSession | null =
      zoomLevel === 'session'
        ? {
            id: homeSession?.id ?? `home:${route.botId}`,
            title:
              homeSession?.title.trim() ||
              (locale === 'en' ? 'Home Chat' : '主对话'),
            source: homeSession ? resolveSource(homeSession) : null,
          }
        : null;
    return {
      zoomLevel,
      activeBot,
      activeSession,
      globalPage: null,
    };
  }

  if (route?.kind === 'mission-control') {
    return {
      zoomLevel: zoomLevelOverride ?? 'global-page',
      activeBot: null,
      activeSession: null,
      globalPage: {
        id: 'tasks',
        title: { zh: '任务', en: 'Tasks' },
      },
    };
  }

  if (route?.kind === 'automations') {
    return {
      zoomLevel: zoomLevelOverride ?? 'global-page',
      activeBot: null,
      activeSession: null,
      globalPage: {
        id: 'automations',
        title: { zh: '自动化', en: 'Automations' },
      },
    };
  }

  if (route?.kind === 'connectors') {
    return {
      zoomLevel: zoomLevelOverride ?? 'global-page',
      activeBot: null,
      activeSession: null,
      globalPage: {
        id: 'connectors',
        title: { zh: '连接器', en: 'Connectors' },
      },
    };
  }

  return {
    zoomLevel: zoomLevelOverride ?? 'all-bots',
    activeBot: null,
    activeSession: null,
    globalPage: null,
  };
}
