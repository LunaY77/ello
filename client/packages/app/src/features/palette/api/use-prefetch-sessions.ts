import { useEffect } from 'react';

import { type ConnectionEntry } from '@/features/connection';
import { useConnections } from '@/store/connections';

const PREFETCH_TARGET = 200;

type Idle = (callback: () => void) => number;
const idle: Idle =
  typeof requestIdleCallback === 'function'
    ? (callback) => requestIdleCallback(callback)
    : (callback) => setTimeout(callback, 50) as never;

/** 连接建立后在空闲时间把每个连接的会话补读到 200 条（50 条一页）；面板打开时继续。 */
export function usePrefetchSessions(
  entries: readonly ConnectionEntry[],
  open: boolean,
): void {
  const progress = useConnections((views) =>
    entries
      .map((entry) => {
        const view = views[entry.id];
        return `${entry.id}:${view?.connection.status}:${view?.sessionList.items.length ?? 0}:${view?.sessionList.nextCursor ?? ''}:${view?.sessionList.loading}`;
      })
      .join('|'),
  );
  useEffect(() => {
    const handles: number[] = [];
    for (const entry of entries) {
      const state = entry.client.getSnapshot();
      const list = state.sessionList;
      if (
        state.connection.status !== 'connected' ||
        list.loading ||
        !list.nextCursor
      )
        continue;
      if (list.items.length >= PREFETCH_TARGET) continue;
      handles.push(
        idle(() => entry.client.loadMoreSessions().catch(() => undefined)),
      );
    }
    return () => {
      for (const handle of handles)
        (typeof cancelIdleCallback === 'function'
          ? cancelIdleCallback
          : clearTimeout)(handle);
    };
  }, [entries, progress, open]);
}
