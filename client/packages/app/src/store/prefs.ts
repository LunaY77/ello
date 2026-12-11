import { create } from 'zustand';
import { createJSONStorage, persist } from 'zustand/middleware';

import { isAllowedBaseUrl, normalizeBaseUrl } from '@/lib/api';
import type { Locale } from '@/lib/i18n';
import { clamp } from '@/utils/clamp';

export const PREFS_KEY = 'ello.prefs';
/** 改动版本号时同步 `public/theme-boot.js`。 */
const VERSION = 5;

export type Theme = 'system' | 'light' | 'dark';
export const FONT_SIZE = { min: 12, max: 18, default: 14 } as const;
export type SendKeyMode = 'enter' | 'cmd-enter';
export const DEFAULT_BASE_URL = 'http://127.0.0.1:8765';
export const SIDEBAR_WIDTH = { min: 200, max: 360, default: 252 } as const;
export const RIGHT_PANEL_WIDTH = { min: 320, max: 760, default: 440 } as const;
export const MC_DRAWER_WIDTH = { min: 300, max: 680, default: 380 } as const;
export type SidebarSortMode = 'recent' | 'activity' | 'manual';

export interface SavedConnection {
  source: 'local' | 'manual';
  baseUrl: string;
}

export interface TeamFolder {
  id: string;
  name: string;
  botIds: string[];
  collapsed: boolean;
}

export const NOTIFICATION_KINDS = [
  'proactive',
  'answer',
  'degraded',
  'approval',
] as const;
export type NotificationKind = (typeof NOTIFICATION_KINDS)[number];
export type NotificationToggleKey = 'enabled' | NotificationKind;
export type NotificationPreset = 'all' | 'mentions' | 'p0-only' | 'custom';

export interface NotificationDndSchedule {
  enabled: boolean;
  start: string;
  end: string;
}

export interface NotificationDnd {
  enabled: boolean;
  untilIso: string | null;
  allowP0Bypass: boolean;
  schedule: NotificationDndSchedule;
}

export interface NotificationTiers {
  p0: boolean;
  p1: boolean;
  p2: boolean;
}

export interface NotificationPrefs {
  enabled: boolean;
  proactive: boolean;
  answer: boolean;
  degraded: boolean;
  approval: boolean;
  dnd: NotificationDnd;
  preset: NotificationPreset;
  tiers: NotificationTiers;
  mutedFolderIds: string[];
}

export type TerminalShellMode = 'system' | 'custom';
export type TerminalShellArgsMode = 'login' | 'custom';
export type TerminalFontPreset =
  'sf-mono' | 'jetbrains-mono' | 'menlo' | 'fira-code' | 'custom';
export type TerminalLineHeight = 1.25 | 1.45 | 1.65;
export type TerminalCursorStyle = 'bar' | 'block' | 'underline';
export type TerminalMacOptionAsMeta = 'off' | 'left' | 'both';
export type TerminalRendererMode = 'auto' | 'webgl' | 'dom';
export type CustomShellPathError = 'empty' | 'whitespace' | null;

export const TERMINAL_FONT_SIZE = { min: 11, max: 18, default: 13 } as const;
export const TERMINAL_LINE_HEIGHTS: readonly TerminalLineHeight[] = [
  1.25, 1.45, 1.65,
];
export const TERMINAL_SCROLLBACK = {
  min: 500,
  max: 50_000,
  default: 5000,
  presets: [1000, 5000, 10_000] as const,
} as const;
export const TERMINAL_FONT_STACKS: Record<
  Exclude<TerminalFontPreset, 'custom'>,
  string
> = {
  'sf-mono':
    'ui-monospace, "SF Mono", "JetBrains Mono", Menlo, Consolas, monospace',
  'jetbrains-mono': '"JetBrains Mono", "SF Mono", ui-monospace, monospace',
  menlo: 'Menlo, "SF Mono", Monaco, ui-monospace, monospace',
  'fira-code': '"Fira Code", "SF Mono", ui-monospace, monospace',
};

export interface TerminalPrefs {
  shellMode: TerminalShellMode;
  customShellPath: string;
  shellArgsMode: TerminalShellArgsMode;
  customShellArgs: string;
  fontFamily: TerminalFontPreset;
  customFontFamily: string;
  fontSize: number;
  lineHeight: TerminalLineHeight;
  cursorStyle: TerminalCursorStyle;
  cursorBlink: boolean;
  scrollOnUserInput: boolean;
  copyOnSelect: boolean;
  rightClickPaste: boolean;
  macOptionAsMeta: TerminalMacOptionAsMeta;
  renderer: TerminalRendererMode;
  drawBoldTextInBrightColors: boolean;
  scrollback: number;
}

