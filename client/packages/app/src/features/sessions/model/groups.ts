import type { RunStatus } from '@/components/status';
import type { Session } from '@/lib/api';

/** 会话行的状态点：依据 v2 `active_run` 显示运行中状态。 */
export function rowStatus(session: Session): RunStatus {
  if (session.active_run) {
    if (session.active_run.status === 'failed') return 'failed';
    if (session.active_run.status === 'cancelled') return 'interrupted';
    if (
      session.active_run.status === 'running' ||
      session.active_run.status === 'queued' ||
      session.active_run.status === 'waiting_for_user' ||
      session.active_run.status === 'waiting_for_peer'
    ) {
      return 'running';
    }
  }
  return 'idle';
}

export function rowTitle(session: Session): string {
  return session.title.trim() || '新会话';
}

export type DateLabel = '今天' | '昨天' | '本周' | '更早';

/**
 * 列表里的一段。`running` 段放在最前（谁在跑），之后按最近活动分日期段。
 * 段里的会话保持列表接口给的顺序（`updated_at` 倒序）。
 */
export interface Section {
  key: string;
  label: string;
  kind: 'running' | 'date';
  sessions: Session[];
}

/** 本地日期分段：今天、昨天、本周（7 天内）、更早。 */
export function dateLabel(time: number, now: number): DateLabel {
  const today = new Date(now);
  today.setHours(0, 0, 0, 0);
  const start = today.getTime();
  if (time >= start) return '今天';
  if (time >= start - 86_400_000) return '昨天';
  if (time >= start - 6 * 86_400_000) return '本周';
  return '更早';
}

const ORDER: DateLabel[] = ['今天', '昨天', '本周', '更早'];

/** 会话 -> 段：正在运行的单独一段，其余按日期；空段不出现。 */
export function buildSections(
  sessions: readonly Session[],
  now: number,
): Section[] {
  const running: Session[] = [];
  const byDate = new Map<DateLabel, Session[]>();
  for (const session of sessions) {
    if (rowStatus(session) === 'running') {
      running.push(session);
      continue;
    }
    const label = dateLabel(Date.parse(session.updated_at) || 0, now);
    const list = byDate.get(label) ?? [];
    list.push(session);
    byDate.set(label, list);
  }
  const sections: Section[] = [];
  if (running.length) {
    sections.push({
      key: 'running',
      label: '运行中',
      kind: 'running',
      sessions: running,
    });
  }
  for (const label of ORDER) {
    const list = byDate.get(label);
    if (list) {
      sections.push({
        key: `date:${label}`,
        label,
        kind: 'date',
        sessions: list,
      });
    }
  }
  return sections;
}
