import { execFile } from 'node:child_process';
import { promises as fsPromises } from 'node:fs';
import { homedir } from 'node:os';
import path from 'node:path';
import { promisify } from 'node:util';

import {
  DESKTOP_IPC_CHANNELS,
  type BrowserCaptureFreezeFrameResult,
  type DesktopBrowserDownloadDecision,
  type DesktopLocale,
  type DesktopLogLevel,
  type DesktopReadLocalTextFileRequest,
  type DesktopReadLocalTextFileResult,
  type DesktopResolveBrowserDownloadResult,
  type DesktopThemeSource,
  type DesktopThemeState,
  type DesktopTitlebarDoubleClickResult,
  type DesktopUnreadBadgeRequest,
  type DesktopUnreadBadgeResult,
  type DesktopUpdateStatus,
  type DesktopWindowFocusResult,
  type OpenInTarget,
} from '@ello/desktop-contract';

import type {
  DesktopApiProxy,
  ProxyHttpRequest,
  ProxyHttpResponse,
  ProxySseRequest,
  ProxySseStartResponse,
  ProxyTokenSource,
} from './api-proxy.js';
import type { CdpWsProxy } from './cdp-proxy.js';
import {
  DARK_WINDOW_BACKGROUND_COLOR,
  resolveStartupBackgroundColor,
  type ElectronApp,
  type ElectronBeforeQuitEvent,
  type ElectronIpcMain,
  type ElectronNativeTheme,
  type ElectronPowerSaveBlocker,
  type ElectronRectangle,
  type ElectronShell,
  type ElectronSystemPreferences,
} from './electron-types.js';
import type {
  BrowserSyncedCommentPin,
  InspectUiLabels,
} from './inspect-script.js';
import { readLocalApiPort, type DesktopTokenStore } from './token-store.js';
import type {
  BrowserScreenshotResult,
  BrowserTabBoundsInput,
  BrowserTabSnapshot,
  WindowManager,
} from './window-manager.js';

const execFileAsync = promisify(execFile);

export { DESKTOP_IPC_CHANNELS, type DesktopLogLevel, type OpenInTarget };

const VALID_OPEN_IN_TARGETS = new Set<string>([
  'finder',
  'vscode',
  'terminal',
  'custom',
]);

