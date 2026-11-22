import { describe, expect, it } from 'vitest';

import { buildSections, dateLabel, rowStatus } from './groups';

import { sessionOf } from '@/testing/record-builder';

const NOW = new Date(2026, 10, 23, 15, 0).getTime();
const at = (hoursAgo: number) =>
  new Date(NOW - hoursAgo * 3_600_000).toISOString();

describe('buildSections', () => {
  it('puts running sessions first, then splits the rest by local date', () => {
    const sections = buildSections(
      [
        sessionOf({ id: 'a', updated_at: at(1) }),
        sessionOf({ id: 'b', updated_at: at(2), running_run_id: 'r' }),
        sessionOf({ id: 'c', updated_at: at(30) }),
        sessionOf({ id: 'd', updated_at: at(100) }),
        sessionOf({ id: 'e', updated_at: at(400) }),
      ],
      NOW,
    );
    expect(
      sections.map((section) => [
        section.label,
        section.sessions.map((session) => session.id),
      ]),
    ).toEqual([
      ['运行中', ['b']],
      ['今天', ['a']],
      ['昨天', ['c']],
      ['本周', ['d']],
      ['更早', ['e']],
    ]);
  });

  it('returns no sections for an empty list', () => {
    expect(buildSections([], NOW)).toEqual([]);
  });

  it('labels dates relative to local midnight', () => {
    expect(dateLabel(NOW - 14 * 3_600_000, NOW)).toBe('今天');
    expect(dateLabel(NOW - 16 * 3_600_000, NOW)).toBe('昨天');
    expect(dateLabel(NOW - 30 * 86_400_000, NOW)).toBe('更早');
  });
});

describe('rowStatus', () => {
  it('shows running, failed and interrupted; nothing otherwise', () => {
    expect(rowStatus(sessionOf({ running_run_id: 'r' }))).toBe('running');
    expect(rowStatus(sessionOf({ last_run_status: 'failed' }))).toBe('failed');
    expect(rowStatus(sessionOf({ last_run_status: 'interrupted' }))).toBe(
      'interrupted',
    );
    expect(rowStatus(sessionOf({ last_run_status: 'cancelled' }))).toBe('idle');
    expect(rowStatus(sessionOf({ last_run_status: null }))).toBe('idle');
  });
});
