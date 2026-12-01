import { describe, expect, it } from 'vitest';

import {
  getBotConversations,
  getProjectConversations,
  resolveSessionMeta,
  sortSessions,
} from './workbench-sessions';

import type { SessionWorkbenchMeta } from '@/lib/api';
import { sessionOf } from '@/testing/record-builder';

function metaOf(
  sessionId: string,
  overrides: Partial<SessionWorkbenchMeta> = {},
): SessionWorkbenchMeta {
  return {
    sessionId,
    botId: 'dev-lead',
    projectId: 'ello',
    branch: 'master',
    pinned: false,
    unread: false,
    muted: false,
    archived: false,
    ctxTokens: 40,
    ctxPrevTokens: 35,
    ...overrides,
  };
}

describe('workbench-sessions', () => {
  it('sorts pinned sessions first, then by updated_at descending', () => {
    const olderPinned = sessionOf({
      id: 's-1',
      title: 'Pinned',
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
    const metaMap = {
      's-1': metaOf('s-1', { pinned: true }),
      's-2': metaOf('s-2'),
      's-3': metaOf('s-3'),
    };
    const sorted = sortSessions([oldest, newer, olderPinned], metaMap);
    expect(sorted.map((s) => s.id)).toEqual(['s-1', 's-2', 's-3']);
  });

  it('excludes home chats, archived sessions, and child sessions in getBotConversations', () => {
    const sessions = [
      sessionOf({ id: 'home-dev-lead', title: '@dev-lead' }),
      sessionOf({ id: 's-active', title: 'Active' }),
      sessionOf({ id: 's-archived', title: 'Archived' }),
      sessionOf({ id: 's-child', parent_id: 's-active', title: 'Child' }),
      sessionOf({ id: 's-other', title: 'Other bot' }),
    ];
    const metaMap = {
      'home-dev-lead': metaOf('home-dev-lead', { isHome: true }),
      's-active': metaOf('s-active'),
      's-archived': metaOf('s-archived', { archived: true }),
      's-other': metaOf('s-other', { botId: 'researcher' }),
    };

    const result = getBotConversations(
      'dev-lead',
      sessions,
      metaMap,
      'dev-lead',
    );
    expect(result.map((s) => s.id)).toEqual(['s-active']);
  });

  it('applies unreadOnly and showArchived filters in getProjectConversations', () => {
    const sessions = [
      sessionOf({ id: 's-read', title: 'Read' }),
      sessionOf({ id: 's-unread', title: 'Unread' }),
      sessionOf({ id: 's-arch', title: 'Archived' }),
    ];
    const metaMap = {
      's-read': metaOf('s-read', { projectId: 'ello', unread: false }),
      's-unread': metaOf('s-unread', { projectId: 'ello', unread: true }),
      's-arch': metaOf('s-arch', { projectId: 'ello', archived: true }),
    };

    expect(
      getProjectConversations('ello', sessions, metaMap, {
        unreadOnly: false,
        showArchived: false,
      }).map((s) => s.id),
    ).toEqual(['s-read', 's-unread']);

    expect(
      getProjectConversations('ello', sessions, metaMap, {
        unreadOnly: true,
        showArchived: false,
      }).map((s) => s.id),
    ).toEqual(['s-unread']);

    expect(
      getProjectConversations('ello', sessions, metaMap, {
        unreadOnly: false,
        showArchived: true,
      }).map((s) => s.id),
    ).toEqual(['s-arch', 's-read', 's-unread']);
  });

  it('assigns fallback bot metadata to sessions without explicit workbench meta', () => {
    const external = sessionOf({ id: 's-ext', title: 'External' });
    const home = sessionOf({ id: 'home-dev-lead', title: '@dev-lead' });

    const extMeta = resolveSessionMeta(external, {}, 'dev-lead');
    expect(extMeta?.botId).toBe('dev-lead');
    expect(extMeta?.isHome).toBe(false);

    const homeMeta = resolveSessionMeta(home, {}, 'dev-lead');
    expect(homeMeta?.botId).toBe('dev-lead');
    expect(homeMeta?.isHome).toBe(true);
  });
});
