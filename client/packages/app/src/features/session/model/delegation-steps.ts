import type { EventInput } from './event-input';
import {
  DELEGATION_FAILED_FALLBACK,
  executionFailure,
  parseCancelWas,
  parseObject,
  type DelegationRound,
  type DelegationStep,
  type HeldApproval,
  type Step,
} from './step-types';

import type { InputContent } from '@/lib/api';
import { pickText, type Locale } from '@/lib/i18n';

export type DelegationLike = Extract<
  Step,
  { kind: 'delegation' | 'delegation.more' | 'delegation.cancel' }
>;

export interface Delegations {
  /** 子会话 ID -> 它的卡片（追加指令据此合并）。 */
  byChild: Map<string, DelegationStep>;
  /** 每一轮的 call_id -> 卡片与那一轮（回执据此对上）。 */
  byCall: Map<string, { card: DelegationStep; round: DelegationRound }>;
  /** 子会话 ID -> 最近一次停止它的那一行（排队中被撤销时据此改说法）。 */
  cancels: Map<string, Extract<Step, { kind: 'delegation.cancel' }>>;
  /** 被权限校验拦下的调用的 call_id -> 那一步（`approval.answered` 据此对上）。 */
  held: Map<string, { step: DelegationLike; approval: HeldApproval }>;
}

export function createDelegations(): Delegations {
  return {
    byChild: new Map(),
    byCall: new Map(),
    cancels: new Map(),
    held: new Map(),
  };
}

/** 深拷贝分派索引（仅拷贝容器与可变步骤，用于增量追加时的结构共享）。 */
export function cloneDelegations(
  source: Delegations,
  steps: Step[],
  pendingSource?: Map<string, DelegationLike>,
): { delegations: Delegations; stepMap: Map<DelegationLike, DelegationLike> } {
  const stepMap = new Map<DelegationLike, DelegationLike>();
  const roundMap = new Map<DelegationRound, DelegationRound>();
  const approvalMap = new Map<HeldApproval, HeldApproval>();

  const cloneApproval = (
    approval: HeldApproval | null,
  ): HeldApproval | null => {
    if (!approval) return null;
    let copy = approvalMap.get(approval);
    if (!copy) {
      copy = { ...approval };
      approvalMap.set(approval, copy);
    }
    return copy;
  };

  const cloneCard = (card: DelegationStep): DelegationStep => {
    const existing = stepMap.get(card);
    if (existing?.kind === 'delegation') return existing;
    const rounds = card.rounds.map((r) => {
      const rCopy: DelegationRound = {
        ...r,
        done: r.done ? { ...r.done } : null,
        approval: cloneApproval(r.approval),
      };
      roundMap.set(r, rCopy);
      return rCopy;
    });
    const copy: DelegationStep = { ...card, rounds };
    stepMap.set(card, copy);
    return copy;
  };

  const cloneStep = <T extends DelegationLike>(step: T): T => {
    const existing = stepMap.get(step);
    if (existing) return existing as T;
    if (step.kind === 'delegation') return cloneCard(step) as T;
    const copy = {
      ...step,
      approval: cloneApproval(step.approval),
    } as T;
    stepMap.set(step, copy);
    return copy;
  };

  // 只拷贝仍处于活跃映射中的步骤，其余历史步骤保留原引用。
  const byChild = new Map<string, DelegationStep>();
  for (const [k, v] of source.byChild) byChild.set(k, cloneCard(v));

  const byCall = new Map<
    string,
    { card: DelegationStep; round: DelegationRound }
  >();
  for (const [k, v] of source.byCall) {
    const card = cloneCard(v.card);
    const round = roundMap.get(v.round) ?? v.round;
    byCall.set(k, { card, round });
  }

  const cancels = new Map<
    string,
    Extract<Step, { kind: 'delegation.cancel' }>
  >();
  for (const [k, v] of source.cancels) cancels.set(k, cloneStep(v));

  const held = new Map<
    string,
    { step: DelegationLike; approval: HeldApproval }
  >();
  for (const [k, v] of source.held) {
    const step = cloneStep(v.step);
    const approval = cloneApproval(v.approval) ?? { ...v.approval };
    held.set(k, { step, approval });
  }

  if (pendingSource) {
    for (const v of pendingSource.values()) cloneStep(v);
  }

  for (let i = 0; i < steps.length; i++) {
    const s = steps[i];
    if (
      s &&
      (s.kind === 'delegation' ||
        s.kind === 'delegation.more' ||
        s.kind === 'delegation.cancel')
    ) {
      const cloned = stepMap.get(s);
      if (cloned) steps[i] = cloned;
    }
  }

  return { delegations: { byChild, byCall, cancels, held }, stepMap };
}

