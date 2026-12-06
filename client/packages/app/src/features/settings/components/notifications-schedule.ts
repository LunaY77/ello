import type { NotificationPreset, NotificationTiers } from '@/store/prefs';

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

/** 将 `HH:MM` 解析为自午夜起的分钟数；非法格式返回 `null`。 */
export function parseTimeToMinutes(hhmm: string): number | null {
  const match = /^(\d{2}):(\d{2})$/.exec(hhmm.trim());
  if (!match) return null;
  const h = Number(match[1]);
  const m = Number(match[2]);
  if (h < 0 || h > 23 || m < 0 || m > 59) return null;
  return h * 60 + m;
}

/** 校验定时免打扰起止时间：`start === end` 视为无效并阻止保存。 */
export function validateDndSchedule(start: string, end: string): string | null {
  const s = parseTimeToMinutes(start);
  const e = parseTimeToMinutes(end);
  if (s === null || e === null) return '请选择有效的起止时间';
  if (s === e) return '起止时间不能相同';
  return null;
}

/** 判断免打扰时段是否跨午夜（如 `23:00 – 08:00`）。 */
export function isOvernightSchedule(start: string, end: string): boolean {
  const s = parseTimeToMinutes(start);
  const e = parseTimeToMinutes(end);
  return s !== null && e !== null && s > e;
}

/**
 * 判断给定时间点是否处于定时免打扰窗口内：
 * - 跨午夜（`start > end`，如 `23:00 – 08:00`）：`now >= start || now < end`
 * - 同日（`start < end`）：`now >= start && now < end`
 * - 起止相同：始终返回 `false`
 */
export function isInDndSchedule(
  start: string,
  end: string,
  now: Date = new Date(),
): boolean {
  const s = parseTimeToMinutes(start);
  const e = parseTimeToMinutes(end);
  if (s === null || e === null || s === e) return false;
  const current = now.getHours() * 60 + now.getMinutes();
  return s > e ? current >= s || current < e : current >= s && current < e;
}
