/**
 * `LiveAllBotsCanvas` 纯数据映射、过滤与焦点导航辅助函数（零 React / DOM 依赖，Node 极速单测）。
 *
 * 工程不变量：
 * 1. 所有 Bot 名称与来源 Bot 名称均经 `formatPureBotName` 清洗，界面零前导 `@`；
 * 2. 顶部「等你处理」快捷条与全局 Deck 队列共用同一 `useAttention()` 排序结果（按 `waitingSince` 升序），
 *    仅将真实工作项 ID（过滤 `inb_*`）纳入 Deck 队列；
 * 3. 每个 Bot 永远保留在原始分组（未分组或所属 `BotFolderView`），绝不因存在待处理项从原分组抽离；
 * 4. 静态会话缩略图仅消费 `SessionView` 列表投影字段，自动排除 `archived_at`、`ephemeral` 与 `btw` 支线会话，
 *    零额外 `/records` 请求。
 */

import {
  sortFolderGroups,
  UNGROUPED_FOLDER_ID,
  type AllBotsAttentionShortcut,
  type AllBotsConnectionState,
  type AllBotsFolderGroup,
  type AllBotsFolderOption,
  type AllBotsLaneModel,
} from '../components/all-bots-types';

import type { AttentionItem } from '@/features/approvals';
import { sanitizeBotAvatarRef } from '@/features/bots';
import {
  formatPureBotName,
  type SessionThumbnailItem,
  type SessionThumbnailKind,
  type SessionThumbnailState,
} from '@/features/sessions';
import type { Bot, BotFolderView, Session } from '@/lib/api';
import type { ConnectionPhase } from '@/store/connection';

const INBOX_ID_PREFIX_RE = /^inb[_-]/i;

/** Bot 文件夹名称最大长度（与后端 `CreateBotFolder` / `UpdateBotFolder` 校验上限 1..64 一致）。 */
export const MAX_BOT_FOLDER_NAME_LENGTH = 64;

/** 文件夹名称校验结果。 */
export type BotFolderNameValidationResult =
  | { readonly ok: true; readonly name: string }
  | { readonly ok: false; readonly reason: 'empty' | 'too_long' };

/** 顶部「等你处理」单条快捷卡的点击动作路由目标。 */
export type AttentionShortcutTarget =
  | {
      readonly kind: 'deck';
      readonly workItemId: string;
    }
  | {
      readonly kind: 'session';
      readonly sessionId: string;
    }
  | {
      readonly kind: 'mission-control';
    };

/** 将连接生命周期阶段映射为画布顶部连接态横幅语义。 */
export function mapConnectionPhaseToCanvasState(
  phase: ConnectionPhase,
  everLive: boolean,
): AllBotsConnectionState {
  if (phase === 'offline') return 'offline';
  if (phase === 'connecting' && everLive) return 'reconnecting';
  return 'connected';
}

/** 判断 ID 是否为合法的可打开 Deck 工作项 ID（严禁将 `inb_*` 误传给 Deck）。 */
export function isDeckWorkItemId(raw: string | null | undefined): boolean {
  const trimmed = raw?.trim() ?? '';
  return trimmed.length > 0 && !INBOX_ID_PREFIX_RE.test(trimmed);
}

/** 校验并规范化新建/重命名文件夹名称（1..64 字符）。 */
export function validateBotFolderName(
  rawName: string,
): BotFolderNameValidationResult {
  const trimmed = rawName.trim();
  if (!trimmed) {
    return { ok: false, reason: 'empty' };
  }
  if (trimmed.length > MAX_BOT_FOLDER_NAME_LENGTH) {
    return { ok: false, reason: 'too_long' };
  }
  return { ok: true, name: trimmed };
}

function parseIsoMs(iso: string | null | undefined): number {
  if (!iso) return 0;
  const parsed = Date.parse(iso);
  return Number.isFinite(parsed) ? parsed : 0;
}

function pickLatestIso(
  ...candidates: readonly (string | null | undefined)[]
): string | null {
  let bestIso: string | null = null;
  let bestMs = 0;
  for (const candidate of candidates) {
    if (!candidate) continue;
    const ms = parseIsoMs(candidate);
    if (ms > bestMs) {
      bestMs = ms;
      bestIso = candidate;
    }
  }
  return bestIso;
}

function isStandaloneCommandInbox(entry: AttentionItem): boolean {
  if (entry.kind !== 'inbox' || !entry.inboxItem) return false;
  return (
    entry.inboxItem.kind === 'cmd' ||
    entry.inboxItem.kind === 'browser_write' ||
    entry.inboxItem.kind === 'computer_foreground'
  );
}

