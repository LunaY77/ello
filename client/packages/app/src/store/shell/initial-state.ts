import {
  initialActivityState,
  type ShellActivityState,
} from './slices/activity/initial-state';
import {
  initialApprovalsState,
  type ShellApprovalsState,
} from './slices/approvals/initial-state';
import {
  initialConnectionState,
  type ShellConnectionState,
} from './slices/connection/initial-state';
import {
  initialDelegationState,
  type ShellDelegationState,
} from './slices/delegation/initial-state';
import {
  initialDraftsState,
  type ShellDraftsState,
} from './slices/drafts/initial-state';
import {
  initialMemoryState,
  type ShellMemoryState,
} from './slices/memory/initial-state';
import {
  initialModelsState,
  type ShellModelsState,
} from './slices/models/initial-state';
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

/** 外壳数据在 App 里的镜像：连接状态、会话、记录、待发消息、逐字流的草稿，运行、定时器和发件箱，以及记忆、指令和整理记录。不持久化。 */
/** 外壳数据在 App 里的镜像：连接状态、会话、记录、待发消息、逐字流的草稿，以及运行、定时器、发件箱和审批。不持久化。 */
export type ShellState = ShellConnectionState &
  ShellSessionsState &
  ShellTranscriptsState &
  ShellOutgoingState &
  ShellDraftsState &
  ShellActivityState &
  ShellMemoryState &
  ShellApprovalsState &
  ShellDelegationState &
  ShellModelsState;

export const initialState: ShellState = {
  ...initialConnectionState,
  ...initialSessionsState,
  ...initialTranscriptsState,
  ...initialOutgoingState,
  ...initialDraftsState,
  ...initialActivityState,
  ...initialMemoryState,
  ...initialApprovalsState,
  ...initialDelegationState,
  ...initialModelsState,
};
