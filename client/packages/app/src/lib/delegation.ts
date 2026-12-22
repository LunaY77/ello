import type { Session } from '@/lib/api';
import type { Locale } from '@/lib/i18n';

/**
 * 分派出去的任务（子会话）现在怎样：在跑、排队、等待开始，或最近一次执行的结果。
 */
export type ChildStatus =
  | 'running'
  | 'waiting_for_user'
  | 'queued'
  | 'waiting'
  | 'completed'
  | 'failed'
  | 'cancelled'
  | 'interrupted';

const CHILD_STATUS_TEXT: Record<ChildStatus, string> = {
  running: '运行中',
  waiting_for_user: '等待确认',
  queued: '排队中',
  waiting: '等待开始',
  completed: '完成',
  failed: '失败',
  cancelled: '已取消',
  interrupted: '被打断',
};

const CHILD_STATUS_TEXT_EN: Record<ChildStatus, string> = {
  running: 'Running',
  waiting_for_user: 'Needs you',
  queued: 'Queued',
  waiting: 'Waiting',
  completed: 'Done',
  failed: 'Failed',
  cancelled: 'Cancelled',
  interrupted: 'Interrupted',
};

/** 双语子会话状态文案。 */
export function childStatusText(
  status: ChildStatus,
  locale: Locale = 'zh-CN',
): string {
  return locale === 'en'
    ? CHILD_STATUS_TEXT_EN[status]
    : CHILD_STATUS_TEXT[status];
}

/** 回执的状态（`delegation.done` 的 `status`）-> 状态；未知的当作完成。 */
export function doneStatus(status: string): ChildStatus {
  return status === 'completed' ||
    status === 'failed' ||
    status === 'cancelled' ||
    status === 'interrupted'
    ? status
    : 'completed';
}

/**
 * 子会话对象 -> 状态（基于 `session.active_run`）。
 */
export function childStatus(
  session: Session,
  receipt: string | null = null,
): ChildStatus {
  const active = session.active_run;
  if (active) {
    if (active.status === 'waiting_for_user') {
      return 'waiting_for_user';
    }
    if (active.status === 'running' || active.status === 'waiting_for_peer') {
      return 'running';
    }
    if (active.status === 'queued') return 'queued';
    return active.status;
  }
  if (receipt) return doneStatus(receipt);
  return session.latest_seq > 0 ? 'completed' : 'waiting';
}

/** 回执里的状态（`delegation.done` 的 `status`）-> 一句人话（支持中英双语）。 */
export function doneText(
  agent: string,
  status: string,
  locale: Locale = 'zh-CN',
): string {
  if (locale === 'en') {
    const name = agent || 'Subtask';
    switch (status) {
      case 'completed':
        return `${name} completed`;
      case 'failed':
        return `${name} failed`;
      case 'cancelled':
        return `${name} stopped`;
      case 'interrupted':
        return `${name} was interrupted`;
      default:
        return `${name} finished`;
    }
  }
  const name = agent || '子任务';
  switch (status) {
    case 'completed':
      return `${name} 已完成`;
    case 'failed':
      return `${name} 执行失败`;
    case 'cancelled':
      return `${name} 已停止`;
    case 'interrupted':
      return `${name} 被打断了`;
    default:
      return `${name} 结束了`;
  }
}

const HARNESS_TEXT: Record<string, string> = {
  native: 'Ello Native',
  claude: 'Claude Code',
  codex: 'Codex',
  agy: 'Antigravity',
};

/** Harness 的名字：原生、Claude Code、Codex、Antigravity；未知的原样显示。 */
export function harnessText(harness: string): string {
  return HARNESS_TEXT[harness] ?? harness;
}

const BOUNDARY_TEXT: Record<string, { zh: string; en: string }> = {
  workspace: { zh: '只在工作目录内', en: 'Workspace only' },
  full: { zh: '不限目录', en: 'Full access' },
};

/** 执行边界（支持中英双语）。 */
export function boundaryText(
  boundary: string,
  locale: Locale = 'zh-CN',
): string {
  const entry = BOUNDARY_TEXT[boundary];
  if (!entry) return boundary;
  return locale === 'en' ? entry.en : entry.zh;
}

/** 任务的摘要：第一行，去掉多余空白。 */
export function taskSummary(task: string): string {
  return (
    task
      .split('\n')
      .find((line) => line.trim())
      ?.trim()
      .replace(/\s+/g, ' ') ?? ''
  );
}
