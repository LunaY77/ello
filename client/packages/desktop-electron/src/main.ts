import {
  existsSync,
  lstatSync,
  mkdirSync,
  readFileSync,
  renameSync,
  unlinkSync,
  writeFileSync,
} from 'node:fs';
import { homedir } from 'node:os';
import path from 'node:path';

import type { DesktopLocale, DesktopThemeSource } from '@ello/desktop-contract';

import { DesktopApiProxy } from './api-proxy.js';
import { CdpWsProxy } from './cdp-proxy.js';
import {
  DESKTOP_IPC_CHANNELS,
  KeepAwakeController,
  QuitHoldGuard,
  registerDesktopIpcHandlers,
  type DesktopLogLevel,
  type ExecFileRunner,
} from './desktop-ipc.js';
import {
  loadElectronRuntime,
  resolveDesktopLocale,
  resolveStartupBackgroundColor,
  type ElectronBeforeQuitEvent,
  type ElectronBrowserWindow,
  type ElectronOpenUrlEvent,
  type ElectronRuntime,
  type ElectronTrayHandle,
} from './electron-types.js';
import type {
  HostBridgeClient,
  WebSocketFactory,
} from './host-bridge-client.js';
import {
  ManagedElloServerSupervisor,
  type ManagedElloServerOptions,
} from './managed-server.js';
import {
  extractElloProtocolUrlsFromArgv,
  sanitizeElloProtocolUrl,
} from './protocol-url.js';
import { DesktopTokenStore } from './token-store.js';
import {
  DesktopUpdateChecker,
  type DesktopUpdateCheckerOptions,
} from './update-checker.js';
import { WindowManager } from './window-manager.js';

export interface ElloDesktopAppOptions {
  appUrl?: string;
  distHtmlPath?: string;
  preloadPath?: string;
  elloHome?: string;
  hostBridgeUrl?: string;
  hostBridgeTicket?: string;
  /**
   * 当连上本机 `ello-server` 且未显式指定 `hostBridgeUrl` 时，是否自动建立桌面 `HostBridgeClient`
   * 连接至本机 `/v1/hosts/bridge`（默认跟随 `manageLocalServer`，生产主入口 `entry.ts` 默认开启）。
   */
  autoConnectLocalHostBridge?: boolean;
  /** 可选覆盖本机 HostBridge 签发一次性流票据及标签 URL 查询所用的 `fetch` 实现（供单测注入）。 */
  hostBridgeFetchImpl?: typeof fetch;
  enableTray?: boolean;
  enableSingleInstanceLock?: boolean;
  /** 是否向操作系统注册 `ello://` 默认协议处理器（默认跟随生产入口开启，单测可关闭）。 */
  enableProtocolClient?: boolean;
  /** 进程启动参数（用于提取 Windows/Linux 冷启动传入的 `ello://` 深链）。 */
  initialArgv?: readonly string[];
  /** 应用版本号（默认读取 `runtime.app.getVersion()`，缺省 `'0.1.0'`）。 */
  appVersion?: string;
  /** 是否启用启动后延迟非阻塞的 GitHub Release 更新检测（单测默认 `false`，生产入口开启）。 */
  enableUpdateCheck?: boolean;
  updateCheckerOptions?: Partial<DesktopUpdateCheckerOptions>;
  /**
   * 启动时是否自动检查 `$ELLO_HOME/run/server.json` 并在未运行时托管拉起随包 `ello-server`
   * （默认 `false` 供纯前端 Mock 单测隔离使用，生产与开发主入口 `entry.ts` 默认开启）。
   */
  manageLocalServer?: boolean;
  resourcesPath?: string;
  packageRoot?: string;
  repoRoot?: string;
  managedServerOptions?: Partial<ManagedElloServerOptions>;
  /** `WebContentsView` 预热隐藏池上限（默认 2，设为 0 关闭池化复用）。 */
  maxIdlePooledViews?: number;
  /** 主窗口就绪后是否后台预热默认 Profile 的 `WebContentsView`（默认 false，生产入口开启）。 */
  prewarmBrowserPool?: boolean;
  platform?: NodeJS.Platform;
  runtime?: ElectronRuntime;
  execRunner?: ExecFileRunner;
  webSocketFactory?: WebSocketFactory;
  onLog?: (
    level: DesktopLogLevel,
    message: string,
    context?: Record<string, string>,
  ) => void;
}