function mapSessionKindToThumbnailKind(
  kind: Session['session_kind'],
): SessionThumbnailKind | null {
  switch (kind) {
    case 'home':
      return 'home';
    case 'project':
      return 'project';
    case 'delegation':
      return 'delegation';
    case 'automation':
      return 'automation';
    case 'btw':
      return null;
  }
}

/**
 * 构建 `sessionId -> 等待最久的一条 AttentionItem` 索引（同时覆盖 `entry.sessionId` 与 `linkedInboxItems[].session_id`）。
 */
export function buildAttentionBySessionMap(
  attentionItems: readonly AttentionItem[],
): ReadonlyMap<string, AttentionItem> {
  const map = new Map<string, AttentionItem>();
  for (const entry of attentionItems) {
    if (entry.sessionId && !map.has(entry.sessionId)) {
      map.set(entry.sessionId, entry);
    }
    for (const linked of entry.linkedInboxItems) {
      if (linked.session_id && !map.has(linked.session_id)) {
        map.set(linked.session_id, entry);
      }
    }
  }
  return map;
}

/**
 * 将 `useAttention()` 统一去重列表映射为：
 * - `shortcuts`：顶部「等你处理」快捷条 ViewModel 列表；
 * - `deckQueueOrder`：全部可打开一叠（Deck）的真实工作项 ID 队列（严格按等待最久排前）；
 * - `targetByShortcutId`：点击单张快捷卡时的精确路由目标表（工作项直开 Deck，独立会话审批直达会话）。
 */
export function mapAttentionToShortcuts(input: {
  readonly attentionItems: readonly AttentionItem[];
  readonly botsById: ReadonlyMap<string, Bot>;
  readonly sessionsById: ReadonlyMap<string, Session>;
  readonly homeSessionLabel: string;
}): {
  readonly shortcuts: readonly AllBotsAttentionShortcut[];
  readonly deckQueueOrder: readonly string[];
  readonly targetByShortcutId: ReadonlyMap<string, AttentionShortcutTarget>;
} {
  const { attentionItems, botsById, sessionsById, homeSessionLabel } = input;
  const shortcuts: AllBotsAttentionShortcut[] = [];
  const deckQueueOrder: string[] = [];
  const seenShortcutIds = new Set<string>();
  const seenDeckIds = new Set<string>();
  const targetByShortcutId = new Map<string, AttentionShortcutTarget>();

  for (const entry of attentionItems) {
    const bot = botsById.get(entry.botId);
    if (bot?.archived_at) continue;

    const canOpenDeck =
      isDeckWorkItemId(entry.workItemId) && !isStandaloneCommandInbox(entry);
    const workItemId = canOpenDeck ? (entry.workItemId?.trim() ?? null) : null;
    const shortcutId = workItemId ?? entry.id;

    if (!shortcutId || seenShortcutIds.has(shortcutId)) {
      continue;
    }
    seenShortcutIds.add(shortcutId);

    if (workItemId && !seenDeckIds.has(workItemId)) {
      seenDeckIds.add(workItemId);
      deckQueueOrder.push(workItemId);
    }

    const linkedSession = entry.sessionId
      ? (sessionsById.get(entry.sessionId) ?? null)
      : null;
    const rawSessionTitle = linkedSession?.title.trim() ?? '';
    const sessionTitle =
      rawSessionTitle ||
      (linkedSession?.session_kind === 'home' ? homeSessionLabel : null);

    const title =
      entry.workItem?.active_ask?.question.trim() ||
      entry.title.trim() ||
      entry.summary.trim() ||
      shortcutId;

    shortcuts.push({
      itemId: shortcutId,
      title,
      botId: entry.botId,
      botName: formatPureBotName(bot?.name ?? entry.botName, entry.botId),
      botAvatar: sanitizeBotAvatarRef(bot?.avatar_ref),
      sessionId: entry.sessionId,
      sessionTitle,
      waitingSince: entry.waitingSince,
    });

    if (workItemId) {
      targetByShortcutId.set(shortcutId, {
        kind: 'deck',
        workItemId,
      });
    } else if (entry.sessionId) {
      targetByShortcutId.set(shortcutId, {
        kind: 'session',
        sessionId: entry.sessionId,
      });
    } else {
      targetByShortcutId.set(shortcutId, { kind: 'mission-control' });
    }
  }

  return {
    shortcuts,
    deckQueueOrder,
    targetByShortcutId,
  };
}

/**
 * 将后端 `SessionView` 映射为静态 `SessionThumbnailItem`：
 * - 自动过滤已归档、临时（`ephemeral`）与 `btw` 支线会话；
 * - 依据 `active_run`、待处理索引与未读数推导 `asking > running > unread > quiet` 四态；
 * - 零额外网络请求，全部字段直接取自列表投影。
 */
