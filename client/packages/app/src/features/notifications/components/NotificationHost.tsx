import { useEffect } from 'react';

import { useNotificationSink } from '../model/context';
import { Notifier } from '../model/notifier';
import { openNotifyTarget } from '../model/open-target';

import { useShell } from '@/features/connection';
import { windowInForeground } from '@/lib/notify';
import { getPrefsState } from '@/store/prefs';
import { getShellState, useShellStore } from '@/store/shell';

/** 不画任何东西：连上外壳后启动 Notifier，在窗口不在前台时发系统通知。 */
export function NotificationHost({
  isForeground = windowInForeground,
}: {
  /** 测试里换掉“窗口在不在前台”的判断。 */
  isForeground?: () => boolean;
}) {
  const shell = useShell();
  const sink = useNotificationSink();
  useEffect(() => {
    if (!shell) return;
    const notifier = new Notifier({
      shell,
      sink,
      isForeground,
      prefs: () => getPrefsState().notifications,
      health: {
        current: () => getShellState().connection.health,
        subscribe: (listener) =>
          useShellStore.subscribe((state, previous) => {
            if (state.connection.health !== previous.connection.health)
              listener(state.connection.health);
          }),
      },
      open: openNotifyTarget,
    });
    notifier.start();
    return () => {
      notifier.stop();
    };
  }, [shell, sink, isForeground]);
  return null;
}
