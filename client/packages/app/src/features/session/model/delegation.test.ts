import { describe, expect, it } from 'vitest';

import {
  cancelOutcome,
  cardStatus,
  deniedText,
  heldOutcome,
  heldText,
  localizeDelegationError,
  withApprovals,
} from './delegation';
import { buildSteps, type DelegationStep, type Step } from './steps';

import type { InboxItem } from '@/lib/api';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS } from '@/testing/fake-seed';

function makeInbox(patch: Partial<InboxItem> = {}): InboxItem {
  return {
    id: 'inb-1',
    kind: 'cmd',
    state: 'pending',
    bot_id: SEED_BOT_IDS.devLead,
    session_id: 's-parent',
    run_id: 'run-1',
    title: '审批',
    summary: '',
    payload: {},
    resolution: null,
    created_at: '2026-12-02T08:00:00Z',
    resolved_at: null,
    expires_at: null,
    revision: 1,
    ...patch,
  };
}

function stepsOf(backend: FakeBackend, id: string): Step[] {
  return buildSteps(backend.recordsOf(id)).steps;
}

function cardOf(list: Step[]): DelegationStep {
  const found = list.find((step) => step.kind === 'delegation');
  if (!found) throw new Error('missing delegation step');
  return found;
}

const none = (): InboxItem | undefined => undefined;

describe('delegation model (InboxItem + Session active_run)', () => {
  it('computes cardStatus from active_run and round done status', () => {
    const backend = new FakeBackend();
    const parent = backend.addSession({ title: '整理 PDF' });
    const child = backend.addSession({
      title: '子任务',
      parent_session_id: parent.id,
      session_kind: 'delegation',
    });
    backend.startRun(parent.id);
    backend.appendItem(parent.id, {
      type: 'function_call',
      call_id: 'c1',
      name: 'delegate',
      arguments: JSON.stringify({ agent: 'coder', task: '按月份归档' }),
    });
    backend.appendItem(
      parent.id,
      {
        type: 'function_call_output',
        call_id: 'c1',
        output: JSON.stringify({ child_session_id: child.id }),
      },
      { outcome: 'success' },
    );
    backend.endRun(parent.id);

    const step = cardOf(stepsOf(backend, parent.id));
    expect(step.childSessionId).toBe(child.id);

    backend.startRun(child.id, 'r-child');
    expect(cardStatus(step, backend.session(child.id))).toBe('running');

    backend.endRun(child.id, 'completed');
    expect(cardStatus(step, backend.session(child.id))).toBe('completed');
  });

  it('maps held approval outcomes from InboxItem resolution', () => {
    const waiting = heldOutcome({ id: 'inb-1', state: 'waiting' }, () =>
      makeInbox({ id: 'inb-1', state: 'pending' }),
    );
    expect(waiting).toBeNull();
    expect(
      heldText({
        callId: 'c1',
        task: '归档',
        args: '{}',
        approval: { id: 'inb-1', state: 'waiting' },
        error: null,
        done: null,
        queuedBehind: null,
      }),
    ).toBe('等你批准');

    const denied = heldOutcome({ id: 'inb-2', state: 'waiting' }, () =>
      makeInbox({
        id: 'inb-2',
        state: 'rejected',
        outcome: 'denied',
        resolution: { decision: 'deny' },
      }),
    );
    expect(denied?.approval.state).toBe('denied');

    const executed = heldOutcome({ id: 'inb-3', state: 'waiting' }, () =>
      makeInbox({
        id: 'inb-3',
        state: 'resolved',
        resolution: {
          decision: 'approve',
          result: JSON.stringify({ child_session_id: 's-child-9' }),
        },
      }),
    );
    expect(executed?.approval.state).toBe('executed');
    expect(executed?.childSessionId).toBe('s-child-9');

    const failed = heldOutcome({ id: 'inb-4', state: 'waiting' }, () =>
      makeInbox({
        id: 'inb-4',
        state: 'resolved',
        resolution: {
          decision: 'approve',
          error: '目录不存在',
        },
      }),
    );
    expect(failed?.approval.state).toBe('failed');
    expect(failed?.error).toBe('目录不存在');
  });

  it('merges resolved inbox approval into held delegation step via withApprovals', () => {
    const backend = new FakeBackend();
    const parent = backend.addSession();
    backend.startRun(parent.id);
    backend.appendItem(parent.id, {
      type: 'function_call',
      call_id: 'call_h',
      name: 'delegate',
      arguments: JSON.stringify({ agent: 'coder', task: '按月份归档' }),
    });
    backend.appendItem(
      parent.id,
      {
        type: 'function_call_output',
        call_id: 'call_h',
        output: '等待审批',
      },
      { outcome: 'success', metadata: { approval_id: 'inb-h' } },
    );
    const step = cardOf(stepsOf(backend, parent.id));
    expect(withApprovals(step, none)).toBe(step);

    const resolved = makeInbox({
      id: 'inb-h',
      state: 'resolved',
      resolution: {
        decision: 'approve',
        result: JSON.stringify({ child_session_id: 's-child-x' }),
      },
    });
    const merged = withApprovals(step, (id) =>
      id === 'inb-h' ? resolved : undefined,
    );
    expect(merged.childSessionId).toBe('s-child-x');
    expect(merged.rounds[0]?.approval?.state).toBe('executed');
  });

  it('determines cancelOutcome directly from was for running, queued and already_ended', () => {
    const runWith = (output: Record<string, unknown>) => {
      const backend = new FakeBackend();
      const parent = backend.addSession();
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
      const cancel = stepsOf(backend, parent.id).find(
        (s) => s.kind === 'delegation.cancel',
      );
      if (!cancel) throw new Error('missing cancel step');
      return cancelOutcome(cancel, none);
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

  it('localizes deniedText, heldText, and fallback delegation errors cleanly in en', () => {
    const cjk = /[\u4e00-\u9fff]/;
    const baseRound = {
      callId: 'c-en',
      task: 'Review diff',
      args: '{}',
      error: null,
      done: null,
      queuedBehind: null,
    };

    expect(deniedText('en')).toBe('Not approved; not delegated');
    expect(
      heldText(
        { ...baseRound, approval: { id: 'inb-1', state: 'waiting' } },
        'en',
      ),
    ).toBe('Awaiting approval');
    expect(
      heldText(
        { ...baseRound, approval: { id: 'inb-2', state: 'denied' } },
        'en',
      ),
    ).toBe('Not approved; not delegated');
    expect(
      heldText(
        { ...baseRound, approval: { id: 'inb-3', state: 'uncertain' } },
        'en',
      ),
    ).toBe('Result uncertain');
    expect(localizeDelegationError('分派失败', 'en')).toBe('Delegation failed');
    expect(localizeDelegationError('执行失败', 'en')).toBe('Execution failed');

    for (const s of [
      deniedText('en'),
      heldText(
        { ...baseRound, approval: { id: 'inb-1', state: 'waiting' } },
        'en',
      ) ?? '',
      heldText(
        { ...baseRound, approval: { id: 'inb-3', state: 'uncertain' } },
        'en',
      ) ?? '',
      localizeDelegationError('分派失败', 'en'),
      localizeDelegationError('执行失败', 'en'),
    ]) {
      expect(s).not.toMatch(cjk);
    }
  });
});
