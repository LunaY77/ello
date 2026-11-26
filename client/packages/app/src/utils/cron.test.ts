import { describe, expect, it } from 'vitest';

import { describeCron } from './cron';

describe('describeCron', () => {
  it.each([
    ['0 9 * * *', '每天 09:00'],
    ['30 18 * * *', '每天 18:30'],
    ['0 9 * * 1-5', '工作日 09:00'],
    ['0 10 * * 0,6', '周末 10:00'],
    ['0 9 * * 1', '每周一 09:00'],
    ['0 9 * * 1,3,5', '每周一、三、五 09:00'],
    ['0 9 * * 7', '每周日 09:00'],
    ['0 8 1 * *', '每月 1 日 08:00'],
    ['*/15 * * * *', '每 15 分钟'],
    ['0 * * * *', '每小时整点'],
    ['0 */2 * * *', '每 2 小时'],
    ['* * * * *', '每分钟'],
  ])('describes %s', (cron, text) => {
    expect(describeCron(cron)).toBe(text);
  });

  it.each([
    '0 9 * 1 *',
    '0 9 L * *',
    '@daily',
    '61 9 * * *',
    '0 25 * * *',
    '*/0 * * * *',
    '*/60 * * * *',
    '99 */2 * * *',
    '0 */0 * * *',
    '0 */24 * * *',
    '',
  ])('returns %j as it is when it cannot be read', (cron) => {
    expect(describeCron(cron)).toBe(cron);
  });

  it('returns an empty text for no cron', () => {
    expect(describeCron(null)).toBe('');
  });
});
