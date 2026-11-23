import { createContext, useContext } from 'react';

import { systemNotificationSink, type NotificationSink } from '@/lib/notify';

/** 通知的出口；缺省是真实的系统通知，测试里换成假的。 */
export const NotificationSinkContext = createContext<NotificationSink | null>(
  null,
);

export function useNotificationSink(): NotificationSink {
  return useContext(NotificationSinkContext) ?? systemNotificationSink();
}
