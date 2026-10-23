import { describe, expect, it } from 'vitest';

import { dateLabel, groupSessions, type SessionRowData } from './groups';

const NOW = new Date(2026, 9, 23, 15, 0).getTime();
const row = (id: string, cwd: string, hoursAgo: number): SessionRowData => ({
  id,
  title: id,
  cwd,
  status: 'idle',
  updatedAt: NOW - hoursAgo * 3_600_000,
});

describe('groupSessions', () => {
  it('groups by cwd (latest first) and splits each group by local date', () => {
    const groups = groupSessions(
      [
        row('a', '/w/old', 200),
        row('b', '/w/new', 1),
        row('c', '/w/new', 30),
        row('d', '/w/new', 100),
      ],
      NOW,
    );
    expect(groups.map((group) => group.name)).toEqual(['new', 'old']);
    expect(groups[0]!.sections.map((section) => section.label)).toEqual([
      '今天',
      '昨天',
      '本周',
    ]);
    expect(groups[0]!.count).toBe(3);
  });

  it('labels dates relative to local midnight', () => {
    expect(dateLabel(NOW - 14 * 3_600_000, NOW)).toBe('今天');
    expect(dateLabel(NOW - 16 * 3_600_000, NOW)).toBe('昨天');
    expect(dateLabel(NOW - 30 * 86_400_000, NOW)).toBe('更早');
  });
});
