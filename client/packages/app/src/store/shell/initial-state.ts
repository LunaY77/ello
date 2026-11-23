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
import {
  initialSessionsState,
  type ShellSessionsState,
} from './slices/sessions/initial-state';
import {
  initialTranscriptsState,
  type ShellTranscriptsState,
} from './slices/transcripts/initial-state';

/** 外壳数据在 App 里的镜像：连接状态、会话、记录、待发消息与逐字流的草稿。不持久化。 */
export type ShellState = ShellConnectionState &
  ShellSessionsState &
  ShellTranscriptsState &
  ShellOutgoingState &
  ShellDraftsState;

export const initialState: ShellState = {
  ...initialConnectionState,
  ...initialSessionsState,
  ...initialTranscriptsState,
  ...initialOutgoingState,
  ...initialDraftsState,
};
