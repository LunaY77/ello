import type { ErrorView } from '@/lib/errors';
import type { Attachment } from '@/store/types';

/**
 * 你从 App 发出、还没在会话记录里出现的一条消息。
 */
export interface Outgoing {
  clientId: string;
  sessionId: string | null;
  text: string;
  attachments: readonly Attachment[];
  status: 'sending' | 'queued' | 'failed' | 'rejected' | 'dropped';
  inputId: string | null;
  error: ErrorView | null;
  createdAt: number;
}

export interface ShellOutgoingState {
  outgoing: Record<string, Outgoing>;
  /** 最近已受理发送的 `inputId -> clientId` 有界映射，用于跨乐观消息与持久化消息交接保留局部 Popover 状态。 */
  deliveredClientByInputId: Record<string, string>;
}

export const initialOutgoingState: ShellOutgoingState = {
  outgoing: {},
  deliveredClientByInputId: {},
};
