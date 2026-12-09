import { create } from 'zustand';

import { botDisplayName } from './workbench-sessions';

import type { Bot } from '@/lib/api';
import type { GroupReplyPolicy } from '@/lib/composer';

export interface GroupRoomMessage {
  id: string;
  groupId: string;
  senderKind: 'user' | 'bot';
  senderBotId?: string;
  senderName: string;
  content: string;
  createdAt: string;
  /** 本条消息发送时采用的群聊回复路由策略（预留 BE-Wave 3 契约）。 */
  replyPolicy?: GroupReplyPolicy;
  /** 本条消息显式 `@` 提及的 Bot IDs（预留 BE-Wave 3 契约）。 */
  mentionedBotIds?: string[];
}

export interface GroupRoomPreview {
  senderName: string;
  content: string;
  createdAt: string;
}

export interface SendGroupMessageOptions {
  replyPolicy?: GroupReplyPolicy;
  mentionedBotIds?: readonly string[];
}

interface BotGroupsState {
  messagesByGroupId: Record<string, GroupRoomMessage[]>;
  unreadByGroupId: Record<string, boolean>;
  replyPolicyByGroupId: Record<string, GroupReplyPolicy>;
  setReplyPolicy: (groupId: string, policy: GroupReplyPolicy) => void;
  sendMessage: (
    groupId: string,
    content: string,
    members: readonly Bot[],
    userLabel?: string,
    options?: SendGroupMessageOptions,
  ) => void;
  setGroupUnread: (groupId: string, unread: boolean) => void;
  markGroupRead: (groupId: string) => void;
  seedMessages: (groupId: string, messages: GroupRoomMessage[]) => void;
  clearGroup: (groupId: string) => void;
  reset: () => void;
}

let msgSeq = 0;

function nextMessageId(prefix: string): string {
  msgSeq += 1;
  return `${prefix}_${Date.now().toString(36)}_${msgSeq}`;
}

