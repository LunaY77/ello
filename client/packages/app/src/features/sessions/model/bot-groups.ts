import type { QueryClient } from '@tanstack/react-query';
import { create } from 'zustand';

import { queryKeys } from '@/features/connection';
import type {
  Bot,
  BotGroupLastMessagePreview,
  BotGroupListResponse,
  BotGroupMessageListResponse,
  BotGroupMessageView,
  BotGroupReplyPolicy,
  BotGroupView,
  SendBotGroupMessageResponse,
} from '@/lib/api';
import type { GroupReplyPolicy } from '@/lib/composer';

/** 等待 Bot 回复活态指示的超时上限（90s），防止后端异常断流导致永久卡死。 */
export const PENDING_GROUP_REPLY_TIMEOUT_MS = 90_000;

export interface GroupRoomPreview {
  senderName: string;
  content: string;
  createdAt: string;
}

export interface PendingGroupBatch {
  afterMessageId: string;
  botIds: string[];
  startedAt: number;
}

interface BotGroupsUiState {
  /** 每个群最近一次用户发送后正在等待回复的目标 Bot IDs（纯瞬态 UI 指示，不落盘）。 */
  pendingByGroupId: Record<string, PendingGroupBatch>;
  /** 用户在当前群停留期间主动右键标为未读的标记，用于区分后台 SSE 自动未读与人工标记未读。 */
  manuallyUnreadByGroupId: Record<string, boolean>;
  setPendingBatch: (
    groupId: string,
    afterMessageId: string,
    botIds: readonly string[],
    startedAt?: number,
  ) => void;
  setManuallyUnread: (groupId: string, unread: boolean) => void;
  clearPending: (groupId: string) => void;
  clearGroup: (groupId: string) => void;
  reset: () => void;
}

/**
 * 群聊瞬态 UI 状态层（仅存“等待 Bot 回复中”的调度批次与人工标未读态）；
 * 群实体、成员、策略、静音、未读与消息流全部以 `/v1/bot-groups` TanStack Query 缓存 + Global Delta SSE 为单一事实源。
 */
export const useBotGroupsStore = create<BotGroupsUiState>((set) => ({
  pendingByGroupId: {},
  manuallyUnreadByGroupId: {},

  setPendingBatch: (
    groupId,
    afterMessageId,
    botIds,
    startedAt = Date.now(),
  ) => {
    set((state) => {
      if (botIds.length === 0) {
        const rest = Object.fromEntries(
          Object.entries(state.pendingByGroupId).filter(
            ([key]) => key !== groupId,
          ),
        );
        return { pendingByGroupId: rest };
      }
      return {
        pendingByGroupId: {
          ...state.pendingByGroupId,
          [groupId]: { afterMessageId, botIds: [...botIds], startedAt },
        },
      };
    });
  },

  setManuallyUnread: (groupId, unread) => {
    set((state) => {
      if (!unread) {
        if (!state.manuallyUnreadByGroupId[groupId]) return state;
        return {
          manuallyUnreadByGroupId: Object.fromEntries(
            Object.entries(state.manuallyUnreadByGroupId).filter(
              ([key]) => key !== groupId,
            ),
          ),
        };
      }
      return {
        manuallyUnreadByGroupId: {
          ...state.manuallyUnreadByGroupId,
          [groupId]: true,
        },
      };
    });
  },

  clearPending: (groupId) => {
    set((state) => {
      if (!state.pendingByGroupId[groupId]) return state;
      return {
        pendingByGroupId: Object.fromEntries(
          Object.entries(state.pendingByGroupId).filter(
            ([key]) => key !== groupId,
          ),
        ),
      };
    });
  },

  clearGroup: (groupId) => {
    set((state) => ({
      pendingByGroupId: Object.fromEntries(
        Object.entries(state.pendingByGroupId).filter(
          ([key]) => key !== groupId,
        ),
      ),
      manuallyUnreadByGroupId: Object.fromEntries(
        Object.entries(state.manuallyUnreadByGroupId).filter(
          ([key]) => key !== groupId,
        ),
      ),
    }));
  },

  reset: () => {
    set({ pendingByGroupId: {}, manuallyUnreadByGroupId: {} });
  },
}));