// 严禁 shell 元字符、控制字符或路径穿越。
const CUSTOM_APP_SAFE_PATTERN = /^[a-zA-Z0-9._\-\s/()]{1,128}$/;
const SHELL_META_PATTERN = /[;&|`$<>\\*?[\]{}!]/;

function hasControlChar(value: string): boolean {
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i);
    if (code <= 0x1f || code === 0x7f) {
      return true;
    }
  }
  return false;
}

export type ExecFileRunner = (
  file: string,
  args: readonly string[],
) => Promise<void>;

const defaultExecFileRunner: ExecFileRunner = async (file, args) => {
  await execFileAsync(file, [...args], { windowsHide: true });
};

/** 严格校验 `openIn` 路径：拒绝空值、NUL/控制字符、`..` 穿越与相对路径。 */
export function validateOpenInPath(
  rawPath: string,
  homeDirectory: string = homedir(),
): string {
  if (typeof rawPath !== 'string') {
    throw new Error('Path must be a string');
  }
  const trimmed = rawPath.trim();
  if (!trimmed) {
    throw new Error('Path must not be empty');
  }
  if (hasControlChar(trimmed)) {
    throw new Error('Path contains forbidden control characters');
  }

  // 展开 `~/` 前先按原始分段阻断 `..`，避免 `path.join` 提前折叠 `~/../../...` 绕过穿越校验
  if (trimmed.split(/[\\/]+/).some((segment) => segment === '..')) {
    throw new Error('Path must not contain parent traversal segments (..)');
  }

  let expanded = trimmed;
  if (trimmed === '~') {
    expanded = homeDirectory;
  } else if (trimmed.startsWith('~/') || trimmed.startsWith('~\\')) {
    const subPath = trimmed.slice(2);
    const isWinHome =
      /^[a-zA-Z]:(?:[\\/]|$)/.test(homeDirectory) ||
      homeDirectory.startsWith('\\\\');
    expanded = isWinHome
      ? path.win32.join(homeDirectory, subPath)
      : path.posix.join(homeDirectory, subPath);
  }

  const isPosixAbs = expanded.startsWith('/');
  const isWinAbs = /^[a-zA-Z]:[\\/]/.test(expanded);
  if (!isPosixAbs && !isWinAbs) {
    throw new Error('Path must be absolute or start with ~/');
  }

  const segments = expanded.split(/[\\/]+/);
  if (segments.some((segment) => segment === '..')) {
    throw new Error('Path must not contain parent traversal segments (..)');
  }

  return isPosixAbs
    ? path.posix.normalize(expanded)
    : path.win32.normalize(expanded);
}

const MAX_LOCAL_TEXT_FILE_BYTES = 2 * 1024 * 1024;
const SENSITIVE_DIR_SEGMENT_RE =
  /^(\.ssh|\.gnupg|\.aws|\.kube|\.docker|\.secrets|keychains?)$/i;
const WINDOWS_RESERVED_DEVICE_RE =
  /^(?:CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])(?:\..*)?$/i;
const SENSITIVE_BASENAME_PATTERNS = [
  /^\.env/i,
  /^\.(?:npmrc|pypirc|netrc|git-credentials|htpasswd)$/i,
  /\.(?:pem|key|p12|pfx|jks|keystore|kdbx|keychain(?:-db)?)$/i,
  /^ello\.db(?:[.-](?:wal|shm|journal)|\.|$)/i,
  /^(?:server_identity\.json|connector\.key)$/i,
  /(?:^|[._-])(?:id_rsa|id_ed25519|id_dsa|id_ecdsa|credentials?|secrets?|api\.token|master\.key|private[_-]?key)(?:[._-]|$)/i,
  /^(?:shadow|passwd|sudoers)$/i,
];

async function safeRealpathLocal(rawPath: string): Promise<string | null> {
  try {
    return await fsPromises.realpath(rawPath);
  } catch {
    return null;
  }
}

async function isUnderElloRunSubtree(
  normalizedSlashPath: string,
  homeDirectory: string,
  elloHome?: string,
): Promise<boolean> {
  const candidates: string[] = [];
  if (elloHome?.trim()) {
    candidates.push(elloHome.trim());
  }
  if (homeDirectory.trim()) {
    candidates.push(path.join(homeDirectory.trim(), '.ello'));
  }
  if (process.env.ELLO_DATA_DIR?.trim()) {
    candidates.push(process.env.ELLO_DATA_DIR.trim());
  }
  if (process.env.ELLO_HOME?.trim()) {
    candidates.push(process.env.ELLO_HOME.trim());
  }

  const targetLower = normalizedSlashPath.toLowerCase();
  for (const rawHome of candidates) {
    const variants = [rawHome];
    const realHome = await safeRealpathLocal(rawHome);
    if (realHome && realHome !== rawHome) {
      variants.push(realHome);
    }
    for (const candidateHome of variants) {
      const cleanHome = candidateHome
        .replaceAll('\\', '/')
        .replace(/\/+$/, '')
        .toLowerCase();
      if (!cleanHome) continue;
      if (
        targetLower === `${cleanHome}/run` ||
        targetLower.startsWith(`${cleanHome}/run/`)
      ) {
        return true;
      }
    }
  }
  return false;
}

function hasUnsafeLocalSegment(targetPath: string): boolean {
  if (/^(?:\\\\|\/\/)[?.][\\/]/.test(targetPath)) {
    return true;
  }
  const withoutDrive = /^[a-zA-Z]:[\\/]/.test(targetPath)
    ? targetPath.slice(2)
    : targetPath;
  const segments = withoutDrive
    .replaceAll('\\', '/')
    .split('/')
    .filter(Boolean);
  return segments.some(
    (seg) =>
      seg !== '.' &&
      seg !== '..' &&
      (seg.includes(':') ||
        /[. ]$/.test(seg) ||
        WINDOWS_RESERVED_DEVICE_RE.test(seg)),
  );
}

async function isSensitiveLocalPath(
  targetPath: string,
  homeDirectory: string = homedir(),
  elloHome?: string,
): Promise<boolean> {
  const normalized = targetPath.replaceAll('\\', '/').replace(/\/+$/, '');
  if (await isUnderElloRunSubtree(normalized, homeDirectory, elloHome)) {
    return true;
  }
  const segments = normalized.split('/').filter(Boolean);
  if (segments.some((seg) => SENSITIVE_DIR_SEGMENT_RE.test(seg))) {
    return true;
  }
  const base = segments.at(-1) ?? '';
  return SENSITIVE_BASENAME_PATTERNS.some((re) => re.test(base));
}

/**
 * 异步安全只读读取本机绝对路径文本文件（如内置 `SKILL.md` 或跨仓源码）：
 * - 拒绝非绝对路径、`..` 穿越、NTFS ADS、保留设备名与控制字符；
 * - 对入参与 `fs.promises.realpath` 真实路径双向阻断敏感凭据与控制面路径（`.env*`/`.ssh`/`*.pem`/`*.key`/`ello.db*`/`api.token`/`connector.key`/`server_identity.json`/`$ELLO_HOME/run/`/`Keychain` 等）；
 * - 限制为普通文件、大小 `<= 2 MiB`（`lstat` 与读取结果双重复核）且非二进制（前 8KB 无 NUL 字节），全程异步不阻塞主进程事件循环。
 */
export async function readSafeLocalTextFile(
  rawFilePath: string,
  homeDirectory: string = homedir(),
  elloHome?: string,
): Promise<DesktopReadLocalTextFileResult> {
  if (hasUnsafeLocalSegment(rawFilePath.trim())) {
    throw new Error('Refused to read path with unsafe local syntax');
  }
  const normalized = validateOpenInPath(rawFilePath, homeDirectory);
  if (
    hasUnsafeLocalSegment(normalized) ||
    (await isSensitiveLocalPath(normalized, homeDirectory, elloHome))
  ) {
    throw new Error('Refused to read sensitive credential or key file');
  }
  const realPath = await fsPromises.realpath(normalized);
  if (await isSensitiveLocalPath(realPath, homeDirectory, elloHome)) {
    throw new Error('Refused to read sensitive credential or key file');
  }
  const stat = await fsPromises.lstat(realPath);
  if (!stat.isFile()) {
    throw new Error('Target path must be a regular file');
  }
  if (stat.size > MAX_LOCAL_TEXT_FILE_BYTES) {
    throw new Error('Target file exceeds 2 MiB read-only preview limit');
  }
  const buf = await fsPromises.readFile(realPath);
  if (buf.byteLength > MAX_LOCAL_TEXT_FILE_BYTES) {
    throw new Error('Target file exceeds 2 MiB read-only preview limit');
  }
  const sampleLen = Math.min(buf.length, 8192);
  for (let i = 0; i < sampleLen; i += 1) {
    if (buf[i] === 0) {
      throw new Error('Binary files cannot be opened in text preview');
    }
  }
  return {
    path: realPath,
    content: buf.toString('utf8'),
    sizeBytes: buf.byteLength,
  };
}

/** 校验自定义应用名称/路径，杜绝命令注入。 */
export function validateCustomApp(customApp: string | undefined): string {
  if (typeof customApp !== 'string' || !customApp.trim()) {
    throw new Error('customApp is required when target is "custom"');
  }
  const trimmed = customApp.trim();
  if (
    hasControlChar(trimmed) ||
    SHELL_META_PATTERN.test(trimmed) ||
    !CUSTOM_APP_SAFE_PATTERN.test(trimmed) ||
    trimmed.includes('..')
  ) {
    throw new Error(`Invalid customApp identifier: "${customApp}"`);
  }
  return trimmed;
}

/** 校验 `openIn` 目标类型。 */
export function validateOpenInTarget(target: unknown): OpenInTarget {
  if (typeof target !== 'string' || !VALID_OPEN_IN_TARGETS.has(target)) {
    throw new Error(`Unsupported openIn target: "${String(target)}"`);
  }
  return target as OpenInTarget;
}

export interface OpenInInvocationOptions {
  target: OpenInTarget;
  path: string;
  customApp?: string;
  platform?: NodeJS.Platform;
  homeDirectory?: string;
  shell?: Pick<ElectronShell, 'showItemInFolder'>;
  execRunner?: ExecFileRunner;
}

/**
 * 执行受控 `openIn`（决策 A9）：使用 `execFile` 显式参数数组或 Electron `shell`，绝不经由 shell 拼接。
 */
export async function executeOpenIn(
  options: OpenInInvocationOptions,
): Promise<{ ok: true; target: OpenInTarget; path: string }> {
  const target = validateOpenInTarget(options.target);
  if (target !== 'custom' && options.customApp !== undefined) {
    throw new Error('customApp is only allowed when target is "custom"');
  }

  const resolvedPath = validateOpenInPath(options.path, options.homeDirectory);
  const platform = options.platform ?? process.platform;
  const run = options.execRunner ?? defaultExecFileRunner;

  if (target === 'finder') {
    if (options.shell) {
      options.shell.showItemInFolder(resolvedPath);
    } else if (platform === 'darwin') {
      await run('open', ['-R', resolvedPath]);
    } else if (platform === 'win32') {
      await run('explorer.exe', [resolvedPath]);
    } else {
      await run('xdg-open', [resolvedPath]);
    }
    return { ok: true, target, path: resolvedPath };
  }

  if (target === 'vscode') {
    if (platform === 'darwin') {
      await run('open', ['-a', 'Visual Studio Code', resolvedPath]);
    } else {
      await run('code', [resolvedPath]);
    }
    return { ok: true, target, path: resolvedPath };
  }

  if (target === 'terminal') {
    if (platform === 'darwin') {
      await run('open', ['-a', 'Terminal', resolvedPath]);
    } else if (platform === 'win32') {
      await run('wt.exe', ['-d', resolvedPath]);
    } else {
      await run('x-terminal-emulator', ['--working-directory', resolvedPath]);
    }
    return { ok: true, target, path: resolvedPath };
  }

  const safeApp = validateCustomApp(options.customApp);
  if (platform === 'darwin') {
    await run('open', ['-a', safeApp, resolvedPath]);
  } else {
    await run(safeApp, [resolvedPath]);
  }
  return { ok: true, target, path: resolvedPath };
}

/** `powerSaveBlocker` 封装：幂等开关防休眠，退出时自动释放。 */
export class KeepAwakeController {
  private readonly blocker: ElectronPowerSaveBlocker;
  private blockerId: number | null = null;

  constructor(blocker: ElectronPowerSaveBlocker) {
    this.blocker = blocker;
  }

  get enabled(): boolean {
    return this.blockerId !== null && this.blocker.isStarted(this.blockerId);
  }

  setEnabled(enabled: boolean): boolean {
    if (enabled) {
      if (this.blockerId === null || !this.blocker.isStarted(this.blockerId)) {
        this.blockerId = this.blocker.start('prevent-display-sleep');
      }
      return true;
    }
    this.dispose();
    return false;
  }

  dispose(): void {
    if (this.blockerId !== null) {
      if (this.blocker.isStarted(this.blockerId)) {
        this.blocker.stop(this.blockerId);
      }
      this.blockerId = null;
    }
  }
}

/**
 * `before-quit` 长按/二次确认退出守卫（决策 A9 `Quit: Hold`）。
 * 开启后首次触发退出将阻断并通知渲染器展示提示，须在窗口期内二次触发退出或经托盘显式 `confirmQuit()` 才放行。
 */
export class QuitHoldGuard {
  private enabled = false;
  private confirmed = false;
  private lastAttemptAt: number | null = null;
  private readonly holdWindowMs: number;
  private readonly now: () => number;
  private readonly onPrompt: (remainingMs: number) => void;

  constructor(options?: {
    holdWindowMs?: number;
    now?: () => number;
    onPrompt?: (remainingMs: number) => void;
  }) {
    this.holdWindowMs = options?.holdWindowMs ?? 1200;
    this.now = options?.now ?? (() => Date.now());
    this.onPrompt = options?.onPrompt ?? (() => undefined);
  }

  get isEnabled(): boolean {
    return this.enabled;
  }

  setEnabled(enabled: boolean): boolean {
    this.enabled = enabled;
    if (!enabled) {
      this.lastAttemptAt = null;
      this.confirmed = false;
    }
    return this.enabled;
  }

  /** 渲染器完成长按或用户显式确认后调用，放行接下来的退出。 */
  confirmQuit(): void {
    this.confirmed = true;
  }

  /** 挂载到 Electron `app.on('before-quit', ...)`；返回 `true` 表示放行，`false` 表示已拦截。 */
  handleBeforeQuit(event: ElectronBeforeQuitEvent): boolean {
    if (!this.enabled || this.confirmed) {
      this.confirmed = false;
      this.lastAttemptAt = null;
      return true;
    }
    const current = this.now();
    if (
      this.lastAttemptAt !== null &&
      current - this.lastAttemptAt <= this.holdWindowMs
    ) {
      this.lastAttemptAt = null;
      return true;
    }
    this.lastAttemptAt = current;
    event.preventDefault();
    this.onPrompt(this.holdWindowMs);
    return false;
  }
}

export interface DesktopIpcDependencies {
  ipcMain: ElectronIpcMain;
  app: ElectronApp;
  shell: ElectronShell;
  windowManager: WindowManager;
  cdpProxy: CdpWsProxy;
  keepAwake: KeepAwakeController;
  quitHold: QuitHoldGuard;
  tokenStore?: DesktopTokenStore;
  apiProxy?: DesktopApiProxy;
  systemPreferences?: ElectronSystemPreferences;
  nativeTheme?: ElectronNativeTheme;
  onThemeSourceChanged?: (themeSource: DesktopThemeSource) => void;
  onLocaleChanged?: (locale: DesktopLocale) => void;
  onUnreadBadgeChanged?: (badge: DesktopUnreadBadgeResult) => void;
  getUpdateStatus?: () => DesktopUpdateStatus | Promise<DesktopUpdateStatus>;
  checkForUpdates?: () => DesktopUpdateStatus | Promise<DesktopUpdateStatus>;
  consumePendingDeepLinks?: () => readonly string[];
  /** 渲染进程经主进程代理成功访问本机 `ello-server` 时触发，供主进程按需拉起本机 `HostBridgeClient`。 */
  onLocalServerConnected?: (baseUrl: string) => void;
  showNotification?: (options: {
    id: number;
    title: string;
    body: string;
    onClick: (id: number) => void;
  }) => void;
  onLog?: (
    level: DesktopLogLevel,
    message: string,
    context?: Record<string, string>,
  ) => void;
  execRunner?: ExecFileRunner;
  platform?: NodeJS.Platform;
  homeDirectory?: string;
  elloHome?: string;
}

function validateProxyTokenSource(source: unknown): ProxyTokenSource {
  if (source !== 'local' && source !== 'manual' && source !== 'paired') {
    throw new Error(`Unsupported token source: "${String(source)}"`);
  }
  return source;
}

function parseOptionalProfileId(raw: unknown): string | undefined {
  if (raw === undefined || raw === null) return undefined;
  if (typeof raw !== 'string') {
    throw new Error('profileId 不合法');
  }
  return raw;
}

/** 校验 `nativeTheme.themeSource` 主题枚举（`'system' | 'light' | 'dark'`）。 */
export function validateThemeSource(raw: unknown): DesktopThemeSource {
  if (raw === 'system' || raw === 'light' || raw === 'dark') {
    return raw;
  }
  throw new Error(`Unsupported desktop themeSource: "${String(raw)}"`);
}

/** 校验桌面界面语言枚举（`'zh-CN' | 'en'`）。 */
export function validateDesktopLocale(raw: unknown): DesktopLocale {
  if (raw === 'zh-CN' || raw === 'en') {
    return raw;
  }
  throw new Error(`Unsupported desktop locale: "${String(raw)}"`);
}

/** 计算 macOS Dock 角标文本：`>99` 显示 `'99+'`，`count > 0` 显示数字，无未读但有 `Needs you` 显示 `'•'`，否则清空。 */
export function formatUnreadBadgeText(
  count: number,
  hasNeedsYou: boolean,
): string {
  if (count > 99) return '99+';
  if (count > 0) return String(count);
  return hasNeedsYou ? '•' : '';
}

/** 计算带未读数或 `Needs you` 提醒的桌面窗口标题。 */
export function formatUnreadWindowTitle(
  count: number,
  hasNeedsYou: boolean,
  baseTitle = 'Ello',
): string {
  const cleanBase = baseTitle.trim() || 'Ello';
  if (count > 99) return `(99+) ${cleanBase}`;
  if (count > 0) return `(${String(count)}) ${cleanBase}`;
  if (hasNeedsYou) return `(•) ${cleanBase}`;
  return cleanBase;
}

/** IPC 调用方 WebContents 最小结构子集（用于校验主框架归属）。 */
export interface DesktopIpcSenderWebContentsLike {
  readonly mainFrame?: unknown;
}

/** Electron `IpcMainInvokeEvent` 发送方校验最小结构子集。 */
export interface DesktopIpcInvokeEventLike {
  readonly sender?: unknown;
  readonly senderFrame?: unknown;
}

/**
 * 强制校验全部受控 `ipcMain.handle` 通道的调用来源：
 * - 主窗口必须存在且未销毁；
 * - `event.sender` 必须严格等于 `mainWindow.webContents`；
 * - `event.senderFrame` 必须存在且严格等于 `event.sender.mainFrame`（拒绝任何子 frame、内嵌浏览器视图或伪造事件）。
 */
export function assertTrustedMainRendererSender(
  event: unknown,
  windowManager: WindowManager,
): void {
  const mainWindow = windowManager.getMainWindow();
  if (!mainWindow || mainWindow.isDestroyed()) {
    throw new Error(
      'Blocked IPC invocation: main window is unavailable or destroyed',
    );
  }
  if (!event || typeof event !== 'object') {
    throw new Error('Blocked IPC invocation: missing IPC sender event');
  }
  const invokeEvent = event as DesktopIpcInvokeEventLike;
  const mainWebContents = mainWindow.webContents as unknown;
  if (invokeEvent.sender !== mainWebContents) {
    throw new Error('Blocked IPC invocation from untrusted WebContents sender');
  }
  const senderMainFrame = (
    invokeEvent.sender as DesktopIpcSenderWebContentsLike
  ).mainFrame;
  if (
    senderMainFrame === undefined ||
    senderMainFrame === null ||
    invokeEvent.senderFrame !== senderMainFrame
  ) {
    throw new Error(
      'Blocked IPC invocation from untrusted or non-main senderFrame',
    );
  }
}

/** 注册全部受控主进程 IPC 处理器（统一在入口强制校验主窗口主框架发送方），返回清理函数。 */
export function registerDesktopIpcHandlers(
  deps: DesktopIpcDependencies,
): () => void {
  const {
    ipcMain,
    app,
    shell,
    windowManager,
    cdpProxy,
    keepAwake,
    quitHold,
    tokenStore,
    apiProxy,
    systemPreferences,
    nativeTheme,
    onThemeSourceChanged,
    onLocaleChanged,
    onUnreadBadgeChanged,
    getUpdateStatus,
    checkForUpdates,
    consumePendingDeepLinks,
    onLocalServerConnected,
    showNotification,
    onLog,
    execRunner,
    platform,
    homeDirectory,
    elloHome,
  } = deps;

  const registeredChannels: string[] = [];
  const register = (
    channel: string,
    handler: (event: unknown, ...args: unknown[]) => unknown,
  ) => {
    ipcMain.handle(channel, (event: unknown, ...args: unknown[]) => {
      assertTrustedMainRendererSender(event, windowManager);
      return handler(event, ...args);
    });
    registeredChannels.push(channel);
  };

  register(
    DESKTOP_IPC_CHANNELS.openIn,
    async (
      _event,
      target: unknown,
      targetPath: unknown,
      customApp?: unknown,
    ) => {
      if (typeof targetPath !== 'string') {
        throw new Error('openIn requires a string path');
      }
      return await executeOpenIn({
        target: validateOpenInTarget(target),
        path: targetPath,
        customApp: typeof customApp === 'string' ? customApp : undefined,
        shell,
        execRunner,
        platform,
        homeDirectory,
      });
    },
  );

  register(
    DESKTOP_IPC_CHANNELS.openExternalUrl,
    async (_event, rawUrl: unknown) => {
      if (typeof rawUrl !== 'string') {
        throw new Error('openExternalUrl requires a string URL');
      }
      const parsed = new URL(rawUrl.trim());
      if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
        throw new Error(`Refused to open non-http(s) URL: ${parsed.protocol}`);
      }
      await shell.openExternal(parsed.toString());
      return { ok: true };
    },
  );

  register(DESKTOP_IPC_CHANNELS.setKeepAwake, (_event, enabled: unknown) => {
    return { enabled: keepAwake.setEnabled(Boolean(enabled)) };
  });

  register(DESKTOP_IPC_CHANNELS.setQuitHold, (_event, enabled: unknown) => {
    return { enabled: quitHold.setEnabled(Boolean(enabled)) };
  });

  register(DESKTOP_IPC_CHANNELS.localApiPort, () => {
    if (tokenStore) {
      return tokenStore.readLocalApiPort();
    }
    return readLocalApiPort({ homeDirectory });
  });

  // 远端/多主机 Token 写/清通道（明文读取通道已永久下线：Token 永不离开主进程）
  register(
    DESKTOP_IPC_CHANNELS.remoteTokenSave,
    (_event, token: unknown, profileId?: unknown) => {
      if (!tokenStore) {
        throw new Error('Token store unavailable');
      }
      if (typeof token !== 'string') {
        throw new Error('token 不合法');
      }
      tokenStore.saveRemoteToken(token, parseOptionalProfileId(profileId));
      return { ok: true };
    },
  );

  register(
    DESKTOP_IPC_CHANNELS.remoteTokenClear,
    (_event, profileId?: unknown) => {
      if (!tokenStore) {
        throw new Error('Token store unavailable');
      }
      tokenStore.clearRemoteToken(parseOptionalProfileId(profileId));
      return { ok: true };
    },
  );

  // 受控 HTTP/SSE 代理通道
  register(
    DESKTOP_IPC_CHANNELS.proxyHasToken,
    (_event, source: unknown, profileId?: unknown) => {
      if (!apiProxy) {
        return false;
      }
      return apiProxy.hasToken(
        validateProxyTokenSource(source),
        parseOptionalProfileId(profileId),
      );
    },
  );

  register(
    DESKTOP_IPC_CHANNELS.proxyHttp,
    async (_event, request: unknown): Promise<ProxyHttpResponse> => {
      if (!apiProxy) {
        throw new Error('Desktop API proxy unavailable');
      }
      if (!request || typeof request !== 'object') {
        throw new Error('proxyHttp requires request object');
      }
      const typedReq = request as ProxyHttpRequest;
      const response = await apiProxy.proxyHttp(typedReq);
      if (
        typedReq.source === 'local' &&
        typeof typedReq.baseUrl === 'string' &&
        response.status >= 200 &&
        response.status < 300
      ) {
        onLocalServerConnected?.(typedReq.baseUrl);
      }
      return response;
    },
  );

  register(
    DESKTOP_IPC_CHANNELS.proxySseStart,
    async (_event, request: unknown): Promise<ProxySseStartResponse> => {
      if (!apiProxy) {
        throw new Error('Desktop API proxy unavailable');
      }
      if (!request || typeof request !== 'object') {
        throw new Error('proxySseStart requires request object');
      }
      return await apiProxy.proxySseStart(
        request as ProxySseRequest,
        (payload) => {
          windowManager.sendToRenderer(
            DESKTOP_IPC_CHANNELS.eventProxySse,
            payload,
          );
        },
      );
    },
  );

  register(DESKTOP_IPC_CHANNELS.proxySseStop, (_event, streamId: unknown) => {
    if (apiProxy && typeof streamId === 'string') {
      apiProxy.proxySseStop(streamId);
    }
    return { ok: true };
  });

  // 系统通知通道
  register(
    DESKTOP_IPC_CHANNELS.notificationShow,
    (_event, id: unknown, title: unknown, body: unknown) => {
      if (
        typeof id !== 'number' ||
        typeof title !== 'string' ||
        typeof body !== 'string'
      ) {
        throw new Error('notificationShow requires (id, title, body)');
      }
      showNotification?.({
        id,
        title,
        body,
        onClick: (clickedId) => {
          windowManager.showAndFocusMainWindow();
          windowManager.sendToRenderer(
            DESKTOP_IPC_CHANNELS.eventNotificationClick,
            { id: clickedId },
          );
        },
      });
      return { ok: true };
    },
  );

  // 桌面诊断日志通道
  register(
    DESKTOP_IPC_CHANNELS.desktopLog,
    (_event, level: unknown, message: unknown, context?: unknown) => {
      const normalizedLevel: DesktopLogLevel =
        level === 'trace' ||
        level === 'debug' ||
        level === 'info' ||
        level === 'warn' ||
        level === 'error'
          ? level
          : 'info';
      const text = typeof message === 'string' ? message : String(message);
      const record =
        context && typeof context === 'object' && !Array.isArray(context)
          ? (context as Record<string, string>)
          : undefined;
      if (onLog) {
        onLog(normalizedLevel, text, record);
      } else {
        const logFn =
          normalizedLevel === 'error'
            ? console.error
            : normalizedLevel === 'warn'
              ? console.warn
              : console.info;
        if (record && Object.keys(record).length > 0) {
          logFn(`[ello-desktop:${normalizedLevel}] ${text}`, record);
        } else {
          logFn(`[ello-desktop:${normalizedLevel}] ${text}`);
        }
      }
      return { ok: true };
    },
  );

  // WebContentsView 内嵌浏览器通道
  register(
    DESKTOP_IPC_CHANNELS.browserCreateTab,
    async (_event, options: unknown): Promise<BrowserTabSnapshot> => {
      const opts =
        options && typeof options === 'object'
          ? (options as {
              browserTabId?: string;
              profileId?: string;
              url?: string;
              bounds?: BrowserTabBoundsInput;
              allowedLocalRoot?: string;
            })
          : undefined;
      return await windowManager.createTab(opts);
    },
  );

  register(
    DESKTOP_IPC_CHANNELS.browserSetBounds,
    (_event, browserTabId: unknown, bounds: unknown): BrowserTabSnapshot => {
      if (typeof browserTabId !== 'string') {
        throw new Error('browserSetBounds requires browserTabId');
      }
      if (!bounds || typeof bounds !== 'object') {
        throw new Error('browserSetBounds requires bounds object');
      }
      return windowManager.setTabBounds(
        browserTabId,
        bounds as BrowserTabBoundsInput,
      );
    },
  );

  register(
    DESKTOP_IPC_CHANNELS.browserNavigate,
    async (
      _event,
      browserTabId: unknown,
      url: unknown,
      allowedLocalRoot?: unknown,
    ): Promise<BrowserTabSnapshot> => {
      if (typeof browserTabId !== 'string' || typeof url !== 'string') {
        throw new Error('browserNavigate requires browserTabId and url');
      }
      return await windowManager.navigate(
        browserTabId,
        url,
        typeof allowedLocalRoot === 'string' ? allowedLocalRoot : undefined,
      );
    },
  );

  register(
    DESKTOP_IPC_CHANNELS.browserHistory,
    (_event, browserTabId: unknown, direction: unknown): BrowserTabSnapshot => {
      if (
        typeof browserTabId !== 'string' ||
        (direction !== 'back' && direction !== 'forward')
      ) {
        throw new Error(
          'browserHistory requires browserTabId and direction ("back" | "forward")',
        );
      }
      return windowManager.navigateHistory(browserTabId, direction);
    },
  );

  register(
    DESKTOP_IPC_CHANNELS.browserReload,
    (_event, browserTabId: unknown): BrowserTabSnapshot => {
      if (typeof browserTabId !== 'string') {
        throw new Error('browserReload requires browserTabId');
      }
      return windowManager.reload(browserTabId);
    },
  );

  register(
    DESKTOP_IPC_CHANNELS.browserStop,
    (_event, browserTabId: unknown): BrowserTabSnapshot => {
      if (typeof browserTabId !== 'string') {
        throw new Error('browserStop requires browserTabId');
      }
      return windowManager.stopLoading(browserTabId);
    },
  );

  register(
    DESKTOP_IPC_CHANNELS.browserToggleDevTools,
    (
      _event,
      browserTabId: unknown,
      forceOpen?: unknown,
    ): BrowserTabSnapshot => {
      if (typeof browserTabId !== 'string') {
        throw new Error('browserToggleDevTools requires browserTabId');
      }
      return windowManager.toggleDevTools(
        browserTabId,
        typeof forceOpen === 'boolean' ? forceOpen : undefined,
      );
    },
  );

  register(
    DESKTOP_IPC_CHANNELS.browserCloseTab,
    (_event, browserTabId: unknown): { closed: boolean } => {
      if (typeof browserTabId !== 'string') {
        throw new Error('browserCloseTab requires browserTabId');
      }
      cdpProxy.disconnectTab(browserTabId);
      return { closed: windowManager.destroyTab(browserTabId) };
    },
  );

  register(
    DESKTOP_IPC_CHANNELS.browserCaptureScreenshot,
    async (
      _event,
      browserTabId: unknown,
      rect?: unknown,
    ): Promise<BrowserScreenshotResult> => {
      if (typeof browserTabId !== 'string') {
        throw new Error('browserCaptureScreenshot requires browserTabId');
      }
      const parsedRect =
        rect && typeof rect === 'object'
          ? (rect as ElectronRectangle)
          : undefined;
      return await windowManager.captureTabScreenshotResult(
        browserTabId,
        parsedRect,
      );
    },
  );

  // 轻量无 load-wait 冻结帧通道：缺失 tabId、已销毁、超时或任意异常均安全降级返回 null
  register(
    DESKTOP_IPC_CHANNELS.browserCaptureFreezeFrame,
    async (
      _event,
      browserTabId: unknown,
    ): Promise<BrowserCaptureFreezeFrameResult | null> => {
      if (typeof browserTabId !== 'string' || !browserTabId.trim()) {
        return null;
      }
      try {
        return await windowManager.captureTabFreezeFrame(browserTabId);
      } catch {
        return null;
      }
    },
  );

  const parseInspectLabels = (raw: unknown): InspectUiLabels | undefined => {
    if (!raw || typeof raw !== 'object') return undefined;
    const record = raw as Record<string, unknown>;
    return {
      placeholder:
        typeof record.placeholder === 'string' ? record.placeholder : undefined,
      cancelLabel:
        typeof record.cancelLabel === 'string' ? record.cancelLabel : undefined,
      submitLabel:
        typeof record.submitLabel === 'string' ? record.submitLabel : undefined,
      deleteLabel:
        typeof record.deleteLabel === 'string' ? record.deleteLabel : undefined,
      saveLabel:
        typeof record.saveLabel === 'string' ? record.saveLabel : undefined,
    };
  };

  register(
    DESKTOP_IPC_CHANNELS.browserSetInspectMode,
    async (
      _event,
      browserTabId: unknown,
      enabled: unknown,
      labels?: unknown,
    ): Promise<BrowserTabSnapshot> => {
      if (typeof browserTabId !== 'string') {
        throw new Error('browserSetInspectMode requires browserTabId');
      }
      return await windowManager.setInspectMode(
        browserTabId,
        Boolean(enabled),
        parseInspectLabels(labels),
      );
    },
  );

  register(
    DESKTOP_IPC_CHANNELS.browserSyncComments,
    async (
      _event,
      browserTabId: unknown,
      comments: unknown,
      labels?: unknown,
    ): Promise<{ syncedCount: number }> => {
      if (typeof browserTabId !== 'string') {
        throw new Error('browserSyncComments requires browserTabId');
      }
      const list: BrowserSyncedCommentPin[] = Array.isArray(comments)
        ? comments
            .filter(
              (item): item is Record<string, unknown> =>
                Boolean(item) && typeof item === 'object',
            )
            .map((item) => ({
              id: typeof item.id === 'string' ? item.id : '',
              url: typeof item.url === 'string' ? item.url : '',
              cssSelector:
                typeof item.cssSelector === 'string' ? item.cssSelector : '',
              comment: typeof item.comment === 'string' ? item.comment : '',
              rect:
                item.rect && typeof item.rect === 'object'
                  ? (item.rect as ElectronRectangle)
                  : undefined,
            }))
            .filter((item) => Boolean(item.id && item.url))
        : [];
      return await windowManager.syncCommentPins(
        browserTabId,
        list,
        parseInspectLabels(labels),
      );
    },
  );

  register(
    DESKTOP_IPC_CHANNELS.browserFocusComment,
    async (
      _event,
      browserTabId: unknown,
      commentId: unknown,
      labels?: unknown,
    ): Promise<{ focused: boolean }> => {
      if (typeof browserTabId !== 'string' || typeof commentId !== 'string') {
        throw new Error(
          'browserFocusComment requires browserTabId and commentId',
        );
      }
      return await windowManager.focusCommentPin(
        browserTabId,
        commentId,
        parseInspectLabels(labels),
      );
    },
  );

  register(
    DESKTOP_IPC_CHANNELS.browserResolveDownload,
    (
      _event,
      browserTabId: unknown,
      downloadId: unknown,
      decision: unknown,
    ): DesktopResolveBrowserDownloadResult => {
      if (typeof browserTabId !== 'string' || typeof downloadId !== 'string') {
        throw new Error(
          'browserResolveDownload requires browserTabId and downloadId',
        );
      }
      if (decision !== 'allow' && decision !== 'cancel') {
        throw new Error(
          'browserResolveDownload decision must be "allow" or "cancel"',
        );
      }
      const typedDecision: DesktopBrowserDownloadDecision = decision;
      return windowManager.resolveBrowserDownload(
        browserTabId,
        downloadId,
        typedDecision,
      );
    },
  );

  // 受控只读异步读取本机绝对路径文本文件（用于工作区外 SKILL.md / 跨仓源码跳转）
  register(
    DESKTOP_IPC_CHANNELS.readLocalTextFile,
    async (
      _event,
      rawRequest: unknown,
    ): Promise<DesktopReadLocalTextFileResult> => {
      if (!rawRequest || typeof rawRequest !== 'object') {
        throw new Error('readLocalTextFile requires a request object');
      }
      const req = rawRequest as Partial<DesktopReadLocalTextFileRequest>;
      if (typeof req.filePath !== 'string' || !req.filePath.trim()) {
        throw new Error('readLocalTextFile requires a non-empty filePath');
      }
      return await readSafeLocalTextFile(req.filePath, homeDirectory, elloHome);
    },
  );

  // 标题栏空白区双击缩放/最小化（遵循 macOS AppleActionOnDoubleClick 偏好）
  register(
    DESKTOP_IPC_CHANNELS.windowTitlebarDoubleClick,
    (): DesktopTitlebarDoubleClickResult => {
      const win = windowManager.getMainWindow();
      if (!win) {
        return { action: 'none' };
      }
      const currentPlatform = platform ?? process.platform;
      if (currentPlatform === 'darwin') {
        const pref = systemPreferences?.getUserDefault?.(
          'AppleActionOnDoubleClick',
          'string',
        );
        if (pref === 'None') {
          return { action: 'none' };
        }
        if (pref === 'Minimize') {
          win.minimize?.();
          return { action: 'minimize' };
        }
      }
      if (win.isMaximized?.()) {
        win.unmaximize?.();
        return { action: 'unmaximize' };
      }
      win.maximize?.();
      return { action: 'maximize' };
    },
  );

  // 窗口唤起置顶聚焦辅助通道
  register(DESKTOP_IPC_CHANNELS.windowFocus, (): DesktopWindowFocusResult => ({
    ok: true,
    focused: windowManager.showAndFocusMainWindow(),
  }));

  // 原生主题同步与窗口背景色更新通道（防首帧/缩放白屏）
  register(
    DESKTOP_IPC_CHANNELS.setThemeSource,
    (_event, rawTheme: unknown): DesktopThemeState => {
      const themeSource = validateThemeSource(rawTheme);
      if (nativeTheme) {
        nativeTheme.themeSource = themeSource;
      }
      const backgroundColor = resolveStartupBackgroundColor(
        themeSource,
        nativeTheme,
      );
      const shouldUseDarkColors =
        backgroundColor === DARK_WINDOW_BACKGROUND_COLOR;
      windowManager.setMainWindowBackgroundColor(backgroundColor);
      onThemeSourceChanged?.(themeSource);
      return {
        themeSource,
        shouldUseDarkColors,
        backgroundColor,
      };
    },
  );

  // 界面语言同步通道（同步更新主进程下载拦截文案与系统托盘菜单语言）
  register(
    DESKTOP_IPC_CHANNELS.setLocale,
    (_event, rawLocale: unknown): { locale: DesktopLocale } => {
      const locale = validateDesktopLocale(rawLocale);
      windowManager.setLocale(locale);
      onLocaleChanged?.(locale);
      return { locale };
    },
  );

  // 未读计数与 Needs you 角标同步通道（macOS Dock badge + 跨平台 badgeCount + 窗口标题）
  register(
    DESKTOP_IPC_CHANNELS.setUnreadBadge,
    (_event, rawRequest: unknown): DesktopUnreadBadgeResult => {
      if (!rawRequest || typeof rawRequest !== 'object') {
        throw new Error('setUnreadBadge requires a request object');
      }
      const req = rawRequest as Partial<DesktopUnreadBadgeRequest>;
      if (typeof req.count !== 'number' || !Number.isFinite(req.count)) {
        throw new Error('setUnreadBadge requires a finite numeric count');
      }
      const safeCount = Math.max(0, Math.floor(req.count));
      const safeNeedsYou = Boolean(req.hasNeedsYou);
      const baseTitle =
        typeof req.title === 'string' && req.title.trim()
          ? req.title.trim()
          : 'Ello';
      const badgeText = formatUnreadBadgeText(safeCount, safeNeedsYou);
      const windowTitle = formatUnreadWindowTitle(
        safeCount,
        safeNeedsYou,
        baseTitle,
      );

      // 先调用跨平台 setBadgeCount，再在支持 app.dock 的 macOS 上覆盖写入精确文本（如 '99+' 或 '•'）
      app.setBadgeCount?.(safeCount);
      app.dock?.setBadge?.(badgeText);
      windowManager.setMainWindowTitle(windowTitle);

      const result: DesktopUnreadBadgeResult = {
        ok: true,
        count: safeCount,
        hasNeedsYou: safeNeedsYou,
        badgeText,
        windowTitle,
      };
      onUnreadBadgeChanged?.(result);
      return result;
    },
  );

  // 渲染进程字号缩放同步通道：更新主进程缩放缓存、同步主窗口 webContents 并实时重算全部可见 WebContentsView DIP 边界
  register(
    DESKTOP_IPC_CHANNELS.setZoomFactor,
    (_event, rawFactor: unknown): { zoomFactor: number } => {
      if (typeof rawFactor !== 'number') {
        throw new Error('setZoomFactor requires a numeric factor');
      }
      const zoomFactor = windowManager.setRendererZoomFactor(rawFactor);
      return { zoomFactor };
    },
  );

  // 只读获取桌面端轻量 GitHub Release 更新检测缓存快照
  register(
    DESKTOP_IPC_CHANNELS.getUpdateStatus,
    async (): Promise<DesktopUpdateStatus> => {
      if (getUpdateStatus) {
        return await getUpdateStatus();
      }
      return {
        currentVersion: app.getVersion?.() ?? '0.1.0',
        latestVersion: null,
        updateAvailable: false,
        releaseUrl: null,
        checkedAt: null,
      };
    },
  );

  // 手动触发一次 GitHub Release 更新检测（主进程自带并发防重入折叠）
  register(
    DESKTOP_IPC_CHANNELS.checkForUpdates,
    async (): Promise<DesktopUpdateStatus> => {
      if (checkForUpdates) {
        return await checkForUpdates();
      }
      if (getUpdateStatus) {
        return await getUpdateStatus();
      }
      return {
        currentVersion: app.getVersion?.() ?? '0.1.0',
        latestVersion: null,
        updateAvailable: false,
        releaseUrl: null,
        checkedAt: null,
      };
    },
  );

  // 一次性读取并清空冷启动或主渲染层挂载前排队的 ello:// 深链队列
  register(
    DESKTOP_IPC_CHANNELS.consumePendingDeepLinks,
    (): readonly string[] => {
      return consumePendingDeepLinks ? consumePendingDeepLinks() : [];
    },
  );

  return () => {
    for (const channel of registeredChannels) {
      ipcMain.removeHandler(channel);
    }
  };
}
