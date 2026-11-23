import { describe, expect, it } from 'vitest';

import { cardStatus, heldOutcome, heldText, withApprovals } from './delegation';
import { buildSteps, type DelegationStep, type Step } from './steps';

import type { Approval } from '@/lib/api';
import { FakeBackend } from '@/testing/fake-backend';

function held(backend = new FakeBackend()) {
  const parent = backend.createSession({ title: '整理 PDF' });
  backend.startRun(parent.id);
  const id = backend.holdDelegate(parent.id, {
    agent: 'coder',
    task: '按月份归档',
    callId: 'call_h',
  });
  backend.endRun(parent.id);
  return { backend, parent: parent.id, id };
}

function steps(backend: FakeBackend, id: string): Step[] {
  return buildSteps(backend.records(id)).steps;
}

function card(list: Step[]): DelegationStep {
  return list.find((step) => step.kind === 'delegation')!;
}

const none = (): Approval | undefined => undefined;

describe('a delegate held for approval', () => {
  it('is waiting for an answer, not a failure', () => {
    const { backend, parent, id } = held();
    const step = card(steps(backend, parent));
    expect(step.error).toBeNull();
    expect(step.childSessionId).toBeNull();
    expect(step.rounds[0]).toMatchObject({
      approval: { id, state: 'waiting' },
      error: null,
      args: JSON.stringify({ agent: 'coder', task: '按月份归档' }),
    });
    expect(cardStatus(step, undefined)).toBeNull();
    expect(heldText(step.rounds[0]!)).toBe('等你批准');
  });

  it('becomes a normal delegation after allow: child, receipt and status line up by call_id', () => {
    const { backend, parent, id } = held();
    backend.approvals.answer(id, true);
    const child = backend.executeHeldDelegation(id)!;
    backend.finishDelegation(child, 'completed', '归档好了');
    const list = steps(backend, parent);
    const step = card(list);
    expect(step.childSessionId).toBe(child);
    expect(step.error).toBeNull();
    expect(step.rounds[0]).toMatchObject({
      approval: { id, state: 'executed' },
      done: { status: 'completed', text: '归档好了' },
    });
    expect(cardStatus(step, backend.session(child))).toBe('completed');
    // 审批回执不再把执行结果的 JSON 当正文显示。
    const answered = list.find(
      (item) =>
        item.kind === 'event' && item.input.kind === 'approval.answered',
    );
    expect(answered).toMatchObject({ input: { body: '' } });
  });

  it('is not delivered after deny', () => {
    const { backend, parent, id } = held();
    backend.approvals.answer(id, false);
    const step = card(steps(backend, parent));
    expect(step.rounds[0]!.approval).toEqual({ id, state: 'denied' });
    expect(step.error).toBeNull();
    expect(cardStatus(step, undefined)).toBeNull();
    expect(heldText(step.rounds[0]!)).toBe('你没有批准，没有交出去');
  });

  it('fails with the shell reason when the allowed call is refused at execution', () => {
    const backend = new FakeBackend();
    const parent = backend.createSession();
    backend.startRun(parent.id);
    const id = backend.holdDelegate(parent.id, {
      agent: 'coder',
      task: '写',
      cwd: '/nope',
    });
    backend.approvals.answer(id, true);
    backend.executeHeldDelegation(id);
    const step = card(steps(backend, parent.id));
    expect(step.error).toBe('执行目录不存在或不在授权目录内');
    expect(step.rounds[0]!.approval?.state).toBe('executed');
  });

  it('is uncertain when the shell restarted while running it', () => {
    const { backend, parent, id } = held();
    backend.approvals.answer(id, true);
    backend.approvals.startExecuting(id);
    backend.approvals.crash(id);
    const step = card(steps(backend, parent));
    expect(step.rounds[0]!.approval?.state).toBe('uncertain');
    expect(step.error).toBeNull();
  });

  it('takes the outcome from the approval when the answered event is not in the records yet', () => {
    const { backend, parent, id } = held();
    const step = card(steps(backend, parent));
    backend.approvals.answer(id, true);
    const child = backend.executeHeldDelegation(id)!;
    const find = (key: number) => backend.approvals.get(key);
    const merged = withApprovals(step, find);
    expect(merged.childSessionId).toBe(child);
    expect(merged.rounds[0]!.approval?.state).toBe('executed');
    // 没读到审批单时照记录显示。
    expect(withApprovals(step, none)).toBe(step);
    const pending = held();
    const waiting = card(steps(pending.backend, pending.parent));
    expect(
      withApprovals(waiting, (key) => pending.backend.approvals.get(key)),
    ).toBe(waiting);
  });

  it('reads a refusal from the approval result too', () => {
    const outcome = heldOutcome(
      { id: 1, state: 'waiting' },
      () =>
        ({
          status: 'executed',
          result: '执行失败：Agent 定义已不存在。',
        }) as Approval,
    );
    expect(outcome).toMatchObject({
      approval: { state: 'executed' },
      error: 'Agent 定义已不存在。',
      childSessionId: null,
    });
  });

  it('holds a continuation without touching the earlier round', () => {
    const backend = new FakeBackend();
    const parent = backend.createSession();
    backend.startRun(parent.id);
    const child = backend.delegate(parent.id, { agent: 'coder', task: '写' });
    backend.finishDelegation(child, 'completed', '好了');
    backend.endRun(parent.id);
    backend.startRun(parent.id);
    const id = backend.holdDelegate(parent.id, {
      agent: 'coder',
      task: '再写',
      continueSession: child,
      callId: 'call_more',
    });
    let list = steps(backend, parent.id);
    let step = card(list);
    expect(cardStatus(step, backend.session(child))).toBe('completed');
    expect(step.rounds[1]!.approval).toEqual({ id, state: 'waiting' });
    expect(list.find((item) => item.kind === 'delegation.more')).toMatchObject({
      approval: { id, state: 'waiting' },
      error: null,
    });

    backend.approvals.answer(id, true);
    backend.executeHeldDelegation(id);
    list = steps(backend, parent.id);
    step = card(list);
    expect(step.rounds[1]).toMatchObject({
      approval: { state: 'executed' },
      error: null,
    });
    expect(cardStatus(step, backend.session(child))).toBe('running');
    backend.finishDelegation(child, 'failed', null, '出错了');
    step = card(steps(backend, parent.id));
    expect(step.rounds[0]!.done?.status).toBe('completed');
    expect(step.rounds[1]!.done?.status).toBe('failed');
  });

  it('keeps the old behaviour when nothing is held', () => {
    const backend = new FakeBackend();
    const parent = backend.createSession();
    backend.startRun(parent.id);
    backend.tryDelegate(parent.id, {
      agent: 'coder',
      task: '写',
      cwd: '/nope',
    });
    const step = card(steps(backend, parent.id));
    expect(step.error).toBe('执行目录不存在或不在授权目录内');
    expect(step.rounds[0]!.approval).toBeNull();
  });
});
