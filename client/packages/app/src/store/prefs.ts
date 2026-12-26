import { useEffect, useState } from 'react';
import { create } from 'zustand';
import { createJSONStorage, persist } from 'zustand/middleware';

import { isAllowedBaseUrl, normalizeBaseUrl } from '@/lib/api/transport';
import { pickText, type Locale } from '@/lib/i18n';
import { clamp } from '@/utils/clamp';

export const PREFS_KEY = 'ello.prefs';
/** 改动版本号时同步 `public/theme-boot.js`。 */
const VERSION = 6;

export type Theme = 'system' | 'light' | 'dark';
export const FONT_SIZE = { min: 12, max: 18, default: 14 } as const;
export const BOT_FLOOR_CHROMA_MAX = 1.3;

/** Bot 环境底色微光偏好（持久化最近一次安全 OKLCH 色相与色度，供首帧 `theme-boot.js` 无闪烁恢复）。 */
export interface BotFloorPrefs {
  enabled: boolean;
  hue: number;
  chroma: number;
}

export const DEFAULT_BOT_FLOOR_PREFS: Readonly<BotFloorPrefs> = Object.freeze({
  enabled: true,
  hue: 260,
  chroma: 0,
});

function normalizeBotFloorHue(rawHue: number): number {
  if (!Number.isFinite(rawHue)) return DEFAULT_BOT_FLOOR_PREFS.hue;
  return ((Math.round(rawHue) % 360) + 360) % 360;
}

function normalizeBotFloorChroma(rawChroma: number): number {
  if (!Number.isFinite(rawChroma)) return 0;
  const bounded = Math.min(BOT_FLOOR_CHROMA_MAX, Math.max(0, rawChroma));
  return Math.round(bounded * 100) / 100;
}
export type SendKeyMode = 'enter' | 'cmd-enter';
export const DEFAULT_BASE_URL = 'http://127.0.0.1:18421';
export const SIDEBAR_WIDTH = { min: 200, max: 360, default: 252 } as const;
export const RIGHT_PANEL_WIDTH = { min: 320, max: 760, default: 440 } as const;
export const MC_DRAWER_WIDTH = { min: 300, max: 680, default: 380 } as const;
export type SidebarSortMode = 'recent' | 'activity' | 'manual';

export type HostProfileSource = 'local' | 'paired' | 'manual';

/** 本机直连默认书签 ID 与 v5->v6 迁移旧单远端书签 ID（与 Electron `DesktopTokenStore` 对齐）。 */
export const HOST_PROFILE_ID_LOCAL = 'host_local';
export const HOST_PROFILE_ID_LEGACY_REMOTE = 'host_legacy_remote';

const SAFE_HOST_PROFILE_ID_RE = /^[A-Za-z0-9_-]{1,96}$/;
const WINDOWS_RESERVED_DEVICE_NAME_RE =
  /^(?:CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])(?:\..*)?$/i;

/** 与 Electron `validateProfileId` 1:1 对齐：拒绝空白、越界字符及 Windows 保留设备名。 */
function isSafeHostProfileId(value: unknown): value is string {
  return (
    typeof value === 'string' &&
    SAFE_HOST_PROFILE_ID_RE.test(value) &&
    !WINDOWS_RESERVED_DEVICE_NAME_RE.test(value)
  );
}

/**
 * 多主机书签结构（`ello.prefs` v6）：
 * 仅持久化非敏感主机元数据与公钥指纹；任何设备/访问凭据均严禁写入 `localStorage`。
 */
export interface SavedHostProfile {
  id: string;
  name: string;
  source: HostProfileSource;
  baseUrl: string;
  serverId?: string;
  serverPublicKey?: string;
  serverFingerprint?: string;
  deviceId?: string;
  deviceName?: string;
  lastConnectedAt?: string;
}

export interface SavedConnection {
  source: HostProfileSource;
  baseUrl: string;
  profileId?: string;
  name?: string;
  serverId?: string;
  serverPublicKey?: string;
  serverFingerprint?: string;
  deviceId?: string;
  deviceName?: string;
}

/** 生成符合 Electron `validateProfileId` 安全白名单的新主机书签 ID。 */
export function generateHostProfileId(): string {
  if (
    typeof crypto !== 'undefined' &&
    typeof crypto.randomUUID === 'function'
  ) {
    return `host_prof_${crypto.randomUUID().replace(/-/g, '').slice(0, 16)}`;
  }
  return `host_prof_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 10)}`;
}

