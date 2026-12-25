import { afterEach, beforeEach, describe, expect, it } from 'vitest';

import {
  DELEGATION_VISIBILITY_STORAGE_KEY,
  MAX_DELEGATION_VISIBILITY_SESSIONS,
  STALE_COMPLETED_TTL_MS,
  deriveDelegationFingerprint,
  deriveSettledAt,
  evaluateDelegationVisibility,
  filterVisibleDelegations,
  getDelegationVisibilityActions,
  getDelegationVisibilityState,
  rehydrateDelegationVisibility,
  resetDelegationVisibilityState,
  type DelegationVisibilityTarget,
} from './delegation-visibility';

function makeItem(
  overrides: Partial<DelegationVisibilityTarget> & { id: string },
): DelegationVisibilityTarget {
  return {
    status: 'completed',
    startedAt: '2026-12-25T08:00:00.000Z',
    elapsedSeconds: 60,
    ...overrides,
  };
}

describe('delegation-visibility store & lifecycle rules (Node)', () => {
  const memoryStorage = new Map<string, string>();
  const mockLocalStorage: Storage = {
    get length() {
      return memoryStorage.size;
    },
    clear: () => {
      memoryStorage.clear();
    },
    getItem: (key: string) => memoryStorage.get(key) ?? null,
    key: (index: number) => Array.from(memoryStorage.keys())[index] ?? null,
    removeItem: (key: string) => {
      memoryStorage.delete(key);
    },
    setItem: (key: string, value: string) => {
      memoryStorage.set(key, value);
    },
  };

  beforeEach(() => {
    memoryStorage.clear();
    Object.defineProperty(globalThis, 'window', {
      value: { localStorage: mockLocalStorage },
      configurable: true,
      writable: true,
    });
    resetDelegationVisibilityState();
  });

  afterEach(() => {
    resetDelegationVisibilityState();
    memoryStorage.clear();
  });

  describe('deriveSettledAt & deriveDelegationFingerprint', () => {
    it('prefers completedAt when available and derives deterministically from startedAt + elapsedSeconds otherwise', () => {
      const withCompletedAt = makeItem({
        id: 'd1',
        startedAt: '2026-12-25T08:00:00.000Z',
        completedAt: '2026-12-25T08:02:15.500Z',
        elapsedSeconds: 999,
      });
      expect(deriveSettledAt(withCompletedAt)).toBe('2026-12-25T08:02:15.500Z');
      expect(deriveDelegationFingerprint(withCompletedAt)).toBe(
        'completed:2026-12-25T08:02:15.500Z',
      );

      const withoutCompletedAt = makeItem({
        id: 'd2',
        startedAt: '2026-12-25T08:00:00Z',
        elapsedSeconds: 125,
      });
      expect(deriveSettledAt(withoutCompletedAt)).toBe(
        '2026-12-25T08:02:05.000Z',
      );
      expect(deriveDelegationFingerprint(withoutCompletedAt)).toBe(
        'completed:2026-12-25T08:00:00Z:125',
      );
    });

    it('returns null settledAt for missing or unparseable timestamps and guards negative/NaN elapsedSeconds', () => {
      expect(
        deriveSettledAt({
          startedAt: null,
          completedAt: null,
          elapsedSeconds: 10,
        }),
      ).toBeNull();
      expect(
        deriveSettledAt({
          startedAt: '2026-12-25T08:00:00.000Z',
          elapsedSeconds: Number.NaN,
        }),
      ).toBe('2026-12-25T08:00:00.000Z');
      expect(
        deriveDelegationFingerprint({
          status: 'failed',
          startedAt: '2026-12-25T08:00:00.000Z',
          elapsedSeconds: -5,
        }),
      ).toBe('failed:2026-12-25T08:00:00.000Z:0');
    });
  });

  describe('4 lifecycle rules', () => {
    const nowMs = Date.parse('2026-12-25T10:00:00.000Z');

    it('Rule 1: running and needs_you are always visible and flag stale dismissedById for cleanup', () => {
      const running = makeItem({ id: 'd-run', status: 'running' });
      const needsYou = makeItem({ id: 'd-ask', status: 'needs_you' });
      const record = {
        retiredBeforeAt: '2026-12-25T12:00:00.000Z',
        dismissedById: {
          'd-run': 'completed:2026-12-25T07:00:00.000Z:30',
          'd-ask': 'failed:2026-12-25T07:00:00.000Z:30',
        },
        touchedAt: nowMs,
      };

      const evaluation = evaluateDelegationVisibility(
        [running, needsYou],
        record,
        nowMs,
      );
      expect(evaluation.visibleItems.map((i) => i.id)).toEqual([
        'd-run',
        'd-ask',
      ]);
      expect(evaluation.staleDismissedIds).toEqual(['d-run', 'd-ask']);
      expect(evaluation.expiredBy24h).toBe(false);
    });

    it('Rule 2: failed is immune to retiredBeforeAt, 24h expiry, and clearCompletedDelegations, hiding only on exact fingerprint dismiss', () => {
      const oldFailed = makeItem({
        id: 'd-fail',
        status: 'failed',
        startedAt: '2026-12-20T08:00:00.000Z',
        elapsedSeconds: 45,
      });
      const completed = makeItem({
        id: 'd-done',
        status: 'completed',
        startedAt: '2026-12-20T08:00:00.000Z',
        elapsedSeconds: 45,
      });

      const actions = getDelegationVisibilityActions();
      // Even with a newer turn waterline, failed stays visible while completed retires
      actions.retireCompletedOnNewTurn('host-a', 'sess-1', {
        nowIso: '2026-12-25T09:00:00.000Z',
        nowMs,
      });
      const recAfterRetire =
        getDelegationVisibilityState().byHost['host-a']?.['sess-1'];
      expect(
        filterVisibleDelegations([oldFailed, completed], recAfterRetire, nowMs),
      ).toEqual([oldFailed]);

      // Batch clearCompleted never hides failed
      actions.clearSessionVisibility('host-a', 'sess-1');
      const snapshot = actions.clearCompletedDelegations(
        'host-a',
        'sess-1',
        [oldFailed, completed],
        nowMs,
      );
      expect(snapshot.clearedIds).toEqual(['d-done']);
      const recAfterClear =
        getDelegationVisibilityState().byHost['host-a']?.['sess-1'];
      expect(
        filterVisibleDelegations([oldFailed, completed], recAfterClear, nowMs),
      ).toEqual([oldFailed]);

      // Explicit single dismiss hides failed for matching fingerprint only
      actions.dismissDelegation('host-a', 'sess-1', oldFailed, nowMs);
      const recAfterDismiss =
        getDelegationVisibilityState().byHost['host-a']?.['sess-1'];
      expect(
        filterVisibleDelegations([oldFailed], recAfterDismiss, nowMs),
      ).toEqual([]);
    });

    it('Rule 3: retires completed items on new idle turn waterline and expires all-completed sessions older than 24h', () => {
      const actions = getDelegationVisibilityActions();
      const earlierDone = makeItem({
        id: 'd-1',
        status: 'completed',
        startedAt: '2026-12-25T08:00:00.000Z',
        elapsedSeconds: 120, // settled 08:02:00Z
      });
      const laterDone = makeItem({
        id: 'd-2',
        status: 'completed',
        startedAt: '2026-12-25T09:10:00.000Z',
        elapsedSeconds: 60, // settled 09:11:00Z
      });

      actions.retireCompletedOnNewTurn('host-a', 'sess-turn', {
        nowIso: '2026-12-25T09:00:00.000Z',
        nowMs,
      });
      const rec =
        getDelegationVisibilityState().byHost['host-a']?.['sess-turn'];
      expect(
        filterVisibleDelegations([earlierDone, laterDone], rec, nowMs).map(
          (i) => i.id,
        ),
      ).toEqual(['d-2']);

      // 24h cold-start rule: all completed & latest > 24h ago -> empty
      const staleDone1 = makeItem({
        id: 'stale-1',
        status: 'completed',
        startedAt: '2026-12-24T08:00:00.000Z',
        elapsedSeconds: 60,
      });
      const staleDone2 = makeItem({
        id: 'stale-2',
        status: 'completed',
        startedAt: '2026-12-24T09:50:00.000Z',
        elapsedSeconds: 60, // 09:51Z -> 24h09m before 2026-12-25T10:00:00Z
      });
      const expiredEval = evaluateDelegationVisibility(
        [staleDone1, staleDone2],
        null,
        nowMs,
      );
      expect(expiredEval.visibleItems).toEqual([]);
      expect(expiredEval.expiredBy24h).toBe(true);

      // Presence of any active or failed item prevents 24h expiry
      const activeRun = makeItem({
        id: 'active-run',
        status: 'running',
        startedAt: '2026-12-25T09:59:00.000Z',
        elapsedSeconds: 60,
      });
      const mixedEval = evaluateDelegationVisibility(
        [staleDone1, activeRun],
        null,
        nowMs,
      );
      expect(mixedEval.visibleItems.map((i) => i.id)).toEqual([
        'stale-1',
        'active-run',
      ]);
      expect(mixedEval.expiredBy24h).toBe(false);

      // Within 24h stays visible
      const freshNow =
        Date.parse('2026-12-24T09:51:00.000Z') + STALE_COMPLETED_TTL_MS;
      expect(
        filterVisibleDelegations([staleDone2], null, freshNow).map((i) => i.id),
      ).toEqual(['stale-2']);
    });

    it('Rule 4: reused delegation session reappears automatically when status or settled fingerprint changes', () => {
      const actions = getDelegationVisibilityActions();
      const round1Done = makeItem({
        id: 'del-shared',
        status: 'completed',
        startedAt: '2026-12-25T08:00:00.000Z',
        elapsedSeconds: 90,
      });

      actions.dismissDelegation('host-a', 'sess-reuse', round1Done, nowMs);
      const rec =
        getDelegationVisibilityState().byHost['host-a']?.['sess-reuse'];
      expect(filterVisibleDelegations([round1Done], rec, nowMs)).toEqual([]);

      // Reused session enters running -> reappears & flags stale dismissed entry
      const round2Running = makeItem({
        id: 'del-shared',
        status: 'running',
        startedAt: '2026-12-25T09:30:00.000Z',
        elapsedSeconds: 10,
      });
      const runningEval = evaluateDelegationVisibility(
        [round2Running],
        rec,
        nowMs,
      );
      expect(runningEval.visibleItems).toEqual([round2Running]);
      expect(runningEval.staleDismissedIds).toEqual(['del-shared']);

      // Even if observed directly at round 2 completed, new fingerprint reappears
      const round2Done = makeItem({
        id: 'del-shared',
        status: 'completed',
        startedAt: '2026-12-25T09:30:00.000Z',
        elapsedSeconds: 120,
      });
      const doneEval = evaluateDelegationVisibility([round2Done], rec, nowMs);
      expect(doneEval.visibleItems).toEqual([round2Done]);
      expect(doneEval.staleDismissedIds).toEqual(['del-shared']);
    });
  });

  describe('batch clear + undo, host namespace isolation, persistence, and 120-session LRU', () => {
    it('supports clearCompletedDelegations and exact undoClearCompletedDelegations restoration', () => {
      const actions = getDelegationVisibilityActions();
      const nowMs = Date.parse('2026-12-25T10:00:00.000Z');
      const d1 = makeItem({
        id: 'd1',
        status: 'completed',
        elapsedSeconds: 30,
      });
      const d2 = makeItem({
        id: 'd2',
        status: 'completed',
        elapsedSeconds: 45,
      });
      const d3 = makeItem({
        id: 'd3',
        status: 'completed',
        elapsedSeconds: 60,
      });

      // Pre-dismiss d1 individually before batch clear
      actions.dismissDelegation('host-1', 'sess-undo', d1, nowMs);
      const snapshot = actions.clearCompletedDelegations(
        'host-1',
        'sess-undo',
        [d1, d2, d3],
        nowMs + 1000,
      );
      expect(snapshot.clearedCount).toBe(2);
      expect(snapshot.clearedIds).toEqual(['d2', 'd3']);

      let rec = getDelegationVisibilityState().byHost['host-1']?.['sess-undo'];
      expect(filterVisibleDelegations([d1, d2, d3], rec, nowMs + 2000)).toEqual(
        [],
      );

      // Undo restores d2 and d3 while preserving earlier individual dismiss of d1
      actions.undoClearCompletedDelegations(snapshot, nowMs + 3000);
      rec = getDelegationVisibilityState().byHost['host-1']?.['sess-undo'];
      expect(
        filterVisibleDelegations([d1, d2, d3], rec, nowMs + 3000).map(
          (i) => i.id,
        ),
      ).toEqual(['d2', 'd3']);
    });

    it('records clearedFingerprints, refuses to resurrect a cleared session on undo, and skips rollback when an item was re-dismissed with a newer fingerprint', () => {
      const actions = getDelegationVisibilityActions();
      const nowMs = Date.parse('2026-12-25T10:00:00.000Z');
      const d1 = makeItem({
        id: 'd1',
        status: 'completed',
        startedAt: '2026-12-25T08:00:00.000Z',
        elapsedSeconds: 30,
      });
      const d2 = makeItem({
        id: 'd2',
        status: 'completed',
        startedAt: '2026-12-25T08:05:00.000Z',
        elapsedSeconds: 45,
      });
      const d3 = makeItem({
        id: 'd3',
        status: 'completed',
        startedAt: '2026-12-25T08:10:00.000Z',
        elapsedSeconds: 60,
      });

      const snapshot1 = actions.clearCompletedDelegations(
        'host-1',
        'sess-cleared',
        [d1, d2],
        nowMs,
      );
      expect(snapshot1.clearedFingerprints).toEqual({
        d1: deriveDelegationFingerprint(d1),
        d2: deriveDelegationFingerprint(d2),
      });

      // Deleting the session visibility record prevents undo from resurrecting it
      actions.clearSessionVisibility('host-1', 'sess-cleared');
      expect(
        getDelegationVisibilityState().byHost['host-1']?.['sess-cleared'],
      ).toBeUndefined();
      actions.undoClearCompletedDelegations(snapshot1, nowMs + 1000);
      expect(
        getDelegationVisibilityState().byHost['host-1']?.['sess-cleared'],
      ).toBeUndefined();

      // If d2 is reused and manually dismissed again with a newer fingerprint, undo only rolls back untouched d3
      const snapshot2 = actions.clearCompletedDelegations(
        'host-1',
        'sess-drift',
        [d2, d3],
        nowMs,
      );
      const d2NextRound = makeItem({
        id: 'd2',
        status: 'completed',
        startedAt: '2026-12-25T09:30:00.000Z',
        elapsedSeconds: 20,
      });
      actions.dismissDelegation(
        'host-1',
        'sess-drift',
        d2NextRound,
        nowMs + 500,
      );

      actions.undoClearCompletedDelegations(snapshot2, nowMs + 1000);
      const recAfterUndo =
        getDelegationVisibilityState().byHost['host-1']?.['sess-drift'];
      expect(recAfterUndo?.dismissedById['d2']).toBe(
        deriveDelegationFingerprint(d2NextRound),
      );
      expect(recAfterUndo?.dismissedById['d3']).toBeUndefined();
      expect(
        filterVisibleDelegations(
          [d2NextRound, d3],
          recAfterUndo,
          nowMs + 1500,
        ).map((item) => item.id),
      ).toEqual(['d3']);
    });

    it('isolates records per hostId, persists to localStorage, and evicts oldest sessions beyond 120', () => {
      const actions = getDelegationVisibilityActions();
      const item = makeItem({ id: 'd-lru', status: 'completed' });

      actions.dismissDelegation('host-A', 'shared-sid', item, 1_000);
      expect(
        getDelegationVisibilityState().byHost['host-A']?.['shared-sid'],
      ).toBeDefined();
      expect(
        getDelegationVisibilityState().byHost['host-B']?.['shared-sid'],
      ).toBeUndefined();

      // Rehydrate from localStorage
      const persistedRaw = mockLocalStorage.getItem(
        DELEGATION_VISIBILITY_STORAGE_KEY,
      );
      expect(persistedRaw).not.toBeNull();
      resetDelegationVisibilityState();
      rehydrateDelegationVisibility();
      expect(
        getDelegationVisibilityState().byHost['host-A']?.['shared-sid']
          ?.dismissedById['d-lru'],
      ).toBe(deriveDelegationFingerprint(item));

      // Fill 125 sessions in host-lru and confirm oldest 5 evicted
      for (let i = 0; i < MAX_DELEGATION_VISIBILITY_SESSIONS + 5; i += 1) {
        actions.dismissDelegation('host-lru', `sess-${i}`, item, 10_000 + i);
      }
      const hostMap = getDelegationVisibilityState().byHost['host-lru'] ?? {};
      expect(Object.keys(hostMap)).toHaveLength(
        MAX_DELEGATION_VISIBILITY_SESSIONS,
      );
      expect(hostMap['sess-0']).toBeUndefined();
      expect(hostMap['sess-4']).toBeUndefined();
      expect(hostMap['sess-5']).toBeDefined();
      expect(
        hostMap[`sess-${MAX_DELEGATION_VISIBILITY_SESSIONS + 4}`],
      ).toBeDefined();
    });

    it('ignores prototype-chain keys and recovers cleanly from corrupted localStorage JSON', () => {
      const actions = getDelegationVisibilityActions();
      actions.dismissDelegation(
        '__proto__',
        'constructor',
        makeItem({ id: 'prototype' }),
      );
      expect(Object.keys(getDelegationVisibilityState().byHost)).toEqual([]);

      mockLocalStorage.setItem(DELEGATION_VISIBILITY_STORAGE_KEY, '{bad-json');
      rehydrateDelegationVisibility();
      expect(getDelegationVisibilityState().byHost).toEqual({});
    });
  });
});
