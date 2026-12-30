/**
 * Bot 概览页与静态会话缩略图的纯计算辅助函数（无 React / DOM 副作用）。
 *
 * 职责：
 * - 统一剥离 Bot 名称前导 `@`（遵守全站单名制硬红线）；
 * - 按状态优先级排序活跃会话（`asking > unread > running > quiet`）；
 * - 从会话列表中提取「谁交代的」来源与自动化来源筛选选项；
 * - 将安静会话按本地日历日期桶（今天 / 昨天 / N 天前 / 月日）确定性分组，支持固定 `now` 快照。
 */

import type {
  BotOverviewTaskStatus,
  BotOverviewWorkItem,
  SessionOriginFilterOption,
  SessionThumbnailItem,
  SessionThumbnailState,
} from './bot-overview-types';

import type { Locale } from '@/lib/i18n';
import { normalizeBotName } from '@/utils/bot-name';

/** 活跃态展示顺序：等你处理最前，其次未读、运行中，最后安静。 */
export const SESSION_STATE_RANK: Record<SessionThumbnailState, number> = {
  asking: 0,
  unread: 1,
  running: 2,
  quiet: 3,
};

/** 任务五分组固定展示顺序：等你处理 -> 进行中 -> 等待中 -> 已完成 -> 已取消。 */
export const TASK_STATUS_ORDER: readonly BotOverviewTaskStatus[] = [
  'needs_you',
  'in_progress',
  'waiting',
  'done',
  'cancelled',
];

const EN_MONTHS = [
  'Jan',
  'Feb',
  'Mar',
  'Apr',
  'May',
  'Jun',
  'Jul',
  'Aug',
  'Sep',
  'Oct',
  'Nov',
  'Dec',
] as const;

const DAY_MS = 86_400_000;

/**
 * 将任意 Bot 名称归一化为不含 `@` 前缀的纯显示名。
 * 即使调用方误传 `"@主控"` 或带首尾空格，界面也绝不渲染前导 `@`。
 */
export function formatPureBotName(
  rawName: string | null | undefined,
  fallbackId?: string | null,
): string {
  if (rawName) {
    const cleaned = normalizeBotName(rawName);
    if (cleaned) return cleaned;
  }
  if (fallbackId) {
    const cleanedFallback = normalizeBotName(fallbackId);
    if (cleanedFallback) return cleanedFallback;
  }
  return '';
}

/** 判断会话是否属于活跃会话（非安静且未归档）。 */
export function isLiveSession(session: SessionThumbnailItem): boolean {
  return !session.archived && session.state !== 'quiet';
}

function parseTimestamp(iso: string): number {
  const ts = Date.parse(iso);
  return Number.isFinite(ts) ? ts : 0;
}

/**
 * 拆分并排序 Bot 会话：
 * - `homeSession`：固定首张主对话卡（取第一条 `kind === 'home'`，未归档优先）；
 * - `activeSessions`：非主对话且未归档的活跃会话，按状态优先级 + 最新活跃时间降序；
 * - `quietSessions`：安静会话（默认排除已归档，`includeArchived` 为真时一并包含），按最新时间降序。
 */
