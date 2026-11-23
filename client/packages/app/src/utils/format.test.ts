import { describe, expect, it } from 'vitest';

import {
  clock,
  localFire,
  relativeAgo,
  relativeTime,
  timeOfDay,
} from './format';

const NOW = new Date(2026, 9, 23, 15, 0).getTime();

describe('format', () => {
  it('relative time drops the 前 suffix and switches to dates', () => {
    expect(relativeTime(NOW - 30_000, NOW)).toBe('刚刚');
    expect(relativeTime(NOW - 5 * 60_000, NOW)).toBe('5 分钟');
    expect(relativeTime(NOW - 3 * 3_600_000, NOW)).toBe('3 小时');
    expect(relativeTime(NOW - 2 * 86_400_000, NOW)).toBe('2 天');
    expect(relativeTime(new Date(2026, 0, 5).getTime(), NOW)).toBe('1月5日');
    expect(relativeTime(new Date(2024, 0, 5).getTime(), NOW)).toBe('2024/1/5');
  });

  it('formats run clocks and times of day', () => {
    expect(clock(42_000)).toBe('0:42');
    expect(clock(3_725_000)).toBe('1:02:05');
    expect(timeOfDay(new Date(2026, 10, 23, 9, 5).toISOString())).toBe('09:05');
  });
});

describe('localFire', () => {
  const now = new Date(2026, 10, 23, 15, 0).getTime();
  it('names today and tomorrow, then gives the date', () => {
    expect(localFire('2026-11-23T18:00:00+08:00', now)).toBe('今天 18:00');
    expect(localFire('2026-11-24T09:00:00+08:00', now)).toBe('明天 09:00');
    expect(localFire('2026-11-30T09:05:00+08:00', now)).toBe('11月30日 09:05');
    expect(localFire('2027-01-02T09:00:00+08:00', now)).toBe(
      '2027年1月2日 09:00',
    );
  });
  it('returns text it cannot read as it is', () => {
    expect(localFire('明天', now)).toBe('明天');
  });
});

describe('relativeAgo', () => {
  it('adds 前 to counted spans only', () => {
    const now = new Date(2026, 9, 23, 15, 0).getTime();
    expect(relativeAgo(now - 5 * 60_000, now)).toBe('5 分钟前');
    expect(relativeAgo(now - 3 * 3_600_000, now)).toBe('3 小时前');
    expect(relativeAgo(now - 10_000, now)).toBe('刚刚');
  });
});
