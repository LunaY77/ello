import {
  initialConnectionState,
  type ShellConnectionState,
} from './slices/connection/initial-state';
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

/** 外壳数据在 App 里的镜像：连接状态、会话、记录与待发消息。不持久化。 */
export type ShellState = ShellConnectionState &
  ShellSessionsState &
  ShellTranscriptsState &
  ShellOutgoingState;

export const initialState: ShellState = {
  ...initialConnectionState,
  ...initialSessionsState,
  ...initialTranscriptsState,
  ...initialOutgoingState,
};
