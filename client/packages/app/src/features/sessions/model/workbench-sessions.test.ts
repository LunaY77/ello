import { describe, expect, it } from 'vitest';

import {
  collectOpenBotSessionIds,
  collectSecondaryBotSessionIds,
  getBotSidebarSessions,
  isIncomingDelegationSession,
  isSessionArchived,
  isSessionUnread,
  resolveDelegationSourceBotName,
  sortSessions,
} from './workbench-sessions';

import { createHomeTab, type BotSpace } from '@/store/workbench';
import { createDefaultBots, SEED_BOT_IDS } from '@/testing/fake-seed';
import { sessionOf } from '@/testing/record-builder';

describe('workbench-sessions', () => {
  it('sorts pinned sessions first, then by updated_at descending', () => {
    const olderPinned = sessionOf({
      id: 's-1',
      title: 'Pinned',
      pinned: true,
      updated_at: '2026-11-23T08:00:00.000Z',
    });
    const newer = sessionOf({
      id: 's-2',
      title: 'Newer',
      updated_at: '2026-11-23T10:00:00.000Z',
    });
    const oldest = sessionOf({
      id: 's-3',
      title: 'Oldest',
      updated_at: '2026-11-23T06:00:00.000Z',
    });
    const sorted = sortSessions([oldest, newer, olderPinned]);
    expect(sorted.map((s) => s.id)).toEqual(['s-1', 's-2', 's-3']);
  });

  it('detects unread and archived session flags', () => {
    const unreadSession = sessionOf({
      id: 's-unread',
      title: 'Unread',
      unread_count: 2,
    });
    const archivedSession = sessionOf({
      id: 's-arch',
      title: 'Archived',
      archived_at: '2026-11-23T09:00:00.000Z',
    });

    expect(isSessionUnread(unreadSession)).toBe(true);
    expect(isSessionArchived(unreadSession)).toBe(false);
    expect(isSessionUnread(archivedSession)).toBe(false);
    expect(isSessionArchived(archivedSession)).toBe(true);
  });

  it('implements left-sidebar rules 1–3: shows open workspace tabs and active incoming delegations, hides closed inactive sessions to right Chats', () => {
    const openPrimary = sessionOf({
      id: 's-open-primary',
      title: 'Workspace Primary Tab',
      bot_id: SEED_BOT_IDS.devLead,
      session_kind: 'project',
      unread_count: 0,
      updated_at: '2026-11-23T10:05:00.000Z',
    });
    const openSecondary = sessionOf({
      id: 's-open-secondary',
      title: 'Workspace Right Split Tab',
      bot_id: SEED_BOT_IDS.devLead,
      session_kind: 'project',
      unread_count: 0,
      updated_at: '2026-11-23T10:04:00.000Z',
    });
    const closedInactive = sessionOf({
      id: 's-closed-inactive',
      title: 'Closed History Chat',
      bot_id: SEED_BOT_IDS.devLead,
      session_kind: 'project',
      unread_count: 0,
      updated_at: '2026-11-23T10:03:00.000Z',
    });
    const activeDelegationRunning = sessionOf({
      id: 's-del-running',
      title: 'Incoming Mail Task',
      bot_id: SEED_BOT_IDS.devLead,
      parent_session_id: 's-from-researcher',
      session_kind: 'delegation',
      unread_count: 0,
      active_run: {
        id: 'r'.repeat(32),
        status: 'running',
        started_at: '2026-11-23T10:02:00.000Z',
      },
      updated_at: '2026-11-23T10:02:00.000Z',
    });
    const activeDelegationPendingInbox = sessionOf({
      id: 's-del-inbox',
      title: 'Pending Decision Handoff',
      bot_id: SEED_BOT_IDS.devLead,
      parent_session_id: 's-from-researcher',
      session_kind: 'delegation',
      unread_count: 0,
      updated_at: '2026-11-23T10:01:00.000Z',
    });
    const closedInactiveDelegation = sessionOf({
      id: 's-del-done',
      title: 'Completed Old Delegation',
      bot_id: SEED_BOT_IDS.devLead,
      parent_session_id: 's-from-researcher',
      session_kind: 'delegation',
      unread_count: 0,
      updated_at: '2026-11-23T09:00:00.000Z',
    });

    const homeTab = createHomeTab(SEED_BOT_IDS.devLead);
    const homeKey = homeTab.id;
    const baseSpace: BotSpace = {
      activeSessionId: homeKey,
      layoutsBySessionId: {
        [homeKey]: {
          type: 'group',
          id: 'g-home',
          tabs: [homeKey],
          active: homeKey,
        },
      },
      tabsById: { [homeKey]: homeTab },
      focusedGroupIdBySessionId: { [homeKey]: 'g-home' },
    };
    const space: BotSpace = {
      ...baseSpace,
      activeSessionId: openPrimary.id,
      layoutsBySessionId: {
        ...baseSpace.layoutsBySessionId,
        [openPrimary.id]: {
          type: 'split',
          id: 'split-1',
          dir: 'row',
          ratio: 0.5,
          a: {
            type: 'group',
            id: 'g-primary',
            tabs: [`session:${openPrimary.id}`],
            active: `session:${openPrimary.id}`,
          },
          b: {
            type: 'group',
            id: 'g-secondary',
            tabs: [`session:${openSecondary.id}`],
            active: `session:${openSecondary.id}`,
          },
        },
      },
      tabsById: {
        ...baseSpace.tabsById,
        [`session:${openPrimary.id}`]: {
          id: `session:${openPrimary.id}`,
          kind: 'session',
          sessionId: openPrimary.id,
          title: openPrimary.title,
        },
        [`session:${openSecondary.id}`]: {
          id: `session:${openSecondary.id}`,
          kind: 'session',
          sessionId: openSecondary.id,
          title: openSecondary.title,
        },
      },
      focusedGroupIdBySessionId: {
        ...baseSpace.focusedGroupIdBySessionId,
        [openPrimary.id]: 'g-primary',
      },
    };

    const allSessions = [
      openPrimary,
      openSecondary,
      closedInactive,
      activeDelegationRunning,
      activeDelegationPendingInbox,
      closedInactiveDelegation,
    ];

    expect(Array.from(collectOpenBotSessionIds(space))).toEqual([
      openPrimary.id,
      openSecondary.id,
    ]);
    expect(Array.from(collectSecondaryBotSessionIds(space))).toEqual([
      openSecondary.id,
    ]);

    const visibleBeforeClose = getBotSidebarSessions(
      SEED_BOT_IDS.devLead,
      allSessions,
      {
        space,
        pendingInboxSessionIds: new Set([activeDelegationPendingInbox.id]),
      },
    );
    expect(visibleBeforeClose.map((s) => s.id)).toEqual([
      openPrimary.id,
      openSecondary.id,
      activeDelegationRunning.id,
      activeDelegationPendingInbox.id,
    ]);

    // Simulate clicking × to close `openPrimary` tab -> retreats to right-panel Chats immediately
    const spaceAfterClose: BotSpace = {
      ...space,
      layoutsBySessionId: {
        ...baseSpace.layoutsBySessionId,
        [openSecondary.id]: {
          type: 'group',
          id: 'g-secondary',
          tabs: [`session:${openSecondary.id}`],
          active: `session:${openSecondary.id}`,
        },
      },
      tabsById: {
        ...baseSpace.tabsById,
        [`session:${openSecondary.id}`]: {
          id: `session:${openSecondary.id}`,
          kind: 'session',
          sessionId: openSecondary.id,
          title: openSecondary.title,
        },
      },
    };
    const visibleAfterClose = getBotSidebarSessions(
      SEED_BOT_IDS.devLead,
      allSessions,
      {
        space: spaceAfterClose,
        pendingInboxSessionIds: new Set([activeDelegationPendingInbox.id]),
      },
    );
    expect(visibleAfterClose.map((s) => s.id)).toEqual([
      openSecondary.id,
      activeDelegationRunning.id,
      activeDelegationPendingInbox.id,
    ]);

    // Regression: when space exists (e.g. a non-session Draft/Terminal tab is open so URL stays on `/#/s/<sid>`),
    // closing an inactive session tab MUST remove it from the left sidebar even if activeSessionId still matches it
    const spaceWithNonSessionTab: BotSpace = {
      ...spaceAfterClose,
      layoutsBySessionId: {
        ...spaceAfterClose.layoutsBySessionId,
        [homeKey]: {
          type: 'group',
          id: 'g-home',
          tabs: [homeKey, 'term:term-1'],
          active: 'term:term-1',
        },
      },
      tabsById: {
        ...spaceAfterClose.tabsById,
        'term:term-1': {
          id: 'term:term-1',
          kind: 'terminal',
          terminalId: 'term-1',
          title: 'Terminal',
        },
      },
    };
    const visibleWithStaleRoute = getBotSidebarSessions(
      SEED_BOT_IDS.devLead,
      allSessions,
      {
        space: spaceWithNonSessionTab,
        activeSessionId: openPrimary.id,
        pendingInboxSessionIds: new Set([activeDelegationPendingInbox.id]),
      },
    );
    expect(visibleWithStaleRoute.map((s) => s.id)).not.toContain(
      openPrimary.id,
    );

    // Cold-start fallback: when space does not exist yet, activeSessionId still surfaces the current route session
    const visibleColdStart = getBotSidebarSessions(
      SEED_BOT_IDS.devLead,
      [openPrimary, closedInactive],
      {
        space: null,
        activeSessionId: openPrimary.id,
      },
    );
    expect(visibleColdStart.map((s) => s.id)).toEqual([openPrimary.id]);
  });

  it('resolves pure delegation source bot name without @ prefix for cross-bot parent or forked sessions', () => {
    const bots = createDefaultBots('2026-11-23T08:00:00.000Z');
    const botsById = new Map(bots.map((b) => [b.id, b]));
    const parentSession = sessionOf({
      id: 's-parent-researcher',
      bot_id: SEED_BOT_IDS.researcher,
      bot_name: '@Researcher',
      title: 'Origin',
    });
    const crossBotDelegation = sessionOf({
      id: 's-child-dev',
      bot_id: SEED_BOT_IDS.devLead,
      parent_session_id: parentSession.id,
      session_kind: 'delegation',
      title: 'Implement fix',
    });
    const sameBotChild = sessionOf({
      id: 's-same-bot-child',
      bot_id: SEED_BOT_IDS.researcher,
      parent_session_id: parentSession.id,
      session_kind: 'project',
      title: 'Local subtask',
    });
    const sessionsById = new Map(
      [parentSession, crossBotDelegation, sameBotChild].map((s) => [s.id, s]),
    );

    const sourceName = resolveDelegationSourceBotName(
      crossBotDelegation,
      sessionsById,
      botsById,
    );
    expect(sourceName).toBe('Researcher');
    expect(sourceName).not.toContain('@');
    expect(isIncomingDelegationSession(crossBotDelegation, sourceName)).toBe(
      true,
    );
    expect(
      resolveDelegationSourceBotName(sameBotChild, sessionsById, botsById),
    ).toBeNull();
  });
});
