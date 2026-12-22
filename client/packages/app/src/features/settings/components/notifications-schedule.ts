import { pickText, type Locale } from '@/lib/i18n';
import {
  isInDndSchedule,
  parseDndTimeToMinutes,
  type NotificationPreset,
  type NotificationTiers,
} from '@/store/prefs';

export { isInDndSchedule, parseDndTimeToMinutes as parseTimeToMinutes };

/** 预设档位对应的三级通知布尔矩阵。 */
export const PRESET_TIERS: Record<
  Exclude<NotificationPreset, 'custom'>,
  NotificationTiers
> = {
  all: { p0: true, p1: true, p2: true },
  mentions: { p0: true, p1: true, p2: false },
  'p0-only': { p0: true, p1: false, p2: false },
};

/**
 * 规范化用户键入的时间字符串：支持 `H:MM` / `HH:MM`（如 `8:05` → `08:05`、`23:15` → `23:15`）；
 * 非法格式或越界时间返回 `null`。
 */
export function normalizeTimeInput(raw: string): string | null {
  const match = /^(\d{1,2}):(\d{2})$/.exec(raw.trim());
  if (!match) return null;
  const h = Number(match[1]);
  const m = Number(match[2]);
  if (h < 0 || h > 23 || m < 0 || m > 59) return null;
  return `${String(h).padStart(2, '0')}:${String(m).padStart(2, '0')}`;
}

/** 校验定时免打扰起止时间：`start === end` 视为无效并阻止保存。 */
export function validateDndSchedule(
  start: string,
  end: string,
  locale: Locale = 'zh-CN',
): string | null {
  const s = parseDndTimeToMinutes(start);
  const e = parseDndTimeToMinutes(end);
  if (s === null || e === null) {
    return pickText(locale, {
      zh: '请选择有效的起止时间',
      en: 'Choose valid start and end times',
    });
  }
  if (s === e) {
    return pickText(locale, {
      zh: '起止时间不能相同',
      en: 'Start and end times cannot be the same',
    });
  }
  return null;
}

/** 判断免打扰时段是否跨午夜（如 `23:00 – 08:00`）。 */
export function isOvernightSchedule(start: string, end: string): boolean {
  const s = parseDndTimeToMinutes(start);
  const e = parseDndTimeToMinutes(end);
  return s !== null && e !== null && s > e;
}
