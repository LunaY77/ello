import { describe, expect, it } from 'vitest';

import {
  clearDeckDraft,
  createEmptyDeckDraft,
  createLockedDeckQueue,
  formatDeckStatusLabel,
  getDeckQueueProgress,
  getDeckStackDepth,
  getNextDeckItemId,
  hasUnsavedDeckDraft,
  isDeckOpenable,
  isDeckQueueActionable,
  makeDeckDraftKey,
  readDeckDraft,
  reconcileDeckQueue,
  resolveAnchoredTranscriptMessageIds,
  sortNeedsYouByWaitOrder,
  stripLeadingAtPrefix,
  toBotItemIconStatus,
  writeDeckDraft,
  type DeckItem,
  type DeckTranscriptMessage,
} from './deck-types';

function makeItem(id: string, overrides: Partial<DeckItem> = {}): DeckItem {
  return {
    id,
    title: `Task ${id}`,
    status: 'needs_you',
    waitStartedAt: 1_000,
    bot: { id: `bot-${id}`, name: `Bot ${id}` },
    activities: [],
    ...overrides,
  };
}

describe('Redesign/05-Deck pure queue, draft, and anchor logic', () => {
  it('excludes command approvals from both Deck queue and direct opening', () => {
    const cmdApproval = makeItem('cmd-1', {
      kind: 'command_approval',
      status: 'needs_you',
      waitStartedAt: 100,
    });
    const workItem = makeItem('wi-1', {
      kind: 'work_item',
      status: 'needs_you',
      waitStartedAt: 500,
    });

    expect(isDeckQueueActionable(cmdApproval)).toBe(false);
    expect(isDeckOpenable(cmdApproval)).toBe(false);
    expect(isDeckQueueActionable(workItem)).toBe(true);
    expect(isDeckOpenable(workItem)).toBe(true);

    const queue = createLockedDeckQueue([cmdApproval, workItem], 'cmd-1');
    expect(queue.lockedOrder).toEqual(['wi-1']);
    expect(queue.currentItemId).toBe('wi-1');
  });

  it('locks cross-Bot queue order by longest wait on open and appends newcomers strictly to tail', () => {
    const oldest = makeItem('a', { waitStartedAt: 1_000 });
    const middle = makeItem('b', { waitStartedAt: 2_000 });
    const newest = makeItem('c', { waitStartedAt: 3_000 });

    const initial = createLockedDeckQueue([newest, oldest, middle]);
    expect(initial.lockedOrder).toEqual(['a', 'b', 'c']);
    expect(initial.currentItemId).toBe('a');

    // Even if an existing item's waitStartedAt mutates OR a newcomer has an earlier timestamp,
    // locked items keep their order and newcomers append to the tail.
    const urgentNewcomer = makeItem('d', { waitStartedAt: 500 });
    const mutatedC = makeItem('c', { waitStartedAt: 100 });
    const cmdApproval = makeItem('cmd-x', {
      kind: 'command_approval',
      waitStartedAt: 10,
    });

    const reconciled = reconcileDeckQueue(initial, [
      urgentNewcomer,
      mutatedC,
      middle,
      oldest,
      cmdApproval,
    ]);
    expect(reconciled.lockedOrder).toEqual(['a', 'b', 'c', 'd']);
    expect(reconciled.currentItemId).toBe('a');
  });

  it('skips closed/cancelled non-current items while keeping current item visible after answering', () => {
    const a = makeItem('a', { waitStartedAt: 1_000 });
    const b = makeItem('b', { waitStartedAt: 2_000 });
    const c = makeItem('c', { waitStartedAt: 3_000 });

    const queue = createLockedDeckQueue([a, b, c]);
    // User answers 'a' (transitions to in_progress) while 'b' is cancelled elsewhere
    const latest = [
      makeItem('a', { status: 'in_progress', waitStartedAt: 1_000 }),
      makeItem('b', { status: 'cancelled', waitStartedAt: 2_000 }),
      c,
    ];
    const answeredQueue = { ...queue, answeredIds: ['a'] };

    const reconciled = reconcileDeckQueue(answeredQueue, latest);
    expect(reconciled.lockedOrder).toEqual(['a', 'c']);
    expect(reconciled.currentItemId).toBe('a');
    expect(getNextDeckItemId(answeredQueue, latest)).toBe('c');

    const progress = getDeckQueueProgress(answeredQueue, latest);
    expect(progress.remainingOthersCount).toBe(1);
    expect(progress.remainingTotalCount).toBe(1);
  });

  it('supports opening a non-needs_you item while preserving locked needs_you queue behind it', () => {
    const active = makeItem('review-1', { status: 'in_progress' });
    const wait1 = makeItem('n-1', { waitStartedAt: 100 });
    const wait2 = makeItem('n-2', { waitStartedAt: 200 });

    const queue = createLockedDeckQueue([wait2, active, wait1], 'review-1');
    expect(queue.currentItemId).toBe('review-1');
    expect(queue.lockedOrder).toEqual(['review-1', 'n-1', 'n-2']);
    expect(getNextDeckItemId(queue, [wait2, active, wait1])).toBe('n-1');
  });

  it('wraps around cleanly when skipping items and returns null once all are resolved', () => {
    const a = makeItem('a', { waitStartedAt: 100 });
    const b = makeItem('b', { waitStartedAt: 200 });
    const c = makeItem('c', { waitStartedAt: 300 });
    const all = [a, b, c];

    let queue = createLockedDeckQueue(all);
    expect(getNextDeckItemId(queue, all)).toBe('b');

    // Skip to b, then c, then wrap back to a
    queue = { ...queue, currentItemId: 'b', skippedIds: ['a'] };
    expect(getNextDeckItemId(queue, all)).toBe('c');

    queue = { ...queue, currentItemId: 'c', skippedIds: ['a', 'b'] };
    expect(getNextDeckItemId(queue, all)).toBe('a');

    // Answer all three -> next is null
    const finished = { ...queue, answeredIds: ['a', 'b', 'c'] };
    expect(getNextDeckItemId(finished, all)).toBeNull();
  });

  it('computes stack depth accurately (0 for <=1, 1 for 2, 2 for >=3)', () => {
    expect(getDeckStackDepth(0)).toBe(0);
    expect(getDeckStackDepth(1)).toBe(0);
    expect(getDeckStackDepth(2)).toBe(1);
    expect(getDeckStackDepth(3)).toBe(2);
    expect(getDeckStackDepth(9)).toBe(2);
  });

  it('isolates drafts strictly by item:<id> key without cross-item bleed', () => {
    expect(makeDeckDraftKey('abc')).toBe('item:abc');
    expect(hasUnsavedDeckDraft(createEmptyDeckDraft())).toBe(false);

    let store = writeDeckDraft({}, 'item-1', {
      text: 'Draft for one',
      selectedOptionIds: ['opt-a'],
    });
    store = writeDeckDraft(store, 'item-2', {
      mode: 'note',
      followUpText: 'Follow up for two',
    });

    const d1 = readDeckDraft(store, 'item-1');
    const d2 = readDeckDraft(store, 'item-2');
    const d3 = readDeckDraft(store, 'item-3');

    expect(d1.text).toBe('Draft for one');
    expect(d1.followUpText).toBe('');
    expect(d2.mode).toBe('note');
    expect(d2.text).toBe('');
    expect(d2.followUpText).toBe('Follow up for two');
    expect(hasUnsavedDeckDraft(d1)).toBe(true);
    expect(hasUnsavedDeckDraft(d2)).toBe(true);
    expect(hasUnsavedDeckDraft(d3)).toBe(false);

    store = clearDeckDraft(store, 'item-1');
    expect(hasUnsavedDeckDraft(readDeckDraft(store, 'item-1'))).toBe(false);
    expect(readDeckDraft(store, 'item-2').followUpText).toBe(
      'Follow up for two',
    );

    // Prototype property names must never leak or pollute Object.prototype
    const specialIds = ['__proto__', 'toString', 'constructor'];
    let protoSafeStore: Record<
      string,
      ReturnType<typeof createEmptyDeckDraft>
    > = {};
    for (const specialId of specialIds) {
      expect(
        hasUnsavedDeckDraft(readDeckDraft(protoSafeStore, specialId)),
      ).toBe(false);
      protoSafeStore = writeDeckDraft(protoSafeStore, specialId, {
        text: `draft-${specialId}`,
      });
      expect(readDeckDraft(protoSafeStore, specialId).text).toBe(
        `draft-${specialId}`,
      );
      protoSafeStore = clearDeckDraft(protoSafeStore, specialId);
      expect(
        hasUnsavedDeckDraft(readDeckDraft(protoSafeStore, specialId)),
      ).toBe(false);
    }
    expect(({} as Record<string, unknown>)['item:__proto__']).toBeUndefined();
  });

  it('resolves anchored transcript message IDs including same-run assistant reply and rejects unreachable anchors', () => {
    const messages: DeckTranscriptMessage[] = [
      { id: 'm1', nodeId: 'n1', seq: 1, role: 'user', content: 'hi' },
      {
        id: 'm2',
        nodeId: 'n2',
        seq: 2,
        runId: 'run-1',
        role: 'assistant',
        content: 'earlier reply',
      },
      {
        id: 'm3',
        nodeId: 'n3',
        seq: 4,
        runId: 'run-2',
        role: 'assistant',
        content: 'target assistant reply',
      },
      {
        id: 'm4',
        nodeId: 'n4',
        seq: 5,
        runId: 'run-2',
        role: 'activity',
        content: 'asked question',
      },
    ];

    // Activity anchor with runId highlights both the activity and nearest preceding assistant reply in same run
    expect(
      resolveAnchoredTranscriptMessageIds(messages, {
        sessionId: 's1',
        nodeId: 'n4',
        seq: 5,
        runId: 'run-2',
        reachable: true,
      }),
    ).toEqual(['m4', 'm3']);

    // Activity node omitted from condensed excerpt still anchors nearest assistant reply in same runId
    expect(
      resolveAnchoredTranscriptMessageIds(messages.slice(0, 3), {
        sessionId: 's1',
        nodeId: 'n-omitted',
        seq: 6,
        runId: 'run-2',
        reachable: true,
      }),
    ).toEqual(['m3']);

    // User message anchor highlights only the user message itself
    expect(
      resolveAnchoredTranscriptMessageIds(messages, {
        sessionId: 's1',
        nodeId: 'n1',
        seq: 1,
        reachable: true,
      }),
    ).toEqual(['m1']);

    // Retracted (reachable: false) never anchors any message
    expect(
      resolveAnchoredTranscriptMessageIds(messages, {
        sessionId: 's1',
        nodeId: 'n3',
        seq: 4,
        runId: 'run-2',
        reachable: false,
      }),
    ).toEqual([]);
  });

  it('strips accidental leading @ prefixes and formats bilingual statuses cleanly', () => {
    expect(stripLeadingAtPrefix('@主控')).toBe('主控');
    expect(stripLeadingAtPrefix('@@backend-dev')).toBe('backend-dev');
    expect(stripLeadingAtPrefix('  前端  ')).toBe('前端');

    expect(toBotItemIconStatus('cancelled')).toBe('canceled');
    expect(toBotItemIconStatus('needs_you')).toBe('needs_you');

    expect(formatDeckStatusLabel('needs_you', 'zh-CN')).toBe('等你处理');
    expect(formatDeckStatusLabel('needs_you', 'en')).toBe('Needs you');
    expect(formatDeckStatusLabel('in_progress', 'zh-CN')).toBe('进行中');
    expect(formatDeckStatusLabel('in_progress', 'en')).toBe('In progress');
    expect(formatDeckStatusLabel('waiting', 'en')).toBe('Waiting');
    expect(formatDeckStatusLabel('done', 'en')).toBe('Done');
    expect(formatDeckStatusLabel('cancelled', 'en')).toBe('Cancelled');

    // sortNeedsYouByWaitOrder keeps stable tie-break order
    const tie1 = makeItem('t1', { waitStartedAt: 500 });
    const tie2 = makeItem('t2', { waitStartedAt: 500 });
    expect(sortNeedsYouByWaitOrder([tie1, tie2]).map((i) => i.id)).toEqual([
      't1',
      't2',
    ]);
  });
});
