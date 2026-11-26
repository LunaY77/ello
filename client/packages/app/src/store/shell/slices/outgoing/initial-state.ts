import type { ErrorView } from '@/lib/errors';
import type { Attachment } from '@/store/types';

/**
 * 主人从 App 发出、还没在会话记录里出现的一条消息。
 */
export interface Outgoing {
  clientId: string;
  sessionId: string | null;
  text: string;
  attachments: readonly Attachment[];
  status: 'sending' | 'queued' | 'failed' | 'rejected' | 'dropped';
  eventId: number | null;
  error: ErrorView | null;
  createdAt: number;
}

export interface ShellOutgoingState {
  outgoing: Record<string, Outgoing>;
}

export const initialOutgoingState: ShellOutgoingState = {
  outgoing: {},
};
