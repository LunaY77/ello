import type { AutomationTriggerKind } from '@/lib/api';
import type { Locale } from '@/lib/i18n';

const EVENT_LABELS: Readonly<Record<string, { zh: string; en: string }>> = {
  'github.ci_failed': { zh: 'GitHub CI 失败', en: 'GitHub CI failed' },
  'github.ci_passed': { zh: 'GitHub CI 通过', en: 'GitHub CI passed' },
  'github.ci_finished': { zh: 'GitHub CI 完成', en: 'GitHub CI finished' },
  'github.pr_checks_finished': {
    zh: 'PR 检查完成',
    en: 'PR checks finished',
  },
  'github.pr_conflicted': { zh: 'PR 出现冲突', en: 'PR conflicted' },
  'github.pr_merged': { zh: 'PR 已合并', en: 'PR merged' },
  'github.pr_closed': { zh: 'PR 已关闭', en: 'PR closed' },
  'github.pr_review_submitted': {
    zh: 'PR 收到评审',
    en: 'PR review submitted',
  },
  'github.pr_review_comment': {
    zh: 'PR 收到行内评论',
    en: 'PR review comment',
  },
  'github.issue_comment': { zh: 'Issue 收到评论', en: 'Issue comment' },
  'connector.message': { zh: '收到连接器消息', en: 'Connector message' },
};

const WEEKDAY_LABELS: Readonly<Record<string, { zh: string; en: string }>> = {
  '0': { zh: '周日', en: 'Sundays' },
  '7': { zh: '周日', en: 'Sundays' },
  '1': { zh: '周一', en: 'Mondays' },
  '2': { zh: '周二', en: 'Tuesdays' },
  '3': { zh: '周三', en: 'Wednesdays' },
  '4': { zh: '周四', en: 'Thursdays' },
  '5': { zh: '周五', en: 'Fridays' },
  '6': { zh: '周六', en: 'Saturdays' },
};

function padTwo(value: number): string {
  return String(value).padStart(2, '0');
}

/** 将间隔秒数格式化为自然双语周期（如 `3600` → `每小时` / `Every hour`）。 */
export function formatAutomationInterval(
  rawExpr: string | null | undefined,
  locale: Locale,
): string {
  const seconds = Number((rawExpr ?? '').trim());
  const isEn = locale === 'en';
  if (!Number.isFinite(seconds) || seconds <= 0) {
    return isEn ? 'Interval' : '按间隔执行';
  }
  const whole = Math.round(seconds);
  if (whole <= 0) {
    return isEn ? 'Interval' : '按间隔执行';
  }
  if (whole % 86_400 === 0) {
    const days = whole / 86_400;
    if (days === 1) return isEn ? 'Every day' : '每天';
    return isEn ? `Every ${days} days` : `每 ${days} 天`;
  }
  if (whole % 3_600 === 0) {
    const hours = whole / 3_600;
    if (hours === 1) return isEn ? 'Every hour' : '每小时';
    return isEn ? `Every ${hours} hours` : `每 ${hours} 小时`;
  }
  if (whole > 3_600) {
    const hours = Math.floor(whole / 3_600);
    const remAfterHours = whole % 3_600;
    const mins = Math.floor(remAfterHours / 60);
    const secs = remAfterHours % 60;
    if (isEn) {
      const parts = [`${hours}h`];
      if (mins > 0) parts.push(`${mins}m`);
      if (secs > 0) parts.push(`${secs}s`);
      return `Every ${parts.join(' ')}`;
    }
    const parts = [`${hours} 小时`];
    if (mins > 0) parts.push(`${mins} 分钟`);
    if (secs > 0) parts.push(`${secs} 秒`);
    return `每 ${parts.join(' ')}`;
  }
  if (whole % 60 === 0) {
    const mins = whole / 60;
    if (mins === 1) return isEn ? 'Every minute' : '每分钟';
    return isEn ? `Every ${mins} min` : `每 ${mins} 分钟`;
  }
  if (whole > 60) {
    const mins = Math.floor(whole / 60);
    const secs = whole % 60;
    return isEn ? `Every ${mins}m ${secs}s` : `每 ${mins} 分 ${secs} 秒`;
  }
  return isEn ? `Every ${whole}s` : `每 ${whole} 秒`;
}

