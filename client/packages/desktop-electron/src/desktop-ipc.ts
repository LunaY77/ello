import { execFile } from 'node:child_process';
import { lstatSync, readFileSync, realpathSync } from 'node:fs';
import { homedir } from 'node:os';
import path from 'node:path';
import { promisify } from 'node:util';

import {
  DESKTOP_IPC_CHANNELS,
  type DesktopAuthorizeHtmlPreviewRequest,
  type DesktopAuthorizeHtmlPreviewResult,
  type DesktopLogLevel,
  type DesktopReadLocalTextFileRequest,
  type DesktopReadLocalTextFileResult,
  type DesktopTitlebarDoubleClickResult,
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
import type {
  ElectronApp,
  ElectronBeforeQuitEvent,
  ElectronIpcMain,
  ElectronPowerSaveBlocker,
  ElectronRectangle,
  ElectronShell,
  ElectronSystemPreferences,
} from './electron-types.js';
import type {
  BrowserSyncedCommentPin,
  InspectUiLabels,
} from './inspect-script.js';
import {
  HTML_PREVIEW_EXTENSIONS,
  type PreviewAuthorizationRegistry,
} from './preview-protocol.js';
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

  let expanded = trimmed;
  if (trimmed === '~') {
    expanded = homeDirectory;
  } else if (trimmed.startsWith('~/')) {
    expanded = path.join(homeDirectory, trimmed.slice(2));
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
const SENSITIVE_BASENAME_PATTERNS = [
  /^\.env(?:\.|$)/i,
  /^\.(?:npmrc|pypirc|netrc|git-credentials|htpasswd)$/i,
  /\.(?:pem|key|p12|pfx|jks|keystore|kdbx|keychain(?:-db)?)$/i,
  /(?:^|[._-])(?:id_rsa|id_ed25519|id_dsa|id_ecdsa|credentials?|secrets?|api\.token|master\.key|private[_-]?key)(?:[._-]|$)/i,
  /^(?:shadow|passwd|sudoers)$/i,
];

function isSensitiveLocalPath(targetPath: string): boolean {
  const normalized = targetPath.replaceAll('\\', '/');
  const segments = normalized.split('/').filter(Boolean);
  if (segments.some((seg) => SENSITIVE_DIR_SEGMENT_RE.test(seg))) {
    return true;
  }
  const base = segments.at(-1) ?? '';
  return SENSITIVE_BASENAME_PATTERNS.some((re) => re.test(base));
}

/**
 * 安全只读读取本机绝对路径文本文件（如内置 `SKILL.md` 或跨仓源码）：
 * - 拒绝非绝对路径、`..` 穿越与控制字符；
 * - 对入参与 `realpathSync` 真实路径双向阻断敏感凭据路径（`.env*`/`.ssh`/`*credentials*`/`*secret*`/`Keychain` 等）；
 * - 限制为普通文件、大小 `<= 2 MiB` 且非二进制（前 8KB 无 NUL 字节）。
 */
export function readSafeLocalTextFile(
  rawFilePath: string,
  homeDirectory: string = homedir(),
): DesktopReadLocalTextFileResult {
  const normalized = validateOpenInPath(rawFilePath, homeDirectory);
  if (isSensitiveLocalPath(normalized)) {
    throw new Error('Refused to read sensitive credential or key file');
  }
  const realPath = realpathSync(normalized);
  if (isSensitiveLocalPath(realPath)) {
    throw new Error('Refused to read sensitive credential or key file');
  }
  const stat = lstatSync(realPath);
  if (!stat.isFile()) {
    throw new Error('Target path must be a regular file');
  }
  if (stat.size > MAX_LOCAL_TEXT_FILE_BYTES) {
    throw new Error('Target file exceeds 2 MiB read-only preview limit');
  }
  const buf = readFileSync(realPath);
  const sampleLen = Math.min(buf.length, 8192);
  for (let i = 0; i < sampleLen; i += 1) {
    if (buf[i] === 0) {
      throw new Error('Binary files cannot be opened in text preview');
    }
  }
  return {
    path: realPath,
    content: buf.toString('utf8'),
    sizeBytes: stat.size,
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
 * 开启后首次触发退出将阻断并通知渲染器展示提示，须在窗口期内二次确认或显式 `confirmQuit()` 才放行。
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
  previewRegistry?: PreviewAuthorizationRegistry;
  systemPreferences?: ElectronSystemPreferences;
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
}

function validateProxyTokenSource(source: unknown): ProxyTokenSource {
  if (source !== 'local' && source !== 'manual') {
    throw new Error(`Unsupported token source: "${String(source)}"`);
  }
  return source;
}

/** 注册全部受控主进程 IPC 处理器，返回清理函数。 */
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
    previewRegistry,
    systemPreferences,
    showNotification,
    onLog,
    execRunner,
    platform,
    homeDirectory,
  } = deps;

  const registeredChannels: string[] = [];
  const register = (
    channel: string,
    handler: (event: unknown, ...args: unknown[]) => unknown,
  ) => {
    ipcMain.handle(channel, handler);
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

  register(DESKTOP_IPC_CHANNELS.confirmQuit, () => {
    quitHold.confirmQuit();
    app.quit();
    return { ok: true };
  });

  register(DESKTOP_IPC_CHANNELS.getState, () => ({
    platform: platform ?? process.platform,
    keepAwake: keepAwake.enabled,
    quitHold: quitHold.isEnabled,
    tabs: windowManager.listTabs(),
  }));

  register(DESKTOP_IPC_CHANNELS.localApiPort, () => {
    if (tokenStore) {
      return tokenStore.readLocalApiPort();
    }
    return readLocalApiPort({ homeDirectory });
  });

  // 远端 Token 写/清通道（明文读取通道已永久下线：Token 永不离开主进程）
  register(DESKTOP_IPC_CHANNELS.remoteTokenSave, (_event, token: unknown) => {
    if (!tokenStore) {
      throw new Error('Token store unavailable');
    }
    if (typeof token !== 'string') {
      throw new Error('token 不合法');
    }
    tokenStore.saveRemoteToken(token);
    return { ok: true };
  });

  register(DESKTOP_IPC_CHANNELS.remoteTokenClear, () => {
    if (!tokenStore) {
      throw new Error('Token store unavailable');
    }
    tokenStore.clearRemoteToken();
    return { ok: true };
  });

  // 受控 HTTP/SSE 代理通道
  register(DESKTOP_IPC_CHANNELS.proxyHasToken, (_event, source: unknown) => {
    if (!apiProxy) {
      return false;
    }
    return apiProxy.hasToken(validateProxyTokenSource(source));
  });

  register(
    DESKTOP_IPC_CHANNELS.proxyHttp,
    async (_event, request: unknown): Promise<ProxyHttpResponse> => {
      if (!apiProxy) {
        throw new Error('Desktop API proxy unavailable');
      }
      if (!request || typeof request !== 'object') {
        throw new Error('proxyHttp requires request object');
      }
      return await apiProxy.proxyHttp(request as ProxyHttpRequest);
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
    ): Promise<BrowserTabSnapshot> => {
      if (typeof browserTabId !== 'string' || typeof url !== 'string') {
        throw new Error('browserNavigate requires browserTabId and url');
      }
      return await windowManager.navigate(browserTabId, url);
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
    DESKTOP_IPC_CHANNELS.browserSwitchProfile,
    async (
      _event,
      browserTabId: unknown,
      profileId: unknown,
    ): Promise<BrowserTabSnapshot> => {
      if (typeof browserTabId !== 'string' || typeof profileId !== 'string') {
        throw new Error(
          'browserSwitchProfile requires browserTabId and profileId',
        );
      }
      return await windowManager.switchProfile(browserTabId, profileId);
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
    DESKTOP_IPC_CHANNELS.browserGetCdpEndpoint,
    (
      _event,
      browserTabId: unknown,
    ): { browser_tab_id: string; cdp_ws_url: string } => {
      if (typeof browserTabId !== 'string') {
        throw new Error('browserGetCdpEndpoint requires browserTabId');
      }
      if (!windowManager.getLease(browserTabId)) {
        throw new Error(`Unknown browser_tab_id: "${browserTabId}"`);
      }
      return {
        browser_tab_id: browserTabId,
        cdp_ws_url: cdpProxy.getCdpUrl(browserTabId),
      };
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

  // 本地 HTML 只读沙箱预览（ello-preview://）令牌授权与撤销通道
  register(
    DESKTOP_IPC_CHANNELS.previewAuthorizeHtml,
    (_event, rawRequest: unknown): DesktopAuthorizeHtmlPreviewResult => {
      if (!previewRegistry) {
        throw new Error('Desktop preview protocol registry is not configured');
      }
      if (!rawRequest || typeof rawRequest !== 'object') {
        throw new Error('previewAuthorizeHtml requires a request object');
      }
      const req = rawRequest as Partial<DesktopAuthorizeHtmlPreviewRequest>;
      if (typeof req.filePath !== 'string' || !req.filePath.trim()) {
        throw new Error('previewAuthorizeHtml requires a non-empty filePath');
      }
      if (typeof req.allowedRoot !== 'string' || !req.allowedRoot.trim()) {
        throw new Error(
          'previewAuthorizeHtml requires a non-empty allowedRoot',
        );
      }
      if (hasControlChar(req.filePath)) {
        throw new Error('Preview filePath contains forbidden control chars');
      }
      const normalizedRoot = validateOpenInPath(req.allowedRoot, homeDirectory);
      const trimmedFile = req.filePath.trim();
      const candidateFile =
        path.isAbsolute(trimmedFile) || /^[a-zA-Z]:[\\/]/.test(trimmedFile)
          ? trimmedFile
          : path.resolve(normalizedRoot, trimmedFile);

      return previewRegistry.authorizeFile({
        filePath: candidateFile,
        allowedRoot: normalizedRoot,
        ttlMs: typeof req.ttlMs === 'number' ? req.ttlMs : undefined,
        allowedExtensions: HTML_PREVIEW_EXTENSIONS,
      });
    },
  );

  register(
    DESKTOP_IPC_CHANNELS.previewRevoke,
    (_event, rawToken: unknown): { revoked: boolean } => {
      if (typeof rawToken !== 'string' || !rawToken.trim()) {
        throw new Error('previewRevoke requires a non-empty token');
      }
      if (!previewRegistry) {
        return { revoked: false };
      }
      return { revoked: previewRegistry.revoke(rawToken.trim()) };
    },
  );

  // 受控只读读取本机绝对路径文本文件（用于工作区外 SKILL.md / 跨仓源码跳转）
  register(
    DESKTOP_IPC_CHANNELS.readLocalTextFile,
    (_event, rawRequest: unknown): DesktopReadLocalTextFileResult => {
      if (!rawRequest || typeof rawRequest !== 'object') {
        throw new Error('readLocalTextFile requires a request object');
      }
      const req = rawRequest as Partial<DesktopReadLocalTextFileRequest>;
      if (typeof req.filePath !== 'string' || !req.filePath.trim()) {
        throw new Error('readLocalTextFile requires a non-empty filePath');
      }
      return readSafeLocalTextFile(req.filePath, homeDirectory);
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

  return () => {
    for (const channel of registeredChannels) {
      ipcMain.removeHandler(channel);
    }
  };
}
