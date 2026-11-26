import {
  executionFailure,
  parseCancelWas,
  parseObject,
  type CancelWas,
  type DelegationRound,
  type DelegationStep,
  type HeldApproval,
  type Step,
} from './steps';

import type { Approval, Session } from '@/lib/api';
import { childStatus, doneStatus, type ChildStatus } from '@/lib/delegation';

/** 回执的状态 -> 卡片上的状态。 */
export const fromDone = doneStatus;

/**
 * 这一轮交给子会话了：服务没有拒绝，被权限校验拦下的也已经允许并执行了。还在等批复、被拒绝、
 * 结果不确定的不算。
 */
export function delivered(round: DelegationRound): boolean {
  return (
    !round.error && (!round.approval || round.approval.state === 'executed')
  );
}

/**
 * 卡片的状态：子会话在跑就是执行中；否则看最近一轮分派出去的任务（被服务拒绝、还在等批准或没被批准的
 * 追加指令没有交给子会话，不算）：已经有回执就用回执；单轮分派且子会话已有终态（含排队中被撤销时的
 * `last_run_status: 'cancelled'`）直接用子会话状态；交出时前面有人排队、还没开始就是排队中；否则看
 * 子会话最近一次运行。续接的一轮还没开始时，子会话上的是上一轮的结果，不用它。
 */
export function cardStatus(
  step: DelegationStep,
  session: Session | undefined,
): ChildStatus | null {
  if (step.error) return null;
  const accepted = step.rounds.filter(delivered);
  const last = accepted.at(-1);
  if (!last) return null;
  if (session?.running_run_id) return 'running';
  if (last.done) return fromDone(last.done.status);
  if (
    session &&
    accepted.length === 1 &&
    session.last_run_status &&
    session.last_run_status !== 'running'
  )
    return childStatus(session);
  if ((last.queuedBehind ?? 0) > 0) return 'queued';
  if (session && accepted.length === 1) return childStatus(session);
  return 'waiting';
}

/** 追加指令的一轮在卡片上的状态：被服务拒绝是失败，有回执用回执，否则还没有结果。 */
export function roundStatus(round: DelegationRound): ChildStatus | null {
  if (round.error) return 'failed';
  return round.done ? fromDone(round.done.status) : null;
}

/** 被拦下、还没分派出去的一轮在卡片上的说法；不是这种情况时为 null。 */
export function heldText(round: DelegationRound): string | null {
  switch (round.approval?.state) {
    case 'waiting':
      return '等你批准';
    case 'denied':
      return DENIED_TEXT;
    case 'uncertain':
      return '结果不确定';
    default:
      return null;
  }
}

/** 停止那一行要说的结局。 */
export type CancelOutcome =
  | { kind: 'cancelled' }
  | { kind: 'withdrawn' }
  | { kind: 'ended' }
  | { kind: 'failed'; reason: string }
  | { kind: 'pending' };

type CancelStep = Extract<Step, { kind: 'delegation.cancel' }>;

function outcomeFromWas(was: CancelWas): CancelOutcome {
  switch (was) {
    case 'running':
      return { kind: 'cancelled' };
    case 'queued':
      return { kind: 'withdrawn' };
    case 'already_ended':
      return { kind: 'ended' };
  }
}

/**
 * 停止的结局：服务没有执行（结果是错误，或审批允许后 `执行失败…`）就写原因，不说任务结束了；
 * 结果带 `was` 字段时直接按 `running`/`queued`/`already_ended` 判定；历史记录缺少 `was` 字段时，
 * 按 `cancelled` 与父会话是否收到已取消回执回退判定。记录里还没有 `approval.answered`、审批请求已执行时
 * 按审批请求的 `result` 判断。
 */
