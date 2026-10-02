import type { Result, SessionChanged } from '@ello/protocol';
import type { SessionFilter, SessionListState } from './types.js';

export const initialSessionList: SessionListState = { filter: null, items: [], nextCursor: null, loading: false, error: null };

/** 一页列表：first 为真时替换（loadSessions），否则追加并按 id 去重（loadMoreSessions）。 */
export function applySessionPage(
  state: SessionListState,
  filter: SessionFilter,
  page: Result<'session.list'>,
  first: boolean,
): SessionListState {
  const items = first ? page.items : dedupe([...state.items, ...page.items]);
  return { filter, items, nextCursor: page.next_cursor, loading: false, error: null };
}

/** session.changed：按 filter 插入、替换或移除，并按 updated_at 降序重排。filter 为 null 时忽略。 */
export function applySessionChanged(state: SessionListState, change: SessionChanged): SessionListState {
  const { filter } = state;
  if (filter === null) return state;
  const rest = state.items.filter((item) => item.id !== change.session_id);
  const summary = change.summary;
  if (summary === null || (filter.cwd !== undefined && summary.cwd !== filter.cwd) || (filter.agent !== undefined && summary.agent !== filter.agent)) {
    return rest.length === state.items.length ? state : { ...state, items: rest };
  }
  const items = [...rest, summary].sort((a, b) => (a.updated_at < b.updated_at ? 1 : a.updated_at > b.updated_at ? -1 : 0));
  return { ...state, items };
}

function dedupe<T extends { id: string }>(items: readonly T[]): T[] {
  const seen = new Set<string>();
  return items.filter((item) => (seen.has(item.id) ? false : (seen.add(item.id), true)));
}
