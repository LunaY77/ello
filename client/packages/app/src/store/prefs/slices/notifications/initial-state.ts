/** 系统通知的四类，各有一个开关。 */
export const NOTIFICATION_KINDS = [
  'proactive',
  'answer',
  'degraded',
  'approval',
] as const;
export type NotificationKind = (typeof NOTIFICATION_KINDS)[number];

/** 通知偏好：总开关加四类各一个开关，存在本机，缺省全开。 */
export interface NotificationPrefs {
  enabled: boolean;
  proactive: boolean;
  answer: boolean;
  degraded: boolean;
  approval: boolean;
}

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
  },
};
