import { create } from 'zustand';

import { botDisplayName } from './workbench-sessions';

import type { Bot } from '@/lib/api';

export interface GroupRoomMessage {
  id: string;
  groupId: string;
  senderKind: 'user' | 'bot';
  senderBotId?: string;
  senderName: string;
  content: string;
  createdAt: string;
}

export interface GroupRoomPreview {
  senderName: string;
  content: string;
  createdAt: string;
}

interface BotGroupsState {
  messagesByGroupId: Record<string, GroupRoomMessage[]>;
  unreadByGroupId: Record<string, boolean>;
  sendMessage: (
    groupId: string,
    content: string,
    members: readonly Bot[],
    userLabel?: string,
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

/**
 * 本地 Mock 群聊房间状态层（为 BE-Wave 3 真实 `/v1/bot-groups` 预留清晰抽象）。
 * - 群成员、名称、折叠态、静音态持久化在 `usePrefsStore`（`teamFolders` & `notifications.mutedFolderIds`）；
 * - 群消息流与未读态由本 store 承载，支持即时发消息并实时刷新左侧栏群聊第 2 行摘要，零假报错。
 */
export const useBotGroupsStore = create<BotGroupsState>((set) => ({
  messagesByGroupId: {},
  unreadByGroupId: {},

  sendMessage: (groupId, rawContent, members, userLabel = 'You') => {
    const content = rawContent.trim();
    if (!content) return;

    const now = new Date().toISOString();
    const userMsg: GroupRoomMessage = {
      id: nextMessageId('gm_u'),
      groupId,
      senderKind: 'user',
      senderName: userLabel,
      content,
      createdAt: now,
    };

    const responder =
      members.find((b) => b.enabled && !b.paused) ?? members[0] ?? null;
    const nextBatch: GroupRoomMessage[] = [userMsg];
    if (responder) {
      const responderName = botDisplayName(responder);
      nextBatch.push({
        id: nextMessageId('gm_b'),
        groupId,
        senderKind: 'bot',
        senderBotId: responder.id,
        senderName: responderName,
        content: `收到，已同步给组内 ${members.length} 位成员跟进：「${content.slice(0, 80)}」`,
        createdAt: new Date(Date.now() + 200).toISOString(),
      });
    }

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
    }));
  },

  reset: () => {
    set({ messagesByGroupId: {}, unreadByGroupId: {} });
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