export interface ElloDesktopAppHandle {
  readonly windowManager: WindowManager;
  readonly cdpProxy: CdpWsProxy;
  readonly keepAwake: KeepAwakeController;
  readonly quitHold: QuitHoldGuard;
  readonly tokenStore: DesktopTokenStore;
  readonly apiProxy: DesktopApiProxy;
  readonly managedServer: ManagedElloServerSupervisor;
  readonly updateChecker: DesktopUpdateChecker;
  readonly hostBridge: HostBridgeClient | null;
  start(): Promise<{ cdpPort: number; acquiredLock: boolean }>;
  dispose(): Promise<void>;
}

const WINDOW_THEME_CACHE_FILENAME = 'window-theme.json';
const WINDOW_LOCALE_CACHE_FILENAME = 'window-locale.json';

function isLoopbackBridgeHost(hostname: string): boolean {
  const lower = hostname.trim().toLowerCase();
  if (lower === 'localhost' || lower === '::1' || lower === '[::1]') {
    return true;
  }
  const parts = lower.split('.');
  if (parts.length !== 4) return false;
  for (const part of parts) {
    if (!/^(?:0|[1-9]\d{0,2})$/.test(part)) return false;
    const value = Number(part);
    if (value < 0 || value > 255) return false;
  }
  return Number(parts[0]) === 127;
}

