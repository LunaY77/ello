import { useQuery } from '@tanstack/react-query';
import { useMemo } from 'react';

import { extractLinkedWorkItemId } from './choice';

import { useShell, workItemQueryKeys } from '@/features/connection';
import type { InboxItem, WorkItemView } from '@/lib/api';

/** 单页最大拉取条数（对齐服务端 `MaxItemsPageLimit = 200` 与 `ListInboxItems` 上限 200）。 */
const ATTENTION_PAGE_LIMIT = 200;
/** 游标分页安全上限（最多 25 页 = 5,000 条），防止异常游标死循环。 */
const MAX_ATTENTION_PAGES = 25;

/** 待办条目来源：`work_item` 为 `needs_you` 工作项（已吸收其关联 pending inbox），`inbox` 为独立待审批项。 */
export type AttentionItemKind = 'work_item' | 'inbox';

/** 统一去重排序后的单条待人类处理（Needs you / Pending Inbox）记录。 */
export interface AttentionItem {
  /** 全局稳定唯一键：`work_item:<workItemId>` 或 `inbox:<inboxId>`。 */
  id: string;
  /** 来源分类。 */
  kind: AttentionItemKind;
  /** 归属 Bot ID。 */
  botId: string;
  /** 归属 Bot 显示名（来自 WorkItem 时可直接读取，否则为 `null`）。 */
  botName: string | null;
  /** 关联会话 ID（若存在，用于精准跳转对话现场）。 */
  sessionId: string | null;
  /** 关联工作项 ID（若存在，作为去重锚点与右栏详情直达 ID）。 */
  workItemId: string | null;
  /** 关联主待处理 Inbox ID（若存在）。 */
  inboxId: string | null;
  /** 展示标题。 */
  title: string;
  /** 展示摘要或补充说明。 */
  summary: string;
  /** 权威等待起点时间戳（严格 `waiting_since ?? created_at`，绝不随普通评论 `updated_at` 漂移）。 */
  waitingSince: string;
  /** 关联的 `needs_you` 工作项快照（存在时提供完整上下文）。 */
  workItem: WorkItemView | null;
  /** 关联的主待处理 Inbox 快照（存在时提供完整上下文）。 */
  inboxItem: InboxItem | null;
  /** 合并到本条待办下的全部 pending Inbox 快照（按 `created_at` 升序）。 */
  linkedInboxItems: readonly InboxItem[];
}

/** 按 Bot ID 聚合后的待办计数与有序列表（按等待时长从久到近排序）。 */
export interface BotAttentionBucket {
  botId: string;
  count: number;
  items: readonly AttentionItem[];
  oldestWaitingAt: string | null;
}

/** 统一待办聚合结果（供 `LiveAppSidebar`、`CommandPaletteDialog`、Dock 角标及全局 `Deck` 共享）。 */
export interface AttentionSummary {
  /** 排序去重后的完整待办列表（按 `waiting_since ?? created_at` 升序，等最久排最前）。 */
  items: readonly AttentionItem[];
  /** 准确去重总数（恒等于 `items.length`）。 */
  count: number;
  /** 按 Bot ID 聚合的待办桶。 */
  byBotId: ReadonlyMap<string, BotAttentionBucket>;
  /** 等待最久的待办时间戳；无待办时为 `null`。 */
  oldestWaitingAt: string | null;
}

export interface ComputeAttentionInput {
  needsYouWorkItems: readonly WorkItemView[];
  pendingInbox: readonly InboxItem[];
}

export interface UseAttentionResult extends AttentionSummary {
  /** 完整拉取的 `status=needs_you` 原始工作项列表。 */
  needsYouWorkItems: readonly WorkItemView[];
  /** 完整拉取的 `state=pending` 原始 Inbox 列表。 */
  pendingInbox: readonly InboxItem[];
  /** 仅当 `needs_you` 工作项与 `pending` Inbox 两路查询均成功返回后为 `true`（未启用或报错时为 `false`，避免抹掉兜底角标）。 */
  isLoaded: boolean;
  isLoading: boolean;
  isFetching: boolean;
  error: Error | null;
}

export interface PaginatedAttentionPage<T extends { id: string }> {
  items: readonly T[];
  has_more: boolean;
  next_cursor?: string | null;
}

/**
 * 游标分页全量拉取器：循环沿 `has_more` + `next_cursor` 拉完所有页，消除旧 50 条截断。
 * 内置去重与游标防环守卫，确保任意异常响应都不会触发死循环。
 */
