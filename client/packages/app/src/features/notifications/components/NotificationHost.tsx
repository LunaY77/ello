import { useEffect } from 'react';

import { useNotificationSink } from '../model/context';
import { Notifier, type NotifyTarget } from '../model/notifier';

import { paths } from '@/config/paths';
import { useShell } from '@/features/connection';
import { navigate } from '@/lib/navigation';
import { navigateActivity } from '@/lib/navigation';
import { windowInForeground } from '@/lib/notify';
import { getPrefsState } from '@/store/prefs';
import { getShellState, useShellStore } from '@/store/shell';
import { getUiState } from '@/store/ui';

function open(target: NotifyTarget): void {
  switch (target.kind) {
    case 'session':
      // 设置、快捷键等浮层会盖住会话，先关掉再跳。
      getUiState().openDialog(null);
      navigate(target.id);
      return;
    case 'messages':
      getUiState().openDialog(null);
      navigateActivity('messages');
      return;
    case 'status':
      getUiState().openSettings('status');
      return;
    case 'approvals':
      getUiState().openDialog(null);
      location.hash = paths.approvals.getHref();
  }
}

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
      open,
    });
    notifier.start();
    return () => notifier.stop();
  }, [shell, sink, isForeground]);
  return null;
}
