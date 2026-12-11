import { beforeEach, describe, expect, it } from 'vitest';

import {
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

  it('captures error and run.state(failed) even when no open stream buffer exists', () => {
    const actions = getStreamBufferActions();
    actions.applyStreamEvent(
      's-1',
      makeEvent(
        1,
        'error',
        {
          code: 'PERMISSION_DENIED',
          message: '403 PERMISSION_DENIED: allow_full_access is false',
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
      code: 'PERMISSION_DENIED',
      message: '403 PERMISSION_DENIED: allow_full_access is false',
    });
  });

  it('synthesizes an INTERNAL_ERROR runError when run.state(failed) arrives without a prior error event', () => {
    const actions = getStreamBufferActions();
    actions.applyStreamEvent(
      's-1',
      makeEvent(
        5,
        'run.state',
        {
          status: 'failed',
          error_code: 'INTERNAL_ERROR',
          error_message:
            'full_access mode requires ExecutionBoundary.allow_full_access=True.',
        },
        'run-fail-2',
      ),
      0,
    );

    const errors = getStreamBufferState().runErrors['s-1'] ?? [];
    expect(errors).toHaveLength(1);
    expect(errors[0]).toMatchObject({
      runId: 'run-fail-2',
      code: 'INTERNAL_ERROR',
      message:
        'full_access mode requires ExecutionBoundary.allow_full_access=True.',
    });
  });
});
