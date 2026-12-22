import { describe, expect, it } from 'vitest';

import {
  collectOpenBotSessionIds,
  collectSecondaryBotSessionIds,
  getBotConversations,
  getBotSidebarSessions,
  getProjectConversations,
  isIncomingDelegationSession,
  isSessionArchived,
  isSessionUnread,
  resolveDelegationSourceBotName,
  sortSessions,
} from './workbench-sessions';

import { createDefaultBotSpaceLayout } from '@/store/workbench';
import {
  createDefaultBots,
  SEED_BOT_IDS,
  SEED_PROJECT_IDS,
} from '@/testing/fake-seed';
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

  it('excludes home chats, btw chats, archived sessions, and child sessions in getBotConversations', () => {
    const sessions = [
      sessionOf({
        id: `home-${SEED_BOT_IDS.devLead}`,
        title: '@dev-lead',
        bot_id: SEED_BOT_IDS.devLead,
        session_kind: 'home',
      }),
      sessionOf({
        id: 's-active',
        title: 'Active',
        bot_id: SEED_BOT_IDS.devLead,
        session_kind: 'project',
      }),
      sessionOf({
        id: 's-archived',
        title: 'Archived',
        bot_id: SEED_BOT_IDS.devLead,
        archived_at: '2026-11-23T09:00:00.000Z',
      }),
      sessionOf({
        id: 's-child',
        parent_session_id: 's-active',
        bot_id: SEED_BOT_IDS.devLead,
        title: 'Child',
      }),
      sessionOf({
        id: 's-other',
        bot_id: SEED_BOT_IDS.researcher,
        title: 'Other bot',
      }),
    ];

    const result = getBotConversations(SEED_BOT_IDS.devLead, sessions);
    expect(result.map((s) => s.id)).toEqual(['s-active']);
  });

  it('applies unreadOnly and showArchived filters in getProjectConversations', () => {
    const sessions = [
      sessionOf({
        id: 's-read',
        title: 'Read',
        project_id: SEED_PROJECT_IDS.ello,
        unread_count: 0,
      }),
      sessionOf({
        id: 's-unread',
        title: 'Unread',
        project_id: SEED_PROJECT_IDS.ello,
        unread_count: 2,
      }),
      sessionOf({
        id: 's-arch',
        title: 'Archived',
        project_id: SEED_PROJECT_IDS.ello,
        archived_at: '2026-11-23T09:00:00.000Z',
      }),
    ];

    const [, unreadSession, archivedSession] = sessions;
    if (!unreadSession || !archivedSession) {
      throw new Error('expected 3 seeded sessions');
    }
    expect(isSessionUnread(unreadSession)).toBe(true);
    expect(isSessionArchived(archivedSession)).toBe(true);

    expect(
      getProjectConversations(SEED_PROJECT_IDS.ello, sessions, {
        unreadOnly: false,
        showArchived: false,
      }).map((s) => s.id),
    ).toEqual(['s-read', 's-unread']);

    expect(
      getProjectConversations(SEED_PROJECT_IDS.ello, sessions, {
        unreadOnly: true,
        showArchived: false,
      }).map((s) => s.id),
    ).toEqual(['s-unread']);

    expect(
      getProjectConversations(SEED_PROJECT_IDS.ello, sessions, {
        unreadOnly: false,
        showArchived: true,
      }).map((s) => s.id),
    ).toEqual(['s-arch', 's-read', 's-unread']);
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

    const baseLayout = createDefaultBotSpaceLayout(SEED_BOT_IDS.devLead);
    const spaceLayout = {
      ...baseLayout,
      primary: {
        ...baseLayout.primary,
        tabs: [
          ...baseLayout.primary.tabs,
          {
            id: `session:${openPrimary.id}`,
            kind: 'session' as const,
            sessionId: openPrimary.id,
            title: openPrimary.title,
          },
        ],
      },
      secondary: {
        tabs: [
          {
            id: `session:${openSecondary.id}`,
            kind: 'session' as const,
            sessionId: openSecondary.id,
            title: openSecondary.title,
          },
        ],
        activeTabId: `session:${openSecondary.id}`,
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

    expect(Array.from(collectOpenBotSessionIds(spaceLayout))).toEqual([
      openPrimary.id,
      openSecondary.id,
    ]);
    expect(Array.from(collectSecondaryBotSessionIds(spaceLayout))).toEqual([
      openSecondary.id,
    ]);

    const visibleBeforeClose = getBotSidebarSessions(
      SEED_BOT_IDS.devLead,
      allSessions,
      {
        spaceLayout,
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
    const layoutAfterClose = {
      ...spaceLayout,
      primary: {
        ...spaceLayout.primary,
        tabs: spaceLayout.primary.tabs.filter(
          (t) => t.sessionId !== openPrimary.id,
        ),
      },
    };
    const visibleAfterClose = getBotSidebarSessions(
      SEED_BOT_IDS.devLead,
      allSessions,
      {
        spaceLayout: layoutAfterClose,
        pendingInboxSessionIds: new Set([activeDelegationPendingInbox.id]),
      },
    );
    expect(visibleAfterClose.map((s) => s.id)).toEqual([
      openSecondary.id,
      activeDelegationRunning.id,
      activeDelegationPendingInbox.id,
    ]);

    // Regression: when spaceLayout exists (e.g. a non-session Draft/Terminal tab is open so URL stays on `/#/s/<sid>`),
    // closing an inactive session tab MUST remove it from the left sidebar even if activeSessionId still matches it
    const layoutWithNonSessionTab = {
      ...layoutAfterClose,
      primary: {
        tabs: [
          ...layoutAfterClose.primary.tabs,
          {
            id: 'term:term-1',
            kind: 'terminal' as const,
            terminalId: 'term-1',
            title: 'Terminal',
          },
        ],
        activeTabId: 'term:term-1',
      },
    };
    const visibleWithStaleRoute = getBotSidebarSessions(
      SEED_BOT_IDS.devLead,
      allSessions,
      {
        spaceLayout: layoutWithNonSessionTab,
        activeSessionId: openPrimary.id,
        pendingInboxSessionIds: new Set([activeDelegationPendingInbox.id]),
      },
    );
    expect(visibleWithStaleRoute.map((s) => s.id)).not.toContain(
      openPrimary.id,
    );

    // Cold-start fallback: when spaceLayout does not exist yet, activeSessionId still surfaces the current route session
    const visibleColdStart = getBotSidebarSessions(
      SEED_BOT_IDS.devLead,
      [openPrimary, closedInactive],
      {
        spaceLayout: null,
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