/** 根据连接来源与端点地址推导可读的默认主机展示名。 */
export function deriveDefaultHostName(
  source: HostProfileSource,
  baseUrl: string,
  locale: Locale = 'zh-CN',
): string {
  if (source === 'local') {
    return pickText(locale, { zh: '本机服务', en: 'Local service' });
  }
  try {
    const parsed = new URL(baseUrl);
    return parsed.host || baseUrl;
  } catch {
    return baseUrl;
  }
}

/** 将 `SavedHostProfile` 转换为供连接层使用的 `SavedConnection`。 */
export function hostProfileToConnection(
  profile: SavedHostProfile,
): SavedConnection {
  return {
    source: profile.source,
    baseUrl: profile.baseUrl,
    profileId: profile.id,
    name: profile.name,
    ...(profile.serverId ? { serverId: profile.serverId } : {}),
    ...(profile.serverPublicKey
      ? { serverPublicKey: profile.serverPublicKey }
      : {}),
    ...(profile.serverFingerprint
      ? { serverFingerprint: profile.serverFingerprint }
      : {}),
    ...(profile.deviceId ? { deviceId: profile.deviceId } : {}),
    ...(profile.deviceName ? { deviceName: profile.deviceName } : {}),
  };
}

export type NotificationKind = 'proactive' | 'answer' | 'degraded' | 'approval';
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
}

/** 将 `HH:MM` 解析为自午夜起的分钟数；非法格式返回 `null`。 */
export function parseDndTimeToMinutes(hhmm: string): number | null {
  const match = /^(\d{2}):(\d{2})$/.exec(hhmm.trim());
  if (!match) return null;
  const h = Number(match[1]);
  const m = Number(match[2]);
  if (h < 0 || h > 23 || m < 0 || m > 59) return null;
  return h * 60 + m;
}

/**
 * 判断给定时间点是否处于定时免打扰窗口内：
 * - 跨午夜（`start > end`，如 `23:00 – 08:00`）：`now >= start || now < end`
 * - 同日（`start < end`）：`now >= start && now < end`
 * - 起止相同或格式非法：始终返回 `false`
 */
export function isInDndSchedule(
  start: string,
  end: string,
  now: Date = new Date(),
): boolean {
  const s = parseDndTimeToMinutes(start);
  const e = parseDndTimeToMinutes(end);
  if (s === null || e === null || s === e) return false;
  const current = now.getHours() * 60 + now.getMinutes();
  return s > e ? current >= s || current < e : current >= s && current < e;
}

/** 统一计算「至明早 08:00」截止时刻的 ISO 字符串（状态栏与通知设置页共用单一时间口径）。 */
export function untilTomorrowMorningIso(now: Date = new Date()): string {
  const target = new Date(now.getTime());
  target.setDate(target.getDate() + 1);
  target.setHours(8, 0, 0, 0);
  return target.toISOString();
}

/**
 * 统一判定当前是否处于生效的免打扰（DND）状态：
 * 1. 手动长开（`dnd.enabled && dnd.untilIso === null`）-> 生效；
 * 2. 倒计时免打扰（`dnd.enabled && dnd.untilIso` 未过期）-> 生效；已过期则自动视为失效；
 * 3. 定时免打扰（`dnd.schedule.enabled` 且命中当日/跨午夜窗口）-> 生效。
 */
export function isDndActive(
  prefsOrDnd: NotificationPrefs | NotificationDnd,
  now: Date = new Date(),
): boolean {
  const dnd = 'dnd' in prefsOrDnd ? prefsOrDnd.dnd : prefsOrDnd;
  if (dnd.enabled) {
    if (dnd.untilIso === null) return true;
    const untilMs = Date.parse(dnd.untilIso);
    if (Number.isFinite(untilMs) && now.getTime() < untilMs) {
      return true;
    }
  }
  if (
    dnd.schedule.enabled &&
    isInDndSchedule(dnd.schedule.start, dnd.schedule.end, now)
  ) {
    return true;
  }
  return false;
}

export type TerminalShellMode = 'system' | 'custom';
export type TerminalShellArgsMode = 'login' | 'custom';
export type TerminalFontPreset =
  'sf-mono' | 'jetbrains-mono' | 'menlo' | 'fira-code' | 'custom';
