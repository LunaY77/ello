import type { ClientState } from '@ello/client';

import type { LiveRow } from './groups';

/** 已订阅会话中会话行用到的字段拼成的字符串：selector 只在这些字段变化时返回新值，流式更新不让侧栏重渲染。 */
export function liveRowsKey(state: ClientState | undefined): string {
  if (!state) return '';
  return Object.values(state.sessions)
    .map((session) =>
      [
        session.sessionId,
        session.status.state,
        session.queue.length,
        session.params.title ?? '',
      ].join('\t'),
    )
    .join('\n');
}

export function parseLiveRows(key: string): Map<string, LiveRow> {
  const rows = new Map<string, LiveRow>();
  for (const line of key ? key.split('\n') : []) {
    const [id, state, queued, title] = line.split('\t');
    rows.set(id!, {
      state: state as LiveRow['state'],
      queued: Number(queued),
      title: title || null,
    });
  }
  return rows;
}
