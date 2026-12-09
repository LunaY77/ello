import type { PrefsState } from './initial-state';
import { FONT_SIZE } from './slices/appearance/initial-state';
import {
  RIGHT_PANEL_WIDTH,
  SIDEBAR_WIDTH,
  type TeamFolder,
} from './slices/layout/initial-state';
import { initialNotificationsState } from './slices/notifications/initial-state';
import {
  DEFAULT_TERMINAL_PREFS,
  TERMINAL_FONT_SIZE,
  TERMINAL_SCROLLBACK,
} from './slices/terminal/initial-state';

import { isAllowedBaseUrl, normalizeBaseUrl } from '@/lib/api';
import { clamp } from '@/utils/clamp';

function isStringArray(value: unknown): value is string[] {
  return (
    Array.isArray(value) && value.every((item) => typeof item === 'string')
  );
}

function sanitizeTeamFolders(value: unknown): TeamFolder[] | undefined {
  if (!Array.isArray(value)) return undefined;
  const out: TeamFolder[] = [];
  for (const item of value) {
    if (!isRecord(item)) continue;
    if (typeof item.id !== 'string' || typeof item.name !== 'string') continue;
    out.push({
      id: item.id,
      name: item.name,
      botIds: isStringArray(item.botIds) ? item.botIds : [],
      collapsed: item.collapsed === true,
    });
  }
  return out;
}