/** 解析群聊的默认回复策略：优先第 1 位有效成员，空群回退为 `mentioned_only`。 */
export function resolveDefaultGroupReplyPolicy(
  members: readonly Bot[],
): GroupReplyPolicy {
  const firstActive =
    members.find((m) => m.enabled && !m.paused && !m.archived_at) ?? members[0];
  return firstActive
    ? { kind: 'bot', botId: firstActive.id }
    : { kind: 'mentioned_only' };
}

/** 解析当前有效回复策略：若原指定成员已移出群聊则回退到默认第 1 位成员。 */
export function resolveEffectiveGroupReplyPolicy(
  stored: GroupReplyPolicy | undefined,
  members: readonly Bot[],
): GroupReplyPolicy {
  if (!stored) return resolveDefaultGroupReplyPolicy(members);
  if (stored.kind === 'bot') {
    const stillMember = members.some((member) => member.id === stored.botId);
    if (!stillMember) return resolveDefaultGroupReplyPolicy(members);
  }
  return stored;
}

/** 前端 Composer `GroupReplyPolicy`（camelCase）-> 后端 OpenAPI `BotGroupReplyPolicy`（snake_case）。 */
export function toApiReplyPolicy(
  policy: GroupReplyPolicy,
): BotGroupReplyPolicy {
  if (policy.kind === 'bot') {
    return { kind: 'bot', bot_id: policy.botId };
  }
  return policy;
}

/** 后端 OpenAPI `BotGroupReplyPolicy`（snake_case）-> 前端 Composer `GroupReplyPolicy`（camelCase）。 */
export function fromApiReplyPolicy(
  policy: BotGroupReplyPolicy | null | undefined,
  members: readonly Bot[],
): GroupReplyPolicy {
  if (!policy) return resolveDefaultGroupReplyPolicy(members);
  if (policy.kind === 'bot') {
    return resolveEffectiveGroupReplyPolicy(
      { kind: 'bot', botId: policy.bot_id },
      members,
    );
  }
  return policy;
}

/** 将后端 `BotGroupLastMessagePreview` 映射为侧栏群聊行摘要。 */
export function toGroupRoomPreview(
  lastMessage: BotGroupLastMessagePreview | null | undefined,
): GroupRoomPreview | null {
  if (!lastMessage) return null;
  const text =
    lastMessage.status === 'failed' && !lastMessage.content.trim()
      ? '…'
      : lastMessage.content;
  return {
    senderName: lastMessage.sender_name,
    content: text,
    createdAt: lastMessage.created_at,
  };
}

/** 按 `message.id` 去重并按 `(created_at ASC, id ASC)` 合并群消息，防止响应返回与 SSE 推送出现重复消息。 */
export function mergeGroupMessages(
  existing: readonly BotGroupMessageView[],
  incoming: readonly BotGroupMessageView[],
): BotGroupMessageView[] {
  const byId = new Map<string, BotGroupMessageView>();
  for (const msg of existing) {
    byId.set(msg.id, msg);
  }
  for (const msg of incoming) {
    byId.set(msg.id, msg);
  }
  return Array.from(byId.values()).sort((a, b) => {
    if (a.created_at !== b.created_at) {
      return a.created_at < b.created_at ? -1 : 1;
    }
    return a.id.localeCompare(b.id);
  });
}

/** 计算当前批次尚未落位的目标 Bot IDs（任意 Bot 完成/失败落盘或超过 90s 超时即移出等待态）。 */
export function resolveWaitingBotIds(
  pending: PendingGroupBatch | undefined,
  messages: readonly BotGroupMessageView[],
  now = Date.now(),
): string[] {
  if (!pending || pending.botIds.length === 0) return [];
  if (now - pending.startedAt >= PENDING_GROUP_REPLY_TIMEOUT_MS) return [];
  const afterIdx = messages.findIndex((m) => m.id === pending.afterMessageId);
  if (afterIdx === -1) return pending.botIds;
  const repliedBotIds = new Set<string>();
  for (let i = afterIdx + 1; i < messages.length; i += 1) {
    const msg = messages[i];
    if (msg && msg.sender_kind === 'bot' && msg.sender_bot_id) {
      repliedBotIds.add(msg.sender_bot_id);
    }
  }
  return pending.botIds.filter((id) => !repliedBotIds.has(id));
}

