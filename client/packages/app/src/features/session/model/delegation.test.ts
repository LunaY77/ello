import { describe, expect, it } from 'vitest';

import {
  cancelOutcome,
  cardStatus,
  heldOutcome,
  heldText,
  withApprovals,
} from './delegation';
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
  const found = list.find((step) => step.kind === 'delegation');
  if (!found) throw new Error('missing delegation step');
  return found;
}

function roundAt(step: DelegationStep, index: number) {
  const round = step.rounds[index];
  if (!round) throw new Error(`missing round[${index}]`);
  return round;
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
    expect(heldText(roundAt(step, 0))).toBe('等你批准');
  });

  it('becomes a normal delegation after allow: child, receipt and status line up by call_id', () => {
    const { backend, parent, id } = held();
    backend.approvals.answer(id, true);
    const child = backend.executeHeldDelegation(id);
    if (!child) throw new Error('missing child session');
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
    expect(roundAt(step, 0).approval).toEqual({ id, state: 'denied' });
    expect(step.error).toBeNull();
    expect(cardStatus(step, undefined)).toBeNull();
    expect(heldText(roundAt(step, 0))).toBe('你没有批准，未分派');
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
    expect(roundAt(step, 0).approval?.state).toBe('failed');
  });

  it('treats approval status failed as failure even if the body looks like JSON', () => {
    const outcome = heldOutcome(
      { id: 2, state: 'waiting' },
      () =>
        ({
          status: 'failed',
          result: '{"child_session_id":"not-created"}',
        }) as Approval,
    );
    expect(outcome).toMatchObject({
      approval: { state: 'failed' },
      error: '{"child_session_id":"not-created"}',
      childSessionId: null,
    });
  });

  it('is uncertain when the shell restarted while running it', () => {
    const { backend, parent, id } = held();
    backend.approvals.answer(id, true);
    backend.approvals.startExecuting(id);
    backend.approvals.crash(id);
    const step = card(steps(backend, parent));
    expect(roundAt(step, 0).approval?.state).toBe('uncertain');
    expect(step.error).toBeNull();
  });

  it('takes the outcome from the approval when the answered event is not in the records yet', () => {
    const { backend, parent, id } = held();
    const step = card(steps(backend, parent));
    backend.approvals.answer(id, true);
    const child = backend.executeHeldDelegation(id);
    if (!child) throw new Error('missing child session');
    const find = (key: number) => backend.approvals.get(key);
    const merged = withApprovals(step, find);
    expect(merged.childSessionId).toBe(child);
    expect(roundAt(merged, 0).approval?.state).toBe('executed');
    // 没读到审批请求时照记录显示。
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
    expect(roundAt(step, 1).approval).toEqual({ id, state: 'waiting' });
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
    expect(roundAt(step, 0).done?.status).toBe('completed');
    expect(roundAt(step, 1).done?.status).toBe('failed');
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
    expect(roundAt(step, 0).approval).toBeNull();
  });

  it('uses session last_run_status cancelled for a single queued round even without a parent receipt', () => {
    const backend = new FakeBackend();
    const parent = backend.createSession();
    backend.startRun(parent.id);
    const child = backend.delegate(parent.id, {
      agent: 'coder',
      task: '排着',
      queuedBehind: 2,
    });
    const beforeReceipt = steps(backend, parent.id);
    backend.cancelDelegation(parent.id, child);
    const step = card(beforeReceipt);
    expect(roundAt(step, 0).done).toBeNull();
    expect(cardStatus(step, backend.session(child))).toBe('cancelled');
  });
});

