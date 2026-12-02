import { CdpWsProxy } from './cdp-proxy.js';
import {
  DESKTOP_IPC_CHANNELS,
  KeepAwakeController,
  QuitHoldGuard,
  registerDesktopIpcHandlers,
  type ExecFileRunner,
} from './desktop-ipc.js';
import {
  loadElectronRuntime,
  type ElectronBeforeQuitEvent,
  type ElectronRuntime,
} from './electron-types.js';
import {
  HostBridgeClient,
  type WebSocketFactory,
} from './host-bridge-client.js';
import { WindowManager } from './window-manager.js';

export interface ElloDesktopAppOptions {
  appUrl: string;
  preloadPath?: string;
  hostBridgeUrl?: string;
  hostBridgeTicket?: string;
  runtime?: ElectronRuntime;
  execRunner?: ExecFileRunner;
  webSocketFactory?: WebSocketFactory;
}

export interface ElloDesktopAppHandle {
  readonly windowManager: WindowManager;
  readonly cdpProxy: CdpWsProxy;
  readonly keepAwake: KeepAwakeController;
  readonly quitHold: QuitHoldGuard;
  readonly hostBridge: HostBridgeClient | null;
  start(): Promise<{ cdpPort: number }>;
  dispose(): Promise<void>;
}

/**
 * 组装并启动 Ello Electron 30+ 桌面壳层：主窗口、`WebContentsView` 标签池、
 * 256-bit 令牌认证 `CdpWsProxy`、受控桌面 IPC 与 `WS /v1/hosts/bridge` 宿主桥接。
 */
export function createElloDesktopApp(
  options: ElloDesktopAppOptions,
): ElloDesktopAppHandle {
  const runtime = options.runtime ?? loadElectronRuntime();
  const windowManager = new WindowManager(runtime);
  const cdpProxy = new CdpWsProxy(windowManager);
  const keepAwake = new KeepAwakeController(runtime.powerSaveBlocker);
  const quitHold = new QuitHoldGuard({
    onPrompt: (remainingMs) => {
      windowManager.sendToRenderer(DESKTOP_IPC_CHANNELS.eventQuitHoldPrompt, {
        remainingMs,
      });
    },
  });

  const hostBridge = options.hostBridgeUrl
    ? new HostBridgeClient({
        bridgeUrl: options.hostBridgeUrl,
        ticket: options.hostBridgeTicket,
        windowManager,
        cdpProxy,
        webSocketFactory: options.webSocketFactory,
      })
    : null;

  let unregisterIpc: (() => void) | null = null;
  let unsubscribeTabClosed: (() => void) | null = null;
  let disposed = false;

  const handleBeforeQuit = (event: ElectronBeforeQuitEvent) => {
    const allowed = quitHold.handleBeforeQuit(event);
    if (allowed) {
      void dispose();
    }
  };

  const handleWindowAllClosed = () => {
    if (process.platform !== 'darwin') {
      runtime.app.quit();
    }
  };

  const start = async (): Promise<{ cdpPort: number }> => {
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
      execRunner: options.execRunner,
    });

    runtime.app.on('before-quit', handleBeforeQuit);
    runtime.app.on('window-all-closed', handleWindowAllClosed);

    await windowManager.createMainWindow({
      appUrl: options.appUrl,
      preloadPath: options.preloadPath,
    });

    hostBridge?.connect();
    return { cdpPort: port };
  };

  const dispose = async (): Promise<void> => {
    if (disposed) return;
    disposed = true;

    runtime.app.removeListener('before-quit', handleBeforeQuit);
    runtime.app.removeListener('window-all-closed', handleWindowAllClosed);

    hostBridge?.dispose();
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
    hostBridge,
    start,
    dispose,
  };
}
