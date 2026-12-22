import {
  DELEGATION_FAILED_FALLBACK,
  EXECUTION_FAILED_FALLBACK,
  executionFailure,
  parseCancelWas,
  parseObject,
  type CancelWas,
  type DelegationRound,
  type DelegationStep,
  type HeldApproval,
  type Step,
} from './steps';

import type { InboxItem, Session } from '@/lib/api';
import { childStatus, doneStatus, type ChildStatus } from '@/lib/delegation';
import { pickText, type Locale } from '@/lib/i18n';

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
 * 卡片的状态：子会话在跑就是执行中；否则看最近一轮分派出去的任务。
 */
export function cardStatus(
  step: DelegationStep,
  session: Session | undefined,
): ChildStatus | null {
  if (step.error) return null;
  const accepted = step.rounds.filter(delivered);
  const last = accepted.at(-1);
  if (!last) return null;
  if (session?.active_run?.status === 'waiting_for_user') {
    return 'waiting_for_user';
  }
  if (
    session?.active_run &&
    (session.active_run.status === 'running' ||
      session.active_run.status === 'waiting_for_peer')
  ) {
    return 'running';
  }
  if (last.done) return fromDone(last.done.status);
  if (
    session?.active_run &&
    accepted.length === 1 &&
    session.active_run.status !== 'running'
  ) {
    return childStatus(session);
  }
  if ((last.queuedBehind ?? 0) > 0) return 'queued';
  if (session && accepted.length === 1) return childStatus(session);
  return 'waiting';
}

/** 追加指令的一轮在卡片上的状态：被服务拒绝是失败，有回执用回执，否则还没有结果。 */
export function roundStatus(round: DelegationRound): ChildStatus | null {
  if (round.error) return 'failed';
  return round.done ? fromDone(round.done.status) : null;
}

/** 你拒绝了被拦下的分派。不是失败（双语）。 */
export function deniedText(locale: Locale = 'zh-CN'): string {
  return pickText(locale, {
    zh: '你没有批准，未分派',
    en: 'Not approved; not delegated',
  });
}

/** 兜底分派/执行错误文案按当前语言输出，避免 buildSteps 缓存的默认中文在英文模式渗漏。 */
export function localizeDelegationError(
  error: string,
  locale: Locale = 'zh-CN',
): string {
  if (error === DELEGATION_FAILED_FALLBACK.zh) {
    return pickText(locale, DELEGATION_FAILED_FALLBACK);
  }
  if (error === EXECUTION_FAILED_FALLBACK.zh) {
    return pickText(locale, EXECUTION_FAILED_FALLBACK);
  }
  return error;
}

/** 被拦下、还没分派出去的一轮在卡片上的说法；不是这种情况时为 null。 */
export function heldText(
  round: DelegationRound,
  locale: Locale = 'zh-CN',
): string | null {
  switch (round.approval?.state) {
    case 'waiting':
      return pickText(locale, { zh: '等你批准', en: 'Awaiting approval' });
    case 'denied':
      return deniedText(locale);
    case 'uncertain':
      return pickText(locale, { zh: '结果不确定', en: 'Result uncertain' });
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

function resolutionResultString(item: InboxItem): string {
  const res = item.resolution;
  if (!res) return '';
  if (typeof res.result === 'string') return res.result;
  if (typeof res.error === 'string') return res.error;
  try {
    return JSON.stringify(res);
  } catch {
    return '';
  }
}

/** 停止的结局：支持 `InboxItem` 审批结果映射。 */
export function cancelOutcome(
  step: CancelStep,
  find: (id: string) => InboxItem | undefined,
  locale: Locale = 'zh-CN',
): CancelOutcome {
  if (step.error) {
    return {
      kind: 'failed',
      reason: localizeDelegationError(step.error, locale),
    };
  }
  let was = step.was;
  let cancelled = step.cancelled;
  let withdrawn = step.withdrawn;
  if (step.approval?.state === 'waiting') {
    const approval = find(step.approval.id);
    const state = approval ? settled(approval) : null;
    if (state === 'failed') {
      return {
        kind: 'failed',
        reason: executionFailure(
          approval ? resolutionResultString(approval) : '',
          locale,
        ),
      };
    }
    if (!approval || state !== 'executed') return { kind: 'pending' };
    const result = parseObject(resolutionResultString(approval));
    if (!result) {
      return {
        kind: 'failed',
        reason: executionFailure(resolutionResultString(approval), locale),
      };
    }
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

/** 被拦下的一次分派按审批请求补上的结果。 */
export interface HeldOutcome {
  approval: HeldApproval;
  /** 允许并分派时的子会话 ID。 */
  childSessionId: string | null;
  queuedBehind: number | null;
  /** 允许了但服务执行时拒绝的原因。 */
  error: string | null;
}

/** 用统一 Inbox 审批状态补上被拦下的分派。 */
export function heldOutcome(
  held: HeldApproval | null,
  find: (id: string) => InboxItem | undefined,
  locale: Locale = 'zh-CN',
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
    outcome.error = executionFailure(resolutionResultString(approval), locale);
    return outcome;
  }
  if (state !== 'executed') return outcome;
  const result = parseObject(resolutionResultString(approval));
  if (!result)
    outcome.error = executionFailure(resolutionResultString(approval), locale);
  if (typeof result?.child_session_id === 'string')
    outcome.childSessionId = result.child_session_id;
  if (typeof result?.queued_behind === 'number')
    outcome.queuedBehind = result.queued_behind;
  return outcome;
}

/** 卡片按审批请求补上被拦下的几轮；没有要补的时原样返回。 */
export function withApprovals(
  step: DelegationStep,
  find: (id: string) => InboxItem | undefined,
  locale: Locale = 'zh-CN',
): DelegationStep {
  let { childSessionId, error } = step;
  const rounds = step.rounds.map((round, index) => {
    const outcome = heldOutcome(round.approval, find, locale);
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
function settled(approval: InboxItem): HeldApproval['state'] | null {
  if (approval.state === 'pending') {
    return null;
  }
  if (approval.state === 'expired' || approval.state === 'ignored') {
    return 'denied';
  }
  if (approval.state === 'rejected') {
    return 'denied';
  }
  if (
    approval.resolution &&
    typeof approval.resolution.error === 'string' &&
    approval.resolution.error.length > 0
  ) {
    return 'failed';
  }
  switch (approval.outcome) {
    case 'approved':
    case 'selected':
      return 'executed';
    case 'denied':
    case 'dismissed':
      return 'denied';
    default:
      return 'executed';
  }
}
