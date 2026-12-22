import { describe, expect, it } from 'vitest';

import {
  placeSessionApprovals,
  selectUnrenderedSessionApprovals,
  type ApprovalAnchorTurn,
} from './live-approvals';

import type { InboxItem } from '@/lib/api';

function makeInbox(overrides: Partial<InboxItem> = {}): InboxItem {
  return {
    id: 'inb_1',
    kind: 'choice',
    state: 'pending',
    bot_id: 'bot_1',
    session_id: 's_1',
    run_id: null,
    title: '选择下一步',
    summary: '',
    payload: { options: [{ id: 'a', label: '选项 A', recommended: true }] },
    resolution: null,
    created_at: '2026-12-19T08:00:05.000Z',
    resolved_at: null,
    expires_at: null,
    revision: 1,
    ...overrides,
  };
}

function makeTurn(key: string, runId: string, at: string): ApprovalAnchorTurn {
  return {
    key,
    steps: [
      { kind: 'run.started', key: `${key}:start`, turn: false, runId, at },
      {
        kind: 'text',
        key: `${key}:text`,
        turn: false,
        seq: 1,
        at,
        text: 'hello',
        refusal: false,
        runId,
      },
      {
        kind: 'run.ended',
        key: `${key}:end`,
        turn: false,
        runId,
        at,
        startedAt: at,
        status: 'completed',
        errorCode: null,
        errorMessage: null,
        text: 'hello',
        changedFiles: [],
      },
    ],
  };
}

describe('live-approvals selection & placement', () => {
  it('retains pending session approvals and choice history (including transient refetch overlap) while skipping rendered IDs', () => {
    const pendingChoice = makeInbox({ id: 'inb_pending', state: 'pending' });
    const renderedCmd = makeInbox({
      id: 'inb_rendered',
      kind: 'cmd',
      state: 'pending',
    });
    const resolvedChoice = makeInbox({
      id: 'inb_resolved_choice',
      kind: 'choice',
      state: 'resolved',
    });
    const transientHistoryChoice = makeInbox({
      id: 'inb_transient_choice',
      kind: 'choice',
      state: 'pending',
    });
    const resolvedCmd = makeInbox({
      id: 'inb_resolved_cmd',
      kind: 'cmd',
      state: 'resolved',
    });
    const otherSession = makeInbox({
      id: 'inb_other',
      session_id: 's_other',
    });

    const selected = selectUnrenderedSessionApprovals(
      [pendingChoice, renderedCmd, otherSession],
      's_1',
      new Set(['inb_rendered']),
      [resolvedChoice, transientHistoryChoice, resolvedCmd],
    );

    expect(selected.map((item) => item.id)).toEqual([
      'inb_pending',
      'inb_resolved_choice',
      'inb_transient_choice',
    ]);
  });

  it('permanently anchors choices to their source turn by run_id or timestamp and keeps only unmatched live-run cmd approvals in tail', () => {
    const turn1 = makeTurn('turn:1', 'run_1', '2026-12-19T08:00:00.000Z');
    const turn2 = makeTurn('turn:2', 'run_2', '2026-12-19T08:02:00.000Z');

    const anchoredByRun = makeInbox({
      id: 'inb_run1',
      run_id: 'run_1',
      created_at: '2026-12-19T08:00:10.000Z',
    });
    const anchoredByTime = makeInbox({
      id: 'inb_time1',
      run_id: null,
      created_at: '2026-12-19T08:01:00.000Z',
    });
    const standaloneOnLatestTurn = makeInbox({
      id: 'inb_choice_turn2',
      kind: 'choice',
      run_id: null,
      created_at: '2026-12-19T08:03:00.000Z',
    });
    const liveStreamingCmd = makeInbox({
      id: 'inb_live_cmd_tail',
      kind: 'cmd',
      run_id: 'run_3_streaming',
      created_at: '2026-12-19T08:04:00.000Z',
    });

    const placement = placeSessionApprovals(
      [turn1, turn2],
      [liveStreamingCmd, standaloneOnLatestTurn, anchoredByTime, anchoredByRun],
    );

    expect(placement.afterTurn.get('turn:1')?.map((item) => item.id)).toEqual([
      'inb_run1',
      'inb_time1',
    ]);
    // 无 run_id 的 choice 锚定在 turn:2 而非 tail，后续新消息流式输出时不会跳到正文底部
    expect(placement.afterTurn.get('turn:2')?.map((item) => item.id)).toEqual([
      'inb_choice_turn2',
    ]);
    expect(placement.tail.map((item) => item.id)).toEqual([
      'inb_live_cmd_tail',
    ]);
  });

  it('anchors clock-skewed early choice to the first turn instead of dropping it to the bottom after newer turns', () => {
    const turn1 = makeTurn('turn:1', 'run_1', '2026-12-19T08:00:02.000Z');
    const turn2 = makeTurn('turn:2', 'run_2', '2026-12-19T08:05:00.000Z');
    const slightlyEarlyChoice = makeInbox({
      id: 'inb_early',
      kind: 'choice',
      run_id: null,
      created_at: '2026-12-19T08:00:00.000Z',
    });

    const placement = placeSessionApprovals(
      [turn1, turn2],
      [slightlyEarlyChoice],
    );

    expect(placement.afterTurn.get('turn:1')?.map((item) => item.id)).toEqual([
      'inb_early',
    ]);
    expect(placement.tail).toHaveLength(0);
  });
});
