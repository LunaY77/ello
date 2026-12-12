import { useQueryClient } from '@tanstack/react-query';
import { useEffect } from 'react';

import type { RecordsPage } from '@/lib/api';

/** 记录每个 `(sessionId:worktreeId)` 已触发过树缓存失效的最高 `run.ended` 序号，防止多处订阅重复刷新。 */
const lastInvalidatedRunEndedSeq = new Map<string, number>();

function findMaxRunEndedSeq(page: RecordsPage | undefined): number {
  let maxSeq = 0;
  for (const rec of page?.records ?? []) {
    if (rec.kind === 'run.ended' && typeof rec.seq === 'number') {
      if (rec.seq > maxSeq) maxSeq = rec.seq;
    }
  }
  return maxSeq;
}

/**
 * 订阅指定会话的 transcript 缓存：一旦新增 `run.ended` 记录，立即失效当前绑定 Worktree 的目录树缓存
 * （`['worktree', worktreeId, 'tree']`），确保 AI 新建的文件在点击正文文件芯片前即完成刷新。
 */
export function useRunEndedTreeInvalidation(
  sessionId: string | null | undefined,
  worktreeId: string | null | undefined,
): void {
  const queryClient = useQueryClient();

  useEffect(() => {
    if (!sessionId || !worktreeId) return;
    const dedupeKey = `${sessionId}:${worktreeId}`;
    const transcriptKey = ['transcript', sessionId] as const;

    // 首次挂载先记录当前已有的最高 run.ended seq，避免历史消息挂载瞬间无谓刷新
    const initialPage = queryClient.getQueryData<RecordsPage>(transcriptKey);
    const initialSeq = findMaxRunEndedSeq(initialPage);
    if (!lastInvalidatedRunEndedSeq.has(dedupeKey)) {
      lastInvalidatedRunEndedSeq.set(dedupeKey, initialSeq);
    }

    const unsubscribe = queryClient.getQueryCache().subscribe((event) => {
      if (event.type !== 'updated') return;
      const key = event.query.queryKey as readonly unknown[];
      if (key[0] !== 'transcript' || key[1] !== sessionId) return;
      const page = event.query.state.data as RecordsPage | undefined;
      const maxSeq = findMaxRunEndedSeq(page);
      const prevSeq = lastInvalidatedRunEndedSeq.get(dedupeKey) ?? 0;
      if (maxSeq > prevSeq) {
        lastInvalidatedRunEndedSeq.set(dedupeKey, maxSeq);
        void queryClient.invalidateQueries({
          queryKey: ['worktree', worktreeId, 'tree'],
          refetchType: 'all',
        });
      }
    });

    return () => {
      unsubscribe();
    };
  }, [queryClient, sessionId, worktreeId]);
}