export const DEFAULT_TERMINAL_PREFS: TerminalPrefs = {
  shellMode: 'system',
  customShellPath: '/bin/zsh',
  shellArgsMode: 'login',
  customShellArgs: '',
  fontFamily: 'sf-mono',
  customFontFamily: '',
  fontSize: TERMINAL_FONT_SIZE.default,
  lineHeight: 1.45,
  cursorStyle: 'block',
  cursorBlink: true,
  scrollOnUserInput: true,
  copyOnSelect: false,
  rightClickPaste: false,
  macOptionAsMeta: 'left',
  renderer: 'auto',
  drawBoldTextInBrightColors: true,
  scrollback: TERMINAL_SCROLLBACK.default,
};

/** 解析最终传入 xterm.js 与预览卡的等宽字体栈。 */
export function resolveTerminalFontFamily(prefs: TerminalPrefs): string {
  if (prefs.fontFamily === 'custom') {
    const custom = prefs.customFontFamily.trim();
    return custom.length > 0
      ? `${custom}, ui-monospace, monospace`
      : TERMINAL_FONT_STACKS['sf-mono'];
  }
  return TERMINAL_FONT_STACKS[prefs.fontFamily];
}

/** 校验自定义 Shell 路径：非空且不包含非法空白字符。 */
export function validateCustomShellPath(path: string): CustomShellPathError {
  if (path.trim().length === 0) return 'empty';
  if (/\s/.test(path)) return 'whitespace';
  return null;
}

export type PanelTabKind =
  'code' | 'browser' | 'terminal' | 'pr' | 'soul' | 'fork' | 'artifacts';

export interface PanelTab {
  id: string;
  kind: PanelTabKind;
  file?: string;
  pr?: string;
  botId?: string;
  sourceSessionId?: string;
  sourceSeq?: number;
  sourceNodeId?: string;
  sideSessionId?: string;
  title?: string;
  excerpt?: string;
}

export const VALID_PANEL_TAB_KINDS: ReadonlySet<PanelTabKind> = new Set([
  'code',
  'browser',
  'terminal',
  'pr',
  'soul',
  'fork',
  'artifacts',
]);

/** 旧版独立存储键（仅用于一次性向 `ello.prefs.workbenchTabs` 平滑迁移）。 */
export const WORKBENCH_TABS_STORAGE_KEY = 'ello.workbench.tabs';
export const DEFAULT_RP_TABS: PanelTab[] = [{ id: 'browser', kind: 'browser' }];

/** 清洗持久化的右栏 Tab 列表：静默丢弃旧版 `diff` / `items` 等已移除或非法 kind。 */
export function sanitizePanelTabs(raw: unknown): PanelTab[] {
  if (!Array.isArray(raw)) return [];
  const seen = new Set<string>();
  const result: PanelTab[] = [];
  for (const entry of raw) {
    if (!isRecord(entry)) continue;
    const id = typeof entry.id === 'string' ? entry.id : '';
    const kind = entry.kind;
    if (
      !id ||
      typeof kind !== 'string' ||
      !VALID_PANEL_TAB_KINDS.has(kind as PanelTabKind) ||
      seen.has(id)
    ) {
      continue;
    }
    seen.add(id);
    result.push({
      id,
      kind: kind as PanelTabKind,
      ...(typeof entry.file === 'string' ? { file: entry.file } : {}),
      ...(typeof entry.pr === 'string' ? { pr: entry.pr } : {}),
      ...(typeof entry.botId === 'string' ? { botId: entry.botId } : {}),
      ...(typeof entry.sourceSessionId === 'string'
        ? { sourceSessionId: entry.sourceSessionId }
        : {}),
      ...(typeof entry.sourceSeq === 'number'
        ? { sourceSeq: entry.sourceSeq }
        : {}),
      ...(typeof entry.sourceNodeId === 'string'
        ? { sourceNodeId: entry.sourceNodeId }
        : {}),
      ...(typeof entry.sideSessionId === 'string'
        ? { sideSessionId: entry.sideSessionId }
        : {}),
      ...(typeof entry.title === 'string' ? { title: entry.title } : {}),
      ...(typeof entry.excerpt === 'string' ? { excerpt: entry.excerpt } : {}),
    });
  }
  return result;
}

