import type { PrefsState } from './initial-state';
import { FONT_SIZE } from './slices/appearance/initial-state';
import { SIDEBAR_WIDTH } from './slices/layout/initial-state';
import { initialNotificationsState } from './slices/notifications/initial-state';

import { clamp } from '@/utils/clamp';

/** 读回的持久化数据逐字段校验：越界钳制，类型不对的字段取缺省值。 */
export function sanitize(raw: unknown): Partial<PrefsState> {
  if (!isRecord(raw)) return {};
  const out: Partial<PrefsState> = {};
  if (raw.theme === 'system' || raw.theme === 'light' || raw.theme === 'dark')
    out.theme = raw.theme;
  if (typeof raw.fontSize === 'number')
    out.fontSize = clamp(raw.fontSize, FONT_SIZE.min, FONT_SIZE.max);
  if (isRecord(raw.sidebar)) {
    out.sidebar = {
      collapsed: raw.sidebar.collapsed === true,
      width:
        typeof raw.sidebar.width === 'number'
          ? clamp(raw.sidebar.width, SIDEBAR_WIDTH.min, SIDEBAR_WIDTH.max)
          : SIDEBAR_WIDTH.default,
    };
  }
  if (
    isRecord(raw.connection) &&
    (raw.connection.source === 'local' || raw.connection.source === 'manual') &&
    typeof raw.connection.baseUrl === 'string' &&
    /^https?:\/\//.test(raw.connection.baseUrl)
  )
    out.connection = {
      source: raw.connection.source,
      baseUrl: raw.connection.baseUrl,
    };
  if (isRecord(raw.notifications)) {
    const defaults = initialNotificationsState.notifications;
    const saved = raw.notifications;
    out.notifications = {
      enabled:
        typeof saved.enabled === 'boolean' ? saved.enabled : defaults.enabled,
      proactive:
        typeof saved.proactive === 'boolean'
          ? saved.proactive
          : defaults.proactive,
      answer:
        typeof saved.answer === 'boolean' ? saved.answer : defaults.answer,
      degraded:
        typeof saved.degraded === 'boolean'
          ? saved.degraded
          : defaults.degraded,
      approval:
        typeof saved.approval === 'boolean'
          ? saved.approval
          : defaults.approval,
    };
  }
  return out;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}