/** 将常见 5 段 Cron 表达式格式化为自然双语描述（如 `0 9 * * 1-5` → `工作日 09:00` / `Weekdays 09:00`）。 */
export function formatAutomationCron(
  rawExpr: string | null | undefined,
  locale: Locale,
): string {
  const trimmed = (rawExpr ?? '').trim();
  const isEn = locale === 'en';
  if (!trimmed) {
    return isEn ? 'Scheduled' : '定时触发';
  }

  const parts = trimmed.split(/\s+/);
  if (parts.length !== 5) {
    return trimmed;
  }
  const [
    minPart = '*',
    hourPart = '*',
    domPart = '*',
    monPart = '*',
    dowPart = '*',
  ] = parts;

  // 每 N 分钟：*/N * * * *（步长需在 1..59 内）
  const everyMinMatch = /^\*\/(\d+)$/.exec(minPart);
  if (
    everyMinMatch &&
    hourPart === '*' &&
    domPart === '*' &&
    monPart === '*' &&
    dowPart === '*'
  ) {
    const n = Number(everyMinMatch[1]);
    if (n >= 1 && n <= 59) {
      if (n === 1) return isEn ? 'Every minute' : '每分钟';
      return isEn ? `Every ${n} min` : `每 ${n} 分钟`;
    }
    return trimmed;
  }

  // 每 N 小时：m */N * * * 或 m * * * *（分钟 0..59，小时步长 1..23，保留非零分钟不丢弃）
  if (
    domPart === '*' &&
    monPart === '*' &&
    dowPart === '*' &&
    /^\d{1,2}$/.test(minPart)
  ) {
    const minute = Number(minPart);
    if (minute >= 0 && minute <= 59) {
      if (hourPart === '*') {
        if (minute === 0) return isEn ? 'Every hour' : '每小时';
        return isEn
          ? `Hourly at :${padTwo(minute)}`
          : `每小时 ${padTwo(minute)} 分`;
      }
      const everyHourMatch = /^\*\/(\d+)$/.exec(hourPart);
      if (everyHourMatch) {
        const n = Number(everyHourMatch[1]);
        if (n >= 1 && n <= 23) {
          if (n === 1) {
            if (minute === 0) return isEn ? 'Every hour' : '每小时';
            return isEn
              ? `Hourly at :${padTwo(minute)}`
              : `每小时 ${padTwo(minute)} 分`;
          }
          if (minute === 0) {
            return isEn ? `Every ${n} hours` : `每 ${n} 小时`;
          }
          return isEn
            ? `Every ${n} hours at :${padTwo(minute)}`
            : `每 ${n} 小时 ${padTwo(minute)} 分`;
        }
        return trimmed;
      }
    }
  }

  // 固定时刻：m h * * dow
  if (
    /^\d{1,2}$/.test(minPart) &&
    /^\d{1,2}$/.test(hourPart) &&
    domPart === '*' &&
    monPart === '*'
  ) {
    const minute = Number(minPart);
    const hour = Number(hourPart);
    if (minute >= 0 && minute <= 59 && hour >= 0 && hour <= 23) {
      const timeStr = `${padTwo(hour)}:${padTwo(minute)}`;
      if (dowPart === '*') {
        return isEn ? `Daily ${timeStr}` : `每天 ${timeStr}`;
      }
      if (dowPart === '1-5') {
        return isEn ? `Weekdays ${timeStr}` : `工作日 ${timeStr}`;
      }
      if (dowPart === '0,6' || dowPart === '6,0') {
        return isEn ? `Weekends ${timeStr}` : `周末 ${timeStr}`;
      }
      const weekday = WEEKDAY_LABELS[dowPart];
      if (weekday) {
        return isEn ? `${weekday.en} ${timeStr}` : `每${weekday.zh} ${timeStr}`;
      }
    }
  }

  return trimmed;
}

/** 将自动化事件名格式化为自然双语标签（如 `github.ci_failed` → `GitHub CI 失败`）。 */
export function formatAutomationEvent(
  rawExpr: string | null | undefined,
  locale: Locale,
): string {
  const trimmed = (rawExpr ?? '').trim();
  const isEn = locale === 'en';
  if (!trimmed) {
    return isEn ? 'Event trigger' : '事件触发';
  }
  const known = EVENT_LABELS[trimmed];
  if (known) {
    return isEn ? known.en : known.zh;
  }
  return trimmed;
}

