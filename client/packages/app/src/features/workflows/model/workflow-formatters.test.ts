import { describe, expect, it } from 'vitest';

import {
  formatWorkflowCron,
  formatWorkflowDuration,
  formatWorkflowEvent,
  formatWorkflowInterval,
  formatWorkflowSchedule,
  isOpaqueInternalPeerId,
} from './workflow-formatters';

describe('workflow-formatters', () => {
  it('formats intervals into natural bilingual schedules', () => {
    expect(formatWorkflowInterval('3600', 'zh-CN')).toBe('每小时');
    expect(formatWorkflowInterval('3600', 'en')).toBe('Every hour');
    expect(formatWorkflowInterval('7200', 'zh-CN')).toBe('每 2 小时');
    expect(formatWorkflowInterval('7200', 'en')).toBe('Every 2 hours');
    expect(formatWorkflowInterval('300', 'zh-CN')).toBe('每 5 分钟');
    expect(formatWorkflowInterval('300', 'en')).toBe('Every 5 min');
    expect(formatWorkflowInterval('86400', 'zh-CN')).toBe('每天');
    expect(formatWorkflowInterval('86400', 'en')).toBe('Every day');
    expect(formatWorkflowInterval('45', 'zh-CN')).toBe('每 45 秒');
    expect(formatWorkflowInterval('45', 'en')).toBe('Every 45s');
    expect(formatWorkflowInterval('90', 'zh-CN')).toBe('每 1 分 30 秒');
    expect(formatWorkflowInterval('90', 'en')).toBe('Every 1m 30s');
    expect(formatWorkflowInterval('5400', 'zh-CN')).toBe('每 1 小时 30 分钟');
    expect(formatWorkflowInterval('5400', 'en')).toBe('Every 1h 30m');
    expect(formatWorkflowInterval('3610', 'zh-CN')).toBe('每 1 小时 10 秒');
    expect(formatWorkflowInterval('3610', 'en')).toBe('Every 1h 10s');
    expect(formatWorkflowInterval('7190', 'zh-CN')).toBe(
      '每 1 小时 59 分钟 50 秒',
    );
    expect(formatWorkflowInterval('7190', 'en')).toBe('Every 1h 59m 50s');
    expect(formatWorkflowInterval('0.4', 'zh-CN')).toBe('按间隔执行');
    expect(formatWorkflowInterval('0.4', 'en')).toBe('Interval');
    expect(formatWorkflowInterval('0', 'zh-CN')).toBe('按间隔执行');
    expect(formatWorkflowInterval('-10', 'en')).toBe('Interval');
  });

  it('formats common 5-field cron expressions into natural bilingual descriptions', () => {
    expect(formatWorkflowCron('0 9 * * 1-5', 'zh-CN')).toBe('工作日 09:00');
    expect(formatWorkflowCron('0 9 * * 1-5', 'en')).toBe('Weekdays 09:00');
    expect(formatWorkflowCron('0 8 * * *', 'zh-CN')).toBe('每天 08:00');
    expect(formatWorkflowCron('0 8 * * *', 'en')).toBe('Daily 08:00');
    expect(formatWorkflowCron('30 18 * * 5', 'zh-CN')).toBe('每周五 18:30');
    expect(formatWorkflowCron('30 18 * * 5', 'en')).toBe('Fridays 18:30');
    expect(formatWorkflowCron('*/15 * * * *', 'zh-CN')).toBe('每 15 分钟');
    expect(formatWorkflowCron('*/15 * * * *', 'en')).toBe('Every 15 min');
    expect(formatWorkflowCron('0 */2 * * *', 'zh-CN')).toBe('每 2 小时');
    expect(formatWorkflowCron('30 */2 * * *', 'zh-CN')).toBe('每 2 小时 30 分');
    expect(formatWorkflowCron('30 */2 * * *', 'en')).toBe(
      'Every 2 hours at :30',
    );
    expect(formatWorkflowCron('0 * * * *', 'zh-CN')).toBe('每小时');
    expect(formatWorkflowCron('15 * * * *', 'en')).toBe('Hourly at :15');

    // Out-of-range or zero-step cron fields fall back verbatim instead of producing broken prose
    expect(formatWorkflowCron('*/0 * * * *', 'zh-CN')).toBe('*/0 * * * *');
    expect(formatWorkflowCron('*/60 * * * *', 'en')).toBe('*/60 * * * *');
    expect(formatWorkflowCron('99 * * * *', 'zh-CN')).toBe('99 * * * *');
    expect(formatWorkflowCron('0 */0 * * *', 'zh-CN')).toBe('0 */0 * * *');
    expect(formatWorkflowCron('0 */25 * * *', 'en')).toBe('0 */25 * * *');
  });

  it('formats known workflow events and unified schedules cleanly', () => {
    expect(formatWorkflowEvent('github.ci_failed', 'zh-CN')).toBe(
      'GitHub CI 失败',
    );
    expect(formatWorkflowEvent('github.pr_checks_finished', 'zh-CN')).toBe(
      'PR 检查完成',
    );
    expect(formatWorkflowEvent('github.pr_checks_finished', 'en')).toBe(
      'PR checks finished',
    );
    expect(formatWorkflowSchedule('interval', '3600', 'zh-CN')).toBe('每小时');
    expect(formatWorkflowSchedule('cron', '0 9 * * 1-5', 'zh-CN')).toBe(
      '工作日 09:00',
    );
    expect(formatWorkflowSchedule('event', 'github.ci_failed', 'zh-CN')).toBe(
      'GitHub CI 失败',
    );
    expect(formatWorkflowSchedule('manual', null, 'zh-CN')).toBe('手动触发');
    expect(formatWorkflowSchedule('manual', null, 'en')).toBe('Manual');
  });

  it('formats run durations into human-readable seconds and minutes', () => {
    expect(formatWorkflowDuration(18420, 'zh-CN')).toBe('18.4 秒');
    expect(formatWorkflowDuration(18420, 'en')).toBe('18.4s');
    expect(formatWorkflowDuration(21140, 'zh-CN')).toBe('21.1 秒');
    expect(formatWorkflowDuration(42, 'zh-CN')).toBe('< 0.1 秒');
    expect(formatWorkflowDuration(42, 'en')).toBe('< 0.1s');
    expect(formatWorkflowDuration(125000, 'zh-CN')).toBe('2 分 5 秒');
    expect(formatWorkflowDuration(120000, 'en')).toBe('2m');
    expect(formatWorkflowDuration(null, 'zh-CN')).toBeNull();
  });

  it('detects opaque Feishu internal peer IDs while allowing human-readable refs', () => {
    expect(isOpaqueInternalPeerId('ou_chenmingyu_01')).toBe(true);
    expect(isOpaqueInternalPeerId('oc_ci_alerts_group')).toBe(true);
    expect(isOpaqueInternalPeerId('on_abc123')).toBe(true);
    expect(isOpaqueInternalPeerId('')).toBe(true);
    expect(isOpaqueInternalPeerId('LunaY77/ello#42')).toBe(false);
    expect(isOpaqueInternalPeerId('研发协同群')).toBe(false);
  });
});