export function mapSessionToThumbnailItem(
  session: Session,
  attentionBySessionId: ReadonlyMap<string, AttentionItem>,
): SessionThumbnailItem | null {
  if (session.archived_at || session.ephemeral) {
    return null;
  }
  const kind = mapSessionKindToThumbnailKind(session.session_kind);
  if (!kind) {
    return null;
  }

  const linkedAttention = attentionBySessionId.get(session.id) ?? null;
  const runStatus = session.active_run?.status ?? null;

  let state: SessionThumbnailState = 'quiet';
  if (runStatus === 'waiting_for_user' || linkedAttention !== null) {
    state = 'asking';
  } else if (
    runStatus === 'running' ||
    runStatus === 'queued' ||
    runStatus === 'waiting_for_peer'
  ) {
    state = 'running';
  } else if (!session.muted && session.unread_count > 0) {
    state = 'unread';
  }

  const pendingQuestionTitle =
    state === 'asking'
      ? linkedAttention?.workItem?.active_ask?.question.trim() ||
        linkedAttention?.title.trim() ||
        linkedAttention?.summary.trim() ||
        null
      : null;

  const runningActivityLabel =
    state === 'running'
      ? session.active_run?.current_activity?.trim() || null
      : null;

  return {
    id: session.id,
    title: session.title,
    kind,
    lastMessagePreview: session.last_message_preview.trim() || null,
    originBotId: session.origin_bot_id ?? null,
    originBotName: session.origin_bot_name
      ? formatPureBotName(session.origin_bot_name, session.origin_bot_id)
      : null,
    originBotAvatar: null,
    originAutomationName: session.origin_automation_name?.trim() || null,
    modelLabel: session.effective_config.model?.trim() || null,
    state,
    pendingQuestionTitle,
    runningActivityLabel,
    updatedAt: session.updated_at,
    archived: false,
  };
}

/** 将服务端 `BotFolderView[]` 排序并投影为下拉归类菜单选项。 */
export function mapBotFoldersToOptions(
  folders: readonly BotFolderView[],
): readonly AllBotsFolderOption[] {
  return [...folders]
    .sort((a, b) => {
      if (a.position !== b.position) return a.position - b.position;
      const nameCmp = a.name.localeCompare(b.name);
      if (nameCmp !== 0) return nameCmp;
      return a.id.localeCompare(b.id);
    })
    .map((folder) => ({
      id: folder.id,
      name: folder.name,
    }));
}

/**
 * 将 `useBots()`、`useBotFolders()`、`useSessions()` 与 `useAttention()` 装配为按原分组组织的 `AllBotsFolderGroup[]`：
 * - 自动排除已归档 Bot；
 * - 归属于无效/已删除 `folder_id` 的 Bot 自动安全落回未分组；
 * - 保留所有用户文件夹顺序（`position` 升序），并完整保留原分组归属，绝不因 `Needs you` 抽走 Bot；
 * - 每条 Bot 泳道的 `totalSessionCount` 取 `Math.max(loadedCount, runtime_summary.session_count)` 保证溢出计数准确。
 */
