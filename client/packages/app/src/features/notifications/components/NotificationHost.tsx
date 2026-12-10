import { useEffect, useRef, type RefObject } from 'react';
import { useInRouterContext, useNavigate } from 'react-router';

import { useNotificationSink } from '../model/context';
import { Notifier } from '../model/notifier';
import { openNotifyTarget } from '../model/open-target';

import { useShell } from '@/features/connection';
import { windowInForeground } from '@/lib/notify';
import { getConnectionState, subscribeConnection } from '@/store/connection';
import { getPrefsState } from '@/store/prefs';

type NavigateTo = (to: string) => void;

function RouterNavigateBridge({
  navigateRef,
}: {
  navigateRef: RefObject<NavigateTo | null>;
}) {
  const navigate = useNavigate();
  useEffect(() => {
    navigateRef.current = (to) => {
      void navigate(to);
    };
    return () => {
      navigateRef.current = null;
    };
  }, [navigate, navigateRef]);
  return null;
}

/** 不画任何东西：连上服务后启动 Notifier，在窗口不在前台时发系统通知。 */
export function NotificationHost({
  isForeground = windowInForeground,
}: {
  /** 测试里换掉“窗口在不在前台”的判断。 */
  isForeground?: () => boolean;
}) {
  const shell = useShell();
  const sink = useNotificationSink();
  const inRouter = useInRouterContext();
  const navigateRef = useRef<NavigateTo | null>(null);
  useEffect(() => {
    if (!shell) return;
    const notifier = new Notifier({
      shell,
      sink,
      isForeground,
      prefs: () => getPrefsState().notifications,
      health: {
        current: () => getConnectionState().connection.health,
        subscribe: (listener) =>
          subscribeConnection((state, previous) => {
            if (state.connection.health !== previous.connection.health)
              listener(state.connection.health);
          }),
      },
      open: (target) => {
        openNotifyTarget(target, navigateRef.current ?? undefined);
      },
    });
    notifier.start();
    return () => {
      notifier.stop();
    };
  }, [shell, sink, isForeground]);
  return inRouter ? <RouterNavigateBridge navigateRef={navigateRef} /> : null;
}
