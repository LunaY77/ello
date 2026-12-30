import { useQuery } from '@tanstack/react-query';
import { useMemo } from 'react';

import { extractLinkedWorkItemId } from './choice';

import { useShell, workItemQueryKeys } from '@/features/connection';
import type { InboxItem, InboxKind, WorkItemView } from '@/lib/api';
import type { Locale } from '@/lib/i18n';

/** 单页最大拉取条数（对齐服务端 `MaxItemsPageLimit = 200` 与 `ListInboxItems` 上限 200）。 */
const ATTENTION_PAGE_LIMIT = 200;
/** 游标分页安全上限（最多 25 页 = 5,000 条），防止异常游标死循环。 */
const MAX_ATTENTION_PAGES = 25;

/** 待办条目来源：`work_item` 为单提问/开放式 `needs_you` 工作项，`inbox` 为 6 类独立或并发待拍板卡。 */
export type AttentionItemKind = 'work_item' | 'inbox';

/** 全端 6 类统一人工阻塞分类（与服务端 `inbox_items.kind` 一一对齐）。 */
export type AttentionInboxKind = InboxKind;

/** 解析一叠目标 ID 指向的是工作项还是具体 Inbox 卡片。 */
export type ParsedDeckTarget =
  | { readonly kind: 'work_item'; readonly workItemId: string }
  | { readonly kind: 'inbox'; readonly inboxItemId: string };

const INBOX_TARGET_PREFIX = 'inbox:';
const INBOX_ID_RE = /^inb[_-]/i;

/** 将任意一叠目标 ID 解析为强类型目标（支持 `wi_*`、`inbox:<id>` 与 `inb_*`）。 */
export function parseDeckTargetId(
  raw: string | null | undefined,
): ParsedDeckTarget | null {
  const trimmed = raw?.trim() ?? '';
  if (!trimmed) return null;
  if (trimmed.startsWith(INBOX_TARGET_PREFIX)) {
    const inboxId = trimmed.slice(INBOX_TARGET_PREFIX.length).trim();
    return inboxId ? { kind: 'inbox', inboxItemId: inboxId } : null;
  }
  if (INBOX_ID_RE.test(trimmed)) {
    return { kind: 'inbox', inboxItemId: trimmed };
  }
  return { kind: 'work_item', workItemId: trimmed };
}

/** 构造指向指定 Inbox 卡片的一叠目标 ID。 */
export function makeInboxDeckTargetId(inboxId: string): string {
  return `${INBOX_TARGET_PREFIX}${inboxId}`;
}

/** 返回 6 类阻塞卡的双语短标签（供指挥舞台、`⌘K` 与全局一叠共用）。 */
export function formatAttentionKindLabel(
  kind: AttentionInboxKind,
  locale: Locale,
): string {
  switch (kind) {
    case 'choice':
      return locale === 'en' ? 'Question' : '工作项提问';
    case 'cmd':
      return locale === 'en' ? 'Command' : '命令审批';
    case 'bot_offer':
      return locale === 'en' ? 'Bot offer' : '新建 Bot 提议';
    case 'soul_edit':
      return locale === 'en' ? 'SOUL update' : '人设更新提案';
    case 'memory_candidate':
      return locale === 'en' ? 'Memory' : '长期记忆晋升';
    case 'fail':
      return locale === 'en' ? 'Failure' : '执行异常确认';
  }
}