export function cancelOutcome(
  step: CancelStep,
  find: (id: number) => Approval | undefined,
): CancelOutcome {
  if (step.error) return { kind: 'failed', reason: step.error };
  let was = step.was;
  let cancelled = step.cancelled;
  let withdrawn = step.withdrawn;
  if (step.approval?.state === 'waiting') {
    const approval = find(step.approval.id);
    if (approval?.status === 'failed')
      return {
        kind: 'failed',
        reason: executionFailure(approval.result ?? ''),
      };
    if (approval?.status !== 'executed') return { kind: 'pending' };
    const result = parseObject(approval.result ?? '');
    if (!result)
      return {
        kind: 'failed',
        reason: executionFailure(approval.result ?? ''),
      };
    was = parseCancelWas(result.was);
    cancelled = result.cancelled === true;
    withdrawn =
      was === null ? !cancelled && step.receiptCancelled : was === 'queued';
  }
  if (was !== null) return outcomeFromWas(was);
  if (cancelled === null) return { kind: 'pending' };
  if (withdrawn) return { kind: 'withdrawn' };
  return cancelled ? { kind: 'cancelled' } : { kind: 'ended' };
}

/** 你拒绝了被拦下的分派。不是失败。 */
export const DENIED_TEXT = '你没有批准，未分派';

/** 被拦下的一次分派按审批请求补上的结果。 */
export interface HeldOutcome {
  approval: HeldApproval;
  /** 允许并分派时的子会话 ID。 */
  childSessionId: string | null;
  queuedBehind: number | null;
  /** 允许了但服务执行时拒绝的原因。 */
  error: string | null;
}

/**
 * 记录里还没有 `approval.answered`（事件还没交付）时，用审批请求的状态补上被拦下的分派：审批请求已经终结，
 * 就按它的结果和记录里收到事件时一样处理。记录里已经终结的、读不到审批请求的返回 null，照记录显示。
 */
export function heldOutcome(
  held: HeldApproval | null,
  find: (id: number) => Approval | undefined,
): HeldOutcome | null {
  if (held?.state !== 'waiting') return null;
  const approval = find(held.id);
  const state = approval ? settled(approval) : null;
  if (!approval || !state) return null;
  const outcome: HeldOutcome = {
    approval: { ...held, state },
    childSessionId: null,
    queuedBehind: null,
    error: null,
  };
  if (state === 'failed') {
    outcome.error = executionFailure(approval.result ?? '');
    return outcome;
  }
  if (state !== 'executed') return outcome;
  const result = parseObject(approval.result ?? '');
  if (!result) outcome.error = executionFailure(approval.result ?? '');
  if (typeof result?.child_session_id === 'string')
    outcome.childSessionId = result.child_session_id;
  if (typeof result?.queued_behind === 'number')
    outcome.queuedBehind = result.queued_behind;
  return outcome;
}

/** 卡片按审批请求补上被拦下的几轮；没有要补的时原样返回。 */
export function withApprovals(
  step: DelegationStep,
  find: (id: number) => Approval | undefined,
): DelegationStep {
  let { childSessionId, error } = step;
  const rounds = step.rounds.map((round, index) => {
    const outcome = heldOutcome(round.approval, find);
    if (!outcome) return round;
    const next: DelegationRound = {
      ...round,
      approval: outcome.approval,
      error: outcome.error,
      queuedBehind: outcome.queuedBehind ?? round.queuedBehind,
    };
    if (index === 0) {
      childSessionId ??= outcome.childSessionId;
      error = outcome.error;
    }
    return next;
  });
  const changed = rounds.some((round, index) => round !== step.rounds[index]);
  return changed ? { ...step, rounds, childSessionId, error } : step;
}

/** 审批请求终结时卡片上的状态；还没终结时为 null。 */
function settled(approval: Approval): HeldApproval['state'] | null {
  switch (approval.status) {
    case 'executed':
      return 'executed';
    case 'failed':
      return 'failed';
    case 'denied':
      return 'denied';
    case 'uncertain':
      return 'uncertain';
    default:
      return null;
  }
}
