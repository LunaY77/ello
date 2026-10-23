import type { SessionState } from '@ello/client';
import type { SessionSummary } from '@ello/protocol';

import type { RunStatus } from '@/components/status';
import { baseName } from '@/utils/path';

export interface SessionRowData {
  id: string;
  title: string;
  cwd: string;
  status: RunStatus;
  /** 最近活动时间（毫秒）。 */
  updatedAt: number;
}

export interface DateSection {
  label: '今天' | '昨天' | '本周' | '更早';
  rows: SessionRowData[];
}

export interface CwdGroup {
  cwd: string;
  name: string;
  count: number;
  latest: number;
  sections: DateSection[];
}

/** 已订阅会话中会话行用到的字段。 */
export interface LiveRow {
  state: SessionState['status']['state'];
  queued: number;
  title: string | null;
}

/** 列表摘要与已订阅会话的实时状态合并为一行；订阅的标题与状态优先。 */
export function rowData(
  summary: SessionSummary,
  live: LiveRow | undefined,
): SessionRowData {
  const title = (live?.title ?? summary.title ?? '').trim();
  let status: RunStatus;
  if (live && live.state !== 'idle') status = 'running';
  else if (live?.queued) status = 'queued';
  else status = fromRunStatus(summary.run_status);
  return {
    id: summary.id,
    title: title || '新会话',
    cwd: summary.cwd,
    status,
    updatedAt: Date.parse(summary.updated_at) || 0,
  };
}

function fromRunStatus(status: SessionSummary['run_status']): RunStatus {
  if (status === 'running') return 'running';
  if (status === 'failed') return 'failed';
  if (status === 'interrupted' || status === 'cancelled') return 'interrupted';
  return 'idle';
}

/** 本地日期分段：今天、昨天、本周（7 天内）、更早；空的不出现。 */
export function dateLabel(time: number, now: number): DateSection['label'] {
  const today = new Date(now);
  today.setHours(0, 0, 0, 0);
  const start = today.getTime();
  if (time >= start) return '今天';
  if (time >= start - 86_400_000) return '昨天';
  if (time >= start - 6 * 86_400_000) return '本周';
  return '更早';
}

const ORDER: DateSection['label'][] = ['今天', '昨天', '本周', '更早'];

/** 按执行目录分组（组按组内最近活动倒序），组内按日期分段、行按活动时间倒序。 */
export function groupSessions(
  rows: readonly SessionRowData[],
  now: number,
): CwdGroup[] {
  const byCwd = new Map<string, SessionRowData[]>();
  for (const row of rows) {
    const list = byCwd.get(row.cwd) ?? [];
    list.push(row);
    byCwd.set(row.cwd, list);
  }
  const groups: CwdGroup[] = [];
  for (const [cwd, list] of byCwd) {
    list.sort((a, b) => b.updatedAt - a.updatedAt);
    const sections = new Map<DateSection['label'], SessionRowData[]>();
    for (const row of list) {
      const label = dateLabel(row.updatedAt, now);
      sections.set(label, [...(sections.get(label) ?? []), row]);
    }
    groups.push({
      cwd,
      name: baseName(cwd),
      count: list.length,
      latest: list[0]?.updatedAt ?? 0,
      sections: ORDER.filter((label) => sections.has(label)).map((label) => ({
        label,
        rows: sections.get(label)!,
      })),
    });
  }
  return groups.sort((a, b) => b.latest - a.latest);
}
