import { createRequire } from 'node:module';

import type {
  DesktopLocale,
  DesktopNavHistoryDirection,
} from '@ello/desktop-contract';

import {
  createElloTrayNativeImage,
  type MinimalNativeImageFactory,
} from './tray-icon.js';

export type { DesktopLocale };

/** 暗色与亮色主题对应的首帧窗口背景色，消除冷启动与调整窗口尺寸时的白屏闪烁。 */
export const DARK_WINDOW_BACKGROUND_COLOR = '#0a0a0b';
export const LIGHT_WINDOW_BACKGROUND_COLOR = '#ffffff';

/** `TopBar` 与 `AppSidebar` 顶部拖拽安全带高度（px）。 */
export const MAC_TOPBAR_HEIGHT_PX = 44;

/** 收起态左侧栏宽度（px），右侧紧接 `TopBar` 内 `x = 76px` 起的 `ToggleSidebarButton`。 */
export const MAC_COLLAPSED_SIDEBAR_WIDTH_PX = 72;

/**
 * macOS AppKit `NSWindow.standardWindowButton` 单个红绿灯按钮帧高度（px）：
 * `NSWindowCloseButton.frame` 为 `14×16pt`（内含 `12pt` 圆形图标，上下各 `2pt` 帧留白），
 * Electron `WindowButtonsProxy` 会将原生 `titleBarContainer` 高度设为 `buttonHeight + 2 * y`。
 */
export const MAC_TRAFFIC_LIGHT_BUTTON_FRAME_HEIGHT_PX = 16;

/** macOS 原生红绿灯 3 颗 `NSButton` 帧总宽（`14 + 6 + 14 + 6 + 14 = 54pt`，视觉圆点跨度 `52pt`）。 */
export const MAC_TRAFFIC_LIGHT_CLUSTER_WIDTH_PX = 54;

/**
 * macOS `hiddenInset` 标题栏红绿灯坐标（适配 `44px` 顶栏与 `72px` 收起态侧栏）：
 * - `y = (44 - 16) / 2 = 14`：原生 `titleBarContainer` 精准贴合 `44px`（`16 + 2 * 14`），
 *   `NSButton` 落位于 `y: 14..30px`，内部 `12px` 圆形图标落位于 `y: 16..28px`，严格居中对齐 `y = 22px`；
 * - `x = 12`：三颗按钮帧落位于 `x: 12..66px`（`< 72px` 收起态侧栏右界），与 `x = 76px` 起的 `ToggleSidebarButton` 零碰撞。
 */
export const MAC_TRAFFIC_LIGHT_POSITION: Readonly<{ x: number; y: number }> =
  Object.freeze({
    x: 12,
    y: (MAC_TOPBAR_HEIGHT_PX - MAC_TRAFFIC_LIGHT_BUTTON_FRAME_HEIGHT_PX) / 2,
  });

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
    clear?(): void;
  };
  loadURL(url: string): Promise<void>;
  reload(): void;
  stop(): void;
  getURL(): string;
  getTitle(): string;
  getUserAgent?(): string;
  setUserAgent?(userAgent: string): void;
  getZoomFactor?(): number;
  setZoomFactor?(factor: number): void;
  setVisualZoomLevelLimits?(
    minimumLevel: number,
    maximumLevel: number,
  ): Promise<void>;
  isLoading?(): boolean;
  isLoadingMainFrame?(): boolean;
  isFocused?(): boolean;
  canGoBack?(): boolean;
  canGoForward?(): boolean;
  goBack?(): void;
  goForward?(): void;
  openDevTools(options?: { mode?: 'detach' | 'right' | 'bottom' }): void;
  closeDevTools(): void;
  isDevToolsOpened(): boolean;
  isDestroyed(): boolean;
  isCrashed?(): boolean;
  close?(): void;
  destroy?(): void;
  setWindowOpenHandler?(
    handler: (details: { url: string }) => { action: 'allow' | 'deny' },
  ): void;
  capturePage?(rect?: ElectronRectangle): Promise<{
    toPNG(): Buffer;
    toJPEG?(quality: number): Buffer;
    isEmpty?(): boolean;
    getSize?(): { width: number; height: number };
  }>;
  executeJavaScript?(code: string, userGesture?: boolean): Promise<unknown>;
  downloadURL?(url: string): void;
  send(channel: string, ...args: unknown[]): void;
  on(event: string, listener: (...args: unknown[]) => void): void;
  removeListener(event: string, listener: (...args: unknown[]) => void): void;
  removeAllListeners?(event?: string): void;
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

