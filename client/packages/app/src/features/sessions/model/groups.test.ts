import { describe, expect, it } from 'vitest';

import {
  buildScheduleGroups,
  buildSections,
  dateLabel,
  rowStatus,
} from './groups';

import { sessionOf } from '@/testing/record-builder';

const NO_SYSTEM: ReadonlySet<number> = new Set();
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

describe('buildScheduleGroups', () => {
  it('names a system dream schedule 整理记忆 and an owner-made one dream, by whether the timer is a system one', () => {
    const sessions = [
      sessionOf({
        id: 'a',
        timer_id: 3,
        timer_name: 'dream',
        updated_at: at(1),
      }),
      sessionOf({
        id: 'b',
        timer_id: 4,
        timer_name: 'dream',
        updated_at: at(2),
      }),
    ];
    const groups = buildScheduleGroups(sessions, new Set([3]));
    expect(groups.map((group) => [group.timerId, group.name])).toEqual([
      [3, '整理记忆'],
      [4, 'dream'],
    ]);
  });

  it('does not trip over a schedule named like something on the prototype', () => {
    const [group] = buildScheduleGroups(
      [sessionOf({ id: 'a', timer_id: 5, timer_name: 'constructor' })],
      new Set([5]),
    );
    expect(group?.name).toBe('constructor');
  });

  it('groups schedule sessions by timer, newest group first, and leaves running ones out', () => {
    const sessions = [
      sessionOf({
        id: 'a',
        timer_id: 1,
        timer_name: '早间简报',
        updated_at: at(30),
      }),
      sessionOf({
        id: 'b',
        timer_id: 1,
        timer_name: '早间简报',
        updated_at: at(6),
      }),
      sessionOf({
        id: 'c',
        timer_id: 2,
        timer_name: '周报',
        updated_at: at(2),
      }),
      sessionOf({
        id: 'd',
        timer_id: 2,
        timer_name: '周报',
        updated_at: at(1),
        running_run_id: 'r',
      }),
      sessionOf({ id: 'e', updated_at: at(1) }),
    ];
    const groups = buildScheduleGroups(sessions, NO_SYSTEM);
    expect(
      groups.map((group) => [group.name, group.sessions.map((s) => s.id)]),
    ).toEqual([
      ['周报', ['c']],
      ['早间简报', ['a', 'b']],
    ]);
    expect(groups[1]?.latest).toBe(at(6));
    // 日程的会话不再混进按日期的分段；正在运行的留在“运行中”。
    expect(
      buildSections(sessions, NOW).map((section) => [
        section.label,
        section.sessions.map((s) => s.id),
      ]),
    ).toEqual([
      ['运行中', ['d']],
      ['今天', ['e']],
    ]);
  });

  it('returns no groups when no session came from a schedule', () => {
    expect(buildScheduleGroups([sessionOf({ id: 'a' })], NO_SYSTEM)).toEqual(
      [],
    );
  });
});
