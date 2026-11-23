import type { RunStatus } from '@/components/status';
import type { Session } from '@/lib/api';
import { timerDisplayName } from '@/utils/timer-name';

/** 会话行的状态点：在跑、上次失败、上次被打断；其余不显示。 */
export function rowStatus(session: Session): RunStatus {
  if (session.running_run_id !== null) return 'running';
  if (session.last_run_status === 'failed') return 'failed';
  if (session.last_run_status === 'interrupted') return 'interrupted';
  return 'idle';
}

export function rowTitle(session: Session): string {
  return session.title?.trim() || '新会话';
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

/** 一个日程产生的会话：侧栏里折成一组，标题是日程名，右侧是最近一次的时间。 */
export interface ScheduleGroup {
  timerId: number;
  name: string;
  sessions: Session[];
  /** 组内最近的 `updated_at`。 */
  latest: string;
}

/**
 * 日程产生的、不在运行的会话按日程归组，最近有动静的组在前；`systemTimers` 是系统日程的编号（用来显示中文名）。正在运行的会话留在“运行中”，
 * 不在这里出现。
 */
export function buildScheduleGroups(
  sessions: readonly Session[],
  systemTimers: ReadonlySet<number>,
): ScheduleGroup[] {
  const groups = new Map<number, ScheduleGroup>();
  for (const session of sessions) {
    if (session.timer_id === null || session.running_run_id !== null) continue;
    const group = groups.get(session.timer_id) ?? {
      timerId: session.timer_id,
      name:
        timerDisplayName(
          session.timer_name,
          systemTimers.has(session.timer_id),
        ) ?? '日程',
      sessions: [],
      latest: session.updated_at,
    };
    group.sessions.push(session);
    if (session.updated_at > group.latest) group.latest = session.updated_at;
    groups.set(session.timer_id, group);
  }
  return [...groups.values()].sort((a, b) =>
    a.latest === b.latest
      ? b.timerId - a.timerId
      : a.latest < b.latest
        ? 1
        : -1,
  );
}

/**
 * 会话 -> 段：正在运行的单独一段，其余按日期；空段不出现。日程产生的会话不在这里（见
 * `buildScheduleGroups`），除非它正在运行。
 */
export function buildSections(
  sessions: readonly Session[],
  now: number,
): Section[] {
  const running: Session[] = [];
  const byDate = new Map<DateLabel, Session[]>();
  for (const session of sessions) {
    if (session.running_run_id !== null) {
      running.push(session);
      continue;
    }
    if (session.timer_id !== null) continue;
    const label = dateLabel(Date.parse(session.updated_at) || 0, now);
    const list = byDate.get(label) ?? [];
    list.push(session);
    byDate.set(label, list);
  }
  const sections: Section[] = [];
  if (running.length)
    sections.push({
      key: 'running',
      label: '运行中',
      kind: 'running',
      sessions: running,
    });
  for (const label of ORDER) {
    const list = byDate.get(label);
    if (list)
      sections.push({
        key: `date:${label}`,
        label,
        kind: 'date',
        sessions: list,
      });
  }
  return sections;
}
