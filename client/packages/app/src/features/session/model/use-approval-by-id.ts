import { useQueryClient, type InfiniteData } from '@tanstack/react-query';
import { useCallback, useEffect, useState } from 'react';

import type { HeldApproval } from './steps';

import { queryKeys } from '@/features/connection';
import type { Approval, Page } from '@/lib/api';

/**
 * 精细化审批请求选择器：仅当存在等待中的 `ids` 时才订阅审批缓存变更，
 * 避免无等待审批的卡片随全局审批列表重渲染，且不会在状态切换时卸载子组件。
 */
export function useApprovalById(
  ids: readonly number[],
): (id: number) => Approval | undefined {
  const queryClient = useQueryClient();
  const [version, setVersion] = useState(0);
  const idKey = ids.join(',');

  useEffect(() => {
    if (!idKey) return;
    return queryClient.getQueryCache().subscribe((event) => {
      if (
        event.type === 'updated' &&
        Array.isArray(event.query.queryKey) &&
        event.query.queryKey[0] === 'approvals'
      ) {
        setVersion((v) => v + 1);
      }
    });
  }, [queryClient, idKey]);

  return useCallback(
    (id: number) => {
      if (!idKey || version < 0) return undefined;
      const pending = queryClient.getQueryData<Page<Approval>>(
        queryKeys.approvals('pending'),
      );
      const hit = pending?.items.find((a) => a.id === id);
      if (hit) return hit;
      const history = queryClient.getQueryData<InfiniteData<Page<Approval>>>(
        queryKeys.approvals('history'),
      );
      if (!history) return undefined;
      for (const page of history.pages) {
        const found = page.items.find((a) => a.id === id);
        if (found) return found;
      }
      return undefined;
    },
    [queryClient, idKey, version],
  );
}

export function isWaitingApproval(approval: HeldApproval | null): boolean {
  return approval?.state === 'waiting';
}
