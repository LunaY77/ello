import { create, type StateCreator } from 'zustand';

import { flattenActions } from '../utils/flatten-actions';

import { initialState, type ShellState } from './initial-state';
import {
  createActivitySlice,
  type ShellActivityAction,
} from './slices/activity/action';
import {
  createApprovalsSlice,
  type ShellApprovalsAction,
} from './slices/approvals/action';
import {
  createConnectionSlice,
  type ShellConnectionAction,
} from './slices/connection/action';
import {
  createDelegationSlice,
  type ShellDelegationAction,
} from './slices/delegation/action';
import {
  createDraftsSlice,
  type ShellDraftsAction,
} from './slices/drafts/action';
import {
  createMemorySlice,
  type ShellMemoryAction,
} from './slices/memory/action';
import {
  createModelsSlice,
  type ShellModelsAction,
} from './slices/models/action';
import {
  createOutgoingSlice,
  type ShellOutgoingAction,
} from './slices/outgoing/action';
import {
  createSessionsSlice,
  type ShellSessionsAction,
} from './slices/sessions/action';
import {
  createTranscriptsSlice,
  type ShellTranscriptsAction,
} from './slices/transcripts/action';

type ShellAction = ShellConnectionAction &
  ShellSessionsAction &
  ShellTranscriptsAction &
  ShellOutgoingAction &
  ShellDraftsAction &
  ShellActivityAction &
  ShellMemoryAction &
  ShellApprovalsAction &
  ShellDelegationAction &
  ShellModelsAction;

export type ShellStore = ShellState & ShellAction;

const createStore: StateCreator<ShellStore> = (set) => ({
  ...initialState,
  ...flattenActions<ShellAction>([
    createConnectionSlice(set),
    createSessionsSlice(set),
    createTranscriptsSlice(set),
    createOutgoingSlice(set),
    createDraftsSlice(set),
    createActivitySlice(set),
    createMemorySlice(set),
    createApprovalsSlice(set),
    createDelegationSlice(set),
    createModelsSlice(set),
  ]),
});

/**
 * 外壳数据的镜像。只由连接控制器（`features/connection` 的 `Shell`）写入：它读 HTTP API，
 * 把结果交给这里的 action；组件只读。
 */
export const useShellStore = create<ShellStore>()(createStore);

export const getShellState = () => useShellStore.getState();
