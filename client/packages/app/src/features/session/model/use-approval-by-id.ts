import { useQueryClient, type InfiniteData } from '@tanstack/react-query';
import { useCallback, useEffect, useState } from 'react';

import type { HeldApproval } from './steps';

import type { InboxItem, InboxListResponse } from '@/lib/api';

/**
 * 精细化审批/收件箱选择器：仅当存在等待中的 `ids` 时才订阅 `inbox` 缓存变更，
 * 避免无等待审批的卡片随全局列表重渲染，且不会在状态切换时卸载子组件。
 */
export function useApprovalById(
  ids: readonly string[],
): (id: string) => InboxItem | undefined {
  const queryClient = useQueryClient();
  const [version, setVersion] = useState(0);
  const idKey = ids.join(',');

  useEffect(() => {
    if (!idKey) return;
    return queryClient.getQueryCache().subscribe((event) => {
      if (
        event.type === 'updated' &&
        Array.isArray(event.query.queryKey) &&
        event.query.queryKey[0] === 'inbox'
      ) {
        setVersion((v) => v + 1);
      }
    });
  }, [queryClient, idKey]);

  return useCallback(
    (id: string) => {
      if (!idKey || version < 0) return undefined;
      const queries = queryClient.getQueriesData<
        InfiniteData<InboxListResponse> | InboxListResponse
      >({
        queryKey: ['inbox'],
      });
      for (const [, data] of queries) {
        if (!data) continue;
        if ('pages' in data && Array.isArray(data.pages)) {
          for (const page of data.pages) {
            const hit = page.items.find((item) => item.id === id);
            if (hit) return hit;
          }
        } else if ('items' in data && Array.isArray(data.items)) {
          const hit = data.items.find((item) => item.id === id);
          if (hit) return hit;
        }
      }
      return undefined;
    },
    [queryClient, idKey, version],
  );
}

export function isWaitingApproval(approval: HeldApproval | null): boolean {
  return approval?.state === 'waiting';
}
