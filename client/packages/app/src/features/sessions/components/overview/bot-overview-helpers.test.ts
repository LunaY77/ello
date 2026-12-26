import { describe, expect, it } from 'vitest';

import {
  collectOriginFilterOptions,
  formatPureBotName,
  groupSessionsByDate,
  groupWorkItemsByStatus,
  matchesSessionFilter,
  partitionBotSessions,
} from './bot-overview-helpers';
import type {
  BotOverviewWorkItem,
  SessionThumbnailItem,
} from './bot-overview-types';

const NOW = Date.parse('2026-12-22T12:00:00.000Z');
const hoursAgo = (h: number) => new Date(NOW - h * 3_600_000).toISOString();

function makeSession(
  partial: Partial<SessionThumbnailItem> & { id: string },
): SessionThumbnailItem {
  return {
    title: partial.id,
    kind: 'project',
    state: 'quiet',
    updatedAt: hoursAgo(30),
    ...partial,
  };
}

describe('bot-overview-helpers', () => {
  it('strips leading @ prefixes from bot names consistently', () => {
    expect(formatPureBotName('@主控')).toBe('主控');
    expect(formatPureBotName('  @@backend-dev  ')).toBe('backend-dev');
    expect(formatPureBotName('', '@fallback')).toBe('fallback');
    expect(formatPureBotName(null, null)).toBe('');
  });

  it('partitions home, active (asking > unread > running), quiet, and archived sessions', () => {
    const sessions: SessionThumbnailItem[] = [
      makeSession({ id: 'q-old', state: 'quiet', updatedAt: hoursAgo(48) }),
      makeSession({ id: 'r-1', state: 'running', updatedAt: hoursAgo(1) }),
      makeSession({ id: 'u-1', state: 'unread', updatedAt: hoursAgo(2) }),
      makeSession({ id: 'a-1', state: 'asking', updatedAt: hoursAgo(3) }),
      makeSession({
        id: 'home-1',
        kind: 'home',
        state: 'quiet',
        updatedAt: hoursAgo(0.5),
      }),
      makeSession({
        id: 'arch-1',
        state: 'quiet',
        archived: true,
        updatedAt: hoursAgo(72),
      }),
    ];

    const withoutArchived = partitionBotSessions(sessions, false);
    expect(withoutArchived.homeSession?.id).toBe('home-1');
    expect(withoutArchived.activeSessions.map((s) => s.id)).toEqual([
      'a-1',
      'u-1',
      'r-1',
    ]);
    expect(withoutArchived.quietSessions.map((s) => s.id)).toEqual(['q-old']);
    expect(withoutArchived.archivedCount).toBe(1);

    const withArchived = partitionBotSessions(sessions, true);
    expect(withArchived.quietSessions.map((s) => s.id)).toEqual([
      'q-old',
      'arch-1',
    ]);
  });

  it('prefers unarchived home session even when an archived home precedes it', () => {
    const sessions: SessionThumbnailItem[] = [
      makeSession({
        id: 'home-archived',
        kind: 'home',
        archived: true,
        updatedAt: hoursAgo(10),
      }),
      makeSession({
        id: 'home-active',
        kind: 'home',
        archived: false,
        updatedAt: hoursAgo(1),
      }),
      makeSession({ id: 'q-1', state: 'quiet', updatedAt: hoursAgo(2) }),
    ];

    const withArchived = partitionBotSessions(sessions, true);
    expect(withArchived.homeSession?.id).toBe('home-active');
    expect(withArchived.quietSessions.map((s) => s.id)).toEqual([
      'q-1',
      'home-archived',
    ]);

    const onlyArchivedHome = [sessions[0], sessions[2]].filter(
      (item): item is SessionThumbnailItem => Boolean(item),
    );
    expect(
      partitionBotSessions(onlyArchivedHome, false).homeSession,
    ).toBeNull();
    expect(partitionBotSessions(onlyArchivedHome, true).homeSession?.id).toBe(
      'home-archived',
    );
  });

  it('collects deduplicated bot and automation origin filter chips and filters accurately', () => {
    const sessions: SessionThumbnailItem[] = [
      makeSession({
        id: 's1',
        kind: 'delegation',
        originBotId: 'lead',
        originBotName: '@主控',
      }),
      makeSession({
        id: 's2',
        kind: 'delegation',
        originBotId: 'lead',
        originBotName: '主控',
      }),
      makeSession({
        id: 's3',
        kind: 'automation',
        originAutomationName: '每日巡检',
      }),
    ];

    const options = collectOriginFilterOptions(sessions, false);
    expect(options).toHaveLength(2);
    expect(options[0]).toMatchObject({
      kind: 'bot',
      key: 'bot:lead',
      label: '主控',
      count: 2,
    });
    expect(options[1]).toMatchObject({
      kind: 'automation',
      key: 'automation:每日巡检',
      label: '每日巡检',
      count: 1,
    });

    const firstSession = sessions[0];
    const thirdSession = sessions[2];
    expect(firstSession).toBeDefined();
    expect(thirdSession).toBeDefined();
    if (firstSession && thirdSession) {
      expect(matchesSessionFilter(firstSession, '', 'bot:lead')).toBe(true);
      expect(matchesSessionFilter(thirdSession, '', 'bot:lead')).toBe(false);
      expect(matchesSessionFilter(thirdSession, '巡检', null)).toBe(true);
    }
  });

  it('groups quiet sessions into localized date buckets deterministically', () => {
    const sessions: SessionThumbnailItem[] = [
      makeSession({ id: 'today', updatedAt: hoursAgo(1) }),
      makeSession({ id: 'yesterday', updatedAt: hoursAgo(26) }),
      makeSession({ id: 'days-ago', updatedAt: hoursAgo(74) }),
    ];

    const zhBuckets = groupSessionsByDate(sessions, NOW, 'zh-CN');
    expect(zhBuckets.map((b) => b.label)).toEqual(['今天', '昨天', '3 天前']);

    const enBuckets = groupSessionsByDate(sessions, NOW, 'en');
    expect(enBuckets.map((b) => b.label)).toEqual([
      'Today',
      'Yesterday',
      '3 days ago',
    ]);
  });

  it('groups work items in fixed priority order and omits empty groups', () => {
    const items: BotOverviewWorkItem[] = [
      {
        id: 'done-1',
        title: 'Done task',
        status: 'done',
        updatedAt: hoursAgo(20),
      },
      {
        id: 'needs-1',
        title: 'Decision needed',
        status: 'needs_you',
        updatedAt: hoursAgo(1),
      },
      {
        id: 'wait-1',
        title: 'Waiting on CI',
        status: 'waiting',
        updatedAt: hoursAgo(3),
      },
    ];

    const grouped = groupWorkItemsByStatus(items);
    expect(grouped.map((g) => g.status)).toEqual([
      'needs_you',
      'waiting',
      'done',
    ]);
  });
});