export type TerminalLineHeight = 1.25 | 1.45 | 1.65;
export type TerminalCursorStyle = 'bar' | 'block' | 'underline';
export type TerminalMacOptionAsMeta = 'off' | 'left' | 'both';
export type TerminalRendererMode = 'auto' | 'webgl' | 'dom';
export type TerminalRendererBackend = 'xterm' | 'ghostty';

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
const TERMINAL_FONT_STACKS: Record<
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
  /** 实验性终端渲染引擎灰度开关：默认保守锁定 `'xterm'`，开启 `'ghostty'` 后按需懒加载 `ghostty-web` WASM。 */
  terminalRenderer: TerminalRendererBackend;
  drawBoldTextInBrightColors: boolean;
  scrollback: number;
}

export const DEFAULT_TERMINAL_PREFS: TerminalPrefs = {
  shellMode: 'system',
  customShellPath: '',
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
  terminalRenderer: 'xterm',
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
const DEFAULT_WORKSPACE_STORAGE_KEY = 'ello.defaultWorkspaceId';

/** Bot Spaces v2 独立持久化键名（200ms 防抖写入，仅通过 `prefs.ts` 访问 `localStorage`）。 */
export const WORKBENCH_SPACES_STORAGE_KEY = 'ello.workbench.spaces.v2';

/** 从 `localStorage` 读取历史 `ello.defaultWorkspaceId`（无损迁移）。 */
function hydrateLegacyDefaultWorkspaceId(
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
  botFloor: BotFloorPrefs;
  composer: { sendKeyMode: SendKeyMode };
  sidebar: { collapsed: boolean; width: number };
  rightPanel: { open: boolean; maximized: boolean; width: number };
  mcDrawerWidth: number;
  lastActiveRoute: string | null;
  defaultWorkspaceId: string | null;
  sidebarSort: SidebarSortMode;
  pinnedBotIds: string[];
  manualBotOrder: string[];
  collapsedFolderIds: string[];
  /** 左侧栏中用户手动折叠活跃会话列表的 Bot ID 集合。 */
  sidebarCollapsedBotIds: string[];
  /** 右侧工作台持久化标签页（唯一由 `prefs.ts` 落盘，彻底修复刷新丢失）。 */
  workbenchTabs: PanelTab[];
  connection: SavedConnection | null;
  /** 已保存多主机书签列表（绝不存储明文凭据）。 */
  hostProfiles: SavedHostProfile[];
  /** 当前激活主机书签 ID。 */
  activeHostProfileId: string | null;
  notifications: NotificationPrefs;
  terminal: TerminalPrefs;
}

export interface PrefsActions {
  setTheme: (theme: Theme) => void;
  setLocale: (locale: Locale) => void;
  setFontSize: (size: number) => void;
  setBotFloorEnabled: (enabled: boolean) => void;
  setBotFloorHue: (hue: number, chroma: number) => void;
  setSendKeyMode: (mode: SendKeyMode) => void;
  setSidebarWidth: (width: number) => void;
  setSidebarCollapsed: (collapsed: boolean) => void;
  toggleSidebar: () => void;
  setRightPanelWidth: (width: number) => void;
  setRightPanelOpen: (open: boolean, options?: { instant?: boolean }) => void;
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
  setCollapsedFolderIds: (ids: string[]) => void;
  setFolderCollapsed: (folderId: string, collapsed: boolean) => void;
  toggleFolderCollapsed: (folderId: string) => void;
  setSidebarCollapsedBotIds: (ids: string[]) => void;
  setBotSessionsCollapsed: (botId: string, collapsed: boolean) => void;
  toggleBotSessionsCollapsed: (botId: string) => void;
  setWorkbenchTabs: (tabs: readonly PanelTab[]) => void;
  saveConnection: (connection: SavedConnection | null) => void;
  upsertHostProfile: (
    profile: SavedHostProfile,
    options?: { activate?: boolean },
  ) => void;
  removeHostProfile: (profileId: string) => void;
  setActiveHostProfile: (profileId: string | null) => void;
  setNotification: (key: NotificationToggleKey, value: boolean) => void;
  setDnd: (patch: Partial<NotificationDnd>) => void;
  setNotificationPreset: (preset: NotificationPreset) => void;
  setNotificationTier: (tier: keyof NotificationTiers, value: boolean) => void;
  setTerminalPrefs: (patch: Partial<TerminalPrefs>) => void;
  resetTerminalPrefs: () => void;
}

/** 仅用于 `<1200px` 窄屏自动开分屏让位时的瞬时收起标志（不落盘），用户主动开关仍走 500ms ease-in-out。 */
type PrefsStore = PrefsState & {
  rightPanelInstant: boolean;
  actions: PrefsActions;
};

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
};