/** 统一去重排序后的单条待人类处理（Needs you / Pending Inbox 6 类阻塞）记录。 */
export interface AttentionItem {
  /** 全局稳定唯一键：`work_item:<workItemId>` 或 `inbox:<inboxId>`。 */
  id: string;
  /** 来源分类。 */
  kind: AttentionItemKind;
  /** 对应的 6 类统一阻塞种类（开放式 `needs_you` 工作项归为 `'choice'`）。 */
  inboxKind: AttentionInboxKind;
  /** 打开全局一叠 `LiveDeckOverlay` 使用的规范目标 ID（工作项 ID 或 `inbox:<inboxId>`）。 */
  deckTargetId: string;
  /** 归属 Bot ID。 */
  botId: string;
  /** 归属 Bot 显示名（来自 WorkItem 时可直接读取，否则为 `null`）。 */
  botName: string | null;
  /** 关联会话 ID（严格优先 `inbox_item.session_id`，空时回退 `work_item.session_id`）。 */
  sessionId: string | null;
  /** 关联工作项 ID（若存在，作为去重锚点与关联上下文 ID）。 */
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

/** 从统一待办列表提取与全站计数 1:1 恒等的一叠锁序目标队列。 */
export function buildAttentionDeckQueueOrder(
  items: readonly Pick<AttentionItem, 'deckTargetId'>[],
): string[] {
  const out: string[] = [];
  const seen = new Set<string>();
  for (const item of items) {
    if (!item.deckTargetId || seen.has(item.deckTargetId)) continue;
    seen.add(item.deckTargetId);
    out.push(item.deckTargetId);
  }
  return out;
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
    if (item.workItem?.session_id) {
      ids.add(item.workItem.session_id);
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

/**
 * 纯函数聚合器：全量聚合 6 类 `pending` `inbox_items`（`choice` / `cmd` / `bot_offer` /
 * `soul_edit` / `memory_candidate` / `fail`）与 `status === 'needs_you'` 工作项，
 * 按 `work_item_id` 严格执行唯一归并不变量：
 * - 单 `needs_you` 工作项含 0 或 1 条关联 `pending` `choice` 时归并为 1 张待拍板卡；
 * - 同一 `WorkItem` 下存在 `k >= 2` 条并存 `pending` `choice` 时精确产出 `k` 张待拍板卡（绝不把 `WorkItem` 重复多算 1 次）；
 * - 其余 5 类 `pending` Inbox（`cmd` / `bot_offer` / `soul_edit` / `memory_candidate` / `fail`）各自独立成卡；
 * - 严格按 `waiting_since ?? created_at` 升序排列，并按 `botId` 同步生成聚合桶。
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

  const linkedChoicesByWorkItemId = new Map<string, InboxItem[]>();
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

    // 仅 `choice` 类型与 `needs_you` 工作项按 `work_item_id` 归并；
    // 其余 5 类高危/治理/异常 Inbox 始终作为独立待拍板卡进入统一漏斗。
    if (
      inbox.kind === 'choice' &&
      matchedWorkItemId &&
      workItemById.has(matchedWorkItemId)
    ) {
      const bucket = linkedChoicesByWorkItemId.get(matchedWorkItemId) ?? [];
      bucket.push(inbox);
      linkedChoicesByWorkItemId.set(matchedWorkItemId, bucket);
    } else {
      standaloneInboxes.push(inbox);
    }
  }

  const items: AttentionItem[] = [];

  // 1. 输出去重后的 `needs_you` 工作项及其关联 `pending` `choice`：
  //    - 0 或 1 条 choice：按 work_item_id 归并为 1 张卡；
  //    - >= 2 条并发 choice：按每条 choice 各出 1 张卡（绝不把 WorkItem 多算 1 次）。
  for (const wi of workItemById.values()) {
    const linkedChoices = [
      ...(linkedChoicesByWorkItemId.get(wi.id) ?? []),
    ].sort(compareInboxByCreatedAsc);

    if (linkedChoices.length <= 1) {
      const primaryInbox = linkedChoices[0] ?? null;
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
        inboxKind: 'choice',
        deckTargetId: wi.id,
        botId: primaryInbox?.bot_id || wi.owner_bot_id,
        botName:
          primaryInbox?.bot_id && primaryInbox.bot_id !== wi.owner_bot_id
            ? null
            : nonEmptyTrimmed(wi.owner_bot_name),
        // 严格优先 inbox_item.session_id，空时回退 work_item.session_id（根治 depth=2 错位）
        sessionId: primaryInbox?.session_id ?? wi.session_id ?? null,
        workItemId: wi.id,
        inboxId: primaryInbox?.id ?? wi.pending_inbox_ids[0] ?? null,
        title,
        summary,
        waitingSince: resolveAttentionWaitingSince(wi),
        workItem: wi,
        inboxItem: primaryInbox,
        linkedInboxItems: linkedChoices,
      });
      continue;
    }

    for (const choice of linkedChoices) {
      const title =
        nonEmptyTrimmed(choice.title) ??
        nonEmptyTrimmed(choice.summary) ??
        nonEmptyTrimmed(wi.title) ??
        '';
      const summary =
        nonEmptyTrimmed(choice.summary) ??
        nonEmptyTrimmed(wi.waiting_note) ??
        nonEmptyTrimmed(wi.description) ??
        '';

      items.push({
        id: `inbox:${choice.id}`,
        kind: 'inbox',
        inboxKind: 'choice',
        deckTargetId: makeInboxDeckTargetId(choice.id),
        botId: choice.bot_id || wi.owner_bot_id,
        botName:
          choice.bot_id === wi.owner_bot_id
            ? nonEmptyTrimmed(wi.owner_bot_name)
            : null,
        sessionId: choice.session_id ?? wi.session_id ?? null,
        workItemId: wi.id,
        inboxId: choice.id,
        title,
        summary,
        waitingSince: choice.created_at,
        workItem: wi,
        inboxItem: choice,
        linkedInboxItems: [choice],
      });
    }
  }

  // 2. 输出全部独立或未归属到 `needs_you` 工作项的 6 类 pending Inbox（含已完成父任务下的并发子提问）。
  for (const inbox of standaloneInboxes) {
    const linkedWorkItemId = extractLinkedWorkItemId(inbox.payload);
    const linkedWorkItem = linkedWorkItemId
      ? (workItemById.get(linkedWorkItemId) ?? null)
      : null;
    items.push({
      id: `inbox:${inbox.id}`,
      kind: 'inbox',
      inboxKind: inbox.kind,
      deckTargetId: makeInboxDeckTargetId(inbox.id),
      botId: inbox.bot_id,
      botName:
        linkedWorkItem && linkedWorkItem.owner_bot_id === inbox.bot_id
          ? nonEmptyTrimmed(linkedWorkItem.owner_bot_name)
          : null,
      sessionId: inbox.session_id ?? linkedWorkItem?.session_id ?? null,
      workItemId: linkedWorkItemId,
      inboxId: inbox.id,
      title:
        nonEmptyTrimmed(inbox.title) ?? nonEmptyTrimmed(inbox.summary) ?? '',
      summary: nonEmptyTrimmed(inbox.summary) ?? '',
      waitingSince: inbox.created_at,
      workItem: linkedWorkItem,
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
