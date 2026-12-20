import {
  existsSync,
  lstatSync,
  mkdirSync,
  readFileSync,
  renameSync,
  writeFileSync,
} from 'node:fs';
import { homedir } from 'node:os';
import path from 'node:path';

import type { DesktopThemeSource } from '@ello/desktop-contract';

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
  resolveStartupBackgroundColor,
  type ElectronBeforeQuitEvent,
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
import { DesktopTokenStore } from './token-store.js';
import { WindowManager } from './window-manager.js';

export interface ElloDesktopAppOptions {
  appUrl?: string;
  distHtmlPath?: string;
  preloadPath?: string;
  elloHome?: string;
  hostBridgeUrl?: string;
  hostBridgeTicket?: string;
  enableTray?: boolean;
  enableSingleInstanceLock?: boolean;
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
  readonly hostBridge: HostBridgeClient | null;
  start(): Promise<{ cdpPort: number; acquiredLock: boolean }>;
  dispose(): Promise<void>;
}

const WINDOW_THEME_CACHE_FILENAME = 'window-theme.json';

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

function persistThemeSource(
  userDataDir: string,
  themeSource: DesktopThemeSource,
): void {
  try {
    if (existsSync(userDataDir)) {
      const dirStat = lstatSync(userDataDir);
      if (dirStat.isSymbolicLink() || !dirStat.isDirectory()) return;
    } else {
      mkdirSync(userDataDir, { recursive: true, mode: 0o700 });
    }
    const targetPath = path.join(userDataDir, WINDOW_THEME_CACHE_FILENAME);
    if (existsSync(targetPath) && lstatSync(targetPath).isSymbolicLink()) {
      return;
    }
    const tmpPath = `${targetPath}.tmp-${String(process.pid)}-${String(Date.now())}`;
    writeFileSync(tmpPath, `${JSON.stringify({ themeSource })}\n`, {
      mode: 0o600,
    });
    renameSync(tmpPath, targetPath);
  } catch {
    // 主题缓存落盘失败不影响主流程。
  }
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

  let startupThemeSource: DesktopThemeSource | undefined;
  let hostBridge: HostBridgeClient | null = null;

  let unregisterIpc: (() => void) | null = null;
  let unsubscribeTabClosed: (() => void) | null = null;
  let trayHandle: ElectronTrayHandle | null = null;
  let disposed = false;
  let disposePromise: Promise<void> | null = null;
  let disposeFinished = false;
  const isDisposed = (): boolean => disposed;

  const ensureMainWindow = async () => {
    const backgroundColor = resolveStartupBackgroundColor(
      startupThemeSource,
      runtime.nativeTheme,
    );
    await windowManager.createMainWindow({
      appUrl: options.appUrl,
      distHtmlPath: options.distHtmlPath,
      preloadPath: options.preloadPath,
      backgroundColor,
    });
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
    if (platform !== 'darwin') {
      runtime.app.quit();
    }
  };

  const handleSecondInstance = () => {
    windowManager.showAndFocusMainWindow();
  };

  const handleActivate = () => {
    if (windowManager.getMainWindow()) {
      windowManager.showAndFocusMainWindow();
    } else if (!disposed) {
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
    await runtime.app.whenReady();
    // 必须在 ensureStarted() 之前注册 before-quit，确保托管子进程在 /healthz 就绪前的启动窗口期退出也能被优雅回收。
    runtime.app.on('before-quit', handleBeforeQuit);

    startupThemeSource = readPersistedThemeSource(userDataDir);
    if (startupThemeSource && runtime.nativeTheme) {
      runtime.nativeTheme.themeSource = startupThemeSource;
    }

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
      onUnreadBadgeChanged: (badge) => {
        trayHandle?.setToolTip?.(badge.windowTitle);
      },
      getLocalServerStatus: () => {
        const srv = managedServer.getStatus();
        if (srv.mode === 'managed') {
          return { url: srv.url, managedPid: srv.pid };
        }
        if (srv.mode === 'external') {
          return { url: srv.url, managedPid: null };
        }
        const discovered = tokenStore.readLocalServerDiscovery();
        return { url: discovered?.url ?? null, managedPid: null };
      },
      showNotification: runtime.showNotification
        ? (notifyOpts) => {
            runtime.showNotification?.(notifyOpts);
          }
        : undefined,
      onLog: options.onLog,
      execRunner: options.execRunner,
      platform,
    });

    runtime.app.on('window-all-closed', handleWindowAllClosed);
    runtime.app.on('activate', handleActivate);

    if (options.enableTray !== false && runtime.createTray) {
      trayHandle = runtime.createTray({
        onShow: () => {
          if (windowManager.getMainWindow()) {
            windowManager.showAndFocusMainWindow();
          } else if (!disposed) {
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

    await ensureMainWindow();

    // 仅在配置了远端宿主桥接地址时按需懒加载 `HostBridgeClient`（17.5 KB），减轻本地冷启动解析开销。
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
        });
        hostBridge.connect();
      }
    }

    if (options.prewarmBrowserPool && !isDisposed()) {
      void windowManager.prewarmPool().catch(() => undefined);
    }

    return { cdpPort: port, acquiredLock: true };
  };

  const dispose = (): Promise<void> => {
    if (disposePromise) {
      return disposePromise;
    }
    disposed = true;
    disposePromise = (async () => {
      windowManager.setQuitting(true);

      runtime.app.removeListener('before-quit', handleBeforeQuit);
      runtime.app.removeListener('window-all-closed', handleWindowAllClosed);
      runtime.app.removeListener('second-instance', handleSecondInstance);
      runtime.app.removeListener('activate', handleActivate);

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
    get hostBridge() {
      return hostBridge;
    },
    start,
    dispose,
  };
}
