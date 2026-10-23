import { describe, expect, it } from 'vitest';

import { clock, duration, relativeTime } from './format';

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

  it('formats run clocks and thinking durations', () => {
    expect(clock(42_000)).toBe('0:42');
    expect(clock(3_725_000)).toBe('1:02:05');
    expect(duration(12_400)).toBe('12s');
    expect(duration(65_000)).toBe('1m 5s');
  });
});