export function buildAllBotsFolderGroups(input: {
  readonly bots: readonly Bot[];
  readonly folders: readonly BotFolderView[];
  readonly sessions: readonly Session[];
  readonly attentionItems: readonly AttentionItem[];
  readonly attentionLoaded: boolean;
}): {
  readonly groups: readonly AllBotsFolderGroup[];
  readonly totalBotCount: number;
} {
  const { bots, folders, sessions, attentionItems, attentionLoaded } = input;
  const activeBots = bots.filter((bot) => !bot.archived_at);

  const sortedFolders = [...folders].sort((a, b) => {
    if (a.position !== b.position) return a.position - b.position;
    const nameCmp = a.name.localeCompare(b.name);
    if (nameCmp !== 0) return nameCmp;
    return a.id.localeCompare(b.id);
  });
  const validFolderIds = new Set(sortedFolders.map((folder) => folder.id));

  const attentionBySessionId = buildAttentionBySessionMap(attentionItems);
  const attentionListByBot = new Map<string, AttentionItem[]>();
  for (const item of attentionItems) {
    const list = attentionListByBot.get(item.botId) ?? [];
    list.push(item);
    attentionListByBot.set(item.botId, list);
  }

  const sessionsByBot = new Map<string, SessionThumbnailItem[]>();
  const latestSessionUpdatedByBot = new Map<string, string>();
  const runningActivityByBot = new Map<string, string>();

  for (const session of sessions) {
    const thumb = mapSessionToThumbnailItem(session, attentionBySessionId);
    if (!thumb) continue;
    const list = sessionsByBot.get(session.bot_id) ?? [];
    list.push(thumb);
    sessionsByBot.set(session.bot_id, list);

    const prevLatest = latestSessionUpdatedByBot.get(session.bot_id);
    if (!prevLatest || parseIsoMs(thumb.updatedAt) > parseIsoMs(prevLatest)) {
      latestSessionUpdatedByBot.set(session.bot_id, thumb.updatedAt);
    }
    if (
      thumb.state === 'running' &&
      thumb.runningActivityLabel &&
      !runningActivityByBot.has(session.bot_id)
    ) {
      runningActivityByBot.set(session.bot_id, thumb.runningActivityLabel);
    }
  }

  const ungroupedEntries: {
    readonly lane: AllBotsLaneModel;
    readonly folderPosition: number;
  }[] = [];
  const entriesByFolder = new Map<
    string,
    { readonly lane: AllBotsLaneModel; readonly folderPosition: number }[]
  >();
  for (const folder of sortedFolders) {
    entriesByFolder.set(folder.id, []);
  }

  for (const bot of activeBots) {
    const botSessions = sessionsByBot.get(bot.id) ?? [];
    const botAttentionItems = attentionListByBot.get(bot.id) ?? [];
    const attentionCount = attentionLoaded
      ? botAttentionItems.length
      : Math.max(
          botAttentionItems.length,
          Math.max(0, bot.runtime_summary.pending_inbox_count),
        );

    const oldestAttention = botAttentionItems[0] ?? null;
    const summary =
      oldestAttention?.workItem?.active_ask?.question.trim() ||
      oldestAttention?.title.trim() ||
      runningActivityByBot.get(bot.id) ||
      bot.role.trim() ||
      null;

    const updatedAt = pickLatestIso(
      bot.runtime_summary.last_active_at,
      latestSessionUpdatedByBot.get(bot.id),
      bot.updated_at,
    );

    const resolvedFolderId =
      bot.folder_id && validFolderIds.has(bot.folder_id) ? bot.folder_id : null;

    const lane: AllBotsLaneModel = {
      id: bot.id,
      name: formatPureBotName(bot.name, bot.id),
      avatar: sanitizeBotAvatarRef(bot.avatar_ref),
      folderId: resolvedFolderId,
      summary,
      updatedAt,
      paused: bot.paused || !bot.enabled,
      attentionCount,
      sessions: botSessions,
      totalSessionCount: Math.max(
        botSessions.length,
        Math.max(0, bot.runtime_summary.session_count),
      ),
    };

    const entry = { lane, folderPosition: bot.folder_position };
    if (resolvedFolderId) {
      entriesByFolder.get(resolvedFolderId)?.push(entry);
    } else {
      ungroupedEntries.push(entry);
    }
  }

  const sortLaneEntries = (
    entries: {
      readonly lane: AllBotsLaneModel;
      readonly folderPosition: number;
    }[],
  ): AllBotsLaneModel[] =>
    [...entries]
      .sort((a, b) => {
        if (a.folderPosition !== b.folderPosition) {
          return a.folderPosition - b.folderPosition;
        }
        const tsDiff =
          parseIsoMs(b.lane.updatedAt) - parseIsoMs(a.lane.updatedAt);
        if (tsDiff !== 0) return tsDiff;
        const nameCmp = a.lane.name.localeCompare(b.lane.name);
        if (nameCmp !== 0) return nameCmp;
        return a.lane.id.localeCompare(b.lane.id);
      })
      .map((entry) => entry.lane);

  const groups: AllBotsFolderGroup[] = [];
  if (ungroupedEntries.length > 0) {
    groups.push({
      id: UNGROUPED_FOLDER_ID,
      name: '',
      isUngrouped: true,
      bots: sortLaneEntries(ungroupedEntries),
    });
  }

  for (const folder of sortedFolders) {
    const folderEntries = entriesByFolder.get(folder.id) ?? [];
    groups.push({
      id: folder.id,
      name: folder.name,
      isUngrouped: false,
      order: folder.position,
      bots: sortLaneEntries(folderEntries),
    });
  }

  return {
    groups,
    totalBotCount: activeBots.length,
  };
}

