import { describe, expect, it } from 'vitest';

import {
  channelName,
  clock,
  formatCompactAge,
  formatCompactTokens,
  formatExactContextPct,
  formatExactTokens,
  formatMaxTokensLabel,
  formatResetRelative,
  formatRowTime,
  formatShare,
  formatShortItemId,
  formatTokenCount,
  formatTokens,
  formatUsd,
  formatWorkItemNum,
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

  it('formats run clocks, row times, compact ages, and future reset windows', () => {
    expect(clock(42_000)).toBe('0:42');
    expect(clock(3_725_000)).toBe('1:02:05');
    const sampleIso = new Date(2026, 10, 23, 9, 5).toISOString();
    const afternoonDate = new Date(2026, 10, 23, 14, 59);
    const midnightDate = new Date(2026, 10, 23, 0, 5);
    expect(timeOfDay(sampleIso)).toBe('09:05');
    expect(timeOfDay(sampleIso, 'en')).toBe('9:05 AM');
    expect(timeOfDay(afternoonDate, 'zh-CN')).toBe('14:59');
    expect(timeOfDay(afternoonDate, 'en')).toBe('2:59 PM');
    expect(timeOfDay(midnightDate, 'en')).toBe('12:05 AM');
    expect(formatRowTime(sampleIso)).toBe('09:05');
    expect(formatRowTime(sampleIso, 'en')).toBe('9:05 AM');
    expect(formatRowTime('10:30')).toBe('10:30');
    expect(formatRowTime(null)).toBeNull();
    expect(channelName('app', 'zh-CN')).toBe('App');
    expect(channelName('feishu', 'zh-CN')).toBe('飞书');
    expect(channelName('feishu', 'en')).toBe('Feishu');
    expect(channelName('slack', 'en')).toBe('slack');

    // 中文模式紧凑相对时间：刚刚 / N 分钟前 / N 小时前 / N 天前
    expect(
      formatCompactAge(new Date(NOW - 25_000).toISOString(), NOW, 'zh-CN'),
    ).toBe('刚刚');
    expect(
      formatCompactAge(new Date(NOW - 18 * 60_000).toISOString(), NOW, 'zh-CN'),
    ).toBe('18 分钟前');
    expect(
      formatCompactAge(
        new Date(NOW - 3 * 3_600_000).toISOString(),
        NOW,
        'zh-CN',
      ),
    ).toBe('3 小时前');
    expect(
      formatCompactAge(
        new Date(NOW - 2 * 86_400_000).toISOString(),
        NOW,
        'zh-CN',
      ),
    ).toBe('2 天前');

    // 英文模式紧凑相对时间：now / Nm / Nh / Nd
    expect(
      formatCompactAge(new Date(NOW - 25_000).toISOString(), NOW, 'en'),
    ).toBe('now');
    expect(
      formatCompactAge(new Date(NOW - 18 * 60_000).toISOString(), NOW, 'en'),
    ).toBe('18m');
    expect(
      formatCompactAge(new Date(NOW - 3 * 3_600_000).toISOString(), NOW, 'en'),
    ).toBe('3h');
    expect(
      formatCompactAge(new Date(NOW - 2 * 86_400_000).toISOString(), NOW, 'en'),
    ).toBe('2d');

    expect(formatResetRelative(null, NOW)).toBe('—');
    expect(formatResetRelative(new Date(NOW - 1000).toISOString(), NOW)).toBe(
      'now',
    );
    expect(
      formatResetRelative(new Date(NOW + 45 * 60_000).toISOString(), NOW),
    ).toBe('45m');
    expect(
      formatResetRelative(new Date(NOW + 135 * 60_000).toISOString(), NOW),
    ).toBe('2h 15m');
    expect(
      formatResetRelative(new Date(NOW + 27 * 3_600_000).toISOString(), NOW),
    ).toBe('1d 3h');
  });

  it('formats tokens, currency, and shares consistently', () => {
    expect(formatTokens(800)).toBe('800');
    expect(formatTokens(1250)).toBe('1.3k');
    expect(formatTokens(15_400)).toBe('15k');

    expect(formatExactTokens(12_480)).toBe('12,480');
    expect(formatCompactTokens(69_200)).toBe('69.2k');
    expect(formatCompactTokens(1_050_000)).toBe('1.1M');
    expect(formatMaxTokensLabel(1_000_000)).toBe('1M');
    expect(formatMaxTokensLabel(200_000)).toBe('200k');
    expect(formatExactContextPct(0.02)).toBe('<0.1%');
    expect(formatExactContextPct(12.0)).toBe('12%');

    expect(formatUsd(1234.5)).toBe('$1,234.50');
    expect(formatTokenCount(2_240_000_000)).toBe('2.24B');
    expect(formatTokenCount(163_000_000)).toBe('163M');
    expect(formatTokenCount(17_800)).toBe('17.8K');
    expect(formatShare(0)).toBe('0.0%');
    expect(formatShare(0.0004)).toBe('<0.1%');
    expect(formatShare(0.256)).toBe('25.6%');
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

describe('formatWorkItemNum & formatShortItemId', () => {
  it('never collides real witem_01... ULIDs to #1 and produces distinct short codes', () => {
    // 10 个同一毫秒窗口生成的真实 26 位 ULID（均以 01 开头，部分甚至以数字结尾）
    const realUlids = [
      'witem_01M9G5J4X8Q2K7R3W9N1P4G5JA',
      'witem_01M9G5J4X8Q2K7R3W9N1P4G5JB',
      'witem_01M9G5J4X8Q2K7R3W9N1P4G5JC',
      'witem_01M9G5J4X8Q2K7R3W9N1P4H8K2',
      'witem_01M9G5J4X8Q2K7R3W9N1P49823',
      'witem_01M9G5J4X8Q2K7R3W9N1P40001',
      'witem_01JXYZ0000000000000000ABCD',
      'witem_01JXYZ0000000000000000EFGH',
      'witem_01K8T2M5N6P7Q8R9S0T1V2W3X4',
      'witem_01m9g5j4x8q2k7r3w9n1p4z9y8',
    ];

    const formatted = realUlids.map((id) => formatWorkItemNum(id));

    expect(formatted).toEqual([
      '#G5JA',
      '#G5JB',
      '#G5JC',
      '#H8K2',
      '#9823',
      '#0001',
      '#ABCD',
      '#EFGH',
      '#W3X4',
      '#Z9Y8',
    ]);
    // 绝不出现 #1 撞号，且 10 个短编号互不重复
    expect(formatted).not.toContain('#1');
    expect(new Set(formatted).size).toBe(realUlids.length);
  });

  it('remains compatible with short numeric IDs, seed IDs, and named fallback IDs', () => {
    expect(formatWorkItemNum('witem_12')).toBe('#12');
    expect(formatWorkItemNum('wi_183')).toBe('#183');
    expect(formatWorkItemNum('wi_closed_7')).toBe('#7');
    expect(formatWorkItemNum('witem_01seed_needs_you')).toBe('#1');
    expect(formatWorkItemNum('witem_02seed_in_progress')).toBe('#2');
    expect(formatWorkItemNum('item_alpha_beta')).toBe('#BETA');
    expect(formatWorkItemNum('')).toBe('#ITEM');

    expect(formatShortItemId('witem_parent_mc')).toBe('parent_mc');
    expect(formatShortItemId('witem_01M9G5J4X8Q2K7R3W9N1P4G5JA')).toBe(
      'P4G5JA',
    );
  });
});
