import { create, type StateCreator } from 'zustand';

import { initialState, type ShellState } from './initial-state';
import {
  createConnectionSlice,
  type ShellConnectionAction,
} from './slices/connection/action';
import {
  createDraftsSlice,
  type ShellDraftsAction,
} from './slices/drafts/action';
import {
  createOutgoingSlice,
  type ShellOutgoingAction,
} from './slices/outgoing/action';

type ShellAction = ShellConnectionAction &
  ShellOutgoingAction &
  ShellDraftsAction;

export type ShellStore = ShellState & ShellAction;

const createStore: StateCreator<ShellStore> = (...args) => ({
  ...initialState,
  ...createConnectionSlice(...args),
  ...createDraftsSlice(...args),
  ...createOutgoingSlice(...args),
});

export const useShellStore = create<ShellStore>()(createStore);

export const getShellState = () => useShellStore.getState();