export function partitionBotSessions(
  sessions: readonly SessionThumbnailItem[],
  includeArchived: boolean,
): {
  homeSession: SessionThumbnailItem | null;
  activeSessions: SessionThumbnailItem[];
  quietSessions: SessionThumbnailItem[];
  archivedCount: number;
} {
  let archivedCount = 0;
  for (const session of sessions) {
    if (session.archived) {
      archivedCount += 1;
    }
  }

  // 未归档主对话严格优先；仅当不存在未归档主对话且开启「包含已归档」时回退已归档主对话
  const homeSession =
    sessions.find((session) => session.kind === 'home' && !session.archived) ??
    (includeArchived
      ? (sessions.find((session) => session.kind === 'home') ?? null)
      : null);

  const activeSessions: SessionThumbnailItem[] = [];
  const quietSessions: SessionThumbnailItem[] = [];

  for (const session of sessions) {
    if (session === homeSession) {
      continue;
    }
    if (session.archived && !includeArchived) {
      continue;
    }
    if (isLiveSession(session)) {
      activeSessions.push(session);
    } else {
      quietSessions.push(session);
    }
  }

  activeSessions.sort((a, b) => {
    const rankDiff = SESSION_STATE_RANK[a.state] - SESSION_STATE_RANK[b.state];
    if (rankDiff !== 0) return rankDiff;
    return parseTimestamp(b.updatedAt) - parseTimestamp(a.updatedAt);
  });

  quietSessions.sort(
    (a, b) => parseTimestamp(b.updatedAt) - parseTimestamp(a.updatedAt),
  );

  return { homeSession, activeSessions, quietSessions, archivedCount };
}

/**
 * 收集当前 Bot 会话中出现的「谁交代的」来源 Bot 选项与自动化来源选项。
 * Bot 来源排在前面，自动化来源排在后面，各自按出现频次降序、名称升序稳定排列。
 */
export function collectOriginFilterOptions(
  sessions: readonly SessionThumbnailItem[],
  includeArchived: boolean,
): SessionOriginFilterOption[] {
  const map = new Map<string, SessionOriginFilterOption>();

  for (const session of sessions) {
    if (session.archived && !includeArchived) continue;
    if (session.kind === 'home') continue;

    const cleanOriginBot = formatPureBotName(session.originBotName);
    if (cleanOriginBot) {
      const key = `bot:${(session.originBotId ?? cleanOriginBot).toLowerCase()}`;
      const existing = map.get(key);
      if (existing) {
        map.set(key, { ...existing, count: existing.count + 1 });
      } else {
        map.set(key, {
          kind: 'bot',
          key,
          label: cleanOriginBot,
          botId: session.originBotId ?? null,
          botAvatar: session.originBotAvatar ?? null,
          count: 1,
        });
      }
      continue;
    }

    const automationName = session.originAutomationName?.trim();
    if (automationName) {
      const key = `automation:${automationName.toLowerCase()}`;
      const existing = map.get(key);
      if (existing) {
        map.set(key, { ...existing, count: existing.count + 1 });
      } else {
        map.set(key, {
          kind: 'automation',
          key,
          label: automationName,
          count: 1,
        });
      }
    }
  }

  return [...map.values()].sort((a, b) => {
    if (a.kind !== b.kind) return a.kind === 'bot' ? -1 : 1;
    if (b.count !== a.count) return b.count - a.count;
    return a.label.localeCompare(b.label);
  });
}

/** 计算会话对应的来源过滤键，与 `collectOriginFilterOptions` 保持完全一致。 */
export function getSessionOriginFilterKey(
  session: SessionThumbnailItem,
): string | null {
  const cleanOriginBot = formatPureBotName(session.originBotName);
  if (cleanOriginBot) {
    return `bot:${(session.originBotId ?? cleanOriginBot).toLowerCase()}`;
  }
  const automationName = session.originAutomationName?.trim();
  if (automationName) {
    return `automation:${automationName.toLowerCase()}`;
  }
  return null;
}

/** 判断会话是否命中关键词与来源筛选条件（大小写不敏感）。 */
export function matchesSessionFilter(
  session: SessionThumbnailItem,
  query: string,
  originKey: string | null,
): boolean {
  if (originKey && getSessionOriginFilterKey(session) !== originKey) {
    return false;
  }
  const needle = query.trim().toLowerCase();
  if (!needle) return true;

  const haystack = [
    session.title,
    session.lastMessagePreview ?? '',
    session.pendingQuestionTitle ?? '',
    session.runningActivityLabel ?? '',
    formatPureBotName(session.originBotName),
    session.originAutomationName ?? '',
    session.modelLabel ?? '',
  ]
    .join(' ')
    .toLowerCase();

  return haystack.includes(needle);
}

