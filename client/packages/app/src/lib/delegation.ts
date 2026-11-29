import type { Session } from '@/lib/api';

/**
 * 分派出去的任务（子会话）现在怎样：在跑、等待开始（分派出去了还没有执行，可能在排队）、
 * 或者最近一次执行的结果。
 */
export type ChildStatus =
  | 'running'
  | 'queued'
  | 'waiting'
  | 'completed'
  | 'failed'
  | 'cancelled'
  | 'interrupted';

export const CHILD_STATUS_TEXT: Record<ChildStatus, string> = {
  running: '运行中',
  queued: '排队中',
  waiting: '等待开始',
  completed: '完成',
  failed: '失败',
  cancelled: '已取消',
  interrupted: '被打断',
};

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
 * 子会话对象 -> 状态。优先消费服务返回的 `running_run_id` 与 `last_run_status`（排队中被撤销的
 * 子会话直接返回 `last_run_status: 'cancelled'`）；两者皆为空时，若有从父会话回执补上的状态则用之，
 * 否则是“等待开始”。
 */
export function childStatus(
  session: Session,
  receipt: string | null = null,
): ChildStatus {
  if (session.running_run_id !== null) return 'running';
  const last = session.last_run_status;
  if (!last || last === 'running')
    return receipt ? doneStatus(receipt) : 'waiting';
  return last;
}

/** 子会话还没有执行记录也还没有终态：可能仍在排队，或在旧数据里排队时被撤销。 */
export function neverRan(session: Session): boolean {
  return session.running_run_id === null && session.last_run_status === null;
}

/** 回执里的状态（`delegation.done` 的 `status`）-> 一句人话：“coder 已完成”。 */
export function doneText(agent: string, status: string): string {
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
  native: '原生',
  'claude-code': 'Claude Code',
  antigravity: 'Antigravity',
};

/** Harness 的名字：原生、Claude Code、Antigravity；未知的原样显示。 */
export function harnessText(harness: string): string {
  return HARNESS_TEXT[harness] ?? harness;
}

const BOUNDARY_TEXT: Record<string, string> = {
  workspace: '只在工作目录内',
  full: '不限目录',
};

/** 执行边界（Agent 定义的 `boundary`）。 */
export function boundaryText(boundary: string): string {
  return BOUNDARY_TEXT[boundary] ?? boundary;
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