export async function fetchAllAttentionPages<T extends { id: string }>(
  fetchPage: (cursor: string | undefined) => Promise<PaginatedAttentionPage<T>>,
  maxPages: number = MAX_ATTENTION_PAGES,
): Promise<T[]> {
  const merged: T[] = [];
  const seenIds = new Set<string>();
  const seenCursors = new Set<string>();
  let cursor: string | undefined;

  for (let pageIndex = 0; pageIndex < maxPages; pageIndex += 1) {
    const page = await fetchPage(cursor);
    for (const item of page.items) {
      if (seenIds.has(item.id)) continue;
      seenIds.add(item.id);
      merged.push(item);
    }
    const nextCursor =
      typeof page.next_cursor === 'string' && page.next_cursor.trim()
        ? page.next_cursor.trim()
        : null;
    if (!page.has_more || !nextCursor || seenCursors.has(nextCursor)) {
      break;
    }
    seenCursors.add(nextCursor);
    cursor = nextCursor;
  }

  return merged;
}

function nonEmptyTrimmed(value: string | null | undefined): string | null {
  if (typeof value !== 'string') return null;
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed : null;
}

/**
 * 解析单条工作项的权威等待起点：`waiting_since ?? created_at`。
 * 缺失、空串、空白或无法被 `Date.parse` 解析的非法 `waiting_since` 均安全回退 `created_at`；
 * 严禁使用 `updated_at`，防止工作项收到新普通评论后打乱「等最久排最前」的稳定队列顺序。
 */
export function resolveAttentionWaitingSince(
  item: Pick<WorkItemView, 'waiting_since' | 'created_at'>,
): string {
  const candidate = nonEmptyTrimmed(item.waiting_since);
  if (candidate && Number.isFinite(Date.parse(candidate))) {
    return candidate;
  }
  return item.created_at;
}

/**
 * 收集全部待办项关联的会话 ID（含工作项自身 `sessionId` 以及被合并的跨会话 `linkedInboxItems[].session_id`），
 * 供侧栏会话列表豁免折叠，避免关联审批落在子会话时被错误折叠隐藏。
 */
