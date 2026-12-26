import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  flushStreamBufferQueue,
  getStreamBufferActions,
  getStreamBufferState,
  resetStreamBufferState,
} from './stream-buffer';

import type { SessionStreamEvent } from '@/lib/api';

function makeEvent(
  seq: number,
  event: SessionStreamEvent['event'],
  payload: Record<string, unknown>,
  runId = 'run-1',
  harness: SessionStreamEvent['harness'] = 'claude',
): SessionStreamEvent {
  return {
    seq,
    event,
    session_id: 's-1',
    harness,
    run_id: runId,
    payload,
    at: '2026-12-11T10:21:00.000Z',
  };
}

describe('stream-buffer', () => {
  beforeEach(() => {
    resetStreamBufferState();
  });

  afterEach(() => {
    resetStreamBufferState();
    vi.unstubAllGlobals();
  });

  it('records live tool.started / tool.delta / tool.finished events across engines', () => {
    const actions = getStreamBufferActions();
    actions.applyStreamEvent(
      's-1',
      makeEvent(1, 'tool.started', {
        call_id: 'call-bash-1',
        name: 'Bash',
        display_title: 'Bash',
        input: { command: 'pnpm typecheck' },
      }),
      0,
    );
    actions.applyStreamEvent(
      's-1',
      makeEvent(2, 'tool.delta', {
        call_id: 'call-bash-1',
        delta: 'Checking types...',
      }),
      0,
    );
    actions.applyStreamEvent(
      's-1',
      makeEvent(3, 'tool.finished', {
        call_id: 'call-bash-1',
        name: 'Bash',
        outcome: 'ok',
        output: '0 errors',
      }),
      0,
    );

    const buffers = getStreamBufferState().buffers['s-1'] ?? [];
    expect(buffers).toHaveLength(1);
    expect(buffers[0]?.items).toEqual([
      {
        kind: 'tool',
        callId: 'call-bash-1',
        name: 'Bash',
        displayTitle: 'Bash',
        argumentsSummary: 'pnpm typecheck',
        outputSummary: '0 errors',
        outcome: 'ok',
        startedAt: '2026-12-11T10:21:00.000Z',
        finishedAt: '2026-12-11T10:21:00.000Z',
      },
    ]);
  });

  it('captures flat RFC 9457 error and run.state(failed) even when no open stream buffer exists', () => {
    const actions = getStreamBufferActions();
    actions.applyStreamEvent(
      's-1',
      makeEvent(
        1,
        'error',
        {
          type: 'urn:ello:error:common.policy_blocked',
          title: 'Policy Blocked',
          status: 403,
          code: 'common.policy_blocked',
          detail: 'allow_full_access is false',
          origin: 'client',
          retryable: false,
          hint: 'Enable full access policy in Settings.',
          request_id: 'req_policy_1',
          trace_id: '4bf92f3577b34da6a3ce929d0e0e4736',
          details: { policy: 'allow_full_access' },
        },
        'run-fail-1',
      ),
      0,
    );
    actions.applyStreamEvent(
      's-1',
      makeEvent(2, 'run.state', { status: 'failed' }, 'run-fail-1'),
      0,
    );

    const errors = getStreamBufferState().runErrors['s-1'] ?? [];
    expect(errors).toHaveLength(1);
    expect(errors[0]).toMatchObject({
      runId: 'run-fail-1',
      code: 'common.policy_blocked',
      message: 'allow_full_access is false',
      origin: 'client',
      retryable: false,
      hint: 'Enable full access policy in Settings.',
      requestId: 'req_policy_1',
      traceId: '4bf92f3577b34da6a3ce929d0e0e4736',
      details: { policy: 'allow_full_access' },
    });
  });

  it('extracts flat ProblemDetail from run.state(failed) when no prior error event arrived', () => {
    const actions = getStreamBufferActions();
    actions.applyStreamEvent(
      's-1',
      makeEvent(
        5,
        'run.state',
        {
          status: 'failed',
          error_code: 'common.internal_error',
          error_message:
            'full_access mode requires ExecutionBoundary.allow_full_access=True.',
          error: {
            type: 'urn:ello:error:common.internal_error',
            title: 'Internal Server Error',
            status: 500,
            code: 'common.internal_error',
            detail:
              'full_access mode requires ExecutionBoundary.allow_full_access=True.',
            origin: 'system',
            retryable: false,
            trace_id: '11112222333344445555666677778888',
          },
        },
        'run-fail-2',
      ),
      0,
    );

    const errors = getStreamBufferState().runErrors['s-1'] ?? [];
    expect(errors).toHaveLength(1);
    expect(errors[0]).toMatchObject({
      runId: 'run-fail-2',
      code: 'common.internal_error',
      message:
        'full_access mode requires ExecutionBoundary.allow_full_access=True.',
      origin: 'system',
      retryable: false,
      traceId: '11112222333344445555666677778888',
    });
  });

  it('preserves multi-phase arrival chronology across tool barriers even when item_index stays 0', () => {
    const actions = getStreamBufferActions();
    // Phase 1: thinking -> text
    actions.applyStreamEvent(
      's-1',
      makeEvent(1, 'thinking.delta', { delta: '第一阶段思考', item_index: 0 }),
      0,
    );
    actions.applyStreamEvent(
      's-1',
      makeEvent(2, 'text.delta', { delta: '第一阶段正文', item_index: 0 }),
      0,
    );
    // Tool batch 1
    actions.applyStreamEvent(
      's-1',
      makeEvent(3, 'tool.started', { call_id: 'c1', name: 'Read' }),
      0,
    );
    actions.applyStreamEvent(
      's-1',
      makeEvent(4, 'tool.finished', {
        call_id: 'c1',
        name: 'Read',
        outcome: 'ok',
      }),
      0,
    );
    // Phase 2: thinking + text (item_index still 0 -> must NOT pour back into Phase 1)
    actions.applyStreamEvent(
      's-1',
      makeEvent(5, 'thinking.delta', { delta: '第二阶段思考', item_index: 0 }),
      0,
    );
    actions.applyStreamEvent(
      's-1',
      makeEvent(6, 'text.delta', { delta: '第二阶段正文', item_index: 0 }),
      0,
    );
    actions.applyStreamEvent(
      's-1',
      makeEvent(7, 'text.delta', { delta: '追加', item_index: 0 }),
      0,
    );
    // Tool batch 2
    actions.applyStreamEvent(
      's-1',
      makeEvent(8, 'tool.started', { call_id: 'c2', name: 'Edit' }),
      0,
    );
    // Phase 3: final text
    actions.applyStreamEvent(
      's-1',
      makeEvent(9, 'text.delta', { delta: '最终结论' }),
      0,
    );

    const items = getStreamBufferState().buffers['s-1']?.[0]?.items ?? [];
    expect(items.map((item) => item.kind)).toEqual([
      'reasoning',
      'text',
      'tool',
      'reasoning',
      'text',
      'tool',
      'text',
    ]);
    expect(items[0]).toMatchObject({ kind: 'reasoning', text: '第一阶段思考' });
    expect(items[1]).toMatchObject({ kind: 'text', text: '第一阶段正文' });
    expect(items[3]).toMatchObject({ kind: 'reasoning', text: '第二阶段思考' });
    expect(items[4]).toMatchObject({ kind: 'text', text: '第二阶段正文追加' });
    expect(items[6]).toMatchObject({ kind: 'text', text: '最终结论' });
  });

  it('starts a new segment when item_index advances within the same phase', () => {
    const actions = getStreamBufferActions();
    actions.applyStreamEvent(
      's-1',
      makeEvent(1, 'text.delta', { delta: '第一段', item_index: 0 }),
      0,
    );
    actions.applyStreamEvent(
      's-1',
      makeEvent(2, 'text.delta', { delta: '第二段', item_index: 1 }),
      0,
    );

    const items = getStreamBufferState().buffers['s-1']?.[0]?.items ?? [];
    expect(items).toEqual([
      { kind: 'text', itemIndex: 0, text: '第一段' },
      { kind: 'text', itemIndex: 1, text: '第二段' },
    ]);
  });

  it('closes previous open buffer cleanly when a new runId begins streaming', () => {
    const actions = getStreamBufferActions();
    actions.applyStreamEvent(
      's-1',
      makeEvent(1, 'text.delta', { delta: '旧轮半截' }, 'run-old'),
      1,
    );
    actions.applyStreamEvent(
      's-1',
      makeEvent(2, 'text.delta', { delta: '新轮回复' }, 'run-new'),
      3,
    );

    const buffers = getStreamBufferState().buffers['s-1'] ?? [];
    expect(buffers).toHaveLength(2);
    expect(buffers[0]).toMatchObject({
      runId: 'run-old',
      ended: true,
      baseline: 1,
    });
    expect(buffers[1]).toMatchObject({
      runId: 'run-new',
      ended: false,
      baseline: 3,
    });
  });

  it('does not close the active open buffer when an error event belongs to a different runId', () => {
    const actions = getStreamBufferActions();
    actions.applyStreamEvent(
      's-1',
      makeEvent(1, 'text.delta', { delta: '当前活跃流式输出' }, 'run-active'),
      1,
    );
    actions.applyStreamEvent(
      's-1',
      makeEvent(
        2,
        'error',
        { code: 'STALE_ERR', message: 'late error from older run' },
        'run-stale',
      ),
      1,
    );

    const buffers = getStreamBufferState().buffers['s-1'] ?? [];
    expect(buffers).toHaveLength(1);
    expect(buffers[0]).toMatchObject({
      runId: 'run-active',
      ended: false,
    });
    expect(getStreamBufferState().runErrors['s-1']).toHaveLength(1);
    expect(getStreamBufferState().runErrors['s-1']?.[0]?.runId).toBe(
      'run-stale',
    );
  });

  it('batches high-frequency delta events into a single requestAnimationFrame commit and flushes urgently on terminal/control events', () => {
    const scheduled = new Map<number, FrameRequestCallback>();
    let nextRafId = 1;
    const rafSpy = vi.fn((cb: FrameRequestCallback) => {
      const id = nextRafId++;
      scheduled.set(id, cb);
      return id;
    });
    const cafSpy = vi.fn((id: number) => {
      scheduled.delete(id);
    });
    vi.stubGlobal('requestAnimationFrame', rafSpy);
    vi.stubGlobal('cancelAnimationFrame', cafSpy);

    const actions = getStreamBufferActions();

    // Multiple high-frequency deltas in one frame schedule only one rAF callback
    actions.applyStreamEvent(
      's-raf',
      makeEvent(1, 'thinking.delta', { delta: '思' }),
      0,
    );
    actions.applyStreamEvent(
      's-raf',
      makeEvent(2, 'thinking.delta', { delta: '考' }),
      0,
    );
    actions.applyStreamEvent(
      's-raf',
      makeEvent(3, 'text.delta', { delta: 'Hel' }),
      0,
    );
    actions.applyStreamEvent(
      's-raf',
      makeEvent(4, 'text.delta', { delta: 'lo' }),
      0,
    );
    expect(rafSpy).toHaveBeenCalledTimes(1);
    expect(getStreamBufferState().buffers['s-raf']).toBeUndefined();

    // Firing the single animation frame commits all queued deltas together
    const firstFrame = scheduled.get(1);
    expect(firstFrame).toBeDefined();
    scheduled.delete(1);
    firstFrame?.(16);

    expect(getStreamBufferState().buffers['s-raf']?.[0]?.items).toEqual([
      { kind: 'reasoning', itemIndex: 0, text: '思考' },
      { kind: 'text', itemIndex: 0, text: 'Hello' },
    ]);

    // Urgent run.state / error / approval.requested immediately cancels rAF and flushes FIFO
    actions.applyStreamEvent(
      's-raf',
      makeEvent(5, 'text.delta', { delta: '!' }),
      0,
    );
    expect(rafSpy).toHaveBeenCalledTimes(2);
    expect(getStreamBufferState().buffers['s-raf']?.[0]?.items[1]).toEqual({
      kind: 'text',
      itemIndex: 0,
      text: 'Hello',
    });

    actions.applyStreamEvent(
      's-raf',
      makeEvent(6, 'approval.requested', { approval_id: 'apr-1' }),
      0,
    );
    expect(cafSpy).toHaveBeenCalledWith(2);
    expect(getStreamBufferState().buffers['s-raf']?.[0]?.items[1]).toEqual({
      kind: 'text',
      itemIndex: 0,
      text: 'Hello!',
    });

    actions.applyStreamEvent(
      's-raf',
      makeEvent(7, 'text.delta', { delta: ' done' }),
      0,
    );
    actions.applyStreamEvent(
      's-raf',
      makeEvent(8, 'run.state', { status: 'completed' }),
      0,
    );
    expect(getStreamBufferState().buffers['s-raf']?.[0]).toMatchObject({
      ended: true,
      items: [
        { kind: 'reasoning', itemIndex: 0, text: '思考' },
        { kind: 'text', itemIndex: 0, text: 'Hello! done' },
      ],
    });
  });

  it('drops queued deltas for cleared sessions without affecting other sessions and supports explicit flushStreamBufferQueue', () => {
    const scheduled = new Map<number, FrameRequestCallback>();
    let nextRafId = 1;
    vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => {
      const id = nextRafId++;
      scheduled.set(id, cb);
      return id;
    });
    vi.stubGlobal('cancelAnimationFrame', (id: number) => {
      scheduled.delete(id);
    });

    const actions = getStreamBufferActions();
    actions.applyStreamEvent(
      's-drop',
      makeEvent(1, 'text.delta', { delta: 'should drop' }),
      0,
    );
    actions.applyStreamEvent(
      's-keep',
      makeEvent(2, 'text.delta', { delta: 'should keep' }),
      0,
    );

    actions.clearBuffers('s-drop');
    flushStreamBufferQueue();

    expect(getStreamBufferState().buffers['s-drop']).toBeUndefined();
    expect(getStreamBufferState().buffers['s-keep']?.[0]?.items).toEqual([
      { kind: 'text', itemIndex: 0, text: 'should keep' },
    ]);
  });
});
