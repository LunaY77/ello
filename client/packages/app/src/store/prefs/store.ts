import { create, type StateCreator } from 'zustand';
import { createJSONStorage, persist } from 'zustand/middleware';

import { initialState, type PrefsState } from './initial-state';
import { sanitize } from './sanitize';
import {
  createAppearanceSlice,
  type PrefsAppearanceAction,
} from './slices/appearance/action';
import {
  createComposerSlice,
  type PrefsComposerAction,
} from './slices/composer/action';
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
import {
  createTerminalSlice,
  type PrefsTerminalAction,
} from './slices/terminal/action';

type PrefsAction = PrefsAppearanceAction &
  PrefsComposerAction &
  PrefsLayoutAction &
  PrefsConnectionAction &
  PrefsNotificationsAction &
  PrefsTerminalAction;

/** 界面偏好 store：状态加全部 slice 的 action。 */
export type PrefsStore = PrefsState & PrefsAction;

export const PREFS_KEY = 'ello.prefs';
/** 改动时同步 `public/theme-boot.js` 里的版本判断。 */
const VERSION = 5;

const createStore: StateCreator<PrefsStore> = (...args) => ({
  ...initialState,
  ...createAppearanceSlice(...args),
  ...createComposerSlice(...args),
  ...createLayoutSlice(...args),
  ...createConnectionSlice(...args),
  ...createNotificationsSlice(...args),
  ...createTerminalSlice(...args),
});

/** 持久化到 localStorage 的 `ello.prefs`（version 5）；token 不在这里；v3/v4 向后兼容迁移。 */
export const usePrefsStore = create<PrefsStore>()(
  persist(createStore, {
    name: PREFS_KEY,
    version: VERSION,
    storage: createJSONStorage(() => localStorage),
    migrate: (persisted, version) =>
      version === 3 || version === 4
        ? { ...initialState, ...sanitize(persisted) }
        : initialState,
    merge: (persisted, current) => ({ ...current, ...sanitize(persisted) }),
    partialize: ({
      theme,
      locale,
      fontSize,
      composer,
      sidebar,
      rightPanel,
      lastActiveRoute,
      sidebarSort,
      pinnedBotIds,
      manualBotOrder,
      collapsedGroupIds,
      teamFolders,
      connection,
      notifications,
      terminal,
    }) => ({
      theme,
      locale,
      fontSize,
      composer,
      sidebar,
      rightPanel,
      lastActiveRoute,
      sidebarSort,
      pinnedBotIds,
      manualBotOrder,
      collapsedGroupIds,
      teamFolders,
      connection,
      notifications,
      terminal,
    }),
  }),
);

/** React 之外（快捷键、连接控制）读取偏好。 */
export const getPrefsState = () => usePrefsStore.getState();
