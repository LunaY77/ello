import { create, type StateCreator } from 'zustand';
import { createJSONStorage, persist } from 'zustand/middleware';

import { flattenActions } from '../utils/flatten-actions';

import { initialState, type PrefsState } from './initial-state';
import { sanitize } from './sanitize';
import {
  createAppearanceSlice,
  type PrefsAppearanceAction,
} from './slices/appearance/action';
import {
  createHistorySlice,
  type PrefsHistoryAction,
} from './slices/history/action';
import {
  createLayoutSlice,
  type PrefsLayoutAction,
} from './slices/layout/action';

type PrefsAction = PrefsAppearanceAction &
  PrefsLayoutAction &
  PrefsHistoryAction;

/** 界面偏好 store：状态加全部 slice 的 action。 */
export type PrefsStore = PrefsState & PrefsAction;

export const PREFS_KEY = 'ello.prefs';
const VERSION = 1;

const createStore: StateCreator<PrefsStore> = (set) => ({
  ...initialState,
  ...flattenActions<PrefsAction>([
    createAppearanceSlice(set),
    createLayoutSlice(set),
    createHistorySlice(set),
  ]),
});

/** 持久化到 localStorage 的 `ello.prefs`（version 1）；版本不对的数据丢弃，回到缺省值。 */
export const usePrefsStore = create<PrefsStore>()(
  persist(createStore, {
    name: PREFS_KEY,
    version: VERSION,
    storage: createJSONStorage(() => localStorage),
    migrate: () => initialState,
    merge: (persisted, current) => ({ ...current, ...sanitize(persisted) }),
    partialize: ({
      theme,
      fontSize,
      sidebar,
      collapsedGroups,
      lastCwd,
      lastSession,
      recentSessions,
    }) => ({
      theme,
      fontSize,
      sidebar,
      collapsedGroups,
      lastCwd,
      lastSession,
      recentSessions,
    }),
  }),
);

/** React 之外（命令宿主、路由回退）读取偏好。 */
export const getPrefsState = () => usePrefsStore.getState();