/** 统一格式化自动化的触发条件，彻底告别 `interval: 3600` / `cron: 0 9 * * 1-5` 等原始表达式。 */
export function formatAutomationSchedule(
  triggerKind: AutomationTriggerKind,
  scheduleExpr: string | null | undefined,
  locale: Locale,
): string {
  const isEn = locale === 'en';
  switch (triggerKind) {
    case 'interval':
      return formatAutomationInterval(scheduleExpr, locale);
    case 'cron':
      return formatAutomationCron(scheduleExpr, locale);
    case 'event':
      return formatAutomationEvent(scheduleExpr, locale);
    case 'manual':
      return isEn ? 'Manual' : '手动触发';
  }
}

/** 将毫秒耗时格式化为人类可读时长（如 `18420` → `18.4 秒` / `18.4s`）。 */
export function formatAutomationDuration(
  durationMs: number | null | undefined,
  locale: Locale,
): string | null {
  if (
    durationMs === null ||
    durationMs === undefined ||
    !Number.isFinite(durationMs) ||
    durationMs < 0
  ) {
    return null;
  }
  const isEn = locale === 'en';
  if (durationMs < 100) {
    return isEn ? '< 0.1s' : '< 0.1 秒';
  }
  if (durationMs < 60_000) {
    const seconds = (durationMs / 1000).toFixed(1).replace(/\.0$/, '');
    return isEn ? `${seconds}s` : `${seconds} 秒`;
  }
  const totalSeconds = Math.round(durationMs / 1000);
  const minutes = Math.floor(totalSeconds / 60);
  const remSeconds = totalSeconds % 60;
  if (remSeconds === 0) {
    return isEn ? `${minutes}m` : `${minutes} 分钟`;
  }
  return isEn ? `${minutes}m ${remSeconds}s` : `${minutes} 分 ${remSeconds} 秒`;
}

/** 判断目标 peer ID 是否为飞书等渠道的不透明内部主键（如 `ou_*`、`oc_*`、`on_*`），用于界面隐藏原始 ID。 */
export function isOpaqueInternalPeerId(
  peerId: string | null | undefined,
): boolean {
  const trimmed = (peerId ?? '').trim();
  if (!trimmed) return true;
  return /^(?:ou|oc|on)_[a-zA-Z0-9_-]+$/.test(trimmed);
}

/** `event_waits.wait_kind` 枚举类型（对齐 OpenAPI `EventWaitKind`）。 */
export type EventWaitKind =
  'delegate_settled' | 'mail_reply' | 'timer' | 'external_event';

/** 将 `event_waits.wait_kind` 格式化为自然双语短标签。 */
export function formatEventWaitKind(waitKind: string, locale: Locale): string {
  const isEn = locale === 'en';
  switch (waitKind) {
    case 'external_event':
      return isEn ? 'Event wait' : '事件等待';
    case 'timer':
      return isEn ? 'Timer wake' : '定时唤醒';
    case 'delegate_settled':
      return isEn ? 'Delegation wait' : '委派等待';
    case 'mail_reply':
      return isEn ? 'Mail reply' : '邮件回复';
    default:
      return isEn ? 'Active wait' : '活跃等待';
  }
}

/**
 * 将截止时间戳格式化为紧凑剩余倒计时（如 `剩余 1h 48m`、`剩余 06:42`、`Left 1h 48m`）。
 * 无效时间戳返回 `null`，已过截止时间返回自然到期提示。
 */
export function formatWaitRemaining(
  deadlineAt: string | null | undefined,
  locale: Locale,
  nowMs: number = Date.now(),
): string | null {
  if (!deadlineAt) return null;
  const targetMs = Date.parse(deadlineAt);
  if (!Number.isFinite(targetMs)) return null;
  const isEn = locale === 'en';
  const diffSec = Math.floor((targetMs - nowMs) / 1000);
  if (diffSec <= 0) {
    return isEn ? 'Due now' : '已到期';
  }
  const prefix = isEn ? 'Left' : '剩余';
  if (diffSec < 3600) {
    const mins = Math.floor(diffSec / 60);
    const secs = diffSec % 60;
    return `${prefix} ${padTwo(mins)}:${padTwo(secs)}`;
  }
  if (diffSec < 86_400) {
    const hours = Math.floor(diffSec / 3600);
    const mins = Math.floor((diffSec % 3600) / 60);
    return mins > 0 ? `${prefix} ${hours}h ${mins}m` : `${prefix} ${hours}h`;
  }
  const days = Math.floor(diffSec / 86_400);
  const hours = Math.floor((diffSec % 86_400) / 3600);
  return hours > 0 ? `${prefix} ${days}d ${hours}h` : `${prefix} ${days}d`;
}
