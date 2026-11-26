import type { PrefsStore } from '../../store';

import type { NotificationPrefs } from './initial-state';

import type { SliceCreator } from '@/store/types';

export interface PrefsNotificationsAction {
  /** 改总开关或某一类的开关。 */
  setNotification: (key: keyof NotificationPrefs, value: boolean) => void;
}

export const createNotificationsSlice: SliceCreator<
  PrefsStore,
  PrefsNotificationsAction
> = (set) => ({
  setNotification: (key, value) => {
    set((state) => ({
      notifications: { ...state.notifications, [key]: value },
    }));
  },
});