describe('a cancel held for approval', () => {
  type CancelStep = Extract<Step, { kind: 'delegation.cancel' }>;
  const cancelOf = (list: Step[]): CancelStep => {
    const found = list.find((step) => step.kind === 'delegation.cancel');
    if (!found) throw new Error('missing delegation.cancel step');
    return found;
  };

  /** 父会话分派两件，第二件排着；Ello 要停止 `target`，被权限校验拦下，你允许后，执行器执行。 */
  function heldCancel(
    target: 'running' | 'queued' | 'ended',
    extra?: Record<string, unknown>,
  ) {
    const backend = new FakeBackend();
    const parent = backend.createSession();
    backend.startRun(parent.id);
    const running = backend.delegate(parent.id, { agent: 'coder', task: '慢' });
    const queued = backend.delegate(parent.id, {
      agent: 'coder',
      task: '排着',
      queuedBehind: 1,
    });
    if (target === 'ended')
      backend.finishDelegation(running, 'completed', '好了');
    const child = target === 'queued' ? queued : running;
    const id = backend.holdCancel(parent.id, child, {
      callId: 'call_stop',
      ...(extra && { extra }),
    });
    backend.approvals.answer(id, true);
    backend.executeHeldDelegation(id);
    return { backend, parent: parent.id, child, id };
  }

  const find = (backend: FakeBackend) => (key: number) =>
    backend.approvals.get(key);

  it('says why when the shell refused to run it, and does not claim the task ended', () => {
    const { backend, parent, child } = heldCancel('running', {
      agent: 'coder',
    });
    const step = cancelOf(steps(backend, parent));
    expect(cancelOutcome(step, find(backend))).toEqual({
      kind: 'failed',
      reason: '取消需要 session_id',
    });
    // 任务还在跑。
    expect(backend.session(child)?.running_run_id).not.toBeNull();
  });

  it('says it withdrew the queued task when the receipt comes before the result (real shell order)', () => {
    const { backend, parent } = heldCancel('queued');
    const lines = backend.records(parent);
    const done = lines.findIndex(
      (line) =>
        line.kind === 'item' &&
        line.data.meta.event?.kind === 'delegation.done',
    );
    const answered = lines.findIndex(
      (line) =>
        line.kind === 'item' &&
        line.data.meta.event?.kind === 'approval.answered' &&
        line.data.meta.event.payload.call_id === 'call_stop',
    );
    expect(done).toBeLessThan(answered);
    const step = cancelOf(buildSteps(lines).steps);
    expect(cancelOutcome(step, none)).toEqual({ kind: 'withdrawn' });
  });

  it('says it withdrew the queued task when the result comes before the receipt', () => {
    const { backend, parent } = heldCancel('queued');
    const lines = [...backend.records(parent)];
    const done = lines.findIndex(
      (line) =>
        line.kind === 'item' &&
        line.data.meta.event?.kind === 'delegation.done',
    );
    const [receipt] = lines.splice(done, 1);
    if (!receipt) throw new Error('missing receipt');
    lines.push(receipt);
    const step = cancelOf(buildSteps(lines).steps);
    expect(cancelOutcome(step, none)).toEqual({ kind: 'withdrawn' });
  });

  it('says the task had already ended when there is no cancelled receipt', () => {
    const { backend, parent } = heldCancel('ended');
    const step = cancelOf(steps(backend, parent));
    expect(cancelOutcome(step, none)).toEqual({ kind: 'ended' });
  });

  it('says it stopped a running task', () => {
    const { backend, parent } = heldCancel('running');
    const step = cancelOf(steps(backend, parent));
    expect(cancelOutcome(step, none)).toEqual({ kind: 'cancelled' });
  });

  it('reads the approval result when the answered event is not in the records yet', () => {
    const without = (backend: FakeBackend, parent: string) =>
      buildSteps(
        backend
          .records(parent)
          .filter(
            (line) =>
              !(
                line.kind === 'item' &&
                line.data.meta.event?.kind === 'approval.answered' &&
                line.data.meta.event.payload.call_id === 'call_stop'
              ),
          ),
      ).steps;
    const failed = heldCancel('running', { agent: 'coder' });
    expect(
      cancelOutcome(
        cancelOf(without(failed.backend, failed.parent)),
        find(failed.backend),
      ),
    ).toEqual({ kind: 'failed', reason: '取消需要 session_id' });
    const queued = heldCancel('queued');
    expect(
      cancelOutcome(
        cancelOf(without(queued.backend, queued.parent)),
        find(queued.backend),
      ),
    ).toEqual({ kind: 'withdrawn' });
    const ended = heldCancel('ended');
    expect(
      cancelOutcome(
        cancelOf(without(ended.backend, ended.parent)),
        find(ended.backend),
      ),
    ).toEqual({ kind: 'ended' });
    // 审批请求还没执行完：仍在等。
    const pending = new FakeBackend();
    const parent = pending.createSession();
    pending.startRun(parent.id);
    const child = pending.delegate(parent.id, { agent: 'coder', task: '慢' });
    pending.holdCancel(parent.id, child);
    expect(
      cancelOutcome(cancelOf(steps(pending, parent.id)), find(pending)),
    ).toEqual({ kind: 'pending' });
  });

  it('keeps the old behaviour when nothing is held', () => {
    const backend = new FakeBackend();
    const parent = backend.createSession();
    backend.startRun(parent.id);
    backend.delegate(parent.id, { agent: 'coder', task: '慢' });
    const queued = backend.delegate(parent.id, {
      agent: 'coder',
      task: '排着',
      queuedBehind: 1,
    });
    backend.cancelDelegation(parent.id, queued);
    const step = cancelOf(steps(backend, parent.id));
    expect(cancelOutcome(step, none)).toEqual({ kind: 'withdrawn' });
  });

  it('determines cancel outcome directly from was for running, queued and already_ended', () => {
    const runWith = (output: Record<string, unknown>) => {
      const backend = new FakeBackend();
      const parent = backend.createSession();
      backend.startRun(parent.id);
      backend.appendItem(parent.id, {
        type: 'function_call',
        call_id: 'call_c',
        name: 'delegate',
        arguments: JSON.stringify({ action: 'cancel', session_id: 's_child' }),
      });
      backend.appendItem(
        parent.id,
        {
          type: 'function_call_output',
          call_id: 'call_c',
          output: JSON.stringify(output),
        },
        { outcome: 'success' },
      );
      return cancelOutcome(cancelOf(steps(backend, parent.id)), none);
    };

    expect(
      runWith({ session_id: 's_child', cancelled: true, was: 'running' }),
    ).toEqual({ kind: 'cancelled' });
    expect(
      runWith({ session_id: 's_child', cancelled: true, was: 'queued' }),
    ).toEqual({ kind: 'withdrawn' });
    expect(
      runWith({
        session_id: 's_child',
        cancelled: false,
        was: 'already_ended',
      }),
    ).toEqual({ kind: 'ended' });
  });

  it('reports already ended when a running task was stopped elsewhere while cancel approval was pending', () => {
    const backend = new FakeBackend();
    const parent = backend.createSession();
    backend.startRun(parent.id);
    const running = backend.delegate(parent.id, { agent: 'coder', task: '慢' });
    const id = backend.holdCancel(parent.id, running, { callId: 'call_stop' });
    // 待审批期间你在别处停掉了任务，父会话提前收到已取消的回执。
    backend.finishDelegation(running, 'cancelled');
    // 再批准停止：返回 {session_id, cancelled: false, was: "already_ended"}。
    backend.approvals.answer(id, true);
    backend.executeHeldDelegation(id);

    const step = cancelOf(steps(backend, parent.id));
    expect(step.receiptCancelled).toBe(true);
    expect(step.was).toBe('already_ended');
    expect(cancelOutcome(step, none)).toEqual({ kind: 'ended' });

    // approval.answered 尚未进记录、直接按审批请求判定时也应为 ended。
    const withoutAnswered = buildSteps(
      backend
        .records(parent.id)
        .filter(
          (line) =>
            !(
              line.kind === 'item' &&
              line.data.meta.event?.kind === 'approval.answered' &&
              line.data.meta.event.payload.call_id === 'call_stop'
            ),
        ),
    ).steps;
    expect(cancelOutcome(cancelOf(withoutAnswered), find(backend))).toEqual({
      kind: 'ended',
    });
  });

  it('keeps fallback detection for historical cancel records lacking was', () => {
    const backend = new FakeBackend();
    const parent = backend.createSession();
    backend.startRun(parent.id);
    const child = backend.delegate(parent.id, {
      agent: 'coder',
      task: '旧排队任务',
      callId: 'call_old_q',
      queuedBehind: 1,
    });
    backend.appendItem(parent.id, {
      type: 'function_call',
      call_id: 'call_old_c',
      name: 'delegate',
      arguments: JSON.stringify({ action: 'cancel', session_id: child }),
    });
    backend.appendItem(
      parent.id,
      {
        type: 'function_call_output',
        call_id: 'call_old_c',
        output: JSON.stringify({ cancelled: false }),
      },
      { outcome: 'success' },
    );
    backend.appendItem(
      parent.id,
      {
        type: 'message',
        role: 'user',
        content: [
          {
            type: 'input_text',
            text: `<event kind="delegation.done" time="2026-11-23 16:00 +08:00 Mon" reply="not_expected">\n[delegation call_old_q coder cancelled]\n</event>`,
          },
        ],
      },
      {
        input_id: 'event:9001',
        event: {
          id: 9001,
          kind: 'delegation.done',
          source: 'delegation',
          external_id: `done:${child}:call_old_q`,
          payload: {
            child_session_id: child,
            call_id: 'call_old_q',
            agent: 'coder',
            status: 'cancelled',
            final_text: null,
            error: null,
          },
        },
      },
    );
    const step = cancelOf(steps(backend, parent.id));
    expect(step.was).toBeNull();
    expect(cancelOutcome(step, none)).toEqual({ kind: 'withdrawn' });
  });
});
