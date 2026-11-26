import {
  initialConnectionState,
  type ShellConnectionState,
} from './slices/connection/initial-state';
import {
  initialDraftsState,
  type ShellDraftsState,
} from './slices/drafts/initial-state';
import {
  initialOutgoingState,
  type ShellOutgoingState,
} from './slices/outgoing/initial-state';

/** 当前连接的纯客户端实时状态：连接态、待发消息、SSE 流式草稿。 */
export type ShellState = ShellConnectionState &
  ShellOutgoingState &
  ShellDraftsState;

export const initialState: ShellState = {
  ...initialConnectionState,
  ...initialOutgoingState,
  ...initialDraftsState,
};
