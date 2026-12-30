import { describe, expect, it } from 'vitest';

import {
  formatAutomationCron,
  formatAutomationDuration,
  formatAutomationEvent,
  formatAutomationInterval,
  formatAutomationSchedule,
  formatEventWaitKind,
  formatWaitRemaining,
  isOpaqueInternalPeerId,
} from './automation-formatters';

describe('automation-formatters', () => {
  it('formats intervals into natural bilingual schedules', () => {
    expect(formatAutomationInterval('3600', 'zh-CN')).toBe('每小时');
    expect(formatAutomationInterval('3600', 'en')).toBe('Every hour');
    expect(formatAutomationInterval('7200', 'zh-CN')).toBe('每 2 小时');
    expect(formatAutomationInterval('7200', 'en')).toBe('Every 2 hours');
    expect(formatAutomationInterval('300', 'zh-CN')).toBe('每 5 分钟');
    expect(formatAutomationInterval('300', 'en')).toBe('Every 5 min');
    expect(formatAutomationInterval('86400', 'zh-CN')).toBe('每天');
    expect(formatAutomationInterval('86400', 'en')).toBe('Every day');
    expect(formatAutomationInterval('45', 'zh-CN')).toBe('每 45 秒');
    expect(formatAutomationInterval('45', 'en')).toBe('Every 45s');
    expect(formatAutomationInterval('90', 'zh-CN')).toBe('每 1 分 30 秒');
    expect(formatAutomationInterval('90', 'en')).toBe('Every 1m 30s');
    expect(formatAutomationInterval('5400', 'zh-CN')).toBe('每 1 小时 30 分钟');
    expect(formatAutomationInterval('5400', 'en')).toBe('Every 1h 30m');
    expect(formatAutomationInterval('3610', 'zh-CN')).toBe('每 1 小时 10 秒');
    expect(formatAutomationInterval('3610', 'en')).toBe('Every 1h 10s');
    expect(formatAutomationInterval('7190', 'zh-CN')).toBe(
      '每 1 小时 59 分钟 50 秒',
    );
    expect(formatAutomationInterval('7190', 'en')).toBe('Every 1h 59m 50s');
    expect(formatAutomationInterval('0.4', 'zh-CN')).toBe('按间隔执行');
    expect(formatAutomationInterval('0.4', 'en')).toBe('Interval');
    expect(formatAutomationInterval('0', 'zh-CN')).toBe('按间隔执行');
    expect(formatAutomationInterval('-10', 'en')).toBe('Interval');
  });

  it('formats common 5-field cron expressions into natural bilingual descriptions', () => {
    expect(formatAutomationCron('0 9 * * 1-5', 'zh-CN')).toBe('工作日 09:00');
    expect(formatAutomationCron('0 9 * * 1-5', 'en')).toBe('Weekdays 09:00');
    expect(formatAutomationCron('0 8 * * *', 'zh-CN')).toBe('每天 08:00');
    expect(formatAutomationCron('0 8 * * *', 'en')).toBe('Daily 08:00');
    expect(formatAutomationCron('30 18 * * 5', 'zh-CN')).toBe('每周五 18:30');
    expect(formatAutomationCron('30 18 * * 5', 'en')).toBe('Fridays 18:30');
    expect(formatAutomationCron('*/15 * * * *', 'zh-CN')).toBe('每 15 分钟');
    expect(formatAutomationCron('*/15 * * * *', 'en')).toBe('Every 15 min');
    expect(formatAutomationCron('0 */2 * * *', 'zh-CN')).toBe('每 2 小时');
    expect(formatAutomationCron('30 */2 * * *', 'zh-CN')).toBe(
      '每 2 小时 30 分',
    );
    expect(formatAutomationCron('30 */2 * * *', 'en')).toBe(
      'Every 2 hours at :30',
    );
    expect(formatAutomationCron('0 * * * *', 'zh-CN')).toBe('每小时');
    expect(formatAutomationCron('15 * * * *', 'en')).toBe('Hourly at :15');

    // Out-of-range or zero-step cron fields fall back verbatim instead of producing broken prose
    expect(formatAutomationCron('*/0 * * * *', 'zh-CN')).toBe('*/0 * * * *');
    expect(formatAutomationCron('*/60 * * * *', 'en')).toBe('*/60 * * * *');
    expect(formatAutomationCron('99 * * * *', 'zh-CN')).toBe('99 * * * *');
    expect(formatAutomationCron('0 */0 * * *', 'zh-CN')).toBe('0 */0 * * *');
    expect(formatAutomationCron('0 */25 * * *', 'en')).toBe('0 */25 * * *');
  });

  it('formats known automation events and unified schedules cleanly', () => {
    expect(formatAutomationEvent('github.ci_failed', 'zh-CN')).toBe(
      'GitHub CI 失败',
    );
    expect(formatAutomationEvent('github.pr_checks_finished', 'zh-CN')).toBe(
      'PR 检查完成',
    );
    expect(formatAutomationEvent('github.pr_checks_finished', 'en')).toBe(
      'PR checks finished',
    );
    expect(formatAutomationSchedule('interval', '3600', 'zh-CN')).toBe(
      '每小时',
    );
    expect(formatAutomationSchedule('cron', '0 9 * * 1-5', 'zh-CN')).toBe(
      '工作日 09:00',
    );
    expect(formatAutomationSchedule('event', 'github.ci_failed', 'zh-CN')).toBe(
      'GitHub CI 失败',
    );
    expect(formatAutomationSchedule('manual', null, 'zh-CN')).toBe('手动触发');
    expect(formatAutomationSchedule('manual', null, 'en')).toBe('Manual');
  });

  it('formats run durations into human-readable seconds and minutes', () => {
    expect(formatAutomationDuration(18420, 'zh-CN')).toBe('18.4 秒');
    expect(formatAutomationDuration(18420, 'en')).toBe('18.4s');
    expect(formatAutomationDuration(21140, 'zh-CN')).toBe('21.1 秒');
    expect(formatAutomationDuration(42, 'zh-CN')).toBe('< 0.1 秒');
    expect(formatAutomationDuration(42, 'en')).toBe('< 0.1s');
    expect(formatAutomationDuration(125000, 'zh-CN')).toBe('2 分 5 秒');
    expect(formatAutomationDuration(120000, 'en')).toBe('2m');
    expect(formatAutomationDuration(null, 'zh-CN')).toBeNull();
  });

  it('detects opaque Feishu internal peer IDs while allowing human-readable refs', () => {
    expect(isOpaqueInternalPeerId('ou_chenmingyu_01')).toBe(true);
    expect(isOpaqueInternalPeerId('oc_ci_alerts_group')).toBe(true);
    expect(isOpaqueInternalPeerId('on_abc123')).toBe(true);
    expect(isOpaqueInternalPeerId('')).toBe(true);
    expect(isOpaqueInternalPeerId('LunaY77/ello#42')).toBe(false);
    expect(isOpaqueInternalPeerId('研发协同群')).toBe(false);
  });

  it('formats event_waits kind labels and remaining countdowns cleanly', () => {
    expect(formatEventWaitKind('external_event', 'zh-CN')).toBe('事件等待');
    expect(formatEventWaitKind('external_event', 'en')).toBe('Event wait');
    expect(formatEventWaitKind('timer', 'zh-CN')).toBe('定时唤醒');
    expect(formatEventWaitKind('delegate_settled', 'en')).toBe(
      'Delegation wait',
    );
    expect(formatEventWaitKind('mail_reply', 'zh-CN')).toBe('邮件回复');

    const now = Date.parse('2026-12-30T10:00:00.000Z');
    expect(formatWaitRemaining('2026-12-30T11:48:00.000Z', 'zh-CN', now)).toBe(
      '剩余 1h 48m',
    );
    expect(formatWaitRemaining('2026-12-30T10:06:42.000Z', 'en', now)).toBe(
      'Left 06:42',
    );
    expect(formatWaitRemaining('2026-12-30T09:59:00.000Z', 'zh-CN', now)).toBe(
      '已到期',
    );
    expect(formatWaitRemaining(null, 'en', now)).toBeNull();
  });
});