export function collectAttentionSessionIds(
  items: readonly AttentionItem[],
): Set<string> {
  const ids = new Set<string>();
  for (const item of items) {
    if (item.sessionId) {
      ids.add(item.sessionId);
    }
    for (const linked of item.linkedInboxItems) {
      if (linked.session_id) {
        ids.add(linked.session_id);
      }
    }
  }
  return ids;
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

function compareAttentionItems(a: AttentionItem, b: AttentionItem): number {
  const timeCmp = compareIsoAsc(a.waitingSince, b.waitingSince);
  if (timeCmp !== 0) return timeCmp;
  return a.id.localeCompare(b.id);
}

function compareInboxByCreatedAsc(a: InboxItem, b: InboxItem): number {
  const timeCmp = compareIsoAsc(a.created_at, b.created_at);
  if (timeCmp !== 0) return timeCmp;
  return a.id.localeCompare(b.id);
}

function selectPrimaryLinkedInbox(
  linked: readonly InboxItem[],
): InboxItem | null {
  if (linked.length === 0) return null;
  const sorted = [...linked].sort(compareInboxByCreatedAsc);
  return sorted.find((entry) => entry.kind === 'choice') ?? sorted[0] ?? null;
}

/**
 * 纯函数聚合器：合并 `needs_you` 工作项与 `pending` Inbox，按 `item_id` 严格去重，
 * 严格按 `waiting_since ?? created_at` 升序排列，并按 `botId` 同步生成聚合桶。
 */
export function computeAttention({
  needsYouWorkItems,
  pendingInbox,
}: ComputeAttentionInput): AttentionSummary {
  const workItemById = new Map<string, WorkItemView>();
  const workItemIdByInboxId = new Map<string, string>();

  for (const wi of needsYouWorkItems) {
    if (wi.status !== 'needs_you') continue;
    if (workItemById.has(wi.id)) continue;
    workItemById.set(wi.id, wi);
    for (const inboxId of wi.pending_inbox_ids) {
      if (inboxId) {
        workItemIdByInboxId.set(inboxId, wi.id);
      }
    }
  }

  const linkedInboxByWorkItemId = new Map<string, InboxItem[]>();
  const standaloneInboxes: InboxItem[] = [];
  const seenInboxIds = new Set<string>();

  for (const inbox of pendingInbox) {
    if (inbox.state !== 'pending') continue;
    if (seenInboxIds.has(inbox.id)) continue;
    seenInboxIds.add(inbox.id);

    const payloadWorkItemId = extractLinkedWorkItemId(inbox.payload);
    const matchedWorkItemId =
      (payloadWorkItemId && workItemById.has(payloadWorkItemId)
        ? payloadWorkItemId
        : null) ??
      workItemIdByInboxId.get(inbox.id) ??
      null;

    if (matchedWorkItemId && workItemById.has(matchedWorkItemId)) {
      const bucket = linkedInboxByWorkItemId.get(matchedWorkItemId) ?? [];
      bucket.push(inbox);
      linkedInboxByWorkItemId.set(matchedWorkItemId, bucket);
    } else {
      standaloneInboxes.push(inbox);
    }
  }

  const items: AttentionItem[] = [];

  // 1. 输出去重后的 `needs_you` 工作项（已吸收对应 pending choice/linked inbox）
  for (const wi of workItemById.values()) {
    const linked = [...(linkedInboxByWorkItemId.get(wi.id) ?? [])].sort(
      compareInboxByCreatedAsc,
    );
    const primaryInbox = selectPrimaryLinkedInbox(linked);
    const title =
      nonEmptyTrimmed(wi.title) ??
      nonEmptyTrimmed(primaryInbox?.title) ??
      nonEmptyTrimmed(primaryInbox?.summary) ??
      '';
    const summary =
      nonEmptyTrimmed(primaryInbox?.summary) ??
      nonEmptyTrimmed(wi.waiting_note) ??
      nonEmptyTrimmed(wi.description) ??
      '';

    items.push({
      id: `work_item:${wi.id}`,
      kind: 'work_item',
      botId: wi.owner_bot_id,
      botName: nonEmptyTrimmed(wi.owner_bot_name),
      sessionId: wi.session_id ?? primaryInbox?.session_id ?? null,
      workItemId: wi.id,
      inboxId: primaryInbox?.id ?? wi.pending_inbox_ids[0] ?? null,
      title,
      summary,
      waitingSince: resolveAttentionWaitingSince(wi),
      workItem: wi,
      inboxItem: primaryInbox,
      linkedInboxItems: linked,
    });
  }

  // 2. 输出未归属到 `needs_you` 工作项的独立 pending Inbox（命令授权、写文件、人工接力等）；
  //    对指向同一 `item_id` 的多余未关联 `choice` inbox 同样按 `item_id` 去重。
  const unattachedChoiceByWorkItemId = new Map<string, InboxItem[]>();
  const directStandaloneInboxes: InboxItem[] = [];

  for (const inbox of standaloneInboxes) {
    const linkedId = extractLinkedWorkItemId(inbox.payload);
    if (inbox.kind === 'choice' && linkedId) {
      const group = unattachedChoiceByWorkItemId.get(linkedId) ?? [];
      group.push(inbox);
      unattachedChoiceByWorkItemId.set(linkedId, group);
    } else {
      directStandaloneInboxes.push(inbox);
    }
  }

  for (const [linkedWorkItemId, group] of unattachedChoiceByWorkItemId) {
    const sorted = [...group].sort(compareInboxByCreatedAsc);
    const primary = sorted[0];
    if (!primary) continue;
    items.push({
      id: `inbox:${primary.id}`,
      kind: 'inbox',
      botId: primary.bot_id,
      botName: null,
      sessionId: primary.session_id ?? null,
      workItemId: linkedWorkItemId,
      inboxId: primary.id,
      title:
        nonEmptyTrimmed(primary.title) ??
        nonEmptyTrimmed(primary.summary) ??
        '',
      summary: nonEmptyTrimmed(primary.summary) ?? '',
      waitingSince: primary.created_at,
      workItem: null,
      inboxItem: primary,
      linkedInboxItems: sorted,
    });
  }

  for (const inbox of directStandaloneInboxes) {
    const linkedWorkItemId = extractLinkedWorkItemId(inbox.payload);
    items.push({
      id: `inbox:${inbox.id}`,
      kind: 'inbox',
      botId: inbox.bot_id,
      botName: null,
      sessionId: inbox.session_id ?? null,
      workItemId: linkedWorkItemId,
      inboxId: inbox.id,
      title:
        nonEmptyTrimmed(inbox.title) ?? nonEmptyTrimmed(inbox.summary) ?? '',
      summary: nonEmptyTrimmed(inbox.summary) ?? '',
      waitingSince: inbox.created_at,
      workItem: null,
      inboxItem: inbox,
      linkedInboxItems: [inbox],
    });
  }

  items.sort(compareAttentionItems);

  const grouped = new Map<string, AttentionItem[]>();
  for (const entry of items) {
    const list = grouped.get(entry.botId) ?? [];
    list.push(entry);
    grouped.set(entry.botId, list);
  }

  const byBotId = new Map<string, BotAttentionBucket>();
  for (const [botId, botItems] of grouped) {
    byBotId.set(botId, {
      botId,
      count: botItems.length,
      items: botItems,
      oldestWaitingAt: botItems[0]?.waitingSince ?? null,
    });
  }

  return {
    items,
    count: items.length,
    byBotId,
    oldestWaitingAt: items[0]?.waitingSince ?? null,
  };
}

/**
 * 共享 TanStack Query Key：
 * - `needsYouWorkItems` 挂在 `workItemQueryKeys.all()`（`['work-items']`）之下；
 * - `pendingInbox` 采用 `['inbox', { scope: 'attention', state: 'pending' }]` 对象二元组，
 *   确保 `partialMatchKey(pendingInboxKey, queryKeys.inbox())`（`['inbox', {}]`）与 `['inbox']` 均命中失效，
 *   且缓存值封装为 `{ items }` 与全仓 `getQueriesData({ queryKey: ['inbox'] })` 扫描器保持形态一致。
 */
export const attentionQueryKeys = {
  needsYouWorkItems: () =>
    [...workItemQueryKeys.all(), 'attention', 'needs-you'] as const,
  pendingInbox: () =>
    ['inbox', { scope: 'attention', state: 'pending' }] as const,
};

/**
 * 全站唯一待办聚合 Hook：
 * - 完整分页拉取 `GET /v1/items?status=needs_you` 与 `GET /v1/inbox?state=pending`（消除旧 50 条截断）；
 * - 按 `item_id` 严格去重，并严格按 `waiting_since ?? created_at` 升序排列；
 * - 供 `Root.tsx`（`LiveAppSidebar` + Dock 角标）、`CommandPaletteDialog.tsx` 与全局 `Deck` 共享同一份 TanStack Query 缓存。
 */
export function useAttention(enabled = true): UseAttentionResult {
  const shell = useShell();
  const active = enabled && shell !== null;

  const needsYouQuery = useQuery<WorkItemView[]>({
    queryKey: attentionQueryKeys.needsYouWorkItems(),
    enabled: active,
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('Shell not connected');
      return fetchAllAttentionPages((cursor) =>
        shell.api.listWorkItems(
          {
            status: 'needs_you',
            limit: ATTENTION_PAGE_LIMIT,
            cursor,
          },
          signal,
        ),
      );
    },
  });

  const pendingInboxQuery = useQuery<{ items: InboxItem[] }>({
    queryKey: attentionQueryKeys.pendingInbox(),
    enabled: active,
    queryFn: async ({ signal }) => {
      if (!shell) throw new Error('Shell not connected');
      const items = await fetchAllAttentionPages((cursor) =>
        shell.api.listInbox(
          {
            state: 'pending',
            limit: ATTENTION_PAGE_LIMIT,
            cursor,
          },
          signal,
        ),
      );
      return { items };
    },
  });

  const needsYouWorkItems = needsYouQuery.data ?? EMPTY_WORK_ITEMS;
  const pendingInbox = pendingInboxQuery.data?.items ?? EMPTY_INBOX_ITEMS;

  const summary = useMemo(
    () => computeAttention({ needsYouWorkItems, pendingInbox }),
    [needsYouWorkItems, pendingInbox],
  );

  return {
    ...summary,
    needsYouWorkItems,
    pendingInbox,
    isLoaded: needsYouQuery.isSuccess && pendingInboxQuery.isSuccess,
    isLoading: needsYouQuery.isLoading || pendingInboxQuery.isLoading,
    isFetching: needsYouQuery.isFetching || pendingInboxQuery.isFetching,
    error: needsYouQuery.error ?? pendingInboxQuery.error ?? null,
  };
}

const EMPTY_WORK_ITEMS: readonly WorkItemView[] = [];
const EMPTY_INBOX_ITEMS: readonly InboxItem[] = [];