function createInitialPrefsState(): PrefsState {
  return {
    theme: 'dark',
    locale: 'zh-CN',
    fontSize: FONT_SIZE.default,
    botFloor: { ...DEFAULT_BOT_FLOOR_PREFS },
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
    collapsedFolderIds: [],
    sidebarCollapsedBotIds: [],
    workbenchTabs: hydrateWorkbenchTabs(),
    connection: null,
    hostProfiles: [],
    activeHostProfileId: null,
    notifications: {
      ...DEFAULT_NOTIFICATIONS,
      dnd: {
        ...DEFAULT_NOTIFICATIONS.dnd,
        schedule: { ...DEFAULT_NOTIFICATIONS.dnd.schedule },
      },
      tiers: { ...DEFAULT_NOTIFICATIONS.tiers },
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
    terminalRenderer:
      saved.terminalRenderer === 'xterm' || saved.terminalRenderer === 'ghostty'
        ? saved.terminalRenderer
        : d.terminalRenderer,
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

function isHostProfileSource(value: unknown): value is HostProfileSource {
  return value === 'local' || value === 'paired' || value === 'manual';
}

function optionalNonEmptyString(value: unknown): string | undefined {
  if (typeof value !== 'string') return undefined;
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed : undefined;
}

function sanitizeSavedConnection(raw: unknown): SavedConnection | null {
  if (
    !isRecord(raw) ||
    !isHostProfileSource(raw.source) ||
    typeof raw.baseUrl !== 'string' ||
    !isAllowedBaseUrl(raw.baseUrl)
  ) {
    return null;
  }
  const baseUrl = normalizeBaseUrl(raw.baseUrl);
  const profileId = isSafeHostProfileId(raw.profileId)
    ? raw.profileId
    : undefined;
  const name = optionalNonEmptyString(raw.name);
  const serverId = optionalNonEmptyString(raw.serverId);
  const serverPublicKey = optionalNonEmptyString(raw.serverPublicKey);
  const serverFingerprint = optionalNonEmptyString(raw.serverFingerprint);
  const deviceId = optionalNonEmptyString(raw.deviceId);
  const deviceName = optionalNonEmptyString(raw.deviceName);
  return {
    source: raw.source,
    baseUrl,
    ...(profileId ? { profileId } : {}),
    ...(name ? { name } : {}),
    ...(serverId ? { serverId } : {}),
    ...(serverPublicKey ? { serverPublicKey } : {}),
    ...(serverFingerprint ? { serverFingerprint } : {}),
    ...(deviceId ? { deviceId } : {}),
    ...(deviceName ? { deviceName } : {}),
  };
}

/** 清洗持久化的多主机书签数组：严格过滤非法 URL/ID、去重并剥离任何非白名单字段。 */
function sanitizeHostProfiles(raw: unknown): SavedHostProfile[] {
  if (!Array.isArray(raw)) return [];
  const seen = new Set<string>();
  const out: SavedHostProfile[] = [];
  for (const item of raw) {
    if (!isRecord(item)) continue;
    if (!isSafeHostProfileId(item.id) || seen.has(item.id)) continue;
    const id = item.id;
    if (!isHostProfileSource(item.source)) continue;
    if (typeof item.baseUrl !== 'string' || !isAllowedBaseUrl(item.baseUrl)) {
      continue;
    }
    const baseUrl = normalizeBaseUrl(item.baseUrl);
    const name =
      optionalNonEmptyString(item.name) ??
      deriveDefaultHostName(item.source, baseUrl);
    const serverId = optionalNonEmptyString(item.serverId);
    const serverPublicKey = optionalNonEmptyString(item.serverPublicKey);
    const serverFingerprint = optionalNonEmptyString(item.serverFingerprint);
    const deviceId = optionalNonEmptyString(item.deviceId);
    const deviceName = optionalNonEmptyString(item.deviceName);
    const lastConnectedAt = optionalNonEmptyString(item.lastConnectedAt);
    seen.add(id);
    out.push({
      id,
      name,
      source: item.source,
      baseUrl,
      ...(serverId ? { serverId } : {}),
      ...(serverPublicKey ? { serverPublicKey } : {}),
      ...(serverFingerprint ? { serverFingerprint } : {}),
      ...(deviceId ? { deviceId } : {}),
      ...(deviceName ? { deviceName } : {}),
      ...(lastConnectedAt ? { lastConnectedAt } : {}),
    });
  }
  return out;
}

function buildProfileFromConnection(
  connection: SavedConnection,
  existingProfiles: readonly SavedHostProfile[],
  locale: Locale = 'zh-CN',
): SavedHostProfile {
  const normalizedUrl = normalizeBaseUrl(connection.baseUrl);
  const existing =
    (connection.profileId
      ? existingProfiles.find((p) => p.id === connection.profileId)
      : undefined) ??
    existingProfiles.find(
      (p) => p.source === connection.source && p.baseUrl === normalizedUrl,
    );
  const id =
    connection.profileId ??
    existing?.id ??
    (connection.source === 'local'
      ? HOST_PROFILE_ID_LOCAL
      : existingProfiles.length === 0 && connection.source === 'manual'
        ? HOST_PROFILE_ID_LEGACY_REMOTE
        : generateHostProfileId());
  return {
    id,
    name:
      connection.name ??
      existing?.name ??
      deriveDefaultHostName(connection.source, normalizedUrl, locale),
    source: connection.source,
    baseUrl: normalizedUrl,
    ...((connection.serverId ?? existing?.serverId)
      ? { serverId: connection.serverId ?? existing?.serverId }
      : {}),
    ...((connection.serverPublicKey ?? existing?.serverPublicKey)
      ? {
          serverPublicKey:
            connection.serverPublicKey ?? existing?.serverPublicKey,
        }
      : {}),
    ...((connection.serverFingerprint ?? existing?.serverFingerprint)
      ? {
          serverFingerprint:
            connection.serverFingerprint ?? existing?.serverFingerprint,
        }
      : {}),
    ...((connection.deviceId ?? existing?.deviceId)
      ? { deviceId: connection.deviceId ?? existing?.deviceId }
      : {}),
    ...((connection.deviceName ?? existing?.deviceName)
      ? { deviceName: connection.deviceName ?? existing?.deviceName }
      : {}),
    lastConnectedAt: existing?.lastConnectedAt ?? new Date().toISOString(),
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
  if (isRecord(raw.botFloor)) {
    out.botFloor = {
      enabled: pickBool(raw.botFloor.enabled, DEFAULT_BOT_FLOOR_PREFS.enabled),
      hue:
        typeof raw.botFloor.hue === 'number'
          ? normalizeBotFloorHue(raw.botFloor.hue)
          : DEFAULT_BOT_FLOOR_PREFS.hue,
      chroma:
        typeof raw.botFloor.chroma === 'number'
          ? normalizeBotFloorChroma(raw.botFloor.chroma)
          : DEFAULT_BOT_FLOOR_PREFS.chroma,
    };
  }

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
  if (isStringArray(raw.collapsedFolderIds)) {
    out.collapsedFolderIds = raw.collapsedFolderIds;
  } else if (isStringArray(raw.collapsedGroupIds)) {
    out.collapsedFolderIds = raw.collapsedGroupIds;
  }
  if (Array.isArray(raw.sidebarCollapsedBotIds)) {
    const seen = new Set<string>();
    const cleanIds: string[] = [];
    for (const item of raw.sidebarCollapsedBotIds) {
      if (typeof item !== 'string') continue;
      const trimmed = item.trim();
      if (!trimmed || seen.has(trimmed)) continue;
      seen.add(trimmed);
      cleanIds.push(trimmed);
    }
    out.sidebarCollapsedBotIds = cleanIds;
  }
  if ('workbenchTabs' in raw && Array.isArray(raw.workbenchTabs)) {
    out.workbenchTabs = sanitizePanelTabs(raw.workbenchTabs);
  }
  const cleanConnection = sanitizeSavedConnection(raw.connection);
  if (cleanConnection) {
    out.connection = cleanConnection;
  }
  if ('hostProfiles' in raw && Array.isArray(raw.hostProfiles)) {
    out.hostProfiles = sanitizeHostProfiles(raw.hostProfiles);
  }
  if (isSafeHostProfileId(raw.activeHostProfileId)) {
    out.activeHostProfileId = raw.activeHostProfileId;
  } else if (raw.activeHostProfileId === null) {
    out.activeHostProfileId = null;
  }
  // v5 -> v6 平滑迁移：当旧版数据存在单连接但尚无 hostProfiles 时自动转为首条 SavedHostProfile
  if (cleanConnection && (!out.hostProfiles || out.hostProfiles.length === 0)) {
    const migrated: SavedHostProfile = {
      id:
        cleanConnection.profileId ??
        (cleanConnection.source === 'local'
          ? HOST_PROFILE_ID_LOCAL
          : HOST_PROFILE_ID_LEGACY_REMOTE),
      name:
        cleanConnection.name ??
        deriveDefaultHostName(cleanConnection.source, cleanConnection.baseUrl),
      source: cleanConnection.source,
      baseUrl: cleanConnection.baseUrl,
      ...(cleanConnection.serverId
        ? { serverId: cleanConnection.serverId }
        : {}),
      ...(cleanConnection.serverPublicKey
        ? { serverPublicKey: cleanConnection.serverPublicKey }
        : {}),
      ...(cleanConnection.serverFingerprint
        ? { serverFingerprint: cleanConnection.serverFingerprint }
        : {}),
      ...(cleanConnection.deviceId
        ? { deviceId: cleanConnection.deviceId }
        : {}),
      ...(cleanConnection.deviceName
        ? { deviceName: cleanConnection.deviceName }
        : {}),
    };
    out.hostProfiles = [migrated];
    out.activeHostProfileId = migrated.id;
  } else if (out.hostProfiles && out.activeHostProfileId) {
    const exists = out.hostProfiles.some(
      (p) => p.id === out.activeHostProfileId,
    );
    if (!exists) {
      out.activeHostProfileId = out.hostProfiles[0]?.id ?? null;
    }
  }
  if (isRecord(raw.notifications))
    out.notifications = sanitizeNotifications(raw.notifications);
  if (isRecord(raw.terminal)) out.terminal = sanitizeTerminal(raw.terminal);
  return out;
}

/** 唯一持久化到 `localStorage`（`ello.prefs` v6）的私有 Store，严禁直接裸导出。 */
const usePrefsStore = create<PrefsStore>()(
  persist(
    (set) => ({
      ...createInitialPrefsState(),
      rightPanelInstant: false,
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
        setBotFloorEnabled: (enabled) => {
          set((s) =>
            s.botFloor.enabled === enabled
              ? s
              : { botFloor: { ...s.botFloor, enabled } },
          );
        },
        setBotFloorHue: (hue, chroma) => {
          const nextHue = normalizeBotFloorHue(hue);
          const nextChroma = normalizeBotFloorChroma(chroma);
          set((s) =>
            s.botFloor.hue === nextHue && s.botFloor.chroma === nextChroma
              ? s
              : {
                  botFloor: {
                    ...s.botFloor,
                    hue: nextHue,
                    chroma: nextChroma,
                  },
                },
          );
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
        setRightPanelOpen: (open, options) => {
          set((s) => ({
            rightPanelInstant: Boolean(options?.instant),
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
              rightPanelInstant: false,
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
        setCollapsedFolderIds: (collapsedFolderIds) => {
          set({ collapsedFolderIds });
        },
        setFolderCollapsed: (folderId, collapsed) => {
          set((s) => {
            const exists = s.collapsedFolderIds.includes(folderId);
            if (collapsed === exists) return s;
            return {
              collapsedFolderIds: collapsed
                ? [...s.collapsedFolderIds, folderId]
                : s.collapsedFolderIds.filter((id) => id !== folderId),
            };
          });
        },
        toggleFolderCollapsed: (folderId) => {
          set((s) => ({
            collapsedFolderIds: s.collapsedFolderIds.includes(folderId)
              ? s.collapsedFolderIds.filter((id) => id !== folderId)
              : [...s.collapsedFolderIds, folderId],
          }));
        },
        setSidebarCollapsedBotIds: (sidebarCollapsedBotIds) => {
          set({ sidebarCollapsedBotIds });
        },
        setBotSessionsCollapsed: (botId, collapsed) => {
          set((s) => {
            const exists = s.sidebarCollapsedBotIds.includes(botId);
            if (collapsed === exists) return s;
            return {
              sidebarCollapsedBotIds: collapsed
                ? [...s.sidebarCollapsedBotIds, botId]
                : s.sidebarCollapsedBotIds.filter((id) => id !== botId),
            };
          });
        },
        toggleBotSessionsCollapsed: (botId) => {
          set((s) => ({
            sidebarCollapsedBotIds: s.sidebarCollapsedBotIds.includes(botId)
              ? s.sidebarCollapsedBotIds.filter((id) => id !== botId)
              : [...s.sidebarCollapsedBotIds, botId],
          }));
        },
        setWorkbenchTabs: (tabs) => {
          set({ workbenchTabs: sanitizePanelTabs(tabs) });
        },
        saveConnection: (connection) => {
          if (connection === null) {
            set({ connection: null, activeHostProfileId: null });
            return;
          }
          set((s) => {
            const profile = buildProfileFromConnection(
              connection,
              s.hostProfiles,
              s.locale,
            );
            const exists = s.hostProfiles.some((p) => p.id === profile.id);
            const hostProfiles = exists
              ? s.hostProfiles.map((p) =>
                  p.id === profile.id
                    ? {
                        ...p,
                        ...profile,
                        lastConnectedAt: new Date().toISOString(),
                      }
                    : p,
                )
              : [
                  ...s.hostProfiles,
                  { ...profile, lastConnectedAt: new Date().toISOString() },
                ];
            return {
              connection,
              hostProfiles,
              activeHostProfileId: profile.id,
            };
          });
        },
        upsertHostProfile: (profile, options) => {
          set((s) => {
            const normalized: SavedHostProfile = {
              ...profile,
              baseUrl: normalizeBaseUrl(profile.baseUrl),
              name:
                profile.name.trim() ||
                deriveDefaultHostName(
                  profile.source,
                  profile.baseUrl,
                  s.locale,
                ),
            };
            const exists = s.hostProfiles.some((p) => p.id === normalized.id);
            const hostProfiles = exists
              ? s.hostProfiles.map((p) =>
                  p.id === normalized.id ? { ...p, ...normalized } : p,
                )
              : [...s.hostProfiles, normalized];
            const shouldActivate = options?.activate ?? false;
            return {
              hostProfiles,
              ...(shouldActivate
                ? {
                    activeHostProfileId: normalized.id,
                    connection: hostProfileToConnection(normalized),
                  }
                : {}),
            };
          });
        },
        removeHostProfile: (profileId) => {
          set((s) => {
            const hostProfiles = s.hostProfiles.filter(
              (p) => p.id !== profileId,
            );
            if (s.activeHostProfileId !== profileId) {
              return { hostProfiles };
            }
            const fallback = hostProfiles[0] ?? null;
            return {
              hostProfiles,
              activeHostProfileId: fallback?.id ?? null,
              connection: fallback ? hostProfileToConnection(fallback) : null,
            };
          });
        },
        setActiveHostProfile: (profileId) => {
          set((s) => {
            if (profileId === null) {
              return { activeHostProfileId: null, connection: null };
            }
            const target = s.hostProfiles.find((p) => p.id === profileId);
            if (!target) return s;
            const nowIso = new Date().toISOString();
            const updated: SavedHostProfile = {
              ...target,
              lastConnectedAt: nowIso,
            };
            return {
              hostProfiles: s.hostProfiles.map((p) =>
                p.id === profileId ? updated : p,
              ),
              activeHostProfileId: profileId,
              connection: hostProfileToConnection(updated),
            };
          });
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
        return version === 3 || version === 4 || version === 5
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
        botFloor,
        composer,
        sidebar,
        rightPanel,
        mcDrawerWidth,
        lastActiveRoute,
        defaultWorkspaceId,
        sidebarSort,
        pinnedBotIds,
        manualBotOrder,
        collapsedFolderIds,
        sidebarCollapsedBotIds,
        workbenchTabs,
        connection,
        hostProfiles,
        activeHostProfileId,
        notifications,
        terminal,
      }) => ({
        theme,
        locale,
        fontSize,
        botFloor,
        composer,
        sidebar,
        rightPanel,
        mcDrawerWidth,
        lastActiveRoute,
        defaultWorkspaceId,
        sidebarSort,
        pinnedBotIds,
        manualBotOrder,
        collapsedFolderIds,
        sidebarCollapsedBotIds,
        workbenchTabs,
        connection,
        hostProfiles,
        activeHostProfileId,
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
export const useBotFloorPrefs = () => usePrefsStore((s) => s.botFloor);
export const useSendKeyMode = () =>
  usePrefsStore((s) => s.composer.sendKeyMode);
export const useSidebarPrefs = () => usePrefsStore((s) => s.sidebar);
export const useRightPanelPrefs = () => usePrefsStore((s) => s.rightPanel);
export const useRightPanelInstant = () =>
  usePrefsStore((s) => s.rightPanelInstant);
export const useMcDrawerWidth = () => usePrefsStore((s) => s.mcDrawerWidth);
export const useSidebarSort = () => usePrefsStore((s) => s.sidebarSort);
export const usePinnedBotIds = () => usePrefsStore((s) => s.pinnedBotIds);
export const useManualBotOrder = () => usePrefsStore((s) => s.manualBotOrder);
export const useCollapsedFolderIds = () =>
  usePrefsStore((s) => s.collapsedFolderIds);
export const useSidebarCollapsedBotIds = () =>
  usePrefsStore((s) => s.sidebarCollapsedBotIds);
export const useHostProfiles = () => usePrefsStore((s) => s.hostProfiles);
export const useActiveHostProfileId = () =>
  usePrefsStore((s) => s.activeHostProfileId);
export const useActiveHostProfile = () =>
  usePrefsStore((s) =>
    s.activeHostProfileId
      ? (s.hostProfiles.find((p) => p.id === s.activeHostProfileId) ?? null)
      : null,
  );
export const useNotificationPrefs = () => usePrefsStore((s) => s.notifications);
export const useDndPrefs = () => usePrefsStore((s) => s.notifications.dnd);
export const useTerminalPrefs = () => usePrefsStore((s) => s.terminal);
export const usePrefsActions = () => usePrefsStore((s) => s.actions);

const MAX_TIMEOUT_MS = 2_147_483_647;
let dndExpiryTimer: ReturnType<typeof setTimeout> | null = null;

function clearDndExpiryTimer(): void {
  if (dndExpiryTimer !== null) {
    clearTimeout(dndExpiryTimer);
    dndExpiryTimer = null;
  }
}

/** 若倒计时免打扰 `untilIso` 已到期则自动复位为关闭，否则挂起精确到期定时器。 */
function syncDndExpiryTimer(nowMs: number = Date.now()): void {
  clearDndExpiryTimer();
  const dnd = usePrefsStore.getState().notifications.dnd;
  if (!dnd.enabled || !dnd.untilIso) return;
  const untilMs = Date.parse(dnd.untilIso);
  if (!Number.isFinite(untilMs) || untilMs <= nowMs) {
    usePrefsStore.getState().actions.setDnd({ enabled: false, untilIso: null });
    return;
  }
  const delay = Math.min(untilMs - nowMs, MAX_TIMEOUT_MS);
  dndExpiryTimer = setTimeout(() => {
    dndExpiryTimer = null;
    syncDndExpiryTimer();
  }, delay);
}

usePrefsStore.subscribe((state, prevState) => {
  if (
    state.notifications.dnd.enabled !== prevState.notifications.dnd.enabled ||
    state.notifications.dnd.untilIso !== prevState.notifications.dnd.untilIso
  ) {
    syncDndExpiryTimer();
  }
});
syncDndExpiryTimer();

/**
 * 响应式读取统一免打扰生效态：
 * - 自动响应手动开关、`untilIso` 倒计时到期以及 `schedule` 跨分钟切换。
 */
export function useIsDndActive(): boolean {
  const dnd = useDndPrefs();
  const [, setTick] = useState(0);

  useEffect(() => {
    syncDndExpiryTimer();
    const timers: ReturnType<typeof setTimeout>[] = [];
    const now = Date.now();

    if (dnd.enabled && dnd.untilIso) {
      const untilMs = Date.parse(dnd.untilIso);
      if (Number.isFinite(untilMs) && untilMs > now) {
        timers.push(
          setTimeout(
            () => {
              syncDndExpiryTimer();
              setTick((v) => v + 1);
            },
            Math.min(untilMs - now + 5, MAX_TIMEOUT_MS),
          ),
        );
      }
    }

    let scheduleTimer: ReturnType<typeof setTimeout> | null = null;
    const armNextMinute = () => {
      const currentMs = Date.now();
      const msToNextMinute = 60_000 - (currentMs % 60_000) + 10;
      scheduleTimer = setTimeout(() => {
        setTick((v) => v + 1);
        armNextMinute();
      }, msToNextMinute);
    };
    if (dnd.schedule.enabled) {
      armNextMinute();
    }

    return () => {
      for (const timer of timers) clearTimeout(timer);
      if (scheduleTimer !== null) clearTimeout(scheduleTimer);
    };
  }, [
    dnd.enabled,
    dnd.schedule.enabled,
    dnd.schedule.end,
    dnd.schedule.start,
    dnd.untilIso,
  ]);

  return isDndActive(dnd);
}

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
