import { describe, expect, it } from 'vitest';

import {
  MAX_STACKED_AVATARS,
  buildDelegationIndexMap,
  formatDelegationElapsed,
  formatSubWorkerCount,
  hasAnyKeyboardModifier,
  isAllDelegationsCompleted,
  isDismissibleDelegation,
  isEditableKeyboardTarget,
  isImeComposingKeyboardEvent,
  isToggleDelegationShortcutEvent,
  localizeDelegationActivity,
  normalizeDelegationStatus,
  partitionDelegations,
  selectStackedDelegationAvatars,
  shouldShowLiveDelegationPill,
  sortDelegations,
  stripLeadingAtPrefix,
  summarizeDelegations,
} from './live-delegation-helpers';
import type {
  DelegationStatus,
  LiveDelegationItem,
} from './live-delegation-types';

function makeDelegation(
  overrides: Partial<LiveDelegationItem> & { id: string },
): LiveDelegationItem {
  return {
    sessionId: `sess-${overrides.id}`,
    botId: `bot-${overrides.id}`,
    botName: `Bot ${overrides.id}`,
    title: `Task ${overrides.id}`,
    status: 'running',
    currentActivity: 'Working',
    elapsedSeconds: 42,
    ...overrides,
  };
}

describe('live-delegation-helpers (Node pure logic)', () => {
  describe('normalizeDelegationStatus & isDismissibleDelegation', () => {
    it('preserves known statuses and falls back safely to running for unknown inputs', () => {
      expect(normalizeDelegationStatus('needs_you')).toBe('needs_you');
      expect(normalizeDelegationStatus('running')).toBe('running');
      expect(normalizeDelegationStatus('failed')).toBe('failed');
      expect(normalizeDelegationStatus('completed')).toBe('completed');
      expect(normalizeDelegationStatus('queued')).toBe('running');
      expect(normalizeDelegationStatus('')).toBe('running');
      expect(normalizeDelegationStatus(null)).toBe('running');
      expect(normalizeDelegationStatus(undefined)).toBe('running');
      expect(normalizeDelegationStatus('__proto__')).toBe('running');
      expect(normalizeDelegationStatus('constructor')).toBe('running');
    });

    it('marks only completed and failed delegations as dismissible', () => {
      expect(isDismissibleDelegation({ status: 'completed' })).toBe(true);
      expect(isDismissibleDelegation({ status: 'failed' })).toBe(true);
      expect(isDismissibleDelegation({ status: 'running' })).toBe(false);
      expect(isDismissibleDelegation({ status: 'needs_you' })).toBe(false);
    });
  });

  describe('summarizeDelegations', () => {
    it('counts each status bucket and computes active/total accurately', () => {
      const items: LiveDelegationItem[] = [
        makeDelegation({ id: '1', status: 'running' }),
        makeDelegation({ id: '2', status: 'running' }),
        makeDelegation({ id: '3', status: 'needs_you' }),
        makeDelegation({ id: '4', status: 'failed' }),
        makeDelegation({ id: '5', status: 'completed' }),
        makeDelegation({
          id: '6',
          status: 'unknown_future_state' as DelegationStatus,
        }),
      ];

      expect(summarizeDelegations(items)).toEqual({
        running: 3,
        needsYou: 1,
        failed: 1,
        completed: 1,
        active: 4,
        total: 6,
      });
    });

    it('returns all zeros for an empty array', () => {
      expect(summarizeDelegations([])).toEqual({
        running: 0,
        needsYou: 0,
        failed: 0,
        completed: 0,
        active: 0,
        total: 0,
      });
    });
  });

  describe('partitionDelegations & sortDelegations', () => {
    it('partitions active items by needs_you > running > failed and completed items by settledAt descending', () => {
      const items: LiveDelegationItem[] = [
        makeDelegation({
          id: 'done-older',
          status: 'completed',
          startedAt: '2026-12-25T08:00:00Z',
          elapsedSeconds: 60, // settled 08:01
        }),
        makeDelegation({ id: 'run-1', status: 'running' }),
        makeDelegation({ id: 'fail-1', status: 'failed' }),
        makeDelegation({ id: 'ask-1', status: 'needs_you' }),
        makeDelegation({ id: 'run-2', status: 'running' }),
        makeDelegation({
          id: 'done-newest',
          status: 'completed',
          startedAt: '2026-12-25T08:10:00Z',
          elapsedSeconds: 30, // settled 08:10:30
        }),
        makeDelegation({ id: 'ask-2', status: 'needs_you' }),
        makeDelegation({
          id: 'done-middle',
          status: 'completed',
          startedAt: '2026-12-25T08:05:00Z',
          elapsedSeconds: 60, // settled 08:06
        }),
      ];

      const { activeItems, completedItems } = partitionDelegations(items);
      expect(activeItems.map((item) => item.id)).toEqual([
        'ask-1',
        'ask-2',
        'run-1',
        'run-2',
        'fail-1',
      ]);
      expect(completedItems.map((item) => item.id)).toEqual([
        'done-newest',
        'done-middle',
        'done-older',
      ]);

      const sorted = sortDelegations(items);
      expect(sorted.map((item) => item.id)).toEqual([
        'ask-1',
        'ask-2',
        'run-1',
        'run-2',
        'fail-1',
        'done-newest',
        'done-middle',
        'done-older',
      ]);
      // Does not mutate input array
      expect(items[0]?.id).toBe('done-older');
    });
  });

  describe('formatDelegationElapsed', () => {
    it('defends against NaN, Infinity, negative, and zero values', () => {
      expect(formatDelegationElapsed(Number.NaN)).toBe('0s');
      expect(formatDelegationElapsed(Number.POSITIVE_INFINITY)).toBe('0s');
      expect(formatDelegationElapsed(Number.NEGATIVE_INFINITY)).toBe('0s');
      expect(formatDelegationElapsed(-15)).toBe('0s');
      expect(formatDelegationElapsed(0)).toBe('0s');
    });

    it('formats seconds, minutes+seconds, and hours+minutes cleanly', () => {
      expect(formatDelegationElapsed(0.9)).toBe('0s');
      expect(formatDelegationElapsed(48.7)).toBe('48s');
      expect(formatDelegationElapsed(60)).toBe('1m00s');
      expect(formatDelegationElapsed(102)).toBe('1m42s');
      expect(formatDelegationElapsed(185)).toBe('3m05s');
      expect(formatDelegationElapsed(3600)).toBe('1h00m');
      expect(formatDelegationElapsed(3925)).toBe('1h05m');
    });
  });

  describe('stripLeadingAtPrefix', () => {
    it('removes leading @ / fullwidth ＠ prefixes and outer whitespace', () => {
      expect(stripLeadingAtPrefix('@前端')).toBe('前端');
      expect(stripLeadingAtPrefix('  @@Lead  ')).toBe('Lead');
      expect(stripLeadingAtPrefix('＠后端')).toBe('后端');
      expect(stripLeadingAtPrefix('设计')).toBe('设计');
      expect(stripLeadingAtPrefix('foo@bar')).toBe('foo@bar');
      expect(stripLeadingAtPrefix(null)).toBe('');
      expect(stripLeadingAtPrefix(undefined)).toBe('');
    });
  });

  describe('selectStackedDelegationAvatars', () => {
    it('selects strictly from needs_you > running > failed, deduplicates by botId, caps at 3, and never includes completed teammates', () => {
      const items: LiveDelegationItem[] = [
        makeDelegation({ id: 'd1', botId: 'bot-done-1', status: 'completed' }),
        makeDelegation({ id: 'd2', botId: 'bot-done-2', status: 'completed' }),
        makeDelegation({ id: 'r1', botId: 'bot-fe', status: 'running' }),
        makeDelegation({ id: 'r2', botId: 'bot-fe', status: 'running' }),
        makeDelegation({ id: 'a1', botId: 'bot-be', status: 'needs_you' }),
        makeDelegation({ id: 'f1', botId: 'bot-ops', status: 'failed' }),
        makeDelegation({ id: 'r3', botId: 'bot-design', status: 'running' }),
      ];

      const stacked = selectStackedDelegationAvatars(items);
      expect(stacked).toHaveLength(MAX_STACKED_AVATARS);
      expect(stacked.map((item) => item.botId)).toEqual([
        'bot-be',
        'bot-fe',
        'bot-design',
      ]);

      // When only 1 unsettled item and 3 completed items exist, returns ONLY the 1 unsettled teammate
      const sparse = selectStackedDelegationAvatars([
        makeDelegation({ id: 'd1', botId: 'bot-done-1', status: 'completed' }),
        makeDelegation({ id: 'd2', botId: 'bot-done-2', status: 'completed' }),
        makeDelegation({ id: 'f1', botId: 'bot-ops', status: 'failed' }),
      ]);
      expect(sparse.map((item) => item.botId)).toEqual(['bot-ops']);

      // All completed returns empty array
      expect(
        selectStackedDelegationAvatars([
          makeDelegation({
            id: 'd1',
            botId: 'bot-done-1',
            status: 'completed',
          }),
        ]),
      ).toEqual([]);
    });

    it('respects explicit cap and handles empty lists or oversized limits', () => {
      const items = [
        makeDelegation({ id: '1', botId: 'b1' }),
        makeDelegation({ id: '2', botId: 'b2' }),
        makeDelegation({ id: '3', botId: 'b3' }),
        makeDelegation({ id: '4', botId: 'b4' }),
      ];
      expect(selectStackedDelegationAvatars([])).toEqual([]);
      expect(selectStackedDelegationAvatars(items, 0)).toEqual([]);
      expect(selectStackedDelegationAvatars(items, 2)).toHaveLength(2);
      expect(selectStackedDelegationAvatars(items, 10)).toHaveLength(3);
    });
  });

  describe('visibility, completion, prototype-safety, and keyboard guards', () => {
    it('evaluates pill visibility and all-completed quiet mode', () => {
      expect(shouldShowLiveDelegationPill([])).toBe(false);
      expect(shouldShowLiveDelegationPill([makeDelegation({ id: '1' })])).toBe(
        true,
      );

      const allDone = summarizeDelegations([
        makeDelegation({ id: '1', status: 'completed' }),
        makeDelegation({ id: '2', status: 'completed' }),
      ]);
      expect(isAllDelegationsCompleted(allDone)).toBe(true);
      expect(isAllDelegationsCompleted(summarizeDelegations([]))).toBe(false);

      const withFailed = summarizeDelegations([
        makeDelegation({ id: '1', status: 'completed' }),
        makeDelegation({ id: '2', status: 'failed' }),
      ]);
      expect(isAllDelegationsCompleted(withFailed)).toBe(false);
    });

    it('indexes arbitrary keys safely without prototype-chain collisions', () => {
      const items = [
        makeDelegation({ id: 'constructor' }),
        makeDelegation({ id: '__proto__' }),
        makeDelegation({ id: 'hasOwnProperty' }),
      ];
      const index = buildDelegationIndexMap(items);
      expect(index.get('constructor')?.id).toBe('constructor');
      expect(index.get('__proto__')?.id).toBe('__proto__');
      expect(index.get('hasOwnProperty')?.id).toBe('hasOwnProperty');
      expect(index.get('toString')).toBeUndefined();
    });

    it('detects IME composition, modifiers, macOS shortcut, editable targets, and sub-workers accurately', () => {
      expect(isImeComposingKeyboardEvent({ isComposing: true })).toBe(true);
      expect(isImeComposingKeyboardEvent({ key: 'Process' })).toBe(true);
      expect(isImeComposingKeyboardEvent({ keyCode: 229 })).toBe(true);
      expect(
        isImeComposingKeyboardEvent({ nativeEvent: { isComposing: true } }),
      ).toBe(true);
      expect(
        isImeComposingKeyboardEvent({ isComposing: false, keyCode: 13 }),
      ).toBe(false);

      expect(hasAnyKeyboardModifier({})).toBe(false);
      expect(hasAnyKeyboardModifier({ metaKey: true })).toBe(true);
      expect(hasAnyKeyboardModifier({ ctrlKey: true })).toBe(true);
      expect(hasAnyKeyboardModifier({ altKey: true })).toBe(true);
      expect(hasAnyKeyboardModifier({ shiftKey: true })).toBe(true);

      expect(
        isToggleDelegationShortcutEvent({
          altKey: true,
          shiftKey: true,
          code: 'KeyD',
          key: 'Î',
        }),
      ).toBe(true);
      expect(
        isToggleDelegationShortcutEvent({
          altKey: true,
          shiftKey: true,
          metaKey: true,
          code: 'KeyD',
          key: 'D',
        }),
      ).toBe(false);

      expect(isEditableKeyboardTarget(null)).toBe(false);
      expect(
        isEditableKeyboardTarget({
          tagName: 'INPUT',
        } as unknown as EventTarget),
      ).toBe(true);
      expect(
        isEditableKeyboardTarget({
          tagName: 'TEXTAREA',
        } as unknown as EventTarget),
      ).toBe(true);
      expect(
        isEditableKeyboardTarget({
          parentElement: {
            tagName: 'DIV',
            getAttribute: (name: string) =>
              name === 'contenteditable' ? 'plaintext-only' : null,
          },
        } as unknown as EventTarget),
      ).toBe(true);
      expect(
        isEditableKeyboardTarget({
          tagName: 'BUTTON',
        } as unknown as EventTarget),
      ).toBe(false);

      expect(formatSubWorkerCount(1)).toBe('1 个子任务');
      expect(formatSubWorkerCount(3)).toBe('3 个子任务');
      expect(formatSubWorkerCount(1, 'en')).toBe('1 worker');
      expect(formatSubWorkerCount(3, 'en')).toBe('3 workers');
      expect(formatSubWorkerCount(0)).toBeNull();
      expect(formatSubWorkerCount(-2)).toBeNull();
      expect(formatSubWorkerCount(Number.NaN)).toBeNull();

      expect(
        localizeDelegationActivity('Waiting for approval...', 'zh-CN'),
      ).toBe('等待批准…');
      expect(
        localizeDelegationActivity('Waiting for approval: pnpm test', 'zh-CN'),
      ).toBe('等待批准：pnpm test');
      expect(localizeDelegationActivity('1 worker', 'zh-CN')).toBe(
        '1 个子任务',
      );
      expect(localizeDelegationActivity('Waiting for approval...', 'en')).toBe(
        'Waiting for approval...',
      );
    });
  });
});