/** Electron 窗口 `close` 事件接口。 */
export interface ElectronWindowCloseEvent {
  preventDefault(): void;
}

/** Electron `BrowserWindow` 最小受控接口。 */
export interface ElectronBrowserWindow {
  readonly webContents: ElectronWebContents;
  readonly contentView: ElectronContentView;
  loadURL(url: string): Promise<void>;
  loadFile?(filePath: string): Promise<void>;
  setBackgroundColor?(backgroundColor: string): void;
  setTitle?(title: string): void;
  getTitle?(): string;
  show?(): void;
  hide?(): void;
  focus?(): void;
  isMinimized?(): boolean;
  minimize?(): void;
  isMaximized?(): boolean;
  maximize?(): void;
  unmaximize?(): void;
  restore?(): void;
  isVisible?(): boolean;
  isDestroyed(): boolean;
  close(): void;
  on(event: string, listener: (...args: unknown[]) => void): void;
}

/** Electron `protocol` 最小受控接口。 */
export interface ElectronProtocol {
  handle(
    scheme: string,
    handler: (request: Request) => Promise<Response> | Response,
  ): void;
  unhandle?(scheme: string): void;
  registerSchemesAsPrivileged?(
    schemes: Array<{
      scheme: string;
      privileges?: Record<string, boolean>;
    }>,
  ): void;
}

/** Electron `session.webRequest.onBeforeRequest` 请求详情子集。 */
export interface ElectronBeforeRequestDetails {
  readonly url: string;
  readonly resourceType?: string;
  readonly webContentsId?: number;
}

/** Electron `session.webRequest` 最小受控接口（用于拦截非法 `file://` 请求与本地 XHR）。 */
export interface ElectronWebRequest {
  onBeforeRequest(
    filter: { urls: string[] },
    listener:
      | ((
          details: ElectronBeforeRequestDetails,
          callback: (response: { cancel?: boolean }) => void,
        ) => void)
      | null,
  ): void;
}

/** Electron `session.on('will-download')` 下载条目最小受控接口。 */
export interface ElectronDownloadItem {
  getFilename?(): string;
  getTotalBytes?(): number;
  getURL?(): string;
  cancel?(): void;
  pause?(): void;
  resume?(): void;
  isPaused?(): boolean;
  once?(event: 'done', listener: (event: unknown, state: string) => void): void;
}