/** 按本地日期分组后的安静会话桶。 */
export interface SessionDateBucket {
  readonly key: string;
  readonly label: string;
  readonly sessions: readonly SessionThumbnailItem[];
}

function startOfLocalDayMs(ts: number): number {
  const date = new Date(ts);
  return new Date(
    date.getFullYear(),
    date.getMonth(),
    date.getDate(),
  ).getTime();
}

function formatDateBucketLabel(
  ts: number,
  nowMs: number,
  locale: Locale,
): { key: string; label: string } {
  const todayStart = startOfLocalDayMs(nowMs);
  const itemDayStart = startOfLocalDayMs(ts);
  const diffDays = Math.max(
    0,
    Math.round((todayStart - itemDayStart) / DAY_MS),
  );
  const isEn = locale === 'en';

  if (diffDays === 0) {
    return { key: 'day-0', label: isEn ? 'Today' : '今天' };
  }
  if (diffDays === 1) {
    return { key: 'day-1', label: isEn ? 'Yesterday' : '昨天' };
  }
  if (diffDays < 7) {
    return {
      key: `day-${diffDays}`,
      label: isEn ? `${diffDays} days ago` : `${diffDays} 天前`,
    };
  }

  const date = new Date(itemDayStart);
  const sameYear = date.getFullYear() === new Date(nowMs).getFullYear();
  const key = `${date.getFullYear()}-${date.getMonth() + 1}-${date.getDate()}`;
  if (isEn) {
    const mon = EN_MONTHS[date.getMonth()] ?? '';
    return {
      key,
      label: sameYear
        ? `${mon} ${date.getDate()}`
        : `${mon} ${date.getDate()}, ${date.getFullYear()}`,
    };
  }
  return {
    key,
    label: sameYear
      ? `${date.getMonth() + 1}月${date.getDate()}日`
      : `${date.getFullYear()}年${date.getMonth() + 1}月${date.getDate()}日`,
  };
}

/** 将已按时间降序排列的安静会话按日期桶归类，保持输入顺序不变。 */
export function groupSessionsByDate(
  sessions: readonly SessionThumbnailItem[],
  nowMs: number,
  locale: Locale,
): SessionDateBucket[] {
  const buckets: {
    key: string;
    label: string;
    sessions: SessionThumbnailItem[];
  }[] = [];
  const byKey = new Map<
    string,
    { key: string; label: string; sessions: SessionThumbnailItem[] }
  >();

  for (const session of sessions) {
    const ts = parseTimestamp(session.updatedAt) || nowMs;
    const { key, label } = formatDateBucketLabel(ts, nowMs, locale);
    let bucket = byKey.get(key);
    if (!bucket) {
      bucket = { key, label, sessions: [] };
      byKey.set(key, bucket);
      buckets.push(bucket);
    }
    bucket.sessions.push(session);
  }

  return buckets;
}

/** 将 Bot 任务按四状态分区并各组内按最近更新时间降序排列。 */
export function groupWorkItemsByStatus(
  items: readonly BotOverviewWorkItem[],
): { status: BotOverviewTaskStatus; items: BotOverviewWorkItem[] }[] {
  const grouped = new Map<BotOverviewTaskStatus, BotOverviewWorkItem[]>();
  for (const status of TASK_STATUS_ORDER) {
    grouped.set(status, []);
  }
  for (const item of items) {
    grouped.get(item.status)?.push(item);
  }

  const result: {
    status: BotOverviewTaskStatus;
    items: BotOverviewWorkItem[];
  }[] = [];
  for (const status of TASK_STATUS_ORDER) {
    const list = grouped.get(status);
    if (!list || list.length === 0) continue;
    list.sort(
      (a, b) => parseTimestamp(b.updatedAt) - parseTimestamp(a.updatedAt),
    );
    result.push({ status, items: list });
  }
  return result;
}