/** 从指定 Storage（默认 `localStorage`）读取并清洗历史 `ello.workbench.tabs`。 */
export function hydrateWorkbenchTabs(
  storage: Pick<Storage, 'getItem'> | null = typeof window !== 'undefined'
    ? window.localStorage
    : null,
): PanelTab[] {
  if (!storage) return DEFAULT_RP_TABS;
  try {
    const raw = storage.getItem(WORKBENCH_TABS_STORAGE_KEY);
    if (!raw) return DEFAULT_RP_TABS;
    const parsed: unknown = JSON.parse(raw);
    const source =
      isRecord(parsed) && 'rpTabs' in parsed ? parsed.rpTabs : parsed;
    const sanitized = sanitizePanelTabs(source);
    return sanitized.length > 0 ? sanitized : DEFAULT_RP_TABS;
  } catch {
    return DEFAULT_RP_TABS;
  }
}

/** 历史 `ello.defaultWorkspaceId` 键名（供平滑迁入 `prefs.ts` 统一持久化）。 */
export const DEFAULT_WORKSPACE_STORAGE_KEY = 'ello.defaultWorkspaceId';

/** Bot Spaces v2 独立持久化键名（200ms 防抖写入，仅通过 `prefs.ts` 访问 `localStorage`）。 */
export const WORKBENCH_SPACES_STORAGE_KEY = 'ello.workbench.spaces.v2';

/** 从 `localStorage` 读取历史 `ello.defaultWorkspaceId`（无损迁移）。 */
export function hydrateLegacyDefaultWorkspaceId(
  storage: Pick<Storage, 'getItem'> | null = typeof window !== 'undefined'
    ? window.localStorage
    : null,
): string | null {
  if (!storage) return null;
  try {
    const raw = storage.getItem(DEFAULT_WORKSPACE_STORAGE_KEY);
    return raw && raw.trim().length > 0 ? raw.trim() : null;
  } catch {
    return null;
  }
}

/** 读取 Bot Spaces v2 原始持久化 JSON（由 `store/workbench.ts` 清洗水合）。 */
export function readWorkbenchSpacesRaw(
  storage: Pick<Storage, 'getItem'> | null = typeof window !== 'undefined'
    ? window.localStorage
    : null,
): unknown {
  if (!storage) return null;
  try {
    const raw = storage.getItem(WORKBENCH_SPACES_STORAGE_KEY);
    if (!raw) return null;
    return JSON.parse(raw) as unknown;
  } catch {
    return null;
  }
}

/** 写入 Bot Spaces v2 序列化快照至 `ello.workbench.spaces.v2`。 */
export function writeWorkbenchSpacesRaw(
  payload: unknown,
  storage: Pick<Storage, 'setItem' | 'removeItem'> | null = typeof window !==
  'undefined'
    ? window.localStorage
    : null,
): void {
  if (!storage) return;
  try {
    if (payload === null || payload === undefined) {
      storage.removeItem(WORKBENCH_SPACES_STORAGE_KEY);
      return;
    }
    storage.setItem(WORKBENCH_SPACES_STORAGE_KEY, JSON.stringify(payload));
  } catch {
    // 隐私模式或存储配额不足时静默降级
  }
}

export interface PrefsState {
  theme: Theme;
  locale: Locale;
  fontSize: number;
  composer: { sendKeyMode: SendKeyMode };
  sidebar: { collapsed: boolean; width: number };
  rightPanel: { open: boolean; maximized: boolean; width: number };
  mcDrawerWidth: number;
  lastActiveRoute: string | null;
  defaultWorkspaceId: string | null;
  sidebarSort: SidebarSortMode;
  pinnedBotIds: string[];
  manualBotOrder: string[];
  collapsedGroupIds: string[];
  teamFolders: TeamFolder[];
  /** 右侧工作台持久化标签页（唯一由 `prefs.ts` 落盘，彻底修复刷新丢失）。 */
  workbenchTabs: PanelTab[];
  connection: SavedConnection | null;
  notifications: NotificationPrefs;
  terminal: TerminalPrefs;
}

