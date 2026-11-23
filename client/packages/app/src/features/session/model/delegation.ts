import type { DelegationStep } from './steps';

import type { Session } from '@/lib/api';
import { childStatus, type ChildStatus } from '@/lib/delegation';

/** 回执的状态 -> 卡片上的状态。 */
export function fromDone(status: string): ChildStatus {
  return status === 'completed' ||
    status === 'failed' ||
    status === 'cancelled' ||
    status === 'interrupted'
    ? status
    : 'completed';
}

/**
 * 卡片的状态：子会话在跑就是运行中；这一轮已经有回执就用回执；交出时前面有人排队、还没开始就是
 * 排队中；否则看子会话最近一次运行。续接的一轮还没开始时，子会话上的是上一轮的结果，不用它。
 */
export function cardStatus(
  step: DelegationStep,
  session: Session | undefined,
): ChildStatus | null {
  if (step.error) return null;
  if (session?.running_run_id) return 'running';
  const last = step.rounds.at(-1)!;
  if (last.done) return fromDone(last.done.status);
  if ((last.queuedBehind ?? 0) > 0) return 'queued';
  if (session && step.rounds.length === 1) return childStatus(session);
  return 'waiting';
}
