import { homedir } from 'node:os';
import path from 'node:path';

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
  type ElectronBeforeQuitEvent,
  type ElectronRuntime,
  type ElectronTrayHandle,
} from './electron-types.js';
import type {
  HostBridgeClient,
  WebSocketFactory,
} from './host-bridge-client.js';
import { DesktopTokenStore } from './token-store.js';
import { WindowManager } from './window-manager.js';

export interface ElloDesktopAppOptions {
  appUrl?: string;
  distHtmlPath?: string;
  preloadPath?: string;
  hostBridgeUrl?: string;
  hostBridgeTicket?: string;
  enableTray?: boolean;
  enableSingleInstanceLock?: boolean;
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
  readonly hostBridge: HostBridgeClient | null;
  start(): Promise<{ cdpPort: number; acquiredLock: boolean }>;
  dispose(): Promise<void>;
}

/**
 * 组装并启动 Ello Electron 桌面壳层：主窗口、`WebContentsView` 标签池、
 * 256-bit 令牌认证 `CdpWsProxy`、受控 Token/HTTP/SSE 代理、桌面 IPC 与 `WS /v1/hosts/bridge` 宿主桥接。
 */
export function createElloDesktopApp(
  options: ElloDesktopAppOptions,
): ElloDesktopAppHandle {
  const runtime = options.runtime ?? loadElectronRuntime();
  const platform = options.platform ?? process.platform;
  const windowManager = new WindowManager(runtime, {
    platform,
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
  });
  const apiProxy = new DesktopApiProxy({ tokenStore });

  let hostBridge: HostBridgeClient | null = null;

  let unregisterIpc: (() => void) | null = null;
  let unsubscribeTabClosed: (() => void) | null = null;
  let trayHandle: ElectronTrayHandle | null = null;
  let disposed = false;
  const isDisposed = (): boolean => disposed;

  const ensureMainWindow = async () => {
    await windowManager.createMainWindow({
      appUrl: options.appUrl,
      distHtmlPath: options.distHtmlPath,
      preloadPath: options.preloadPath,
    });
  };

  const handleBeforeQuit = (event: ElectronBeforeQuitEvent) => {
    const allowed = quitHold.handleBeforeQuit(event);
    if (allowed) {
      windowManager.setQuitting(true);
      void dispose();
    }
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
    const { port } = await cdpProxy.start();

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
      showNotification: runtime.showNotification
        ? (notifyOpts) => {
            runtime.showNotification?.(notifyOpts);
          }
        : undefined,
      onLog: options.onLog,
      execRunner: options.execRunner,
      platform,
    });

    runtime.app.on('before-quit', handleBeforeQuit);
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

  const dispose = async (): Promise<void> => {
    if (disposed) return;
    disposed = true;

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
  };

  return {
    windowManager,
    cdpProxy,
    keepAwake,
    quitHold,
    tokenStore,
    apiProxy,
    get hostBridge() {
      return hostBridge;
    },
    start,
    dispose,
  };
}