/** 读回的持久化数据逐字段校验：越界钳制，类型不对的字段取缺省值。 */
export function sanitize(raw: unknown): Partial<PrefsState> {
  if (!isRecord(raw)) return {};
  const out: Partial<PrefsState> = {};
  if (raw.theme === 'system' || raw.theme === 'light' || raw.theme === 'dark')
    out.theme = raw.theme;
  if (raw.locale === 'zh-CN' || raw.locale === 'en') out.locale = raw.locale;
  if (typeof raw.fontSize === 'number' && Number.isFinite(raw.fontSize))
    out.fontSize = clamp(raw.fontSize, FONT_SIZE.min, FONT_SIZE.max);

  if (isRecord(raw.composer)) {
    if (
      raw.composer.sendKeyMode === 'enter' ||
      raw.composer.sendKeyMode === 'cmd-enter'
    ) {
      out.composer = { sendKeyMode: raw.composer.sendKeyMode };
    }
  }

  if (isRecord(raw.sidebar)) {
    out.sidebar = {
      collapsed: raw.sidebar.collapsed === true,
      width:
        typeof raw.sidebar.width === 'number' &&
        Number.isFinite(raw.sidebar.width)
          ? clamp(raw.sidebar.width, SIDEBAR_WIDTH.min, SIDEBAR_WIDTH.max)
          : SIDEBAR_WIDTH.default,
    };
  }
  if (isRecord(raw.rightPanel)) {
    const open =
      typeof raw.rightPanel.open === 'boolean' ? raw.rightPanel.open : true;
    out.rightPanel = {
      open,
      // 最大化状态改由会话级内存态 ui.rpMax 管理，防重启锁死
      maximized: false,
      width:
        typeof raw.rightPanel.width === 'number' &&
        Number.isFinite(raw.rightPanel.width)
          ? clamp(
              raw.rightPanel.width,
              RIGHT_PANEL_WIDTH.min,
              RIGHT_PANEL_WIDTH.max,
            )
          : RIGHT_PANEL_WIDTH.default,
    };
  }
  if (typeof raw.lastActiveRoute === 'string' || raw.lastActiveRoute === null) {
    out.lastActiveRoute = raw.lastActiveRoute;
  }
  if (
    raw.sidebarSort === 'recent' ||
    raw.sidebarSort === 'activity' ||
    raw.sidebarSort === 'manual'
  ) {
    out.sidebarSort = raw.sidebarSort;
  }
  if (isStringArray(raw.pinnedBotIds)) {
    out.pinnedBotIds = raw.pinnedBotIds;
  }
  if (isStringArray(raw.manualBotOrder)) {
    out.manualBotOrder = raw.manualBotOrder;
  }
  const folders = sanitizeTeamFolders(raw.teamFolders);
  if (folders) {
    out.teamFolders = folders;
  }
  if (isStringArray(raw.collapsedGroupIds)) {
    out.collapsedGroupIds = raw.collapsedGroupIds;
  } else if (folders) {
    out.collapsedGroupIds = folders.filter((f) => f.collapsed).map((f) => f.id);
  }

  if (
    isRecord(raw.connection) &&
    (raw.connection.source === 'local' || raw.connection.source === 'manual') &&
    typeof raw.connection.baseUrl === 'string' &&
    isAllowedBaseUrl(raw.connection.baseUrl)
  ) {
    out.connection = {
      source: raw.connection.source,
      baseUrl: normalizeBaseUrl(raw.connection.baseUrl),
    };
  }

  if (isRecord(raw.notifications)) {
    const defaults = initialNotificationsState.notifications;
    const saved = raw.notifications;
    const rawDnd = isRecord(saved.dnd) ? saved.dnd : null;
    const rawSchedule =
      rawDnd && isRecord(rawDnd.schedule) ? rawDnd.schedule : null;
    const rawTiers = isRecord(saved.tiers) ? saved.tiers : null;
    const preset =
      saved.preset === 'all' ||
      saved.preset === 'mentions' ||
      saved.preset === 'p0-only' ||
      saved.preset === 'custom'
        ? saved.preset
        : defaults.preset;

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
      dnd: {
        enabled:
          typeof rawDnd?.enabled === 'boolean'
            ? rawDnd.enabled
            : defaults.dnd.enabled,
        untilIso:
          typeof rawDnd?.untilIso === 'string' || rawDnd?.untilIso === null
            ? rawDnd.untilIso
            : defaults.dnd.untilIso,
        allowP0Bypass:
          typeof rawDnd?.allowP0Bypass === 'boolean'
            ? rawDnd.allowP0Bypass
            : defaults.dnd.allowP0Bypass,
        schedule: {
          enabled:
            typeof rawSchedule?.enabled === 'boolean'
              ? rawSchedule.enabled
              : defaults.dnd.schedule.enabled,
          start:
            typeof rawSchedule?.start === 'string'
              ? rawSchedule.start
              : defaults.dnd.schedule.start,
          end:
            typeof rawSchedule?.end === 'string'
              ? rawSchedule.end
              : defaults.dnd.schedule.end,
        },
      },
      preset,
      tiers: {
        p0: typeof rawTiers?.p0 === 'boolean' ? rawTiers.p0 : defaults.tiers.p0,
        p1: typeof rawTiers?.p1 === 'boolean' ? rawTiers.p1 : defaults.tiers.p1,
        p2: typeof rawTiers?.p2 === 'boolean' ? rawTiers.p2 : defaults.tiers.p2,
      },
      mutedFolderIds: isStringArray(saved.mutedFolderIds)
        ? saved.mutedFolderIds
        : defaults.mutedFolderIds,
    };
  }

  if (isRecord(raw.terminal)) {
    const saved = raw.terminal;
    const d = DEFAULT_TERMINAL_PREFS;
    out.terminal = {
      shellMode:
        saved.shellMode === 'system' || saved.shellMode === 'custom'
          ? saved.shellMode
          : d.shellMode,
      customShellPath:
        typeof saved.customShellPath === 'string'
          ? saved.customShellPath
          : d.customShellPath,
      shellArgsMode:
        saved.shellArgsMode === 'login' || saved.shellArgsMode === 'custom'
          ? saved.shellArgsMode
          : d.shellArgsMode,
      customShellArgs:
        typeof saved.customShellArgs === 'string'
          ? saved.customShellArgs
          : d.customShellArgs,
      fontFamily:
        saved.fontFamily === 'sf-mono' ||
        saved.fontFamily === 'jetbrains-mono' ||
        saved.fontFamily === 'menlo' ||
        saved.fontFamily === 'fira-code' ||
        saved.fontFamily === 'custom'
          ? saved.fontFamily
          : d.fontFamily,
      customFontFamily:
        typeof saved.customFontFamily === 'string'
          ? saved.customFontFamily
          : d.customFontFamily,
      fontSize:
        typeof saved.fontSize === 'number' && Number.isFinite(saved.fontSize)
          ? Math.round(
              clamp(
                saved.fontSize,
                TERMINAL_FONT_SIZE.min,
                TERMINAL_FONT_SIZE.max,
              ),
            )
          : d.fontSize,
      lineHeight:
        saved.lineHeight === 1.25 ||
        saved.lineHeight === 1.45 ||
        saved.lineHeight === 1.65
          ? saved.lineHeight
          : d.lineHeight,
      cursorStyle:
        saved.cursorStyle === 'bar' ||
        saved.cursorStyle === 'block' ||
        saved.cursorStyle === 'underline'
          ? saved.cursorStyle
          : d.cursorStyle,
      cursorBlink:
        typeof saved.cursorBlink === 'boolean'
          ? saved.cursorBlink
          : d.cursorBlink,
      scrollOnUserInput:
        typeof saved.scrollOnUserInput === 'boolean'
          ? saved.scrollOnUserInput
          : d.scrollOnUserInput,
      copyOnSelect:
        typeof saved.copyOnSelect === 'boolean'
          ? saved.copyOnSelect
          : d.copyOnSelect,
      rightClickPaste:
        typeof saved.rightClickPaste === 'boolean'
          ? saved.rightClickPaste
          : d.rightClickPaste,
      macOptionAsMeta:
        saved.macOptionAsMeta === 'off' ||
        saved.macOptionAsMeta === 'left' ||
        saved.macOptionAsMeta === 'both'
          ? saved.macOptionAsMeta
          : d.macOptionAsMeta,
      renderer:
        saved.renderer === 'auto' ||
        saved.renderer === 'webgl' ||
        saved.renderer === 'dom'
          ? saved.renderer
          : d.renderer,
      drawBoldTextInBrightColors:
        typeof saved.drawBoldTextInBrightColors === 'boolean'
          ? saved.drawBoldTextInBrightColors
          : d.drawBoldTextInBrightColors,
      scrollback:
        typeof saved.scrollback === 'number' &&
        Number.isFinite(saved.scrollback)
          ? Math.round(
              clamp(
                saved.scrollback,
                TERMINAL_SCROLLBACK.min,
                TERMINAL_SCROLLBACK.max,
              ),
            )
          : d.scrollback,
    };
  }
  return out;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}