function text(value: unknown): string | null {
  return typeof value === 'string' && value ? value : null;
}

/** `delegate` 调用 -> 卡片、追加指令的一行或停止的一行；参数解析不了时也给一张卡片，不丢这次调用。 */
export function delegationCall(
  key: string,
  callId: string,
  args: string,
  delegations: Delegations,
  at?: string | null,
): DelegationLike | null {
  const input = parseObject(args) ?? {};
  if (input.action === 'cancel')
    return {
      kind: 'delegation.cancel',
      key,
      turn: false,
      childSessionId: text(input.session_id),
      was: null,
      cancelled: null,
      withdrawn: false,
      receiptCancelled: false,
      error: null,
      approval: null,
      args,
    };
  const agent = text(input.agent) ?? '';
  const task = text(input.task) ?? '';
  const round: DelegationRound = {
    callId,
    task,
    queuedBehind: null,
    done: null,
    error: null,
    approval: null,
    args,
  };
  const target = text(input.continue_session);
  const card = target ? delegations.byChild.get(target) : undefined;
  if (target) {
    if (card) {
      card.rounds.push(round);
      delegations.byCall.set(callId, { card, round });
    }
    return {
      kind: 'delegation.more',
      key,
      turn: false,
      agent: agent || card?.agent || '',
      task,
      childSessionId: target,
      cardKey: card?.key ?? null,
      error: null,
      approval: null,
      args,
    };
  }
  const rawPurpose = text(input.purpose) ?? text(input.kind);
  const purpose: DelegationStep['purpose'] =
    rawPurpose === 'question'
      ? 'question'
      : rawPurpose === 'task'
        ? 'task'
        : 'handoff';
  const step: DelegationStep = {
    kind: 'delegation',
    key,
    turn: false,
    direction: 'outgoing',
    purpose,
    at: at ?? null,
    detailBody: task || null,
    agent,
    rounds: [round],
    childSessionId: null,
    error: null,
  };
  delegations.byCall.set(callId, { card: step, round });
  return step;
}

/**
 * 工具结果写入：卡片拿到子会话 ID 与排队数；失败时记下原因。被权限校验拦下的调用（结果带
 * `metadata.approval_id`）还没有分派，只记下审批，等 `approval.answered`。
 */
export function delegationResult(
  step: DelegationLike,
  callId: string,
  output: string | InputContent[],
  outcome: string,
  metadata: unknown,
  delegations: Delegations,
): void {
  const raw = typeof output === 'string' ? output : '';
  const approvalId = heldId(metadata);
  if (approvalId !== null && outcome === 'success') {
    const approval: HeldApproval = { id: approvalId, state: 'waiting' };
    if (step.kind !== 'delegation') step.approval = approval;
    if (step.kind === 'delegation.cancel' && step.childSessionId)
      delegations.cancels.set(step.childSessionId, step);
    const entry = delegations.byCall.get(callId);
    if (entry) entry.round.approval = approval;
    delegations.held.set(callId, { step, approval });
    return;
  }
  applyResult(
    step,
    callId,
    outcome === 'success' ? parseObject(raw) : null,
    rejection(raw),
    delegations,
  );
}

