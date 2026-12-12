import { describe, expect, it } from 'vitest';

import {
  computeBotAttention,
  computeFolderRollup,
  filterSidebarByQuery,
  moveIdByDelta,
  partitionBotSessions,
  partitionBotWorktrees,
  reorderIds,
  sortBots,
} from './sidebar-state';
import type { SidebarWorktree } from './workbench-worktrees';

import type { Bot, BotFolderView, InboxItem, Session } from '@/lib/api';
import type { NotificationDnd } from '@/store/prefs';
import { createDefaultBots } from '@/testing/fake-seed';
import { sessionOf } from '@/testing/record-builder';

const BASE_TIME = '2026-11-23T10:00:00.000Z';
const DND_OFF: NotificationDnd = {
  enabled: false,
  untilIso: null,
  allowP0Bypass: true,
  schedule: { enabled: false, start: '22:00', end: '08:00' },
};

function makeBot(id: string, name: string, overrides?: Partial<Bot>): Bot {
  const [seed] = createDefaultBots(BASE_TIME);
  if (!seed) throw new Error('missing seed');
  return {
    ...seed,
    id,
    name,
    runtime_summary: {
      active_run_count: 0,
      pending_inbox_count: 0,
      unread_session_count: 0,
      last_active_at: BASE_TIME,
      next_scheduled_at: null,
    },
    ...overrides,
  };
}

