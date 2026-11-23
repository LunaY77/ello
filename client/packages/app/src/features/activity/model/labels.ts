import type { Run, RunStatus, Timer } from '@/lib/api';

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
  const name = timer.name?.trim();
  if (name) return name;
  const first = timer.prompt.trim().split('\n')[0] ?? '';
  return first || '（没有内容）';
}

export const isSystemTimer = (timer: Timer): boolean =>
  timer.created_by === 'system';

/** 已经不会再触发的定时器：完成的跟进、取消的。 */
export const isEnded = (timer: Timer): boolean =>
  timer.status === 'done' || timer.status === 'cancelled';