/** 分派的结果（工具结果，或审批允许后执行器的结果）：`result` 解析不了时这次分派失败，原因是 `error`。 */
function applyResult(
  step: DelegationLike,
  callId: string,
  result: Record<string, unknown> | null,
  reason: string,
  delegations: Delegations,
): void {
  if (step.kind === 'delegation.cancel') {
    if (!result) {
      step.error = reason;
      if (step.childSessionId) delegations.cancels.delete(step.childSessionId);
      return;
    }
    const was = parseCancelWas(result.was);
    step.was = was;
    step.cancelled = result.cancelled === true;
    step.childSessionId ??= text(result.session_id);
    if (was !== null) {
      step.withdrawn = was === 'queued';
      if (step.childSessionId) delegations.cancels.delete(step.childSessionId);
      return;
    }
    if (!step.cancelled && step.receiptCancelled) step.withdrawn = true;
    if (step.childSessionId) delegations.cancels.set(step.childSessionId, step);
    return;
  }
  const entry = delegations.byCall.get(callId);
  const child = text(result?.child_session_id);
  const error = result ? null : reason;
  if (entry) {
    entry.round.error = error;
    if (typeof result?.queued_behind === 'number')
      entry.round.queuedBehind = result.queued_behind;
  }
  if (step.kind === 'delegation.more') {
    step.childSessionId ??= child;
    step.error = error;
    return;
  }
  if (error) {
    step.error = error;
    return;
  }
  step.childSessionId = child;
  if (child) delegations.byChild.set(child, step);
}

function heldId(metadata: unknown): string | null {
  if (typeof metadata !== 'object' || metadata === null) return null;
  const id = (metadata as { approval_id?: unknown }).approval_id;
  if (typeof id === 'string' && id.trim().length > 0) return id;
  if (typeof id === 'number' && Number.isInteger(id)) return String(id);
  return null;
}

/** 被拦下的分派的审批终结了（`approval.answered`，正文是执行器的结果）。 */
export function heldAnswered(
  input: EventInput,
  delegations: Delegations,
): void {
  const answer = input.approval;
  if (!answer) return;
  const held = delegations.held.get(answer.callId);
  if (!held) return;
  delegations.held.delete(answer.callId);
  const { step, approval } = held;
  approval.state =
    answer.status === 'uncertain'
      ? 'uncertain'
      : answer.status === 'denied' || answer.decision === 'denied'
        ? 'denied'
        : answer.status === 'failed'
          ? 'failed'
          : 'executed';
  if (approval.state === 'failed') {
    applyResult(
      step,
      answer.callId,
      null,
      executionFailure(input.body),
      delegations,
    );
    return;
  }
  if (approval.state !== 'executed') return;
  const result = parseObject(input.body.trim());
  applyResult(
    step,
    answer.callId,
    result,
    executionFailure(input.body),
    delegations,
  );
  if (result) input.body = '';
}

/** 服务拒绝时工具结果的第一行，去掉 `domain.reason` 错误码前缀（如 `Error (common.validation_error): `）。 */
function rejection(raw: string, locale: Locale = 'zh-CN'): string {
  const line = raw.split('\n', 1)[0]?.trim() ?? '';
  return (
    line.replace(/^Error \([a-z]+\.[a-z0-9_]+\):\s*/, '') ||
    pickText(locale, DELEGATION_FAILED_FALLBACK)
  );
}

/** 回执：对上那一轮，补上只有文字时缺的子会话 ID。 */
export function delegationDone(
  input: EventInput,
  delegations: Delegations,
): void {
  const delegation = input.delegation;
  if (!delegation) return;
  const entry = delegations.byCall.get(delegation.callId);
  const child = delegation.childSessionId ?? entry?.card.childSessionId;
  const cancel = child ? delegations.cancels.get(child) : undefined;
  if (cancel && delegation.status === 'cancelled') {
    cancel.receiptCancelled = true;
    if (cancel.was === null && cancel.cancelled === false)
      cancel.withdrawn = true;
  }
  if (child && cancel && (cancel.was !== null || cancel.cancelled !== null))
    delegations.cancels.delete(child);
  if (!entry) return;
  entry.round.done = { status: delegation.status, text: input.body };
  delegation.childSessionId ??= entry.card.childSessionId;
  if (!delegation.agent) delegation.agent = entry.card.agent;
}