function laneMatchesQuery(
  lane: AllBotsLaneModel,
  folderName: string,
  needle: string,
  botAttentionShortcuts: readonly AllBotsAttentionShortcut[],
): boolean {
  if (folderName.toLowerCase().includes(needle)) return true;
  if (lane.name.toLowerCase().includes(needle)) return true;
  if (lane.summary?.toLowerCase().includes(needle)) return true;

  for (const session of lane.sessions) {
    const hay = [
      session.title,
      session.lastMessagePreview ?? '',
      session.pendingQuestionTitle ?? '',
      session.runningActivityLabel ?? '',
      session.originBotName ?? '',
      session.originAutomationName ?? '',
      session.modelLabel ?? '',
    ]
      .join(' ')
      .toLowerCase();
    if (hay.includes(needle)) return true;
  }

  for (const item of botAttentionShortcuts) {
    const hay = `${item.title} ${item.sessionTitle ?? ''}`.toLowerCase();
    if (hay.includes(needle)) return true;
  }

  return false;
}

/**
 * 按搜索关键词过滤「所有 Bot」画布分组与顶部「等你处理」快捷条（大小写不敏感）。
 */
export function filterAllBotsCanvasData(input: {
  readonly groups: readonly AllBotsFolderGroup[];
  readonly attentionItems: readonly AllBotsAttentionShortcut[];
  readonly query: string;
}): {
  readonly groups: readonly AllBotsFolderGroup[];
  readonly attentionItems: readonly AllBotsAttentionShortcut[];
  readonly matchedBotCount: number;
  readonly hasQuery: boolean;
} {
  const needle = input.query.trim().toLowerCase();
  if (!needle) {
    const matchedBotCount = input.groups.reduce(
      (sum, group) => sum + group.bots.length,
      0,
    );
    return {
      groups: input.groups,
      attentionItems: input.attentionItems,
      matchedBotCount,
      hasQuery: false,
    };
  }

  const shortcutsByBot = new Map<string, AllBotsAttentionShortcut[]>();
  for (const item of input.attentionItems) {
    const list = shortcutsByBot.get(item.botId) ?? [];
    list.push(item);
    shortcutsByBot.set(item.botId, list);
  }

  const matchedBotIds = new Set<string>();
  const filteredGroups: AllBotsFolderGroup[] = [];

  for (const group of input.groups) {
    const folderName = group.name.trim();
    const matchedBots = group.bots.filter((lane) => {
      const hit = laneMatchesQuery(
        lane,
        folderName,
        needle,
        shortcutsByBot.get(lane.id) ?? [],
      );
      if (hit) {
        matchedBotIds.add(lane.id);
      }
      return hit;
    });
    if (matchedBots.length > 0) {
      filteredGroups.push({
        ...group,
        bots: matchedBots,
      });
    }
  }

  const filteredAttention = input.attentionItems.filter((item) => {
    if (matchedBotIds.has(item.botId)) return true;
    const hay =
      `${item.title} ${item.botName} ${item.sessionTitle ?? ''}`.toLowerCase();
    return hay.includes(needle);
  });

  return {
    groups: filteredGroups,
    attentionItems: filteredAttention,
    matchedBotCount: matchedBotIds.size,
    hasQuery: true,
  };
}

/**
 * 提取画布当前所有可见（未折叠分组内）Bot 的展示顺序 ID 列表，供 `⌘↑` / `⌘↓` 键盘焦点导航使用。
 */
export function collectVisibleOrderedBotIds(
  groups: readonly AllBotsFolderGroup[],
  collapsedFolderIds: ReadonlySet<string>,
): string[] {
  const sorted = sortFolderGroups(groups);
  const ordered: string[] = [];
  for (const group of sorted) {
    if (collapsedFolderIds.has(group.id)) continue;
    for (const bot of group.bots) {
      ordered.push(bot.id);
    }
  }
  return ordered;
}

/**
 * 计算 `⌘↑`（`prev`）或 `⌘↓`（`next`）后的下一个焦点 Bot ID，支持首尾循环与空集安全降级。
 */
export function stepFocusedBotId(
  orderedBotIds: readonly string[],
  currentBotId: string | null,
  direction: 'next' | 'prev',
): string | null {
  if (orderedBotIds.length === 0) return null;
  if (!currentBotId) {
    return direction === 'next'
      ? (orderedBotIds[0] ?? null)
      : (orderedBotIds[orderedBotIds.length - 1] ?? null);
  }
  const currentIndex = orderedBotIds.indexOf(currentBotId);
  if (currentIndex === -1) {
    return direction === 'next'
      ? (orderedBotIds[0] ?? null)
      : (orderedBotIds[orderedBotIds.length - 1] ?? null);
  }
  const delta = direction === 'next' ? 1 : -1;
  const nextIndex =
    (currentIndex + delta + orderedBotIds.length) % orderedBotIds.length;
  return orderedBotIds[nextIndex] ?? null;
}
