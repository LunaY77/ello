import { useQueries } from '@tanstack/react-query';
import { useMemo } from 'react';

import { queryKeys, useShell } from '@/features/connection';
import type { Session } from '@/lib/api';

/**
 * 按会话 ID 列表去重并批量确保会话详情已加载到缓存，返回 `id -> Session` 映射。
 */
export function useEnsureSessions(
  ids: readonly (string | null | undefined)[],
): Map<string, Session> {
  const shell = useShell();
  const uniqueIds = useMemo(() => {
    const set = new Set<string>();
    for (const id of ids) {
      if (id) set.add(id);
    }
    return [...set].sort();
  }, [ids]);

  const queries = useQueries({
    queries: uniqueIds.map((id) => ({
      queryKey: queryKeys.session(id),
      queryFn: ({ signal }: { signal: AbortSignal }) => {
        if (!shell) throw new Error('未连接');
        return shell.api.getSession(id, signal);
      },
      enabled: shell !== null,
    })),
  });

  return useMemo(() => {
    const map = new Map<string, Session>();
    for (let i = 0; i < uniqueIds.length; i += 1) {
      const id = uniqueIds[i];
      const data = queries[i]?.data;
      if (id && data) map.set(id, data);
    }
    return map;
  }, [uniqueIds, queries]);
}
