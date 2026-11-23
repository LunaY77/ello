import type { ErrorView } from '@/lib/errors';
import type { Attachment } from '@/store/ui';

/**
 * 主人从 App 发出、还没在会话记录里出现的一条消息。
 * - `sending`：请求在路上；
 * - `queued`：外壳已收下（202），等着交付给 Agent；
 * - `failed`：请求失败，可以用同一个 client_id 重发；
 * - `rejected`：外壳拒绝（例如 403：子会话不收消息），重发也不会成功；
 * - `dropped`：外壳收下了，但没交付给 Agent 就结束了（`GET /v1/events/{id}` 是 `failed`）。
 * 会话记录里出现 `input_id` 为 `event:<eventId>` 的输入时，这一条被移除。
 */
export interface Outgoing {
  clientId: string;
  /** 目标会话；“新会话里直接发第一句”在外壳返回会话之前为 null。 */
  sessionId: string | null;
  text: string;
  attachments: readonly Attachment[];
  status: 'sending' | 'queued' | 'failed' | 'rejected' | 'dropped';
  eventId: number | null;
  error: ErrorView | null;
  /** 发出时刻（毫秒）。 */
  createdAt: number;
}

export interface ShellOutgoingState {
  /** key 是 client_id，按插入顺序就是发出顺序。 */
  outgoing: Record<string, Outgoing>;
}

export const initialOutgoingState: ShellOutgoingState = {
  outgoing: {},
};
