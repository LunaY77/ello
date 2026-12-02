import { createRequire } from 'node:module';

/** 屏幕逻辑像素矩形，用于同步 `WebContentsView` 布局边界。 */
export interface ElectronRectangle {
  x: number;
  y: number;
  width: number;
  height: number;
}

/** Electron `webContents.debugger` 最小受控接口。 */
export interface ElectronDebugger {
  isAttached(): boolean;
  attach(protocolVersion?: string): void;
  detach(): void;
  sendCommand(
    method: string,
    commandParams?: Record<string, unknown>,
  ): Promise<unknown>;
  on(
    event: 'message',
    listener: (
      event: unknown,
      method: string,
      params: Record<string, unknown>,
    ) => void,
  ): void;
  on(event: 'detach', listener: (event: unknown, reason: string) => void): void;
  removeListener(
    event: 'message',
    listener: (
      event: unknown,
      method: string,
      params: Record<string, unknown>,
    ) => void,
  ): void;
  removeListener(
    event: 'detach',
    listener: (event: unknown, reason: string) => void,
  ): void;
}

/** Electron `WebContents` 最小受控接口。 */
export interface ElectronWebContents {
  readonly id: number;
  readonly debugger: ElectronDebugger;
  readonly navigationHistory?: {
    canGoBack(): boolean;
    canGoForward(): boolean;
    goBack(): void;
    goForward(): void;
  };
  loadURL(url: string): Promise<void>;
  reload(): void;
  stop(): void;
  getURL(): string;
  getTitle(): string;
  canGoBack?(): boolean;
  canGoForward?(): boolean;
  goBack?(): void;
  goForward?(): void;
  openDevTools(options?: { mode?: 'detach' | 'right' | 'bottom' }): void;
  closeDevTools(): void;
  isDevToolsOpened(): boolean;
  isDestroyed(): boolean;
  destroy?(): void;
  send(channel: string, ...args: unknown[]): void;
  on(event: string, listener: (...args: unknown[]) => void): void;
  removeListener(event: string, listener: (...args: unknown[]) => void): void;
}

/** Electron 30+ `WebContentsView` 最小受控接口。 */
export interface ElectronWebContentsView {
  readonly webContents: ElectronWebContents;
  setBounds(bounds: ElectronRectangle): void;
  getBounds(): ElectronRectangle;
  setVisible?(visible: boolean): void;
}

/** Electron 30+ `BrowserWindow.contentView` 容器接口。 */
export interface ElectronContentView {
  addChildView(view: ElectronWebContentsView, index?: number): void;
  removeChildView(view: ElectronWebContentsView): void;
}

/** Electron `BrowserWindow` 最小受控接口。 */
export interface ElectronBrowserWindow {
  readonly webContents: ElectronWebContents;
  readonly contentView: ElectronContentView;
  loadURL(url: string): Promise<void>;
  isDestroyed(): boolean;
  close(): void;
  on(event: string, listener: (...args: unknown[]) => void): void;
}

/** Electron `Session` 最小受控接口。 */
export interface ElectronSession {
  readonly partition?: string;
}

/** Electron `ipcMain` 最小受控接口。 */
export interface ElectronIpcMain {
  handle(
    channel: string,
    listener: (event: unknown, ...args: unknown[]) => unknown,
  ): void;
  removeHandler(channel: string): void;
}

/** Electron `ipcRenderer` 最小受控接口（仅限 Preload 使用）。 */
export interface ElectronIpcRenderer {
  invoke(channel: string, ...args: unknown[]): Promise<unknown>;
  on(
    channel: string,
    listener: (event: unknown, ...args: unknown[]) => void,
  ): void;
  removeListener(
    channel: string,
    listener: (event: unknown, ...args: unknown[]) => void,
  ): void;
}

/** Electron `contextBridge` 最小受控接口。 */
export interface ElectronContextBridge {
  exposeInMainWorld(apiKey: string, api: unknown): void;
}

/** Electron `powerSaveBlocker` 最小受控接口。 */
export interface ElectronPowerSaveBlocker {
  start(type: 'prevent-app-suspension' | 'prevent-display-sleep'): number;
  stop(id: number): void;
  isStarted(id: number): boolean;
}

/** Electron `shell` 最小受控接口。 */
export interface ElectronShell {
  showItemInFolder(fullPath: string): void;
  openExternal(url: string): Promise<void>;
}

/** Electron `before-quit` 事件接口。 */
export interface ElectronBeforeQuitEvent {
  preventDefault(): void;
}

/** Electron `app` 最小受控接口。 */
export interface ElectronApp {
  whenReady(): Promise<void>;
  quit(): void;
  on(
    event: 'before-quit',
    listener: (event: ElectronBeforeQuitEvent) => void,
  ): void;
  on(event: 'window-all-closed', listener: () => void): void;
  removeListener(
    event: 'before-quit',
    listener: (event: ElectronBeforeQuitEvent) => void,
  ): void;
  removeListener(event: 'window-all-closed', listener: () => void): void;
}

/** Electron 30+ 主进程运行时依赖集合（支持单测完整注入）。 */
export interface ElectronRuntime {
  app: ElectronApp;
  ipcMain: ElectronIpcMain;
  powerSaveBlocker: ElectronPowerSaveBlocker;
  shell: ElectronShell;
  session: {
    fromPartition(partition: string): ElectronSession;
  };
  createBrowserWindow(options: {
    width: number;
    height: number;
    preloadPath?: string;
  }): ElectronBrowserWindow;
  createWebContentsView(options: {
    session: ElectronSession;
  }): ElectronWebContentsView;
}

interface RawElectronModule {
  app: ElectronApp;
  ipcMain: ElectronIpcMain;
  powerSaveBlocker: ElectronPowerSaveBlocker;
  shell: ElectronShell;
  session: {
    fromPartition(partition: string): ElectronSession;
  };
  BrowserWindow: new (
    options: Record<string, unknown>,
  ) => ElectronBrowserWindow;
  WebContentsView: new (
    options: Record<string, unknown>,
  ) => ElectronWebContentsView;
}

/** 在真实 Electron 主进程中按需加载运行时；纯 Node 环境调用时给出明确错误。 */
export function loadElectronRuntime(): ElectronRuntime {
  const req = createRequire(import.meta.url);
  const loaded: unknown = req('electron');
  if (
    !loaded ||
    typeof loaded !== 'object' ||
    !('BrowserWindow' in loaded) ||
    !('WebContentsView' in loaded) ||
    typeof loaded.BrowserWindow !== 'function' ||
    typeof loaded.WebContentsView !== 'function'
  ) {
    throw new Error(
      'Electron 30+ runtime (with WebContentsView) is required to start the desktop shell',
    );
  }
  const mod = loaded as RawElectronModule;

  return {
    app: mod.app,
    ipcMain: mod.ipcMain,
    powerSaveBlocker: mod.powerSaveBlocker,
    shell: mod.shell,
    session: mod.session,
    createBrowserWindow: ({ width, height, preloadPath }) =>
      new mod.BrowserWindow({
        width,
        height,
        show: true,
        webPreferences: {
          contextIsolation: true,
          nodeIntegration: false,
          sandbox: true,
          preload: preloadPath,
        },
      }),
    createWebContentsView: ({ session }) =>
      new mod.WebContentsView({
        webPreferences: {
          session,
          contextIsolation: true,
          nodeIntegration: false,
          sandbox: true,
        },
      }),
  };
}
