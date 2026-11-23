import type { Run, RunStatus, Timer } from '@/lib/api';
import { timerDisplayName } from '@/utils/timer-name';

export const RUN_STATUS_TEXT: Record<RunStatus, string> = {
  running: '运行中',
  completed: '已完成',
  failed: '失败',
  cancelled: '已取消',
  interrupted: '被打断',
};

const TRIGGER_TEXT: Record<string, string> = {
  'owner.message': '你的消息',
  'feishu.message': '飞书消息',
  'timer.due': '定时器到期',
  'delegation.task': 'Ello 交代的任务',
  'delegation.done': '委派的任务有了结果',
};

/**
 * 一次运行是被什么叫起来的：你的消息、跟进、日程。`timer.due` 在会话属于某个日程时是日程，
 * 否则是跟进。不认识的事件种类原样显示。
 */
export function triggerText(run: Run, scheduled: boolean): string {
  const kinds = run.trigger_kinds.length ? run.trigger_kinds : [];
  if (!kinds.length) return '恢复上次的运行';
  return [
    ...new Set(
      kinds.map((kind) =>
        kind === 'timer.due'
          ? scheduled
            ? '日程到期'
            : '跟进到期'
          : (TRIGGER_TEXT[kind] ?? kind),
      ),
    ),
  ].join('、');
}

/** 运行的失败原因：先用外壳给的说明，没有就用错误码。 */
export function runErrorText(run: Run): string | null {
  if (run.status !== 'failed') return null;
  return run.error_message?.trim() || run.error_code || '没有给出原因';
}

/** 定时器的名字；跟进没有名字时用提示词的第一行。 */
export function timerTitle(timer: Timer): string {
  // 系统日程用中文名；用户建的日程叫什么就是什么。
  const name =
    timer.created_by === 'system'
      ? timerDisplayName(timer.name)
      : timer.name?.trim();
  if (name) return name;
  const first = timer.prompt.trim().split('\n')[0] ?? '';
  return first || '（没有内容）';
}

export const isSystemTimer = (timer: Timer): boolean =>
  timer.created_by === 'system';

/** 已经不会再触发的定时器：完成的跟进、取消的。 */
export const isEnded = (timer: Timer): boolean =>
  timer.status === 'done' || timer.status === 'cancelled';

export type TimerAction = 'pause' | 'resume' | 'delete';

/**
 * 对定时器的操作被外壳拒绝（409）后，按情形告诉主人原因。`current` 是重读之后还在生效的那一条，
 * 已经不在生效列表里（结束了）时为 undefined。
 */
export function timerConflictText(
  action: TimerAction,
  timer: Timer,
  current: Timer | undefined,
): string {
  if (action === 'delete' && isSystemTimer(timer))
    return '这是系统的日程，不能删除，可以暂停。';
  if (!current || isEnded(current))
    return timer.kind === 'followup'
      ? '这条跟进已经结束了，列表已更新。'
      : '这个日程已经结束了，列表已更新。';
  if (action === 'pause' && current.status === 'paused')
    return '它已经是暂停状态了，列表已更新。';
  if (action === 'resume' && current.status === 'active')
    return '它已经在等着触发了，列表已更新。';
  return '现在不能这样操作，列表已更新。';
}