export interface PrefsActions {
  setTheme: (theme: Theme) => void;
  setLocale: (locale: Locale) => void;
  setFontSize: (size: number) => void;
  setSendKeyMode: (mode: SendKeyMode) => void;
  setSidebarWidth: (width: number) => void;
  setSidebarCollapsed: (collapsed: boolean) => void;
  toggleSidebar: () => void;
  setRightPanelWidth: (width: number) => void;
  setRightPanelOpen: (open: boolean) => void;
  toggleRightPanel: () => void;
  setRightPanelMaximized: (maximized: boolean) => void;
  toggleRightPanelMaximized: () => void;
  setMcDrawerWidth: (width: number) => void;
  setLastActiveRoute: (route: string | null) => void;
  setDefaultWorkspaceId: (projectId: string | null) => void;
  setSidebarSort: (sort: SidebarSortMode) => void;
  setPinnedBotIds: (ids: string[]) => void;
  togglePinnedBot: (botId: string) => void;
  setManualBotOrder: (order: string[]) => void;
  setCollapsedGroupIds: (ids: string[]) => void;
  setGroupCollapsed: (groupId: string, collapsed: boolean) => void;
  toggleGroupCollapsed: (groupId: string) => void;
  setTeamFolders: (folders: TeamFolder[]) => void;
  setWorkbenchTabs: (tabs: readonly PanelTab[]) => void;
  saveConnection: (connection: SavedConnection | null) => void;
  setNotification: (key: NotificationToggleKey, value: boolean) => void;
  setDnd: (patch: Partial<NotificationDnd>) => void;
  setNotificationPreset: (preset: NotificationPreset) => void;
  setNotificationTier: (tier: keyof NotificationTiers, value: boolean) => void;
  setMutedFolderIds: (ids: string[]) => void;
  toggleMutedFolder: (folderId: string) => void;
  setTerminalPrefs: (patch: Partial<TerminalPrefs>) => void;
  resetTerminalPrefs: () => void;
}

type PrefsStore = PrefsState & { actions: PrefsActions };

const DEFAULT_NOTIFICATIONS: NotificationPrefs = {
  enabled: true,
  proactive: true,
  answer: true,
  degraded: true,
  approval: true,
  dnd: {
    enabled: false,
    untilIso: null,
    allowP0Bypass: true,
    schedule: { enabled: false, start: '22:00', end: '08:00' },
  },
  preset: 'all',
  tiers: { p0: true, p1: true, p2: true },
  mutedFolderIds: [],
};

