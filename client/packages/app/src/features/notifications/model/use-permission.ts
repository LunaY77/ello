import { useCallback, useEffect, useState } from 'react';

import { useNotificationSink } from './context';

import type { NotificationPermission } from '@/lib/notify';

/** 系统现在允不允许通知；`ask` 向系统请求一次。读到之前是 null。 */
export function useNotificationPermission() {
  const sink = useNotificationSink();
  const [permission, setPermission] = useState<NotificationPermission | null>(
    null,
  );
  useEffect(() => {
    let live = true;
    const read = () => {
      void sink.permission().then((value) => {
        if (live) setPermission(value);
      });
    };
    read();
    // 用户去系统设置里改完回到 App 时重新读。
    window.addEventListener('focus', read);
    return () => {
      live = false;
      window.removeEventListener('focus', read);
    };
  }, [sink]);
  const ask = useCallback(async () => {
    setPermission(await sink.request());
  }, [sink]);
  return { permission, ask };
}
