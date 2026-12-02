import { describe, expect, it } from 'vitest';

import {
  getBotConversations,
  getProjectConversations,
  isSessionArchived,
  isSessionUnread,
  sortSessions,
} from './workbench-sessions';

import { SEED_BOT_IDS, SEED_PROJECT_IDS } from '@/testing/fake-v2-seed';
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
});
