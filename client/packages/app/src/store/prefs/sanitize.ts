import type { PrefsState } from './initial-state';
import { FONT_SIZE } from './slices/appearance/initial-state';
import { RECENT_MAX, type RecentSession } from './slices/history/initial-state';
import { SIDEBAR_WIDTH } from './slices/layout/initial-state';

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
  if (isRecord(raw.collapsedGroups))
    out.collapsedGroups = raw.collapsedGroups as Record<string, true>;
  if (typeof raw.lastCwd === 'string' || raw.lastCwd === null)
    out.lastCwd = raw.lastCwd;
  if (isRecord(raw.lastSession))
    out.lastSession = raw.lastSession as Record<string, string>;
  if (Array.isArray(raw.recentSessions)) {
    out.recentSessions = raw.recentSessions
      .filter(
        (item): item is RecentSession =>
          isRecord(item) &&
          typeof item.connectionId === 'string' &&
          typeof item.sessionId === 'string' &&
          typeof item.at === 'number',
      )
      .slice(0, RECENT_MAX);
  }
  return out;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}
