import { partialMatchKey } from '@tanstack/react-query';
import { describe, expect, it } from 'vitest';

import {
  attentionQueryKeys,
  collectAttentionSessionIds,
  computeAttention,
  fetchAllAttentionPages,
  resolveAttentionWaitingSince,
} from './use-attention';

import { queryKeys, workItemQueryKeys } from '@/features/connection';
import type { InboxItem, WorkItemView } from '@/lib/api';

function makeWorkItem(overrides: Partial<WorkItemView> = {}): WorkItemView {
  return {
    id: 'wi_default',
    owner_bot_id: 'bot_alpha',
    owner_bot_name: 'Alpha',
    title: 'Default Work Item',
    description: '',
    done_means: 'Done',
    status: 'needs_you',
    priority: 'p1',
    pending_inbox_count: 0,
    pending_inbox_ids: [],
    progress: {
      total: 0,
      done: 0,
      in_progress: 0,
      needs_you: 0,
      waiting: 0,
      cancelled: 0,
    },
    revision: 1,
    created_at: '2026-12-20T08:00:00.000Z',
    updated_at: '2026-12-20T08:00:00.000Z',
    waiting_since: '2026-12-20T08:00:00.000Z',
    ...overrides,
  };
}

function makeInbox(overrides: Partial<InboxItem> = {}): InboxItem {
  return {
    id: 'inb_default',
    bot_id: 'bot_alpha',
    session_id: 'sess_1',
    kind: 'cmd',
    state: 'pending',
    title: 'Approve command',
    summary: 'Run migration script',
    payload: { command: 'pnpm migrate' },
    revision: 1,
    created_at: '2026-12-20T08:30:00.000Z',
    ...overrides,
  };
}