/** 解析群聊的默认回复策略：优先第 1 位成员（如 lead），空群回退为 `mentioned_only`。 */
export function resolveDefaultGroupReplyPolicy(
  members: readonly Bot[],
): GroupReplyPolicy {
  const first = members[0];
  return first ? { kind: 'bot', botId: first.id } : { kind: 'mentioned_only' };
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

/** 根据消息内 `@` 提及与当前 `replyPolicy` 解析本次应响应的群成员列表。 */
function resolveGroupResponders(
  content: string,
  members: readonly Bot[],
  policy: GroupReplyPolicy,
  explicitMentionedBotIds?: readonly string[],
): Bot[] {
  if (members.length === 0) return [];

  const membersById = new Map(members.map((m) => [m.id, m]));
  const mentioned: Bot[] = [];
  const seen = new Set<string>();

  if (explicitMentionedBotIds && explicitMentionedBotIds.length > 0) {
    for (const id of explicitMentionedBotIds) {
      const bot = membersById.get(id);
      if (bot && !seen.has(bot.id)) {
        seen.add(bot.id);
        mentioned.push(bot);
      }
    }
  }

  // 兜底：若用户手打纯文本 `@handle`，也识别对应的群成员
  if (mentioned.length === 0) {
    const lowerContent = content.toLowerCase();
    for (const member of members) {
      const token = `@${member.handle.toLowerCase()}`;
      if (lowerContent.includes(token) && !seen.has(member.id)) {
        seen.add(member.id);
        mentioned.push(member);
      }
    }
  }

  if (mentioned.length > 0) {
    return mentioned;
  }

  if (policy.kind === 'mentioned_only') {
    return [];
  }

  if (policy.kind === 'all') {
    return [...members];
  }

  const target =
    membersById.get(policy.botId) ??
    members.find((b) => b.enabled && !b.paused) ??
    members[0];
  return target ? [target] : [];
}

/**
 * 本地 Mock 群聊房间状态层（为 BE-Wave 3 真实 `/v1/bot-groups` 预留清晰抽象）。
 * - 群成员、名称、折叠态、静音态持久化在 `usePrefsStore`（`teamFolders` & `notifications.mutedFolderIds`）；
 * - 群消息流、未读态与当前群 `replyPolicy` 由本 store 承载，支持即时发消息并按路由策略诚实响应，零假报错。
 */
export const useBotGroupsStore = create<BotGroupsState>((set, get) => ({
  messagesByGroupId: {},
  unreadByGroupId: {},
  replyPolicyByGroupId: {},

  setReplyPolicy: (groupId, policy) => {
    set((state) => ({
      replyPolicyByGroupId: {
        ...state.replyPolicyByGroupId,
        [groupId]: policy,
      },
    }));
  },

  sendMessage: (groupId, rawContent, members, userLabel = 'You', options) => {
    const content = rawContent.trim();
    if (!content) return;

    const effectivePolicy = resolveEffectiveGroupReplyPolicy(
      options?.replyPolicy ?? get().replyPolicyByGroupId[groupId],
      members,
    );
    const mentionedBotIds = options?.mentionedBotIds
      ? [...options.mentionedBotIds]
      : undefined;

    const nowMs = Date.now();
    const userMsg: GroupRoomMessage = {
      id: nextMessageId('gm_u'),
      groupId,
      senderKind: 'user',
      senderName: userLabel,
      content,
      createdAt: new Date(nowMs).toISOString(),
      replyPolicy: effectivePolicy,
      ...(mentionedBotIds && mentionedBotIds.length > 0
        ? { mentionedBotIds }
        : {}),
    };

    const responders = resolveGroupResponders(
      content,
      members,
      effectivePolicy,
      mentionedBotIds,
    );

    const nextBatch: GroupRoomMessage[] = [userMsg];
    responders.forEach((responder, idx) => {
      const responderName = botDisplayName(responder);
      const replyContent =
        responders.length === 1
          ? `收到，已同步给组内 ${members.length} 位成员跟进：「${content.slice(0, 80)}」`
          : `收到，${responderName} 已跟进：「${content.slice(0, 80)}」`;
      nextBatch.push({
        id: nextMessageId('gm_b'),
        groupId,
        senderKind: 'bot',
        senderBotId: responder.id,
        senderName: responderName,
        content: replyContent,
        createdAt: new Date(nowMs + 200 * (idx + 1)).toISOString(),
      });
    });

    set((state) => {
      const prev = state.messagesByGroupId[groupId] ?? [];
      return {
        messagesByGroupId: {
          ...state.messagesByGroupId,
          [groupId]: [...prev, ...nextBatch],
        },
        unreadByGroupId: {
          ...state.unreadByGroupId,
          [groupId]: false,
        },
      };
    });
  },

  setGroupUnread: (groupId, unread) => {
    set((state) => ({
      unreadByGroupId: {
        ...state.unreadByGroupId,
        [groupId]: unread,
      },
    }));
  },

  markGroupRead: (groupId) => {
    set((state) => {
      if (!state.unreadByGroupId[groupId]) return state;
      return {
        unreadByGroupId: {
          ...state.unreadByGroupId,
          [groupId]: false,
        },
      };
    });
  },

  seedMessages: (groupId, messages) => {
    set((state) => ({
      messagesByGroupId: {
        ...state.messagesByGroupId,
        [groupId]: messages,
      },
    }));
  },

  clearGroup: (groupId) => {
    set((state) => ({
      messagesByGroupId: Object.fromEntries(
        Object.entries(state.messagesByGroupId).filter(
          ([key]) => key !== groupId,
        ),
      ),
      unreadByGroupId: Object.fromEntries(
        Object.entries(state.unreadByGroupId).filter(
          ([key]) => key !== groupId,
        ),
      ),
      replyPolicyByGroupId: Object.fromEntries(
        Object.entries(state.replyPolicyByGroupId).filter(
          ([key]) => key !== groupId,
        ),
      ),
    }));
  },

  reset: () => {
    set({
      messagesByGroupId: {},
      unreadByGroupId: {},
      replyPolicyByGroupId: {},
    });
  },
}));

export function getLatestGroupPreview(
  messages: readonly GroupRoomMessage[] | undefined,
): GroupRoomPreview | null {
  if (!messages || messages.length === 0) return null;
  const last = messages[messages.length - 1];
  if (!last) return null;
  return {
    senderName: last.senderName,
    content: last.content,
    createdAt: last.createdAt,
  };
}
