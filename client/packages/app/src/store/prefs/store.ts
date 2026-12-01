import { create, type StateCreator } from 'zustand';
import { createJSONStorage, persist } from 'zustand/middleware';

import { initialState, type PrefsState } from './initial-state';
import { sanitize } from './sanitize';
import {
  createAppearanceSlice,
  type PrefsAppearanceAction,
} from './slices/appearance/action';
import {
  createConnectionSlice,
  type PrefsConnectionAction,
} from './slices/connection/action';
import {
  createLayoutSlice,
  type PrefsLayoutAction,
} from './slices/layout/action';
import {
  createNotificationsSlice,
  type PrefsNotificationsAction,
} from './slices/notifications/action';

type PrefsAction = PrefsAppearanceAction &
  PrefsLayoutAction &
  PrefsConnectionAction &
  PrefsNotificationsAction;

/** 界面偏好 store：状态加全部 slice 的 action。 */
export type PrefsStore = PrefsState & PrefsAction;

export const PREFS_KEY = 'ello.prefs';
/** 改动时同步 `public/theme-boot.js` 里的版本判断。 */
const VERSION = 3;

const createStore: StateCreator<PrefsStore> = (...args) => ({
  ...initialState,
  ...createAppearanceSlice(...args),
  ...createLayoutSlice(...args),
  ...createConnectionSlice(...args),
  ...createNotificationsSlice(...args),
});

/** 持久化到 localStorage 的 `ello.prefs`（version 3）；token 不在这里；版本不对的数据丢弃，回到缺省值。 */
export const usePrefsStore = create<PrefsStore>()(
  persist(createStore, {
    name: PREFS_KEY,
    version: VERSION,
    storage: createJSONStorage(() => localStorage),
    migrate: () => initialState,
    merge: (persisted, current) => ({ ...current, ...sanitize(persisted) }),
    partialize: ({
      theme,
      accent,
      locale,
      fontSize,
      sidebar,
      rightPanel,
      connection,
      notifications,
    }) => ({
      theme,
      accent,
      locale,
      fontSize,
      sidebar,
      rightPanel,
      connection,
      notifications,
    }),
  }),
);

/** React 之外（快捷键、连接控制）读取偏好。 */
export const getPrefsState = () => usePrefsStore.getState();