describe('use-attention pure model (Node)', () => {
  it('drains multi-page cursor pagination beyond 50 items without truncation or cursor cycles', async () => {
    const total = 65;
    const allItems = Array.from({ length: total }, (_, idx) =>
      makeWorkItem({
        id: `wi_${String(idx + 1).padStart(3, '0')}`,
        owner_bot_id: idx % 2 === 0 ? 'bot_alpha' : 'bot_beta',
        owner_bot_name: idx % 2 === 0 ? 'Alpha' : 'Beta',
        title: `Task ${idx + 1}`,
        created_at: `2026-12-20T08:${String(Math.floor(idx / 60)).padStart(2, '0')}:${String(idx % 60).padStart(2, '0')}.000Z`,
        waiting_since: `2026-12-20T09:${String(Math.floor(idx / 60)).padStart(2, '0')}:${String(idx % 60).padStart(2, '0')}.000Z`,
      }),
    );

    const requestedCursors: Array<string | undefined> = [];
    const fetched = await fetchAllAttentionPages(async (cursor) => {
      requestedCursors.push(cursor);
      const start = cursor ? Number.parseInt(cursor, 10) : 0;
      const slice = allItems.slice(start, start + 25);
      const next = start + 25;
      return Promise.resolve({
        items: slice,
        has_more: next < allItems.length,
        next_cursor: next < allItems.length ? String(next) : null,
      });
    });

    expect(requestedCursors).toEqual([undefined, '25', '50']);
    expect(fetched).toHaveLength(65);

    const summary = computeAttention({
      needsYouWorkItems: fetched,
      pendingInbox: [
        makeInbox({
          id: 'inb_cmd_1',
          bot_id: 'bot_gamma',
          created_at: '2026-12-20T07:59:00.000Z',
        }),
      ],
    });

    expect(summary.count).toBe(66);
    expect(summary.items).toHaveLength(66);
    expect(summary.oldestWaitingAt).toBe('2026-12-20T07:59:00.000Z');
    expect(summary.byBotId.get('bot_alpha')?.count).toBe(33);
    expect(summary.byBotId.get('bot_beta')?.count).toBe(32);
    expect(summary.byBotId.get('bot_gamma')?.count).toBe(1);

    // Repeating cursor guard breaks cleanly without looping forever
    let calls = 0;
    const guarded = await fetchAllAttentionPages(async () => {
      calls += 1;
      return Promise.resolve({
        items: [makeWorkItem({ id: `wi_loop_${calls}` })],
        has_more: true,
        next_cursor: 'stuck-cursor',
      });
    });
    expect(calls).toBe(2);
    expect(guarded).toHaveLength(2);
  });

  it('deduplicates needs_you WorkItems and linked choice Inbox items strictly by item_id', () => {
    const wiByPayload = makeWorkItem({
      id: 'wi_release',
      owner_bot_id: 'bot_alpha',
      title: 'Confirm release target',
      waiting_since: '2026-12-20T08:00:00.000Z',
      pending_inbox_count: 1,
      pending_inbox_ids: [],
    });
    const choiceByItemId = makeInbox({
      id: 'inb_choice_1',
      bot_id: 'bot_alpha',
      kind: 'choice',
      title: 'Pick staging or prod',
      summary: 'Staging vs Prod',
      payload: { item_id: 'wi_release' },
      created_at: '2026-12-20T08:00:05.000Z',
    });

    const wiByPendingList = makeWorkItem({
      id: 'wi_schema',
      owner_bot_id: 'bot_alpha',
      title: 'Approve schema change',
      waiting_since: '2026-12-20T08:10:00.000Z',
      pending_inbox_count: 1,
      pending_inbox_ids: ['inb_choice_2'],
    });
    const choiceByWorkItemId = makeInbox({
      id: 'inb_choice_2',
      bot_id: 'bot_alpha',
      kind: 'choice',
      title: 'Confirm column drop',
      payload: { work_item_id: 'wi_schema' },
      created_at: '2026-12-20T08:10:05.000Z',
    });

    const standaloneCmd = makeInbox({
      id: 'inb_cmd_allow',
      bot_id: 'bot_beta',
      kind: 'cmd',
      title: 'Run docker build',
      payload: { command: 'docker build .' },
      created_at: '2026-12-20T08:05:00.000Z',
    });

    // Duplicate unattached choice inboxes sharing the same item_id also dedupe to 1
    const orphanChoiceA = makeInbox({
      id: 'inb_orphan_1',
      bot_id: 'bot_beta',
      kind: 'choice',
      title: 'Orphan ask v1',
      payload: { item_id: 'wi_unlisted' },
      created_at: '2026-12-20T08:15:00.000Z',
    });
    const orphanChoiceB = makeInbox({
      id: 'inb_orphan_2',
      bot_id: 'bot_beta',
      kind: 'choice',
      title: 'Orphan ask v2',
      payload: { item_id: 'wi_unlisted' },
      created_at: '2026-12-20T08:20:00.000Z',
    });

    // Non-needs_you work items and resolved inbox items are ignored
    const nonNeedsYou = makeWorkItem({
      id: 'wi_done',
      status: 'done',
    });
    const resolvedInbox = makeInbox({
      id: 'inb_resolved',
      state: 'resolved',
    });

    const summary = computeAttention({
      needsYouWorkItems: [wiByPayload, wiByPendingList, nonNeedsYou],
      pendingInbox: [
        choiceByItemId,
        choiceByWorkItemId,
        standaloneCmd,
        orphanChoiceA,
        orphanChoiceB,
        resolvedInbox,
      ],
    });

    expect(summary.count).toBe(5);
    expect(summary.items.map((item) => item.id)).toEqual([
      'work_item:wi_release',
      'inbox:inb_cmd_allow',
      'work_item:wi_schema',
      'inbox:inb_orphan_1',
      'inbox:inb_orphan_2',
    ]);
    expect(summary.items[0]?.workItemId).toBe('wi_release');
    expect(summary.items[0]?.inboxId).toBe('inb_choice_1');
    expect(summary.items[0]?.linkedInboxItems).toHaveLength(1);
    expect(summary.byBotId.get('bot_alpha')?.count).toBe(2);
    expect(summary.byBotId.get('bot_beta')?.count).toBe(3);
    expect(summary.oldestWaitingAt).toBe('2026-12-20T08:00:00.000Z');
  });

  it('aggregates all 6 blocking kinds, counts k>=2 concurrent pending choices on one work item as k (never k+1), and prioritizes inbox session_id', () => {
    const parentWorkItem = makeWorkItem({
      id: 'wi_multi',
      owner_bot_id: 'bot_lead',
      session_id: 'sess_parent',
      title: 'Multi-ask parent work item',
      pending_inbox_ids: ['inb_c1', 'inb_c2'],
      waiting_since: '2026-12-20T08:00:00.000Z',
    });
    const concurrentChoice1 = makeInbox({
      id: 'inb_c1',
      bot_id: 'bot_dev',
      session_id: 'sess_child_1',
      kind: 'choice',
      title: 'Sub-worker ask 1',
      payload: { work_item_id: 'wi_multi' },
      created_at: '2026-12-20T08:01:00.000Z',
    });
    const concurrentChoice2 = makeInbox({
      id: 'inb_c2',
      bot_id: 'bot_qa',
      session_id: 'sess_child_2',
      kind: 'choice',
      title: 'Sub-worker ask 2',
      payload: { work_item_id: 'wi_multi' },
      created_at: '2026-12-20T08:02:00.000Z',
    });
    const cmd = makeInbox({
      id: 'inb_cmd',
      bot_id: 'bot_dev',
      session_id: 'sess_cmd',
      kind: 'cmd',
      title: 'Run migration',
      created_at: '2026-12-20T08:03:00.000Z',
    });
    const offer = makeInbox({
      id: 'inb_offer',
      bot_id: 'bot_lead',
      session_id: 'sess_parent',
      kind: 'bot_offer',
      title: 'Create sec-auditor',
      created_at: '2026-12-20T08:04:00.000Z',
    });
    const soulEdit = makeInbox({
      id: 'inb_soul',
      bot_id: 'bot_dev',
      session_id: 'sess_dev',
      kind: 'soul_edit',
      title: 'Update SOUL.md',
      created_at: '2026-12-20T08:05:00.000Z',
    });
    const memCand = makeInbox({
      id: 'inb_mem',
      bot_id: 'bot_qa',
      session_id: 'sess_qa',
      kind: 'memory_candidate',
      title: 'Promote CI rule',
      created_at: '2026-12-20T08:06:00.000Z',
    });
    const fail = makeInbox({
      id: 'inb_fail',
      bot_id: 'bot_ops',
      session_id: 'sess_ops',
      kind: 'fail',
      title: 'Nightly sync failed',
      created_at: '2026-12-20T08:07:00.000Z',
    });

    const summary = computeAttention({
      needsYouWorkItems: [parentWorkItem],
      pendingInbox: [
        concurrentChoice1,
        concurrentChoice2,
        cmd,
        offer,
        soulEdit,
        memCand,
        fail,
      ],
    });

    // 2 concurrent choices on 1 work_item = 2 (NOT 3), plus 5 other kinds = 7 total
    expect(summary.count).toBe(7);
    expect(summary.items.map((item) => item.inboxKind)).toEqual([
      'choice',
      'choice',
      'cmd',
      'bot_offer',
      'soul_edit',
      'memory_candidate',
      'fail',
    ]);
    expect(summary.items.some((item) => item.id === 'work_item:wi_multi')).toBe(
      false,
    );
    expect(summary.items[0]?.sessionId).toBe('sess_child_1');
    expect(summary.items[0]?.deckTargetId).toBe('inbox:inb_c1');
    expect(summary.items[1]?.sessionId).toBe('sess_child_2');
    expect(summary.items[1]?.deckTargetId).toBe('inbox:inb_c2');
  });

  it('sorts strictly ascending by waiting_since regardless of newer updated_at from regular comments', () => {
    const oldestWaitingWithFreshComment = makeWorkItem({
      id: 'wi_oldest',
      title: 'Waiting longest with fresh comment',
      created_at: '2026-12-19T10:00:00.000Z',
      waiting_since: '2026-12-20T06:00:00.000Z',
      // A new normal comment bumped updated_at to the very latest timestamp
      updated_at: '2026-12-23T01:59:00.000Z',
    });
    const newerWaitingOlderUpdate = makeWorkItem({
      id: 'wi_newer',
      title: 'Entered needs_you later',
      created_at: '2026-12-18T00:00:00.000Z',
      waiting_since: '2026-12-20T09:00:00.000Z',
      updated_at: '2026-12-20T09:00:00.000Z',
    });
    const middleCmd = makeInbox({
      id: 'inb_middle',
      kind: 'cmd',
      title: 'Approve curl',
      created_at: '2026-12-20T07:30:00.000Z',
    });

    const summary = computeAttention({
      needsYouWorkItems: [
        newerWaitingOlderUpdate,
        oldestWaitingWithFreshComment,
      ],
      pendingInbox: [middleCmd],
    });

    expect(summary.items.map((item) => item.id)).toEqual([
      'work_item:wi_oldest',
      'inbox:inb_middle',
      'work_item:wi_newer',
    ]);
    expect(summary.oldestWaitingAt).toBe('2026-12-20T06:00:00.000Z');
  });

  it('falls back safely to created_at when waiting_since is missing, null, blank, or unparseable', () => {
    const missingWaitingSince = makeWorkItem({
      id: 'wi_missing',
      waiting_since: undefined,
      created_at: '2026-12-20T05:00:00.000Z',
      updated_at: '2026-12-22T12:00:00.000Z',
    });
    const nullWaitingSince = makeWorkItem({
      id: 'wi_null',
      waiting_since: null,
      created_at: '2026-12-20T07:00:00.000Z',
      updated_at: '2026-12-20T07:01:00.000Z',
    });
    const blankWaitingSince = makeWorkItem({
      id: 'wi_blank',
      waiting_since: '   ',
      created_at: '2026-12-20T06:00:00.000Z',
      updated_at: '2026-12-22T18:00:00.000Z',
    });
    const invalidWaitingSince = makeWorkItem({
      id: 'wi_invalid',
      waiting_since: 'not-a-valid-iso-timestamp',
      created_at: '2026-12-20T05:30:00.000Z',
      updated_at: '2026-12-22T20:00:00.000Z',
    });

    expect(resolveAttentionWaitingSince(missingWaitingSince)).toBe(
      '2026-12-20T05:00:00.000Z',
    );
    expect(resolveAttentionWaitingSince(nullWaitingSince)).toBe(
      '2026-12-20T07:00:00.000Z',
    );
    expect(resolveAttentionWaitingSince(blankWaitingSince)).toBe(
      '2026-12-20T06:00:00.000Z',
    );
    expect(resolveAttentionWaitingSince(invalidWaitingSince)).toBe(
      '2026-12-20T05:30:00.000Z',
    );

    const summary = computeAttention({
      needsYouWorkItems: [
        nullWaitingSince,
        invalidWaitingSince,
        blankWaitingSince,
        missingWaitingSince,
      ],
      pendingInbox: [],
    });

    expect(summary.items.map((item) => item.id)).toEqual([
      'work_item:wi_missing',
      'work_item:wi_invalid',
      'work_item:wi_blank',
      'work_item:wi_null',
    ]);
    expect(summary.oldestWaitingAt).toBe('2026-12-20T05:00:00.000Z');
  });

  it('matches queryKeys.inbox() / ["inbox"] and workItemQueryKeys.all() under TanStack partialMatchKey', () => {
    expect(
      partialMatchKey(attentionQueryKeys.pendingInbox(), queryKeys.inbox()),
    ).toBe(true);
    expect(partialMatchKey(attentionQueryKeys.pendingInbox(), ['inbox'])).toBe(
      true,
    );
    expect(
      partialMatchKey(
        attentionQueryKeys.needsYouWorkItems(),
        workItemQueryKeys.all(),
      ),
    ).toBe(true);
  });

  it('collects session IDs from both work items and cross-session linkedInboxItems for sidebar collapse exemption', () => {
    const workItem = makeWorkItem({
      id: 'wi_cross_session',
      session_id: 'sess_home',
      pending_inbox_ids: ['inb_sub_a', 'inb_sub_b'],
    });
    const inboxSubA = makeInbox({
      id: 'inb_sub_a',
      kind: 'choice',
      session_id: 'sess_child_a',
      payload: { item_id: 'wi_cross_session' },
      created_at: '2026-12-20T08:01:00.000Z',
    });
    const inboxSubB = makeInbox({
      id: 'inb_sub_b',
      kind: 'choice',
      session_id: 'sess_child_b',
      payload: { item_id: 'wi_cross_session' },
      created_at: '2026-12-20T08:02:00.000Z',
    });

    const summary = computeAttention({
      needsYouWorkItems: [workItem],
      pendingInbox: [inboxSubA, inboxSubB],
    });
    const sessionIds = collectAttentionSessionIds(summary.items);

    expect(sessionIds).toEqual(
      new Set(['sess_home', 'sess_child_a', 'sess_child_b']),
    );
  });

  it('returns empty summary cleanly when there are no pending items', () => {
    const summary = computeAttention({
      needsYouWorkItems: [],
      pendingInbox: [],
    });
    expect(summary.count).toBe(0);
    expect(summary.items).toEqual([]);
    expect(summary.byBotId.size).toBe(0);
    expect(summary.oldestWaitingAt).toBeNull();
  });
});
