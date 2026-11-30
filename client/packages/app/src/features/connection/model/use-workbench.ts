import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useCallback } from 'react';

import { useShell } from './context';
import { queryKeys } from './query-keys';

import type { WorkbenchSnapshot } from '@/lib/api';

/** 读取工作台全量聚合视图（Bots、项目、会话元数据、批注、待办、工作流、连接器、工作区文件与 Diff）。 */
export function useWorkbench() {
  const shell = useShell();
  const queryClient = useQueryClient();

  const query = useQuery<WorkbenchSnapshot>({
    queryKey: queryKeys.workbench(),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('未连接');
      return shell.api.workbench(signal);
    },
    enabled: shell !== null,
  });

  const refresh = useCallback(async () => {
    await queryClient.invalidateQueries({ queryKey: queryKeys.workbench() });
    await queryClient.invalidateQueries({ queryKey: ['sessions'] });
  }, [queryClient]);

  return {
    data: query.data ?? null,
    isLoading: query.isLoading,
    error: query.error ?? null,
    refetch: query.refetch,
    refresh,
  };
}