/** 将本机回环 HTTP 端点转换为 `WS /v1/hosts/bridge` 地址；非回环地址拒绝自动连接。 */
export function buildLocalHostBridgeUrl(httpBaseUrl: string): string | null {
  let parsed: URL;
  try {
    parsed = new URL(httpBaseUrl.trim());
  } catch {
    return null;
  }
  if (
    (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') ||
    !isLoopbackBridgeHost(parsed.hostname)
  ) {
    return null;
  }
  const wsProto = parsed.protocol === 'https:' ? 'wss:' : 'ws:';
  return `${wsProto}//${parsed.host}/v1/hosts/bridge`;
}

async function requestLocalHostBridgeTicket(
  httpBaseUrl: string,
  tokenStore: DesktopTokenStore,
  fetchImpl: typeof fetch,
): Promise<string | null> {
  let token: string;
  try {
    token = tokenStore.readLocalToken();
  } catch {
    return null;
  }
  const origin = new URL(httpBaseUrl).origin;
  const res = await fetchImpl(
    `${origin}/v1/auth/stream-ticket?channel=host_bridge`,
    {
      method: 'POST',
      headers: { Authorization: `Bearer ${token}` },
    },
  );
  if (!res.ok) {
    return null;
  }
  const payload = (await res.json()) as { ticket?: unknown };
  return typeof payload.ticket === 'string' && payload.ticket.trim()
    ? payload.ticket.trim()
    : null;
}

async function lookupLocalBrowserTabUrl(
  httpBaseUrl: string,
  browserTabId: string,
  tokenStore: DesktopTokenStore,
  fetchImpl: typeof fetch,
): Promise<string | null> {
  let token: string;
  try {
    token = tokenStore.readLocalToken();
  } catch {
    return null;
  }
  const origin = new URL(httpBaseUrl).origin;
  const res = await fetchImpl(
    `${origin}/v1/browser/tabs/${encodeURIComponent(browserTabId)}`,
    {
      method: 'GET',
      headers: { Authorization: `Bearer ${token}` },
    },
  );
  if (!res.ok) {
    return null;
  }
  const payload = (await res.json()) as { url?: unknown };
  return typeof payload.url === 'string' && payload.url.trim()
    ? payload.url.trim()
    : null;
}

function readPersistedThemeSource(
  userDataDir: string,
): DesktopThemeSource | undefined {
  const envTheme = process.env.ELLO_DESKTOP_THEME?.trim();
  if (envTheme === 'system' || envTheme === 'light' || envTheme === 'dark') {
    return envTheme;
  }
  const filePath = path.join(userDataDir, WINDOW_THEME_CACHE_FILENAME);
  if (!existsSync(filePath)) return undefined;
  try {
    const stat = lstatSync(filePath);
    if (stat.isSymbolicLink() || !stat.isFile() || stat.size > 4096) {
      return undefined;
    }
    const parsed = JSON.parse(readFileSync(filePath, 'utf8')) as {
      themeSource?: unknown;
    };
    if (
      parsed.themeSource === 'system' ||
      parsed.themeSource === 'light' ||
      parsed.themeSource === 'dark'
    ) {
      return parsed.themeSource;
    }
  } catch {
    // ignore corrupted or missing cache
  }
  return undefined;
}

/**
 * 原子写入桌面端轻量缓存 JSON 文件：写入同目录临时文件后 `renameSync` 覆盖目标文件；
 * 任一步骤失败时在 catch 路径尽力清理 `.tmp-*` 残留，防止临时文件堆积。
 */
function writeJsonCacheAtomically(
  userDataDir: string,
  filename: string,
  payload: unknown,
): void {
  let tmpPath: string | null = null;
  try {
    if (existsSync(userDataDir)) {
      const dirStat = lstatSync(userDataDir);
      if (dirStat.isSymbolicLink() || !dirStat.isDirectory()) return;
    } else {
      mkdirSync(userDataDir, { recursive: true, mode: 0o700 });
    }
    const targetPath = path.join(userDataDir, filename);
    if (existsSync(targetPath) && lstatSync(targetPath).isSymbolicLink()) {
      return;
    }
    tmpPath = `${targetPath}.tmp-${String(process.pid)}-${String(Date.now())}`;
    writeFileSync(tmpPath, `${JSON.stringify(payload)}\n`, {
      mode: 0o600,
    });
    renameSync(tmpPath, targetPath);
    tmpPath = null;
  } catch {
    if (tmpPath) {
      try {
        unlinkSync(tmpPath);
      } catch {
        // 临时文件可能尚未生成或已不存在，忽略清理错误。
      }
    }
  }
}

export function persistThemeSource(
  userDataDir: string,
  themeSource: DesktopThemeSource,
): void {
  writeJsonCacheAtomically(userDataDir, WINDOW_THEME_CACHE_FILENAME, {
    themeSource,
  });
}

function readPersistedLocale(userDataDir: string): DesktopLocale | undefined {
  const envLocale = process.env.ELLO_DESKTOP_LOCALE?.trim();
  if (envLocale === 'zh-CN' || envLocale === 'en') {
    return envLocale;
  }
  const filePath = path.join(userDataDir, WINDOW_LOCALE_CACHE_FILENAME);
  if (!existsSync(filePath)) return undefined;
  try {
    const stat = lstatSync(filePath);
    if (stat.isSymbolicLink() || !stat.isFile() || stat.size > 4096) {
      return undefined;
    }
    const parsed = JSON.parse(readFileSync(filePath, 'utf8')) as {
      locale?: unknown;
    };
    if (parsed.locale === 'zh-CN' || parsed.locale === 'en') {
      return parsed.locale;
    }
  } catch {
    // ignore corrupted or missing cache
  }
  return undefined;
}

export function persistLocale(
  userDataDir: string,
  locale: DesktopLocale,
): void {
  writeJsonCacheAtomically(userDataDir, WINDOW_LOCALE_CACHE_FILENAME, {
    locale,
  });
}

/**
 * 组装并启动 Ello Electron 桌面壳层：托管/发现本机 `ello-server`、主窗口（首帧防白屏）、
 * `WebContentsView` 标签池、256-bit 令牌认证 `CdpWsProxy`、受控 Token/HTTP/SSE 代理、桌面 IPC 与宿主桥接。
 */
export function createElloDesktopApp(
  options: ElloDesktopAppOptions,
): ElloDesktopAppHandle {
  const runtime = options.runtime ?? loadElectronRuntime();
  const platform = options.platform ?? process.platform;
  const windowManager = new WindowManager(runtime, {
    platform,
    elloHome: options.elloHome,
    maxIdlePooledViews: options.maxIdlePooledViews,
  });
  const cdpProxy = new CdpWsProxy(windowManager);
  const keepAwake = new KeepAwakeController(runtime.powerSaveBlocker);
  const quitHold = new QuitHoldGuard({
    onPrompt: (remainingMs) => {
      windowManager.sendToRenderer(DESKTOP_IPC_CHANNELS.eventQuitHoldPrompt, {
        remainingMs,
      });
    },
  });

  const userDataDir =
    runtime.app.getPath?.('userData') ?? path.join(homedir(), '.ello');
  const tokenStore = new DesktopTokenStore({
    userDataDir,
    safeStorage: runtime.safeStorage,
    elloHome: options.elloHome,
  });
  const apiProxy = new DesktopApiProxy({ tokenStore });
  const managedServer = new ManagedElloServerSupervisor({
    elloHome: options.elloHome,
    platform,
    resourcesPath: options.resourcesPath,
    packageRoot: options.packageRoot,
    repoRoot: options.repoRoot,
    onLog: options.onLog,
    ...options.managedServerOptions,
  });
  const rawRuntimeVersion = runtime.app.getVersion?.();
  const resolvedAppVersion =
    options.appVersion?.trim() ||
    (typeof rawRuntimeVersion === 'string' ? rawRuntimeVersion.trim() : '') ||
    '0.1.0';
  const updateChecker = new DesktopUpdateChecker({
    currentVersion: resolvedAppVersion,
    enabled: options.enableUpdateCheck ?? false,
    onStatusChanged: (nextStatus) => {
      windowManager.sendToRenderer(
        DESKTOP_IPC_CHANNELS.eventUpdateStatus,
        nextStatus,
      );
    },
    onLog: options.onLog,
    ...options.updateCheckerOptions,
  });

  const MAX_PENDING_DEEP_LINKS = 16;
  const pendingDeepLinks: string[] = [];
  let startupReady = false;
  let rendererSubscribedDeepLinks = false;
  let observedMainWindow: ElectronBrowserWindow | null = null;

  const enqueueOrDispatchDeepLink = (rawUrl: unknown): boolean => {
    const cleanUrl = sanitizeElloProtocolUrl(rawUrl);
    if (!cleanUrl) {
      return false;
    }
    if (startupReady && windowManager.getMainWindow()) {
      windowManager.showAndFocusMainWindow();
      if (rendererSubscribedDeepLinks) {
        if (pendingDeepLinks.length > 0) {
          const queued = [...pendingDeepLinks];
          pendingDeepLinks.length = 0;
          for (const queuedUrl of queued) {
            if (queuedUrl !== cleanUrl) {
              windowManager.sendToRenderer(DESKTOP_IPC_CHANNELS.eventDeepLink, {
                url: queuedUrl,
              });
            }
          }
        }
        windowManager.sendToRenderer(DESKTOP_IPC_CHANNELS.eventDeepLink, {
          url: cleanUrl,
        });
        return true;
      }
    }
    if (!pendingDeepLinks.includes(cleanUrl)) {
      if (pendingDeepLinks.length >= MAX_PENDING_DEEP_LINKS) {
        pendingDeepLinks.shift();
      }
      pendingDeepLinks.push(cleanUrl);
    }
    return true;
  };

  for (const coldUrl of extractElloProtocolUrlsFromArgv(options.initialArgv)) {
    enqueueOrDispatchDeepLink(coldUrl);
  }

  let startupThemeSource: DesktopThemeSource | undefined;
  let currentLocale: DesktopLocale = resolveDesktopLocale(
    runtime.app.getLocale?.(),
  );
  let hostBridge: HostBridgeClient | null = null;
  let hostBridgeConnectPromise: Promise<void> | null = null;
  const autoConnectLocalBridge =
    options.autoConnectLocalHostBridge ?? Boolean(options.manageLocalServer);
  const bridgeFetchImpl = options.hostBridgeFetchImpl ?? globalThis.fetch;

  let unregisterIpc: (() => void) | null = null;
  let unsubscribeTabClosed: (() => void) | null = null;
  let trayHandle: ElectronTrayHandle | null = null;
  let disposed = false;
  let disposePromise: Promise<void> | null = null;
  let disposeFinished = false;
  const isDisposed = (): boolean => disposed;

  const ensureLocalHostBridgeConnected = (
    httpBaseUrl: string,
  ): Promise<void> => {
    if (isDisposed() || options.hostBridgeUrl || !autoConnectLocalBridge) {
      return Promise.resolve();
    }
    const bridgeUrl = buildLocalHostBridgeUrl(httpBaseUrl);
    if (!bridgeUrl) {
      return Promise.resolve();
    }
    if (hostBridge && hostBridge.endpointUrl === bridgeUrl) {
      return Promise.resolve();
    }
    if (hostBridgeConnectPromise) {
      return hostBridgeConnectPromise;
    }
    const normalizedHttpOrigin = new URL(httpBaseUrl.trim()).origin;
    hostBridgeConnectPromise = (async () => {
      const { HostBridgeClient: HostBridgeClientCtor } =
        await import('./host-bridge-client.js');
      if (isDisposed()) return;
      if (hostBridge && hostBridge.endpointUrl === bridgeUrl) {
        return;
      }
      hostBridge?.dispose();
      const client = new HostBridgeClientCtor({
        bridgeUrl,
        hostId: `desktop_${platform}`,
        displayName: 'Ello Desktop',
        ticketProvider: () =>
          requestLocalHostBridgeTicket(
            normalizedHttpOrigin,
            tokenStore,
            bridgeFetchImpl,
          ),
        lookupTabUrl: (tabId) =>
          lookupLocalBrowserTabUrl(
            normalizedHttpOrigin,
            tabId,
            tokenStore,
            bridgeFetchImpl,
          ),
        windowManager,
        cdpProxy,
        webSocketFactory: options.webSocketFactory,
        onLog: options.onLog,
      });
      hostBridge = client;
      client.connect();
    })().finally(() => {
      hostBridgeConnectPromise = null;
    });
    return hostBridgeConnectPromise;
  };

  const ensureMainWindow = async () => {
    if (!windowManager.getMainWindow()) {
      rendererSubscribedDeepLinks = false;
    }
    const backgroundColor = resolveStartupBackgroundColor(
      startupThemeSource,
      runtime.nativeTheme,
    );
    const win = await windowManager.createMainWindow({
      appUrl: options.appUrl,
      distHtmlPath: options.distHtmlPath,
      preloadPath: options.preloadPath,
      backgroundColor,
    });
    if (observedMainWindow !== win) {
      observedMainWindow = win;
      win.on('closed', () => {
        if (observedMainWindow === win) {
          observedMainWindow = null;
        }
        rendererSubscribedDeepLinks = false;
      });
    }
  };

  const handleBeforeQuit = (event: ElectronBeforeQuitEvent) => {
    if (disposeFinished) {
      return;
    }
    const allowed = quitHold.handleBeforeQuit(event);
    if (!allowed) {
      return;
    }
    windowManager.setQuitting(true);
    if (managedServer.hasOwnedProcess()) {
      event.preventDefault();
      void dispose().finally(() => {
        runtime.app.quit();
      });
      return;
    }
    void dispose();
  };

  const handleWindowAllClosed = () => {
    rendererSubscribedDeepLinks = false;
    if (platform !== 'darwin') {
      runtime.app.quit();
    }
  };

  const handleSecondInstance = (
    _event?: unknown,
    commandLine?: readonly string[],
  ) => {
    if (startupReady) {
      if (windowManager.getMainWindow()) {
        windowManager.showAndFocusMainWindow();
      } else if (!disposed) {
        void ensureMainWindow();
      }
    }
    for (const url of extractElloProtocolUrlsFromArgv(commandLine)) {
      enqueueOrDispatchDeepLink(url);
    }
  };

  const handleOpenUrl = (event: ElectronOpenUrlEvent, url: string) => {
    event.preventDefault();
    const accepted = enqueueOrDispatchDeepLink(url);
    // 冷启动未完成 app.whenReady()、本机服务启动与 IPC 注册前，绝不提前创建主窗口；
    // 已校验通过的深链保留在 pendingDeepLinks 队列中，待主窗口初始化就绪后由渲染进程消费。
    if (!startupReady || disposed || !accepted) {
      return;
    }
    if (!windowManager.getMainWindow()) {
      void ensureMainWindow();
    }
  };

  const handleActivate = () => {
    if (!startupReady || disposed) {
      return;
    }
    if (windowManager.getMainWindow()) {
      windowManager.showAndFocusMainWindow();
    } else {
      void ensureMainWindow();
    }
  };

  const start = async (): Promise<{
    cdpPort: number;
    acquiredLock: boolean;
  }> => {
    const useSingleInstance = options.enableSingleInstanceLock ?? true;
    if (useSingleInstance && runtime.app.requestSingleInstanceLock) {
      const gotLock = runtime.app.requestSingleInstanceLock();
      if (!gotLock) {
        runtime.app.quit();
        return { cdpPort: 0, acquiredLock: false };
      }
    }

    runtime.app.on('second-instance', handleSecondInstance);
    runtime.app.on('open-url', handleOpenUrl);
    await runtime.app.whenReady();

    if (
      options.enableProtocolClient &&
      typeof runtime.app.setAsDefaultProtocolClient === 'function'
    ) {
      const procWithDefaultApp = process as NodeJS.Process & {
        defaultApp?: boolean;
      };
      const entryScript = options.initialArgv?.[1] ?? process.argv[1];
      if (
        !runtime.app.isPackaged &&
        procWithDefaultApp.defaultApp &&
        entryScript
      ) {
        runtime.app.setAsDefaultProtocolClient('ello', process.execPath, [
          path.resolve(entryScript),
        ]);
      } else {
        runtime.app.setAsDefaultProtocolClient('ello');
      }
    }
    // 安装应用菜单（移除默认缩放快捷键，注册 History 前进/后退并通过 IPC 转发至主渲染进程）。
    runtime.configureApplicationMenu?.({
      onNavHistory: (direction) => {
        const fromBrowserView = windowManager.hasFocusedBrowserTab();
        windowManager.sendToRenderer(DESKTOP_IPC_CHANNELS.eventNavHistory, {
          direction,
          ...(fromBrowserView ? { fromBrowserView: true } : {}),
        });
      },
    });
    // 必须在 ensureStarted() 之前注册 before-quit，确保托管子进程在 /healthz 就绪前的启动窗口期退出也能被优雅回收。
    runtime.app.on('before-quit', handleBeforeQuit);

    startupThemeSource = readPersistedThemeSource(userDataDir);
    if (startupThemeSource && runtime.nativeTheme) {
      runtime.nativeTheme.themeSource = startupThemeSource;
    }
    currentLocale =
      readPersistedLocale(userDataDir) ??
      resolveDesktopLocale(runtime.app.getLocale?.());
    windowManager.setLocale(currentLocale);

    if (options.manageLocalServer && !isDisposed()) {
      await managedServer.ensureStarted();
    }
    if (isDisposed()) {
      return { cdpPort: 0, acquiredLock: true };
    }

    const { port } = await cdpProxy.start();
    if (isDisposed()) {
      return { cdpPort: 0, acquiredLock: true };
    }

    unsubscribeTabClosed = windowManager.onTabClosed((browserTabId) => {
      cdpProxy.disconnectTab(browserTabId);
    });

    unregisterIpc = registerDesktopIpcHandlers({
      ipcMain: runtime.ipcMain,
      app: runtime.app,
      shell: runtime.shell,
      windowManager,
      cdpProxy,
      keepAwake,
      quitHold,
      tokenStore,
      apiProxy,
      systemPreferences: runtime.systemPreferences,
      nativeTheme: runtime.nativeTheme,
      onThemeSourceChanged: (nextTheme) => {
        startupThemeSource = nextTheme;
        persistThemeSource(userDataDir, nextTheme);
      },
      onLocaleChanged: (nextLocale) => {
        currentLocale = nextLocale;
        persistLocale(userDataDir, nextLocale);
        trayHandle?.setLocale?.(nextLocale);
      },
      onUnreadBadgeChanged: (badge) => {
        trayHandle?.setToolTip?.(badge.windowTitle);
      },
      getUpdateStatus: () => updateChecker.getStatus(),
      checkForUpdates: () => updateChecker.checkNow(),
      consumePendingDeepLinks: () => {
        rendererSubscribedDeepLinks = true;
        if (pendingDeepLinks.length === 0) {
          return [];
        }
        const drained = [...pendingDeepLinks];
        pendingDeepLinks.length = 0;
        return drained;
      },
      onLocalServerConnected: (baseUrl) => {
        void ensureLocalHostBridgeConnected(baseUrl).catch(() => undefined);
      },
      showNotification: runtime.showNotification
        ? (notifyOpts) => {
            runtime.showNotification?.(notifyOpts);
          }
        : undefined,
      onLog: options.onLog,
      execRunner: options.execRunner,
      platform,
      elloHome: options.elloHome,
    });

    runtime.app.on('window-all-closed', handleWindowAllClosed);
    runtime.app.on('activate', handleActivate);

    if (options.enableTray !== false && runtime.createTray) {
      trayHandle = runtime.createTray({
        locale: currentLocale,
        onShow: () => {
          if (!startupReady || disposed) {
            return;
          }
          if (windowManager.getMainWindow()) {
            windowManager.showAndFocusMainWindow();
          } else {
            void ensureMainWindow();
          }
        },
        onQuit: () => {
          quitHold.confirmQuit();
          windowManager.setQuitting(true);
          runtime.app.quit();
        },
      });
    }

    startupReady = true;
    await ensureMainWindow();

    // 显式配置了远端宿主桥接地址时按需连接；否则若本机 ello-server 已就绪，自动建立桌面 HostBridgeClient 连接实现同屏浏览器联动。
    if (options.hostBridgeUrl && !isDisposed()) {
      const { HostBridgeClient: HostBridgeClientCtor } =
        await import('./host-bridge-client.js');
      if (!isDisposed()) {
        hostBridge = new HostBridgeClientCtor({
          bridgeUrl: options.hostBridgeUrl,
          ticket: options.hostBridgeTicket,
          windowManager,
          cdpProxy,
          webSocketFactory: options.webSocketFactory,
          onLog: options.onLog,
        });
        hostBridge.connect();
      }
    } else if (autoConnectLocalBridge && !isDisposed()) {
      const srv = managedServer.getStatus();
      const discoveredUrl =
        srv.mode === 'managed' || srv.mode === 'external'
          ? srv.url
          : (tokenStore.readLocalServerDiscovery()?.url ?? null);
      if (discoveredUrl) {
        await ensureLocalHostBridgeConnected(discoveredUrl);
      }
    }

    if (options.prewarmBrowserPool && !isDisposed()) {
      void windowManager.prewarmPool().catch(() => undefined);
    }

    if (!isDisposed()) {
      updateChecker.scheduleStartupCheck();
    }

    return { cdpPort: port, acquiredLock: true };
  };

  const dispose = (): Promise<void> => {
    if (disposePromise) {
      return disposePromise;
    }
    disposed = true;
    startupReady = false;
    rendererSubscribedDeepLinks = false;
    observedMainWindow = null;
    pendingDeepLinks.length = 0;
    disposePromise = (async () => {
      windowManager.setQuitting(true);

      runtime.app.removeListener('before-quit', handleBeforeQuit);
      runtime.app.removeListener('window-all-closed', handleWindowAllClosed);
      runtime.app.removeListener('second-instance', handleSecondInstance);
      runtime.app.removeListener('open-url', handleOpenUrl);
      runtime.app.removeListener('activate', handleActivate);

      updateChecker.dispose();

      trayHandle?.destroy();
      trayHandle = null;

      hostBridge?.dispose();
      hostBridge = null;
      apiProxy.dispose();
      unregisterIpc?.();
      unregisterIpc = null;
      unsubscribeTabClosed?.();
      unsubscribeTabClosed = null;

      keepAwake.dispose();
      windowManager.disposeAllTabs();
      await cdpProxy.close();
      await managedServer.stop();
      disposeFinished = true;
    })();
    return disposePromise;
  };

  return {
    windowManager,
    cdpProxy,
    keepAwake,
    quitHold,
    tokenStore,
    apiProxy,
    managedServer,
    updateChecker,
    get hostBridge() {
      return hostBridge;
    },
    start,
    dispose,
  };
}
