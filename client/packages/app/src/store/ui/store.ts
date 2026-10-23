import { create, type StateCreator } from 'zustand';

import { flattenActions } from '../utils/flatten-actions';

import { initialState, type UiState } from './initial-state';
import { createDraftsSlice, type UiDraftsAction } from './slices/drafts/action';
import {
  createOverlaysSlice,
  type UiOverlaysAction,
} from './slices/overlays/action';
import { createViewSlice, type UiViewAction } from './slices/view/action';

type UiAction = UiDraftsAction & UiViewAction & UiOverlaysAction;

export type UiStore = UiState & UiAction;

const createStore: StateCreator<UiStore> = (set) => ({
  ...initialState,
  ...flattenActions<UiAction>([
    createDraftsSlice(set),
    createViewSlice(set),
    createOverlaysSlice(set),
  ]),
});

/** 界面内存 store：草稿、展开与滚动、浮层开关。 */
export const useUiStore = create<UiStore>()(createStore);

export const getUiState = () => useUiStore.getState();