function createInitialPrefsState(): PrefsState {
  return {
    theme: 'dark',
    locale: 'zh-CN',
    fontSize: FONT_SIZE.default,
    composer: { sendKeyMode: 'enter' },
    sidebar: { collapsed: false, width: SIDEBAR_WIDTH.default },
    rightPanel: {
      open: true,
      maximized: false,
      width: RIGHT_PANEL_WIDTH.default,
    },
    mcDrawerWidth: MC_DRAWER_WIDTH.default,
    lastActiveRoute: null,
    defaultWorkspaceId: hydrateLegacyDefaultWorkspaceId(),
    sidebarSort: 'recent',
    pinnedBotIds: [],
    manualBotOrder: [],
    collapsedGroupIds: [],
    teamFolders: [],
    workbenchTabs: hydrateWorkbenchTabs(),
    connection: null,
    notifications: {
      ...DEFAULT_NOTIFICATIONS,
      dnd: {
        ...DEFAULT_NOTIFICATIONS.dnd,
        schedule: { ...DEFAULT_NOTIFICATIONS.dnd.schedule },
      },
      tiers: { ...DEFAULT_NOTIFICATIONS.tiers },
      mutedFolderIds: [],
    },
    terminal: { ...DEFAULT_TERMINAL_PREFS },
  };
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function isStringArray(value: unknown): value is string[] {
  return (
    Array.isArray(value) && value.every((item) => typeof item === 'string')
  );
}

function pickBool(value: unknown, fallback: boolean): boolean {
  return typeof value === 'boolean' ? value : fallback;
}

function sanitizeTeamFolders(value: unknown): TeamFolder[] | undefined {
  if (!Array.isArray(value)) return undefined;
  const out: TeamFolder[] = [];
  for (const item of value) {
    if (
      !isRecord(item) ||
      typeof item.id !== 'string' ||
      typeof item.name !== 'string'
    ) {
      continue;
    }
    out.push({
      id: item.id,
      name: item.name,
      botIds: isStringArray(item.botIds) ? item.botIds : [],
      collapsed: item.collapsed === true,
    });
  }
  return out;
}

function sanitizeNotifications(
  saved: Record<string, unknown>,
): NotificationPrefs {
  const d = DEFAULT_NOTIFICATIONS;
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
      : d.preset;
  return {
    enabled: pickBool(saved.enabled, d.enabled),
    proactive: pickBool(saved.proactive, d.proactive),
    answer: pickBool(saved.answer, d.answer),
    degraded: pickBool(saved.degraded, d.degraded),
    approval: pickBool(saved.approval, d.approval),
    dnd: {
      enabled: pickBool(rawDnd?.enabled, d.dnd.enabled),
      untilIso:
        typeof rawDnd?.untilIso === 'string' || rawDnd?.untilIso === null
          ? rawDnd.untilIso
          : d.dnd.untilIso,
      allowP0Bypass: pickBool(rawDnd?.allowP0Bypass, d.dnd.allowP0Bypass),
      schedule: {
        enabled: pickBool(rawSchedule?.enabled, d.dnd.schedule.enabled),
        start:
          typeof rawSchedule?.start === 'string'
            ? rawSchedule.start
            : d.dnd.schedule.start,
        end:
          typeof rawSchedule?.end === 'string'
            ? rawSchedule.end
            : d.dnd.schedule.end,
      },
    },
    preset,
    tiers: {
      p0: pickBool(rawTiers?.p0, d.tiers.p0),
      p1: pickBool(rawTiers?.p1, d.tiers.p1),
      p2: pickBool(rawTiers?.p2, d.tiers.p2),
    },
    mutedFolderIds: isStringArray(saved.mutedFolderIds)
      ? saved.mutedFolderIds
      : d.mutedFolderIds,
  };
}

function sanitizeTerminal(saved: Record<string, unknown>): TerminalPrefs {
  const d = DEFAULT_TERMINAL_PREFS;
  return {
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
    cursorBlink: pickBool(saved.cursorBlink, d.cursorBlink),
    scrollOnUserInput: pickBool(saved.scrollOnUserInput, d.scrollOnUserInput),
    copyOnSelect: pickBool(saved.copyOnSelect, d.copyOnSelect),
    rightClickPaste: pickBool(saved.rightClickPaste, d.rightClickPaste),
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
    drawBoldTextInBrightColors: pickBool(
      saved.drawBoldTextInBrightColors,
      d.drawBoldTextInBrightColors,
    ),
    scrollback:
      typeof saved.scrollback === 'number' && Number.isFinite(saved.scrollback)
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

/** 读回的持久化数据逐字段校验：越界钳制，非法字段回退缺省值。 */
export function sanitizePrefs(raw: unknown): Partial<PrefsState> {
  if (!isRecord(raw)) return {};
  const out: Partial<PrefsState> = {};
  if (raw.theme === 'system' || raw.theme === 'light' || raw.theme === 'dark')
    out.theme = raw.theme;
  if (raw.locale === 'zh-CN' || raw.locale === 'en') out.locale = raw.locale;
  if (typeof raw.fontSize === 'number' && Number.isFinite(raw.fontSize))
    out.fontSize = clamp(raw.fontSize, FONT_SIZE.min, FONT_SIZE.max);

  if (
    isRecord(raw.composer) &&
    (raw.composer.sendKeyMode === 'enter' ||
      raw.composer.sendKeyMode === 'cmd-enter')
  ) {
    out.composer = { sendKeyMode: raw.composer.sendKeyMode };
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
    out.rightPanel = {
      open: pickBool(raw.rightPanel.open, true),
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
  if (
    typeof raw.mcDrawerWidth === 'number' &&
    Number.isFinite(raw.mcDrawerWidth)
  ) {
    out.mcDrawerWidth = clamp(
      raw.mcDrawerWidth,
      MC_DRAWER_WIDTH.min,
      MC_DRAWER_WIDTH.max,
    );
  }
  if (typeof raw.lastActiveRoute === 'string' || raw.lastActiveRoute === null)
    out.lastActiveRoute = raw.lastActiveRoute;
  if (
    typeof raw.defaultWorkspaceId === 'string' ||
    raw.defaultWorkspaceId === null
  ) {
    out.defaultWorkspaceId =
      typeof raw.defaultWorkspaceId === 'string' &&
      raw.defaultWorkspaceId.trim().length > 0
        ? raw.defaultWorkspaceId.trim()
        : null;
  }
  if (
    raw.sidebarSort === 'recent' ||
    raw.sidebarSort === 'activity' ||
    raw.sidebarSort === 'manual'
  ) {
    out.sidebarSort = raw.sidebarSort;
  }
  if (isStringArray(raw.pinnedBotIds)) out.pinnedBotIds = raw.pinnedBotIds;
  if (isStringArray(raw.manualBotOrder))
    out.manualBotOrder = raw.manualBotOrder;
  const folders = sanitizeTeamFolders(raw.teamFolders);
  if (folders) out.teamFolders = folders;
  if (isStringArray(raw.collapsedGroupIds)) {
    out.collapsedGroupIds = raw.collapsedGroupIds;
  } else if (folders) {
    out.collapsedGroupIds = folders.filter((f) => f.collapsed).map((f) => f.id);
  }
  if ('workbenchTabs' in raw && Array.isArray(raw.workbenchTabs)) {
    out.workbenchTabs = sanitizePanelTabs(raw.workbenchTabs);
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
  if (isRecord(raw.notifications))
    out.notifications = sanitizeNotifications(raw.notifications);
  if (isRecord(raw.terminal)) out.terminal = sanitizeTerminal(raw.terminal);
  return out;
}

/** 唯一持久化到 `localStorage`（`ello.prefs` v5）的私有 Store，严禁直接裸导出。 */
const usePrefsStore = create<PrefsStore>()(
  persist(
    (set) => ({
      ...createInitialPrefsState(),
      actions: {
        setTheme: (theme) => {
          set({ theme });
        },
        setLocale: (locale) => {
          set({ locale });
        },
        setFontSize: (size) => {
          set({ fontSize: clamp(size, FONT_SIZE.min, FONT_SIZE.max) });
        },
        setSendKeyMode: (sendKeyMode) => {
          set((s) => ({ composer: { ...s.composer, sendKeyMode } }));
        },
        setSidebarWidth: (width) => {
          set((s) => ({
            sidebar: {
              ...s.sidebar,
              width: clamp(width, SIDEBAR_WIDTH.min, SIDEBAR_WIDTH.max),
            },
          }));
        },
        setSidebarCollapsed: (collapsed) => {
          set((s) => ({ sidebar: { ...s.sidebar, collapsed } }));
        },
        toggleSidebar: () => {
          set((s) => ({
            sidebar: { ...s.sidebar, collapsed: !s.sidebar.collapsed },
          }));
        },
        setRightPanelWidth: (width) => {
          set((s) => ({
            rightPanel: {
              ...s.rightPanel,
              width: clamp(width, RIGHT_PANEL_WIDTH.min, RIGHT_PANEL_WIDTH.max),
            },
          }));
        },
        setRightPanelOpen: (open) => {
          set((s) => ({
            rightPanel: {
              ...s.rightPanel,
              open,
              maximized: open ? s.rightPanel.maximized : false,
            },
          }));
        },
        toggleRightPanel: () => {
          set((s) => {
            const nextOpen = !s.rightPanel.open;
            return {
              rightPanel: {
                ...s.rightPanel,
                open: nextOpen,
                maximized: nextOpen ? s.rightPanel.maximized : false,
              },
            };
          });
        },
        setRightPanelMaximized: (maximized) => {
          set((s) => ({
            rightPanel: {
              ...s.rightPanel,
              open: maximized ? true : s.rightPanel.open,
              maximized,
            },
          }));
        },
        toggleRightPanelMaximized: () => {
          set((s) => {
            const nextMax = !s.rightPanel.maximized;
            return {
              rightPanel: {
                ...s.rightPanel,
                open: nextMax ? true : s.rightPanel.open,
                maximized: nextMax,
              },
            };
          });
        },
        setMcDrawerWidth: (width) => {
          set({
            mcDrawerWidth: Math.round(
              clamp(width, MC_DRAWER_WIDTH.min, MC_DRAWER_WIDTH.max),
            ),
          });
        },
        setLastActiveRoute: (lastActiveRoute) => {
          set((s) =>
            s.lastActiveRoute === lastActiveRoute ? s : { lastActiveRoute },
          );
        },
        setDefaultWorkspaceId: (projectId) => {
          const normalized =
            projectId && projectId.trim().length > 0 ? projectId.trim() : null;
          set({ defaultWorkspaceId: normalized });
          // 保持旧键同步，向后兼容已有读路径
          try {
            if (typeof window !== 'undefined') {
              if (normalized) {
                window.localStorage.setItem(
                  DEFAULT_WORKSPACE_STORAGE_KEY,
                  normalized,
                );
              } else {
                window.localStorage.removeItem(DEFAULT_WORKSPACE_STORAGE_KEY);
              }
            }
          } catch {
            // 隐私模式静默忽略
          }
        },
        setSidebarSort: (sidebarSort) => {
          set({ sidebarSort });
        },
        setPinnedBotIds: (pinnedBotIds) => {
          set({ pinnedBotIds });
        },
        togglePinnedBot: (botId) => {
          set((s) => ({
            pinnedBotIds: s.pinnedBotIds.includes(botId)
              ? s.pinnedBotIds.filter((id) => id !== botId)
              : [...s.pinnedBotIds, botId],
          }));
        },
        setManualBotOrder: (manualBotOrder) => {
          set({ manualBotOrder });
        },
        setCollapsedGroupIds: (collapsedGroupIds) => {
          set({ collapsedGroupIds });
        },
        setGroupCollapsed: (groupId, collapsed) => {
          set((s) => {
            const exists = s.collapsedGroupIds.includes(groupId);
            if (collapsed === exists) return s;
            return {
              collapsedGroupIds: collapsed
                ? [...s.collapsedGroupIds, groupId]
                : s.collapsedGroupIds.filter((id) => id !== groupId),
            };
          });
        },
        toggleGroupCollapsed: (groupId) => {
          set((s) => ({
            collapsedGroupIds: s.collapsedGroupIds.includes(groupId)
              ? s.collapsedGroupIds.filter((id) => id !== groupId)
              : [...s.collapsedGroupIds, groupId],
          }));
        },
        setTeamFolders: (teamFolders) => {
          set({ teamFolders });
        },
        setWorkbenchTabs: (tabs) => {
          set({ workbenchTabs: sanitizePanelTabs(tabs) });
        },
        saveConnection: (connection) => {
          set({ connection });
        },
        setNotification: (key, value) => {
          set((s) => ({
            notifications: { ...s.notifications, [key]: value },
          }));
        },
        setDnd: (patch) => {
          set((s) => ({
            notifications: {
              ...s.notifications,
              dnd: {
                ...s.notifications.dnd,
                ...patch,
                schedule: patch.schedule
                  ? { ...s.notifications.dnd.schedule, ...patch.schedule }
                  : s.notifications.dnd.schedule,
              },
            },
          }));
        },
        setNotificationPreset: (preset) => {
          set((s) => ({ notifications: { ...s.notifications, preset } }));
        },
        setNotificationTier: (tier, value) => {
          set((s) => ({
            notifications: {
              ...s.notifications,
              tiers: { ...s.notifications.tiers, [tier]: value },
            },
          }));
        },
        setMutedFolderIds: (mutedFolderIds) => {
          set((s) => ({
            notifications: { ...s.notifications, mutedFolderIds },
          }));
        },
        toggleMutedFolder: (folderId) => {
          set((s) => {
            const cur = s.notifications.mutedFolderIds;
            return {
              notifications: {
                ...s.notifications,
                mutedFolderIds: cur.includes(folderId)
                  ? cur.filter((id) => id !== folderId)
                  : [...cur, folderId],
              },
            };
          });
        },
        setTerminalPrefs: (patch) => {
          set((s) => {
            const next: TerminalPrefs = { ...s.terminal, ...patch };
            if (
              typeof patch.fontSize === 'number' &&
              Number.isFinite(patch.fontSize)
            ) {
              next.fontSize = Math.round(
                clamp(
                  patch.fontSize,
                  TERMINAL_FONT_SIZE.min,
                  TERMINAL_FONT_SIZE.max,
                ),
              );
            }
            if (
              typeof patch.scrollback === 'number' &&
              Number.isFinite(patch.scrollback)
            ) {
              next.scrollback = Math.round(
                clamp(
                  patch.scrollback,
                  TERMINAL_SCROLLBACK.min,
                  TERMINAL_SCROLLBACK.max,
                ),
              );
            }
            return { terminal: next };
          });
        },
        resetTerminalPrefs: () => {
          set({ terminal: { ...DEFAULT_TERMINAL_PREFS } });
        },
      },
    }),
    {
      name: PREFS_KEY,
      version: VERSION,
      storage: createJSONStorage(() => localStorage),
      migrate: (persisted, version) => {
        const base = createInitialPrefsState();
        return version === 3 || version === 4
          ? { ...base, ...sanitizePrefs(persisted) }
          : base;
      },
      merge: (persisted, current) => {
        const clean = sanitizePrefs(persisted);
        return {
          ...current,
          ...clean,
          // 旧数据尚未包含 workbenchTabs / defaultWorkspaceId 时自动回退 legacy 键水合结果
          workbenchTabs: clean.workbenchTabs ?? current.workbenchTabs,
          defaultWorkspaceId:
            clean.defaultWorkspaceId !== undefined
              ? clean.defaultWorkspaceId
              : current.defaultWorkspaceId,
        };
      },
      partialize: ({
        theme,
        locale,
        fontSize,
        composer,
        sidebar,
        rightPanel,
        mcDrawerWidth,
        lastActiveRoute,
        defaultWorkspaceId,
        sidebarSort,
        pinnedBotIds,
        manualBotOrder,
        collapsedGroupIds,
        teamFolders,
        workbenchTabs,
        connection,
        notifications,
        terminal,
      }) => ({
        theme,
        locale,
        fontSize,
        composer,
        sidebar,
        rightPanel,
        mcDrawerWidth,
        lastActiveRoute,
        defaultWorkspaceId,
        sidebarSort,
        pinnedBotIds,
        manualBotOrder,
        collapsedGroupIds,
        teamFolders,
        workbenchTabs,
        connection,
        notifications,
        terminal,
      }),
    },
  ),
);

// ---- 原子 Selector Hooks（TkDodo 范式） ----
export const useTheme = () => usePrefsStore((s) => s.theme);
export const useLocale = () => usePrefsStore((s) => s.locale);
export const useFontSize = () => usePrefsStore((s) => s.fontSize);
export const useComposerPrefs = () => usePrefsStore((s) => s.composer);
export const useSendKeyMode = () =>
  usePrefsStore((s) => s.composer.sendKeyMode);
export const useSidebarPrefs = () => usePrefsStore((s) => s.sidebar);
export const useRightPanelPrefs = () => usePrefsStore((s) => s.rightPanel);
export const useMcDrawerWidth = () => usePrefsStore((s) => s.mcDrawerWidth);
export const useLastActiveRoute = () => usePrefsStore((s) => s.lastActiveRoute);
export const useDefaultWorkspaceId = () =>
  usePrefsStore((s) => s.defaultWorkspaceId);
export const useSidebarSort = () => usePrefsStore((s) => s.sidebarSort);
export const usePinnedBotIds = () => usePrefsStore((s) => s.pinnedBotIds);
export const useManualBotOrder = () => usePrefsStore((s) => s.manualBotOrder);
export const useCollapsedGroupIds = () =>
  usePrefsStore((s) => s.collapsedGroupIds);
export const useTeamFolders = () => usePrefsStore((s) => s.teamFolders);
export const useWorkbenchTabsPref = () => usePrefsStore((s) => s.workbenchTabs);
export const useSavedConnection = () => usePrefsStore((s) => s.connection);
export const useNotificationPrefs = () => usePrefsStore((s) => s.notifications);
export const useDndPrefs = () => usePrefsStore((s) => s.notifications.dnd);
export const useTerminalPrefs = () => usePrefsStore((s) => s.terminal);
export const usePrefsActions = () => usePrefsStore((s) => s.actions);

/** 非 React 场景读取偏好快照与稳定 actions。 */
export const getPrefsState = (): PrefsStore => usePrefsStore.getState();
export const getPrefsActions = (): PrefsActions =>
  usePrefsStore.getState().actions;
export const subscribePrefs = (
  listener: (state: PrefsState, prevState: PrefsState) => void,
) => usePrefsStore.subscribe(listener);
export const rehydratePrefs = () => usePrefsStore.persist.rehydrate();
export const patchPrefsState = (
  patch: Partial<PrefsState> | ((state: PrefsState) => Partial<PrefsState>),
) => {
  usePrefsStore.setState(patch);
};
export const resetPrefsState = () => {
  usePrefsStore.setState(createInitialPrefsState());
};
