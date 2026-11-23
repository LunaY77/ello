import { useMemo } from 'react';

import { shellSelectors, useShellStore } from '@/store/shell';

/**
 * 系统日程的编号。会话对象只带 `timer_id` 和 `timer_name`，不带 `created_by`，
 * 所以由定时器列表（`GET /v1/timers` 的 `created_by`）告诉我们哪些日程是系统建的；
 * 列表还没读到时是空集，名字照外壳给的显示。
 */
export function useSystemTimerIds(): ReadonlySet<number> {
  const timers = useShellStore(shellSelectors.activity('timers')).items;
  return useMemo(
    () =>
      new Set(
        timers
          .filter((timer) => timer.created_by === 'system')
          .map((t) => t.id),
      ),
    [timers],
  );
}
