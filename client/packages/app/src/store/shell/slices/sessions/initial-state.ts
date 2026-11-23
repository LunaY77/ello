import type { Session } from '@/lib/api';
import type { ErrorView } from '@/lib/errors';

/**
 * 一个会话列表：一次 `GET /v1/sessions` 查询的已加载部分。只存 ID，会话对象在 `sessions` 里，
 * 同一个会话出现在几个列表里时只有一份。
 */
export interface SessionList {
  ids: readonly string[];
  nextCursor: string | null;
  status: 'loading' | 'ready' | 'error';
  error: ErrorView | null;
  loadingMore: boolean;
}

/** 会话对象，以及按查询区分的列表。列表的 key 由 `listKey` 从查询条件生成。 */
export interface ShellSessionsState {
  sessions: Record<string, Session>;
  lists: Record<string, SessionList>;
}

export const EMPTY_LIST: SessionList = {
  ids: [],
  nextCursor: null,
  status: 'loading',
  error: null,
  loadingMore: false,
};

export const initialSessionsState: ShellSessionsState = {
  sessions: {},
  lists: {},
};

/** 顶层门面会话的列表（`parent=root`）。 */
export const ROOT_LIST = 'parent=root';

/** 列表的查询条件：某个父会话的子会话（`parent`），或某个日程产生的会话（`timer`）。 */
export type ListQuery = { parent: 'root' | string } | { timer: number };

export function listKey(query: ListQuery): string {
  return 'timer' in query ? `timer=${query.timer}` : `parent=${query.parent}`;
}

/** 列表 key 对应的查询条件。 */
export function queryOfKey(key: string): ListQuery {
  if (key.startsWith('timer=')) return { timer: Number(key.slice(6)) };
  return { parent: key.startsWith('parent=') ? key.slice(7) : 'root' };
}

/** 一个会话是否属于某个列表：同一份判断用于把新出现、变了的会话放进已加载的列表。 */
export function belongsTo(key: string, session: Session): boolean {
  const query = queryOfKey(key);
  if ('timer' in query) return session.timer_id === query.timer;
  if (query.parent === 'root') return session.parent_id === null;
  return session.parent_id === query.parent;
}

/** 列表顺序：`updated_at` 倒序，相同时按 ID 倒序（与外壳一致）。 */
export function compareSessions(a: Session, b: Session): number {
  if (a.updated_at !== b.updated_at)
    return a.updated_at < b.updated_at ? 1 : -1;
  return a.id < b.id ? 1 : a.id > b.id ? -1 : 0;
}
