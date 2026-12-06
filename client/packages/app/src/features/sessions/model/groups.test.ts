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
        sessionOf({
          id: 'b',
          updated_at: at(2),
          active_run: {
            id: 'r',
            status: 'running',
            started_at: at(2),
          },
        }),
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
  it('shows running, failed and interrupted based on active_run; idle otherwise', () => {
    expect(
      rowStatus(
        sessionOf({
          active_run: {
            id: 'r',
            status: 'running',
            started_at: at(1),
          },
        }),
      ),
    ).toBe('running');
    expect(
      rowStatus(
        sessionOf({
          active_run: {
            id: 'r',
            status: 'failed',
            started_at: at(1),
          },
        }),
      ),
    ).toBe('failed');
    expect(
      rowStatus(
        sessionOf({
          active_run: {
            id: 'r',
            status: 'cancelled',
            started_at: at(1),
          },
        }),
      ),
    ).toBe('interrupted');
    expect(rowStatus(sessionOf({ active_run: null }))).toBe('idle');
  });

  it('maps waiting_for_user to needs_you instead of running and orders needs_you before running', () => {
    const waiting = sessionOf({
      id: 's-wait',
      active_run: {
        id: 'r-wait',
        status: 'waiting_for_user',
        started_at: at(1),
      },
    });
    const running = sessionOf({
      id: 's-run',
      active_run: {
        id: 'r-run',
        status: 'running',
        started_at: at(2),
      },
    });
    expect(rowStatus(waiting)).toBe('needs_you');
    expect(rowStatus(running)).toBe('running');

    const sections = buildSections(
      [running, waiting],
      Date.parse('2026-11-23T10:00:00.000Z'),
    );
    expect(sections.map((s) => s.kind)).toEqual(['needs_you', 'running']);
    expect(sections[0]?.sessions.map((s) => s.id)).toEqual(['s-wait']);
  });
});
