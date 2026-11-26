import { useQuery } from '@tanstack/react-query';
import { useMemo } from 'react';

import { useShell } from './context';
import { queryKeys } from './query-keys';

/**
 * 系统日程的编号集合；优先由 `Session.is_system_timer` 判断，此 hook 为兼容兜底。
 */
export function useSystemTimerIds(): ReadonlySet<number> {
  const shell = useShell();
  const query = useQuery({
    queryKey: queryKeys.timers({ status: 'active,paused' }),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('未连接');
      return shell.api.listTimers(
        { status: 'active,paused', limit: 200 },
        signal,
      );
    },
    enabled: shell !== null,
  });

  return useMemo(() => {
    const items = query.data?.items ?? [];
    return new Set(
      items.filter((timer) => timer.created_by === 'system').map((t) => t.id),
    );
  }, [query.data?.items]);
}