function sortGroups(groups: readonly BotGroupView[]): BotGroupView[] {
  return [...groups].sort((a, b) => {
    const ta = a.last_message_at ?? a.updated_at;
    const tb = b.last_message_at ?? b.updated_at;
    if (ta !== tb) return ta < tb ? 1 : -1;
    return b.id.localeCompare(a.id);
  });
}

/** 将最新 `BotGroupView` 写入列表与详情缓存。 */
export function upsertBotGroupInCache(
  queryClient: QueryClient,
  group: BotGroupView,
): void {
  queryClient.setQueryData<BotGroupView>(queryKeys.botGroup(group.id), group);
  queryClient.setQueryData<BotGroupListResponse>(
    queryKeys.botGroups(),
    (prev) => {
      const items = prev?.items ?? [];
      const exists = items.some((g) => g.id === group.id);
      const merged = exists
        ? items.map((g) => (g.id === group.id ? group : g))
        : [group, ...items];
      return { items: sortGroups(merged) };
    },
  );
}

/**
 * 发送消息响应回写群缓存：严格使用函数式 updater，仅当 `res.message.created_at >= prev.last_message_at`
 * 时才更新 `last_message` / `last_message_at`，杜绝旧闭包覆盖更新的 SSE 缓存。
 */
export function patchBotGroupAfterSend(
  queryClient: QueryClient,
  groupId: string,
  res: SendBotGroupMessageResponse,
): void {
  const preview: BotGroupLastMessagePreview = {
    id: res.message.id,
    sender_kind: res.message.sender_kind,
    sender_bot_id: res.message.sender_bot_id ?? null,
    sender_name: res.message.sender_name,
    content: res.message.content,
    status: res.message.status,
    created_at: res.message.created_at,
  };
  const apply = (prev: BotGroupView): BotGroupView => {
    const isNewerOrEqual =
      res.message.created_at >= (prev.last_message_at ?? '');
    return {
      ...prev,
      reply_policy: res.effective_reply_policy,
      unread: false,
      ...(isNewerOrEqual
        ? {
            last_message: preview,
            last_message_at: res.message.created_at,
          }
        : {}),
    };
  };

  queryClient.setQueryData<BotGroupView>(queryKeys.botGroup(groupId), (prev) =>
    prev ? apply(prev) : prev,
  );
  queryClient.setQueryData<BotGroupListResponse>(
    queryKeys.botGroups(),
    (prev) => {
      if (!prev) return prev;
      const nextItems = prev.items.map((g) =>
        g.id === groupId ? apply(g) : g,
      );
      return { items: sortGroups(nextItems) };
    },
  );
}

/** 从列表、详情与消息缓存中移除已删除的群聊。 */
export function removeBotGroupFromCache(
  queryClient: QueryClient,
  groupId: string,
): void {
  queryClient.removeQueries({ queryKey: queryKeys.botGroup(groupId) });
  queryClient.removeQueries({ queryKey: queryKeys.botGroupMessages(groupId) });
  queryClient.setQueryData<BotGroupListResponse>(
    queryKeys.botGroups(),
    (prev) =>
      prev
        ? { ...prev, items: prev.items.filter((g) => g.id !== groupId) }
        : prev,
  );
}

/** 将新消息按 `message.id` 去重写入群消息缓存。 */
export function upsertBotGroupMessageInCache(
  queryClient: QueryClient,
  groupId: string,
  message: BotGroupMessageView,
): void {
  queryClient.setQueryData<BotGroupMessageListResponse>(
    queryKeys.botGroupMessages(groupId),
    (prev) => {
      if (!prev) {
        return { items: [message], next_cursor: null, has_more: false };
      }
      return {
        ...prev,
        items: mergeGroupMessages(prev.items, [message]),
      };
    },
  );
}