describe('sidebar-state pure model', () => {
  it('computes Bot attention with Needs you > Running priority and DND allowP0Bypass', () => {
    const bot = makeBot('b1', 'alpha');
    const waitingSession = sessionOf({
      id: 's1',
      bot_id: 'b1',
      active_run: {
        id: 'r1',
        status: 'waiting_for_user',
        started_at: BASE_TIME,
      },
      unread_count: 2,
      updated_at: '2026-11-23T10:05:00.000Z',
    });
    const runningSession = sessionOf({
      id: 's2',
      bot_id: 'b1',
      active_run: {
        id: 'r2',
        status: 'running',
        started_at: BASE_TIME,
      },
      updated_at: '2026-11-23T10:04:00.000Z',
    });

    const attn = computeBotAttention(
      bot,
      [waitingSession, runningSession],
      [],
      DND_OFF,
    );
    expect(attn.needsYouCount).toBe(1);
    expect(attn.isRunning).toBe(true);
    expect(attn.avatarStatus).toBe('needs_you');

    const suppressed = computeBotAttention(
      bot,
      [waitingSession, runningSession],
      [],
      { ...DND_OFF, enabled: true, allowP0Bypass: false },
    );
    expect(suppressed.needsYouCount).toBe(0);
    expect(suppressed.avatarStatus).toBe('running');
  });

  it('sorts bots by activity tier (Needs you > Running > Unread > Idle) and manual order', () => {
    const bIdle = makeBot('b-idle', 'idle');
    const bUnread = makeBot('b-unread', 'unread', {
      runtime_summary: {
        active_run_count: 0,
        pending_inbox_count: 0,
        unread_session_count: 2,
        last_active_at: BASE_TIME,
        next_scheduled_at: null,
      },
    });
    const bRunning = makeBot('b-run', 'running', {
      runtime_summary: {
        active_run_count: 1,
        pending_inbox_count: 0,
        unread_session_count: 0,
        last_active_at: BASE_TIME,
        next_scheduled_at: null,
      },
    });
    const bNeeds = makeBot('b-needs', 'needs', {
      runtime_summary: {
        active_run_count: 0,
        pending_inbox_count: 1,
        unread_session_count: 0,
        last_active_at: BASE_TIME,
        next_scheduled_at: null,
      },
    });

    const all = [bIdle, bUnread, bRunning, bNeeds];
    const attnMap = new Map(
      all.map((b) => [b.id, computeBotAttention(b, [], [], DND_OFF)]),
    );

    const byActivity = sortBots(all, 'activity', [], attnMap);
    expect(byActivity.map((b) => b.id)).toEqual([
      'b-needs',
      'b-run',
      'b-unread',
      'b-idle',
    ]);

    const byManual = sortBots(
      all,
      'manual',
      ['b-unread', 'b-idle', 'b-needs', 'b-run'],
      attnMap,
    );
    expect(byManual.map((b) => b.id)).toEqual([
      'b-unread',
      'b-idle',
      'b-needs',
      'b-run',
    ]);
  });

  it('partitions bot sessions keeping first 5 and always exempting needs_you, running, active, and pinned', () => {
    const sessions: Session[] = Array.from({ length: 10 }, (_, idx) =>
      sessionOf({
        id: `s-${idx + 1}`,
        title: `Session ${idx + 1}`,
        pinned: idx === 8,
        active_run:
          idx === 9
            ? {
                id: 'r-wait',
                status: 'waiting_for_user',
                started_at: BASE_TIME,
              }
            : null,
      }),
    );

    const { visible, older } = partitionBotSessions(sessions, 's-8', 5);
    expect(visible.map((s) => s.id)).toContain('s-8');
    expect(visible.map((s) => s.id)).toContain('s-9');
    expect(visible.map((s) => s.id)).toContain('s-10');
    expect(older.length).toBeGreaterThan(0);
    expect(older.some((s) => s.id === 's-9' || s.id === 's-10')).toBe(false);
  });

  it('partitions sleeping and done worktrees into finished', () => {
    const base: SidebarWorktree = {
      id: 'wt-1',
      project_id: 'p1',
      name: 'active-wt',
      display_name: null,
      emoji: null,
      branch: 'feat/a',
      path: '/tmp/a',
      is_primary: false,
      owner_bot_id: 'b1',
      kanban_status: 'in_progress',
      sleep_state: 'active',
      revision: 1,
    };
    const { active, finished } = partitionBotWorktrees([
      base,
      { ...base, id: 'wt-2', sleep_state: 'sleeping' },
      { ...base, id: 'wt-3', kanban_status: 'done' },
    ]);
    expect(active.map((w) => w.id)).toEqual(['wt-1']);
    expect(finished.map((w) => w.id)).toEqual(['wt-2', 'wt-3']);
  });

  it('computes BotFolder rollup with running, needsYou, unreadCount, and hasActive flags', () => {
    const b1 = makeBot('b1', 'one', {
      folder_id: 'f1',
      runtime_summary: {
        active_run_count: 1,
        pending_inbox_count: 2,
        unread_session_count: 5,
        last_active_at: BASE_TIME,
        next_scheduled_at: null,
      },
    });
    const b2 = makeBot('b2', 'two', {
      folder_id: 'f1',
      runtime_summary: {
        active_run_count: 0,
        pending_inbox_count: 0,
        unread_session_count: 4,
        last_active_at: BASE_TIME,
        next_scheduled_at: null,
      },
    });
    const attnMap = new Map([
      [b1.id, computeBotAttention(b1, [], [] as InboxItem[], DND_OFF)],
      [b2.id, computeBotAttention(b2, [], [] as InboxItem[], DND_OFF)],
    ]);

    expect(computeFolderRollup([b1, b2], attnMap, DND_OFF, 'b2')).toEqual({
      memberCount: 2,
      runningCount: 1,
      needsYouTotal: 2,
      unmutedUnreadTotal: 9,
      mutedUnreadTotal: 0,
      hasActive: true,
    });

    const b1Quiet = makeBot('b1', 'one', {
      folder_id: 'f1',
      muted: true,
      runtime_summary: {
        active_run_count: 0,
        pending_inbox_count: 0,
        unread_session_count: 3,
        last_active_at: BASE_TIME,
        next_scheduled_at: null,
      },
    });
    attnMap.set(b1.id, computeBotAttention(b1Quiet, [], [], DND_OFF));

    expect(computeFolderRollup([b1Quiet, b2], attnMap, DND_OFF, null)).toEqual({
      memberCount: 2,
      runningCount: 0,
      needsYouTotal: 0,
      unmutedUnreadTotal: 4,
      mutedUnreadTotal: 3,
      hasActive: false,
    });
  });

  it('matches older collapsed sessions and folder names in inline search and marks temporary expansions', () => {
    const b1 = makeBot('b1', 'alpha', { folder_id: 'f1' });
    const sessions = Array.from({ length: 7 }, (_, idx) =>
      sessionOf({
        id: `s-${idx + 1}`,
        bot_id: 'b1',
        title: idx === 6 ? 'Deep Archive Needle' : `Regular Chat ${idx + 1}`,
      }),
    );
    const folder: BotFolderView = {
      id: 'f1',
      name: 'Engineering Core',
      position: 0,
      revision: 1,
      created_at: BASE_TIME,
      updated_at: BASE_TIME,
    };
    const match = filterSidebarByQuery(
      [b1],
      new Map([['b1', sessions]]),
      [folder],
      'needle',
      null,
    );
    expect(match.active).toBe(true);
    expect(match.matchedBotIds.has('b1')).toBe(true);
    expect(match.forceExpandedFolderIds.has('f1')).toBe(true);
    expect(match.forceExpandedBotIds.has('b1')).toBe(true);
    expect(match.forceExpandedOlderBotIds.has('b1')).toBe(true);

    // Matching folder name reveals the folder and all its member bots
    const folderMatch = filterSidebarByQuery(
      [b1],
      new Map([['b1', sessions]]),
      [folder],
      'engineering',
      null,
    );
    expect(folderMatch.matchedFolderIds.has('f1')).toBe(true);
    expect(folderMatch.matchedBotIds.has('b1')).toBe(true);
    expect(folderMatch.forceExpandedFolderIds.has('f1')).toBe(true);
  });

  it('reorders ids for manual drag and keyboard Alt+Arrow moves', () => {
    expect(reorderIds(['a', 'b', 'c'], 'c', 'a', 'before')).toEqual([
      'c',
      'a',
      'b',
    ]);
    expect(reorderIds(['a', 'b', 'c'], 'a', 'b', 'after')).toEqual([
      'b',
      'a',
      'c',
    ]);
    expect(moveIdByDelta(['a', 'b', 'c'], 'b', -1)).toEqual(['b', 'a', 'c']);
    expect(moveIdByDelta(['a', 'b', 'c'], 'b', 1)).toEqual(['a', 'c', 'b']);
  });
});
