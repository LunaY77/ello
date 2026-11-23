import type { PrefsStore } from '../../store';

import type { NotificationPrefs } from './initial-state';

import type { StoreSetter } from '@/store/types';

export class PrefsNotificationsActionImpl {
  readonly #set: StoreSetter<PrefsStore>;

  constructor(set: StoreSetter<PrefsStore>) {
    this.#set = set;
  }

  /** 改总开关或某一类的开关。 */
  setNotification = (key: keyof NotificationPrefs, value: boolean): void => {
    this.#set((state) => ({
      notifications: { ...state.notifications, [key]: value },
    }));
  };
}

export type PrefsNotificationsAction = Pick<
  PrefsNotificationsActionImpl,
  keyof PrefsNotificationsActionImpl
>;

export const createNotificationsSlice = (set: StoreSetter<PrefsStore>) =>
  new PrefsNotificationsActionImpl(set);