/** Electron `Session` 最小受控接口。 */
export interface ElectronSession {
  readonly partition?: string;
  readonly protocol?: ElectronProtocol;
  readonly webRequest?: ElectronWebRequest;
  on?(
    event: 'will-download',
    listener: (
      event: unknown,
      item: ElectronDownloadItem,
      webContents: ElectronWebContents,
    ) => void,
  ): void;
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

/** Electron `webFrame` 最小受控接口（仅限 Preload 使用）。 */
export interface ElectronWebFrame {
  setZoomFactor(factor: number): void;
  getZoomFactor?(): number;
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

/** Electron `safeStorage` 最小受控接口。 */
export interface ElectronSafeStorage {
  isEncryptionAvailable(): boolean;
  encryptString(plainText: string): Buffer;
  decryptString(encrypted: Buffer): string;
}

/** Electron 系统托盘最小受控接口。 */
export interface ElectronTrayHandle {
  setToolTip?(tooltip: string): void;
  setLocale?(locale: DesktopLocale): void;
  destroy(): void;
}

/** Electron `nativeTheme` 最小受控接口。 */
export interface ElectronNativeTheme {
  themeSource: 'system' | 'light' | 'dark';
  readonly shouldUseDarkColors: boolean;
}

/** Electron macOS `app.dock` 最小受控接口。 */
export interface ElectronDock {
  setBadge?(text: string): void;
  getBadge?(): string;
  show?(): Promise<void> | void;
}

/** Electron `before-quit` 事件接口。 */
export interface ElectronBeforeQuitEvent {
  preventDefault(): void;
}

/** Electron `open-url` 事件接口（macOS 自定义协议唤起）。 */
export interface ElectronOpenUrlEvent {
  preventDefault(): void;
}

/** Electron `app` 最小受控接口。 */
export interface ElectronApp {
  readonly isPackaged?: boolean;
  whenReady(): Promise<void>;
  quit(): void;
  getVersion?(): string;
  getLocale?(): string;
  focus?(options?: { steal?: boolean }): void;
  setBadgeCount?(count?: number): boolean;
  dock?: ElectronDock;
  requestSingleInstanceLock?(): boolean;
  setAsDefaultProtocolClient?(
    protocol: string,
    path?: string,
    args?: readonly string[],
  ): boolean;
  getPath?(name: 'userData' | 'home'): string;
  on(
    event: 'before-quit',
    listener: (event: ElectronBeforeQuitEvent) => void,
  ): void;
  on(
    event: 'open-url',
    listener: (event: ElectronOpenUrlEvent, url: string) => void,
  ): void;
  on(
    event: 'second-instance',
    listener: (
      event?: unknown,
      commandLine?: readonly string[],
      workingDirectory?: string,
    ) => void,
  ): void;
  on(event: 'window-all-closed' | 'activate', listener: () => void): void;
  removeListener(
    event: 'before-quit',
    listener: (event: ElectronBeforeQuitEvent) => void,
  ): void;
  removeListener(
    event: 'open-url',
    listener: (event: ElectronOpenUrlEvent, url: string) => void,
  ): void;
  removeListener(
    event: 'second-instance',
    listener: (
      event?: unknown,
      commandLine?: readonly string[],
      workingDirectory?: string,
    ) => void,
  ): void;
  removeListener(
    event: 'window-all-closed' | 'activate',
    listener: () => void,
  ): void;
}

/** Electron `systemPreferences` 最小受控接口（用于读取 macOS 标题栏双击偏好）。 */
export interface ElectronSystemPreferences {
  getUserDefault?(key: string, type: 'string'): string;
}

/** Electron 30+ 主进程运行时依赖集合（支持单测完整注入）。 */
export interface ElectronRuntime {
  app: ElectronApp;
  ipcMain: ElectronIpcMain;
  powerSaveBlocker: ElectronPowerSaveBlocker;
  shell: ElectronShell;
  safeStorage?: ElectronSafeStorage;
  systemPreferences?: ElectronSystemPreferences;
  nativeTheme?: ElectronNativeTheme;
  protocol?: ElectronProtocol;
  session: {
    fromPartition(partition: string): ElectronSession;
  };
  createBrowserWindow(options: {
    width: number;
    height: number;
    minWidth?: number;
    minHeight?: number;
    backgroundColor?: string;
    preloadPath?: string;
    platform?: NodeJS.Platform;
  }): ElectronBrowserWindow;
  createWebContentsView(options: {
    session: ElectronSession;
  }): ElectronWebContentsView;
  createTray?(options: {
    locale?: DesktopLocale;
    onShow: () => void;
    onQuit: () => void;
  }): ElectronTrayHandle | null;
  /**
   * 安装应用菜单（移除默认 `zoomIn` / `zoomOut` / `resetZoom` 快捷键，并注册 `History` 前进/后退菜单项），
   * 避免原生缩放快捷键与字号系统冲突，同时确保嵌套 `WebContentsView` 聚焦时仍可触发前进/后退导航。
   */
  configureApplicationMenu?(options?: ElloApplicationMenuOptions): void;
  showNotification?(options: {
    id: number;
    title: string;
    body: string;
    onClick: (id: number) => void;
  }): void;
}

interface RawElectronModule {
  app: ElectronApp;
  ipcMain: ElectronIpcMain;
  powerSaveBlocker: ElectronPowerSaveBlocker;
  shell: ElectronShell;
  safeStorage?: ElectronSafeStorage;
  systemPreferences?: ElectronSystemPreferences;
  nativeTheme?: ElectronNativeTheme;
  protocol?: ElectronProtocol;
  session: {
    fromPartition(partition: string): ElectronSession;
  };
  BrowserWindow: new (
    options: Record<string, unknown>,
  ) => ElectronBrowserWindow;
  WebContentsView: new (
    options: Record<string, unknown>,
  ) => ElectronWebContentsView;
  Menu?: {
    buildFromTemplate(template: Record<string, unknown>[]): unknown;
    setApplicationMenu?(menu: unknown): void;
  };
  Tray?: new (image: unknown) => {
    setToolTip(tip: string): void;
    setContextMenu(menu: unknown): void;
    on(event: string, listener: () => void): void;
    destroy(): void;
  };
  Notification?: (new (options: { title: string; body: string }) => {
    show(): void;
    on(event: string, listener: () => void): void;
  }) & {
    isSupported(): boolean;
  };
  nativeImage?: MinimalNativeImageFactory;
}

export interface ElloApplicationMenuOptions {
  /** 用户触发原生 `History -> Back / Forward` 菜单或加速器时的转发回调。 */
  onNavHistory?: (direction: DesktopNavHistoryDirection) => void;
}

/**
 * 构造移除原生 `resetZoom` / `zoomIn` / `zoomOut` 项并包含 `History` 前进/后退的应用菜单模板：
 * - 保留 `appMenu`（macOS）、`fileMenu`、`editMenu`、`View`（刷新/DevTools/全屏）、`History` 与 `windowMenu`；
 * - macOS 下注册 `Command+[` / `Command+]` 原生加速器，即使焦点在嵌入式 `WebContentsView` 也能触发后退/前进；
 * - Windows/Linux 下展示 `Alt+Left` / `Alt+Right` 菜单项并设置 `registerAccelerator: false`，
 *   避免全局抢占输入框/终端的按词移动，键盘事件交由渲染器与嵌入式 `WebContentsView` 的 `before-input-event` 精准处理。
 */
export function buildElloApplicationMenuTemplate(
  platform: NodeJS.Platform = process.platform,
  options?: ElloApplicationMenuOptions,
): Record<string, unknown>[] {
  const isDarwin = platform === 'darwin';
  const template: Record<string, unknown>[] = [];
  if (isDarwin) {
    template.push({ role: 'appMenu' });
  }
  template.push(
    { role: 'fileMenu' },
    { role: 'editMenu' },
    {
      label: 'View',
      submenu: [
        { role: 'reload' },
        { role: 'forceReload' },
        { role: 'toggleDevTools' },
        { type: 'separator' },
        { role: 'togglefullscreen' },
      ],
    },
    {
      label: 'History',
      submenu: [
        {
          label: 'Back',
          accelerator: isDarwin ? 'Command+[' : 'Alt+Left',
          ...(isDarwin ? {} : { registerAccelerator: false }),
          click: () => {
            options?.onNavHistory?.('back');
          },
        },
        {
          label: 'Forward',
          accelerator: isDarwin ? 'Command+]' : 'Alt+Right',
          ...(isDarwin ? {} : { registerAccelerator: false }),
          click: () => {
            options?.onNavHistory?.('forward');
          },
        },
      ],
    },
    { role: 'windowMenu' },
  );
  return template;
}

/** 将系统/配置语言标识归一化为受支持的 `DesktopLocale`（`en*` 归为 `'en'`，其余默认 `'zh-CN'`）。 */
export function resolveDesktopLocale(raw?: string | null): DesktopLocale {
  if (typeof raw === 'string') {
    const normalized = raw.trim().toLowerCase();
    if (
      normalized === 'en' ||
      normalized.startsWith('en-') ||
      normalized.startsWith('en_')
    ) {
      return 'en';
    }
  }
  return 'zh-CN';
}

/** 托盘上下文菜单的双语文案（显示/退出 Ello）。 */
export function trayMenuLabels(locale: DesktopLocale): {
  show: string;
  quit: string;
} {
  if (locale === 'en') {
    return { show: 'Show Ello', quit: 'Quit Ello' };
  }
  return { show: '显示 Ello', quit: '退出 Ello' };
}

/** 构造中英双语托盘上下文菜单模板。 */
export function buildTrayMenuTemplate(options: {
  locale?: DesktopLocale;
  onShow: () => void;
  onQuit: () => void;
}): Record<string, unknown>[] {
  const labels = trayMenuLabels(options.locale ?? 'zh-CN');
  return [
    { label: labels.show, click: options.onShow },
    { type: 'separator' },
    { label: labels.quit, click: options.onQuit },
  ];
}

/** 根据给定主题源与 `nativeTheme` 状态计算匹配的首帧窗口背景色。 */
export function resolveStartupBackgroundColor(
  themeSource: 'system' | 'light' | 'dark' | undefined,
  nativeTheme?: Pick<
    ElectronNativeTheme,
    'themeSource' | 'shouldUseDarkColors'
  >,
): string {
  const effectiveSource = themeSource ?? nativeTheme?.themeSource ?? 'dark';
  if (effectiveSource === 'light') {
    return LIGHT_WINDOW_BACKGROUND_COLOR;
  }
  if (effectiveSource === 'dark') {
    return DARK_WINDOW_BACKGROUND_COLOR;
  }
  const useDark = nativeTheme ? nativeTheme.shouldUseDarkColors : true;
  return useDark ? DARK_WINDOW_BACKGROUND_COLOR : LIGHT_WINDOW_BACKGROUND_COLOR;
}

/** 构造主窗口 `BrowserWindow` 配置项（macOS 自动挂载 `hiddenInset` 与适配 `44px` 顶栏的红绿灯坐标）。 */
export function buildMainBrowserWindowOptions(options: {
  width: number;
  height: number;
  minWidth?: number;
  minHeight?: number;
  backgroundColor?: string;
  preloadPath?: string;
  platform?: NodeJS.Platform;
  nativeTheme?: Pick<
    ElectronNativeTheme,
    'themeSource' | 'shouldUseDarkColors'
  >;
}): Record<string, unknown> {
  const {
    width,
    height,
    minWidth = 720,
    minHeight = 480,
    backgroundColor,
    preloadPath,
    platform = process.platform,
    nativeTheme,
  } = options;
  const resolvedBg =
    backgroundColor ?? resolveStartupBackgroundColor(undefined, nativeTheme);
  const windowOptions: Record<string, unknown> = {
    title: 'Ello',
    width,
    height,
    minWidth,
    minHeight,
    backgroundColor: resolvedBg,
    show: true,
    webPreferences: {
      contextIsolation: true,
      nodeIntegration: false,
      sandbox: true,
      preload: preloadPath,
    },
  };
  if (platform === 'darwin') {
    windowOptions.titleBarStyle = 'hiddenInset';
    windowOptions.trafficLightPosition = { ...MAC_TRAFFIC_LIGHT_POSITION };
  }
  return windowOptions;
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
    safeStorage: mod.safeStorage,
    systemPreferences: mod.systemPreferences,
    nativeTheme: mod.nativeTheme,
    protocol: mod.protocol,
    session: mod.session,
    createBrowserWindow: (winOpts) =>
      new mod.BrowserWindow(
        buildMainBrowserWindowOptions({
          ...winOpts,
          nativeTheme: mod.nativeTheme,
        }),
      ),
    createWebContentsView: ({ session }) =>
      new mod.WebContentsView({
        webPreferences: {
          session,
          contextIsolation: true,
          nodeIntegration: false,
          sandbox: true,
        },
      }),
    createTray: ({ locale, onShow, onQuit }) => {
      if (!mod.Tray || !mod.Menu || !mod.nativeImage) {
        return null;
      }
      const Menu = mod.Menu;
      try {
        const trayIcon = createElloTrayNativeImage(
          mod.nativeImage,
          process.platform,
        );
        const tray = new mod.Tray(trayIcon);
        const applyLocaleMenu = (nextLocale: DesktopLocale) => {
          const menu = Menu.buildFromTemplate(
            buildTrayMenuTemplate({
              locale: nextLocale,
              onShow,
              onQuit,
            }),
          );
          tray.setContextMenu(menu);
        };
        const initialLocale = resolveDesktopLocale(
          locale ?? mod.app.getLocale?.(),
        );
        tray.setToolTip('Ello');
        applyLocaleMenu(initialLocale);
        tray.on('click', onShow);
        return {
          setToolTip: (tip: string) => {
            tray.setToolTip(tip);
          },
          setLocale: (nextLocale: DesktopLocale) => {
            applyLocaleMenu(nextLocale);
          },
          destroy: () => {
            tray.destroy();
          },
        };
      } catch {
        return null;
      }
    },
    configureApplicationMenu: (menuOptions) => {
      if (!mod.Menu?.buildFromTemplate || !mod.Menu.setApplicationMenu) {
        return;
      }
      const menu = mod.Menu.buildFromTemplate(
        buildElloApplicationMenuTemplate(process.platform, menuOptions),
      );
      mod.Menu.setApplicationMenu(menu);
    },
    showNotification: ({ id, title, body, onClick }) => {
      const Notif = mod.Notification;
      if (!Notif || !Notif.isSupported()) {
        return;
      }
      const notification = new Notif({ title, body });
      notification.on('click', () => {
        onClick(id);
      });
      notification.show();
    },
  };
}
