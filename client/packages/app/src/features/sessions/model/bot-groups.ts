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
} from '@/lib/api';
import type { GroupReplyPolicy } from '@/lib/composer';

export interface GroupRoomPreview {
  senderName: string;
  content: string;
  createdAt: string;
}

export interface PendingGroupBatch {
  afterMessageId: string;
  botIds: string[];
}

interface BotGroupsUiState {
  /** 每个群最近一次用户发送后正在等待回复的目标 Bot IDs（纯瞬态 UI 指示，不落盘）。 */
  pendingByGroupId: Record<string, PendingGroupBatch>;
  setPendingBatch: (
    groupId: string,
    afterMessageId: string,
    botIds: readonly string[],
  ) => void;
  clearGroup: (groupId: string) => void;
  reset: () => void;
}

/**
 * 群聊瞬态 UI 状态层（仅存“等待 Bot 回复中”的调度批次）；
 * 群实体、成员、策略、静音、未读与消息流全部以 `/v1/bot-groups` TanStack Query 缓存 + Global Delta SSE 为单一事实源。
 */
export const useBotGroupsStore = create<BotGroupsUiState>((set) => ({
  pendingByGroupId: {},

  setPendingBatch: (groupId, afterMessageId, botIds) => {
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
          [groupId]: { afterMessageId, botIds: [...botIds] },
        },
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
    }));
  },

  reset: () => {
    set({ pendingByGroupId: {} });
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

/** 计算当前批次尚未落位的目标 Bot IDs（任意 Bot 完成或失败落盘即自动移出等待态）。 */
export function resolveWaitingBotIds(
  pending: PendingGroupBatch | undefined,
  messages: readonly BotGroupMessageView[],
): string[] {
  if (!pending || pending.botIds.length === 0) return [];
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
