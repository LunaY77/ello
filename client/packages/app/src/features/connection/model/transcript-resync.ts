import type { QueryClient } from '@tanstack/react-query';

/**
 * 跟踪需要执行全量基线对齐（跳过 `after_seq` 增量拉取）的会话 Transcript。
 *
 * 按 `QueryClient` 弱引用隔离，切主机销毁旧 `QueryClient` 时自动随 GC 释放；
 * 每个会话记录单调递增的 resync 纪元号，防止全量拉取在途期间再次收到 `resync_required` 时
 * 被旧请求完成回调误清标记。
 */
const resyncEpochByClient = new WeakMap<QueryClient, Map<string, number>>();

function getOrCreateEpochMap(queryClient: QueryClient): Map<string, number> {
  let map = resyncEpochByClient.get(queryClient);
  if (!map) {
    map = new Map<string, number>();
    resyncEpochByClient.set(queryClient, map);
  }
  return map;
}

/** 标记指定会话的下一次 Transcript 拉取必须全量重置基线，禁止继续沿用旧 `last_seq` 增量追平。 */
export function markTranscriptFullResync(
  queryClient: QueryClient,
  sessionId: string,
): number {
  const map = getOrCreateEpochMap(queryClient);
  const next = (map.get(sessionId) ?? 0) + 1;
  map.set(sessionId, next);
  return next;
}

/** 标记当前 `QueryClient` 下全部已缓存 Transcript 查询在下一次拉取时全量重置基线。 */
export function markAllTranscriptsFullResync(queryClient: QueryClient): void {
  for (const query of queryClient.getQueryCache().findAll()) {
    const key = query.queryKey;
    if (
      key.length === 2 &&
      key[0] === 'transcript' &&
      typeof key[1] === 'string'
    ) {
      markTranscriptFullResync(queryClient, key[1]);
    }
  }
}

/** 读取指定会话当前的 resync 纪元号（`0` 表示无需全量重置，允许常规增量追平）。 */
export function getTranscriptResyncEpoch(
  queryClient: QueryClient,
  sessionId: string,
): number {
  return resyncEpochByClient.get(queryClient)?.get(sessionId) ?? 0;
}

/**
 * 在全量基线拉取成功后清除对应纪元的重同步标记。
 * 若请求期间又有新的 `resync_required` 推高了纪元号，则保留新标记以确保下一次继续全量对齐。
 */
export function clearTranscriptFullResync(
  queryClient: QueryClient,
  sessionId: string,
  expectedEpoch: number,
): void {
  const map = resyncEpochByClient.get(queryClient);
  if (!map || map.get(sessionId) !== expectedEpoch) return;
  map.delete(sessionId);
  if (map.size === 0) {
    resyncEpochByClient.delete(queryClient);
  }
}
