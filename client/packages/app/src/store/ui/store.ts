import { create, type StateCreator } from 'zustand';

import { initialState, type UiState } from './initial-state';
import { createDraftsSlice, type UiDraftsAction } from './slices/drafts/action';
import {
  createOverlaysSlice,
  type UiOverlaysAction,
} from './slices/overlays/action';
import { createViewSlice, type UiViewAction } from './slices/view/action';
import {
  createWorkbenchSlice,
  type UiWorkbenchAction,
} from './slices/workbench/action';

type UiAction = UiDraftsAction &
  UiViewAction &
  UiOverlaysAction &
  UiWorkbenchAction;

export type UiStore = UiState & UiAction;

const createStore: StateCreator<UiStore> = (...args) => ({
  ...initialState,
  ...createDraftsSlice(...args),
  ...createViewSlice(...args),
  ...createOverlaysSlice(...args),
  ...createWorkbenchSlice(...args),
});

/** 界面内存 store：草稿、展开与滚动、浮层开关、工作台右侧标签与拆分状态。 */
export const useUiStore = create<UiStore>()(createStore);

export const getUiState = () => useUiStore.getState();
