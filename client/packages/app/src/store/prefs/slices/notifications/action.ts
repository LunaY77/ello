import type { PrefsStore } from '../../store';

import type {
  NotificationDnd,
  NotificationPreset,
  NotificationTiers,
  NotificationToggleKey,
} from './initial-state';

import type { SliceCreator } from '@/store/types';

export interface PrefsNotificationsAction {
  /** 改总开关或某一类的开关。 */
  setNotification: (key: NotificationToggleKey, value: boolean) => void;
  setDnd: (patch: Partial<NotificationDnd>) => void;
  setNotificationPreset: (preset: NotificationPreset) => void;
  setNotificationTier: (tier: keyof NotificationTiers, value: boolean) => void;
  setMutedFolderIds: (ids: string[]) => void;
  toggleMutedFolder: (folderId: string) => void;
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
  setDnd: (patch) => {
    set((state) => ({
      notifications: {
        ...state.notifications,
        dnd: {
          ...state.notifications.dnd,
          ...patch,
          schedule: patch.schedule
            ? { ...state.notifications.dnd.schedule, ...patch.schedule }
            : state.notifications.dnd.schedule,
        },
      },
    }));
  },
  setNotificationPreset: (preset) => {
    set((state) => ({
      notifications: { ...state.notifications, preset },
    }));
  },
  setNotificationTier: (tier, value) => {
    set((state) => ({
      notifications: {
        ...state.notifications,
        tiers: { ...state.notifications.tiers, [tier]: value },
      },
    }));
  },
  setMutedFolderIds: (mutedFolderIds) => {
    set((state) => ({
      notifications: { ...state.notifications, mutedFolderIds },
    }));
  },
  toggleMutedFolder: (folderId) => {
    set((state) => {
      const current = state.notifications.mutedFolderIds;
      const exists = current.includes(folderId);
      return {
        notifications: {
          ...state.notifications,
          mutedFolderIds: exists
            ? current.filter((id) => id !== folderId)
            : [...current, folderId],
        },
      };
    });
  },
});
