/** 系统通知的四类，各有一个开关。 */
export const NOTIFICATION_KINDS = [
  'proactive',
  'answer',
  'degraded',
  'approval',
] as const;
export type NotificationKind = (typeof NOTIFICATION_KINDS)[number];

export type NotificationPreset = 'all' | 'mentions' | 'p0-only' | 'custom';

export interface NotificationDndSchedule {
  enabled: boolean;
  start: string;
  end: string;
}

export interface NotificationDnd {
  enabled: boolean;
  untilIso: string | null;
  allowP0Bypass: boolean;
  schedule: NotificationDndSchedule;
}

export interface NotificationTiers {
  p0: boolean;
  p1: boolean;
  p2: boolean;
}

/** 通知偏好：总开关、四类开关、免打扰 DND（含 P0 穿透与定时）、预设档位、分级开关与静音分组。 */
export interface NotificationPrefs {
  enabled: boolean;
  proactive: boolean;
  answer: boolean;
  degraded: boolean;
  approval: boolean;
  dnd: NotificationDnd;
  preset: NotificationPreset;
  tiers: NotificationTiers;
  mutedFolderIds: string[];
}

export type NotificationToggleKey = 'enabled' | NotificationKind;

export interface PrefsNotificationsState {
  notifications: NotificationPrefs;
}

export const initialNotificationsState: PrefsNotificationsState = {
  notifications: {
    enabled: true,
    proactive: true,
    answer: true,
    degraded: true,
    approval: true,
    dnd: {
      enabled: false,
      untilIso: null,
      allowP0Bypass: true,
      schedule: {
        enabled: false,
        start: '22:00',
        end: '08:00',
      },
    },
    preset: 'all',
    tiers: {
      p0: true,
      p1: true,
      p2: true,
    },
    mutedFolderIds: [],
  },
};
