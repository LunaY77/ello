import type {
  DesktopLocale,
  ElectronApp,
  ElectronBeforeQuitEvent,
  ElectronBeforeRequestDetails,
  ElectronBrowserWindow,
  ElectronDebugger,
  ElectronDownloadItem,
  ElectronIpcMain,
  ElectronOpenUrlEvent,
  ElectronPowerSaveBlocker,
  ElectronRectangle,
  ElectronRuntime,
  ElectronSafeStorage,
  ElectronSession,
  ElectronShell,
  ElectronWebContents,
  ElectronWebContentsView,
  ElectronWindowCloseEvent,
} from './electron-types.js';
import type { WebSocketLike } from './host-bridge-client.js';

export interface MockDebugger extends ElectronDebugger {
  attachCalls: string[];
  detachCalls: number;
  commands: { method: string; params?: Record<string, unknown> }[];
  emitEvent(method: string, params: Record<string, unknown>): void;
  emitDetach(reason: string): void;
  setCommandResponder(
    responder: (method: string, params?: Record<string, unknown>) => unknown,
  ): void;
}

export function createMockDebugger(): MockDebugger {
  let attached = false;
  const attachCalls: string[] = [];
  let detachCalls = 0;
  const commands: { method: string; params?: Record<string, unknown> }[] = [];
  const messageListeners = new Set<
    (event: unknown, method: string, params: Record<string, unknown>) => void
  >();
  const detachListeners = new Set<(event: unknown, reason: string) => void>();
  let responder: (
    method: string,
    params?: Record<string, unknown>,
  ) => unknown = (method, params) => ({
    echoedMethod: method,
    echoedParams: params ?? {},
  });

  return {
    attachCalls,
    get detachCalls() {
      return detachCalls;
    },
    commands,
    isAttached: () => attached,
    attach: (version = '1.3') => {
      attached = true;
      attachCalls.push(version);
    },
    detach: () => {
      attached = false;
      detachCalls += 1;
    },
    sendCommand: async (method, params) => {
      commands.push({ method, params });
      return await responder(method, params);
    },
    on(event: 'message' | 'detach', listener: (...args: never[]) => void) {
      if (event === 'message') {
        messageListeners.add(
          listener as (
            event: unknown,
            method: string,
            params: Record<string, unknown>,
          ) => void,
        );
      } else {
        detachListeners.add(
          listener as (event: unknown, reason: string) => void,
        );
      }
    },
    removeListener(
      event: 'message' | 'detach',
      listener: (...args: never[]) => void,
    ) {
      if (event === 'message') {
        messageListeners.delete(
          listener as (
            event: unknown,
            method: string,
            params: Record<string, unknown>,
          ) => void,
        );
      } else {
        detachListeners.delete(
          listener as (event: unknown, reason: string) => void,
        );
      }
    },
    emitEvent(method, params) {
      for (const listener of messageListeners) {
        listener({}, method, params);
      }
    },
    emitDetach(reason) {
      attached = false;
      for (const listener of detachListeners) {
        listener({}, reason);
      }
    },
    setCommandResponder(fn) {
      responder = fn;
    },
  };
}

export interface MockWebContents extends ElectronWebContents {
  readonly mockDebugger: MockDebugger;
  readonly sentMessages: { channel: string; args: unknown[] }[];
  readonly executedScripts: string[];
  readonly captureCalls: (ElectronRectangle | undefined)[];
  readonly loadUrlCalls: string[];
  readonly reloadCount: number;
  readonly stopCount: number;
  readonly closeCount: number;
  readonly destroyCount: number;
  readonly historyClearCount: number;
  readonly internalListenerIntact: boolean;
  readonly zoomFactorHistory: number[];
  readonly visualZoomLimits: { min: number; max: number } | null;
  userAgent: string;
  setTitle(nextTitle: string): void;
  setFocused(nextFocused: boolean): void;
  setLoadingState(state: { loading?: boolean; mainFrame?: boolean }): void;
  pushHistoryUrl(nextUrl: string): void;
  emit(event: string, ...args: unknown[]): void;
  simulateCrash(reason?: string): void;
  listenerCount(event?: string): number;
  triggerWindowOpen(url: string): { action: 'allow' | 'deny' } | null;
  setLoadUrlHandler(handler: ((url: string) => Promise<void>) | null): void;
}

let nextWebContentsId = 1;

export function createMockWebContents(): MockWebContents {
  const id = nextWebContentsId;
  nextWebContentsId += 1;

  const mockDebugger = createMockDebugger();
  const history: string[] = [];
  let historyIndex = -1;
  let title = '';
  let userAgent =
    'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) ello/0.1.0 Chrome/136.0.0.0 Electron/40.10.6 Safari/537.36';
  let devToolsOpen = false;
  let destroyed = false;
  let crashed = false;
  let loading = false;
  let loadingMainFrame = false;
  let focused = false;
  let reloadCount = 0;
  let stopCount = 0;
  let closeCount = 0;
  let destroyCount = 0;
  let historyClearCount = 0;
  let zoomFactor = 1;
  const zoomFactorHistory: number[] = [];
  let visualZoomLimits: { min: number; max: number } | null = null;
  let windowOpenHandler:
    ((details: { url: string }) => { action: 'allow' | 'deny' }) | null = null;
  let customLoadUrlHandler: ((url: string) => Promise<void>) | null = null;
  const sentMessages: { channel: string; args: unknown[] }[] = [];
  const executedScripts: string[] = [];
  const captureCalls: (ElectronRectangle | undefined)[] = [];
  const loadUrlCalls: string[] = [];
  const listeners = new Map<string, Set<(...args: unknown[]) => void>>();
  // 模拟真实 Electron 40 内置 `-console-message` 桥接监听：若误调无参 removeAllListeners() 将被清除
  const internalConsoleBridge = () => undefined;
  listeners.set('-console-message', new Set([internalConsoleBridge]));

  const goBack = () => {
    if (historyIndex > 0) historyIndex -= 1;
  };
  const goForward = () => {
    if (historyIndex >= 0 && historyIndex < history.length - 1) {
      historyIndex += 1;
    }
  };

  return {
    id,
    debugger: mockDebugger,
    mockDebugger,
    sentMessages,
    executedScripts,
    captureCalls,
    loadUrlCalls,
    get reloadCount() {
      return reloadCount;
    },
    get stopCount() {
      return stopCount;
    },
    get closeCount() {
      return closeCount;
    },
    get destroyCount() {
      return destroyCount;
    },
    get historyClearCount() {
      return historyClearCount;
    },
    get internalListenerIntact() {
      return Boolean(
        listeners.get('-console-message')?.has(internalConsoleBridge),
      );
    },
    zoomFactorHistory,
    get visualZoomLimits() {
      return visualZoomLimits;
    },
    get userAgent() {
      return userAgent;
    },
    set userAgent(next: string) {
      userAgent = next;
    },
    navigationHistory: {
      canGoBack: () => historyIndex > 0,
      canGoForward: () =>
        historyIndex >= 0 && historyIndex < history.length - 1,
      goBack,
      goForward,
      clear: () => {
        // 真实 Electron `navigationHistory.clear()` 仅清除其余历史条目并保留当前页
        historyClearCount += 1;
        const current = historyIndex >= 0 ? history[historyIndex] : undefined;
        if (current !== undefined) {
          history.length = 0;
          history.push(current);
          historyIndex = 0;
        } else {
          history.length = 0;
          historyIndex = -1;
        }
      },
    },
    loadURL: async (url: string) => {
      loadUrlCalls.push(url);
      if (customLoadUrlHandler) {
        await customLoadUrlHandler(url);
        return;
      }
      history.splice(historyIndex + 1);
      history.push(url);
      historyIndex = history.length - 1;
    },
    reload: () => {
      reloadCount += 1;
    },
    stop: () => {
      stopCount += 1;
      loading = false;
      loadingMainFrame = false;
    },
    getURL: () => (historyIndex >= 0 ? (history[historyIndex] ?? '') : ''),
    getTitle: () => title,
    getUserAgent: () => userAgent,
    setUserAgent: (nextUa: string) => {
      userAgent = nextUa;
    },
    getZoomFactor: () => zoomFactor,
    setZoomFactor: (nextFactor: number) => {
      zoomFactor = nextFactor;
      zoomFactorHistory.push(nextFactor);
    },
    setVisualZoomLevelLimits: (minimumLevel: number, maximumLevel: number) => {
      visualZoomLimits = { min: minimumLevel, max: maximumLevel };
      return Promise.resolve();
    },
    isLoading: () => loading,
    isLoadingMainFrame: () => loadingMainFrame,
    canGoBack: () => historyIndex > 0,
    canGoForward: () => historyIndex >= 0 && historyIndex < history.length - 1,
    goBack,
    goForward,
    openDevTools: () => {
      devToolsOpen = true;
    },
    closeDevTools: () => {
      devToolsOpen = false;
    },
    isDevToolsOpened: () => devToolsOpen,
    isDestroyed: () => destroyed,
    isCrashed: () => crashed,
    close: () => {
      closeCount += 1;
    },
    destroy: () => {
      destroyCount += 1;
      destroyed = true;
    },
    setWindowOpenHandler: (handler) => {
      windowOpenHandler = handler;
    },
    capturePage: (rect) => {
      captureCalls.push(rect ? { ...rect } : undefined);
      return Promise.resolve({
        toPNG: () => Buffer.from('mock-png-bytes'),
        getSize: () => ({
          width: rect?.width ?? 640,
          height: rect?.height ?? 480,
        }),
      });
    },
    executeJavaScript: (code) => {
      executedScripts.push(code);
      return Promise.resolve(true);
    },
    send: (channel: string, ...args: unknown[]) => {
      sentMessages.push({ channel, args });
    },
    on: (event: string, listener: (...args: unknown[]) => void) => {
      const set = listeners.get(event) ?? new Set();
      set.add(listener);
      listeners.set(event, set);
    },
    removeListener: (event: string, listener: (...args: unknown[]) => void) => {
      listeners.get(event)?.delete(listener);
    },
    removeAllListeners: (event?: string) => {
      if (event) {
        listeners.delete(event);
      } else {
        listeners.clear();
      }
    },
    listenerCount: (event?: string) => {
      if (event) {
        return listeners.get(event)?.size ?? 0;
      }
      let total = 0;
      for (const set of listeners.values()) {
        total += set.size;
      }
      return total;
    },
    setTitle: (nextTitle: string) => {
      title = nextTitle;
    },
    isFocused: () => focused,
    setFocused: (nextFocused: boolean) => {
      focused = nextFocused;
    },
    setLoadingState: (state: { loading?: boolean; mainFrame?: boolean }) => {
      if (state.loading !== undefined) {
        loading = state.loading;
      }
      if (state.mainFrame !== undefined) {
        loadingMainFrame = state.mainFrame;
      }
    },
    pushHistoryUrl: (nextUrl: string) => {
      history.splice(historyIndex + 1);
      history.push(nextUrl);
      historyIndex = history.length - 1;
    },
    emit: (event: string, ...args: unknown[]) => {
      if (event === 'did-start-loading') {
        loading = true;
        loadingMainFrame = true;
      }
      if (event === 'did-finish-load') {
        loadingMainFrame = false;
      }
      if (event === 'did-stop-loading') {
        loading = false;
        loadingMainFrame = false;
      }
      if (
        event === 'did-fail-load' &&
        args[4] !== false &&
        args[1] !== -3 &&
        args[2] !== 'ERR_ABORTED'
      ) {
        loading = false;
        loadingMainFrame = false;
      }
      for (const listener of [...(listeners.get(event) ?? [])]) {
        listener(...args);
      }
    },
    simulateCrash: (reason = 'crashed') => {
      crashed = true;
      loading = false;
      loadingMainFrame = false;
      for (const listener of [
        ...(listeners.get('render-process-gone') ?? []),
      ]) {
        listener({}, { reason, exitCode: 2 });
      }
    },
    triggerWindowOpen: (url: string) => {
      return windowOpenHandler ? windowOpenHandler({ url }) : null;
    },
    setLoadUrlHandler: (handler) => {
      customLoadUrlHandler = handler;
    },
  };
}

export interface MockElectronRuntimeHandle {
  runtime: ElectronRuntime;
  ipcHandlers: Map<string, (event: unknown, ...args: unknown[]) => unknown>;
  createdPartitions: string[];
  createdViews: {
    session: ElectronSession;
    view: ElectronWebContentsView;
    webContents: MockWebContents;
    isVisible(): boolean;
  }[];
  childViews: Set<ElectronWebContentsView>;
  openedExternalUrls: string[];
  shownFolders: string[];
  shownNotifications: {
    id: number;
    title: string;
    body: string;
    triggerClick(): void;
  }[];
  trayCreatedCount: number;
  trayDestroyedCount: number;
  applicationMenuConfiguredCount: number;
  powerBlockerState: {
    activeIds: Set<number>;
    nextId: number;
  };
  quitCalls: number;
  appFocusCalls: number;
  badgeCount: number;
  dockBadgeText: string;
  dockShowCalls: number;
  trayTooltip: string;
  trayLocale: DesktopLocale;
  mainWindowVisible: boolean;
  mainWindowFocusCount: number;
  browserWindowCreatedCount: number;
  mainWindowBackgroundColor: string;
  mainWindowTitle: string;
  nativeThemeState: {
    themeSource: 'system' | 'light' | 'dark';
    shouldUseDarkColors: boolean;
  };
  beforeRequestListeners: Map<
    string,
    (
      details: ElectronBeforeRequestDetails,
      callback: (response: { cancel?: boolean }) => void,
    ) => void
  >;
  setSingleInstanceLockResult(acquired: boolean): void;
  protocolRegistrations: Array<{
    protocol: string;
    path?: string;
    args?: readonly string[];
  }>;
  triggerBeforeQuit(): { prevented: boolean };
  triggerMainWindowClose(): { prevented: boolean };
  triggerSecondInstance(commandLine?: readonly string[]): void;
  triggerOpenUrl(url: string): { prevented: boolean };
  triggerActivate(): void;
  triggerNavHistoryMenu(direction: 'back' | 'forward'): void;
  triggerWillDownload(
    partition: string,
    item: ElectronDownloadItem,
    webContents: ElectronWebContents,
  ): void;
  getMainWebContents(): MockWebContents | null;
}

export function createMockElectronRuntime(options?: {
  userDataDir?: string;
  systemDark?: boolean;
  appLocale?: string;
  whenReadyPromise?: Promise<void>;
}): MockElectronRuntimeHandle {
  const ipcHandlers = new Map<
    string,
    (event: unknown, ...args: unknown[]) => unknown
  >();
  const createdPartitions: string[] = [];
  const createdViews: {
    session: ElectronSession;
    view: ElectronWebContentsView;
    webContents: MockWebContents;
    isVisible(): boolean;
  }[] = [];
  const childViews = new Set<ElectronWebContentsView>();
  const openedExternalUrls: string[] = [];
  const shownFolders: string[] = [];
  const shownNotifications: {
    id: number;
    title: string;
    body: string;
    triggerClick(): void;
  }[] = [];
  let trayCreatedCount = 0;
  let trayDestroyedCount = 0;
  let applicationMenuConfiguredCount = 0;
  let navHistoryMenuHandler: ((direction: 'back' | 'forward') => void) | null =
    null;
  let singleInstanceLockResult = true;
  const powerBlockerState = {
    activeIds: new Set<number>(),
    nextId: 1,
  };
  let quitCalls = 0;
  let appFocusCalls = 0;
  let badgeCount = 0;
  let dockBadgeText = '';
  let dockShowCalls = 0;
  let trayTooltip = 'Ello';
  let trayLocale: DesktopLocale = 'zh-CN';
  let mainWebContents: MockWebContents | null = null;
  let mainWindowVisible = true;
  let mainWindowFocusCount = 0;
  let browserWindowCreatedCount = 0;
  let mainWindowBackgroundColor = '#0a0a0b';
  let mainWindowTitle = 'Ello';
  const systemDark = options?.systemDark ?? true;
  const nativeThemeState: {
    themeSource: 'system' | 'light' | 'dark';
    shouldUseDarkColors: boolean;
  } = {
    themeSource: 'system',
    get shouldUseDarkColors() {
      if (this.themeSource === 'dark') return true;
      if (this.themeSource === 'light') return false;
      return systemDark;
    },
  };
  let mainWindowListeners = new Map<
    string,
    Set<(...args: unknown[]) => void>
  >();

  const beforeQuitListeners = new Set<
    (event: ElectronBeforeQuitEvent) => void
  >();
  const windowAllClosedListeners = new Set<() => void>();
  const secondInstanceListeners = new Set<
    (
      event?: unknown,
      commandLine?: readonly string[],
      workingDirectory?: string,
    ) => void
  >();
  const openUrlListeners = new Set<
    (event: ElectronOpenUrlEvent, url: string) => void
  >();
  const activateListeners = new Set<() => void>();
  const protocolRegistrations: Array<{
    protocol: string;
    path?: string;
    args?: readonly string[];
  }> = [];

  const safeStorage: ElectronSafeStorage = {
    isEncryptionAvailable: () => true,
    encryptString: (plainText: string) =>
      Buffer.from(`enc:${plainText}`, 'utf8'),
    decryptString: (encrypted: Buffer) => {
      const text = encrypted.toString('utf8');
      if (!text.startsWith('enc:')) {
        throw new Error('corrupted ciphertext');
      }
      return text.slice(4);
    },
  };

  const app: ElectronApp = {
    whenReady: () => options?.whenReadyPromise ?? Promise.resolve(),
    quit: () => {
      quitCalls += 1;
    },
    getVersion: () => '0.1.0',
    getLocale: () => options?.appLocale ?? 'zh-CN',
    focus: () => {
      appFocusCalls += 1;
    },
    setBadgeCount: (count = 0) => {
      badgeCount = count;
      return true;
    },
    dock: {
      setBadge: (text: string) => {
        dockBadgeText = text;
      },
      getBadge: () => dockBadgeText,
      show: () => {
        dockShowCalls += 1;
      },
    },
    requestSingleInstanceLock: () => singleInstanceLockResult,
    setAsDefaultProtocolClient: (protocol, execPath, args) => {
      protocolRegistrations.push({ protocol, path: execPath, args });
      return true;
    },
    getPath: (name) =>
      name === 'userData'
        ? (options?.userDataDir ?? '/tmp/ello-test-userdata')
        : '/tmp/ello-test-home',
    on(
      event:
        | 'before-quit'
        | 'window-all-closed'
        | 'second-instance'
        | 'open-url'
        | 'activate',
      listener: (...args: never[]) => void,
    ) {
      if (event === 'before-quit') {
        beforeQuitListeners.add(
          listener as (event: ElectronBeforeQuitEvent) => void,
        );
      } else if (event === 'window-all-closed') {
        windowAllClosedListeners.add(listener);
      } else if (event === 'second-instance') {
        secondInstanceListeners.add(
          listener as (
            event?: unknown,
            commandLine?: readonly string[],
            workingDirectory?: string,
          ) => void,
        );
      } else if (event === 'open-url') {
        openUrlListeners.add(
          listener as (event: ElectronOpenUrlEvent, url: string) => void,
        );
      } else {
        activateListeners.add(listener);
      }
    },
    removeListener(
      event:
        | 'before-quit'
        | 'window-all-closed'
        | 'second-instance'
        | 'open-url'
        | 'activate',
      listener: (...args: never[]) => void,
    ) {
      if (event === 'before-quit') {
        beforeQuitListeners.delete(
          listener as (event: ElectronBeforeQuitEvent) => void,
        );
      } else if (event === 'window-all-closed') {
        windowAllClosedListeners.delete(listener);
      } else if (event === 'second-instance') {
        secondInstanceListeners.delete(
          listener as (
            event?: unknown,
            commandLine?: readonly string[],
            workingDirectory?: string,
          ) => void,
        );
      } else if (event === 'open-url') {
        openUrlListeners.delete(
          listener as (event: ElectronOpenUrlEvent, url: string) => void,
        );
      } else {
        activateListeners.delete(listener);
      }
    },
  };

  const ipcMain: ElectronIpcMain = {
    handle: (channel, listener) => {
      ipcHandlers.set(channel, listener);
    },
    removeHandler: (channel) => {
      ipcHandlers.delete(channel);
    },
  };

  const powerSaveBlocker: ElectronPowerSaveBlocker = {
    start: () => {
      const id = powerBlockerState.nextId;
      powerBlockerState.nextId += 1;
      powerBlockerState.activeIds.add(id);
      return id;
    },
    stop: (id) => {
      powerBlockerState.activeIds.delete(id);
    },
    isStarted: (id) => powerBlockerState.activeIds.has(id),
  };

  const shell: ElectronShell = {
    showItemInFolder: (fullPath) => {
      shownFolders.push(fullPath);
    },
    openExternal: (url) => {
      openedExternalUrls.push(url);
      return Promise.resolve();
    },
  };

  const beforeRequestListeners = new Map<
    string,
    (
      details: ElectronBeforeRequestDetails,
      callback: (response: { cancel?: boolean }) => void,
    ) => void
  >();
  const willDownloadListeners = new Map<
    string,
    (
      event: unknown,
      item: ElectronDownloadItem,
      webContents: ElectronWebContents,
    ) => void
  >();

  const runtime: ElectronRuntime = {
    app,
    ipcMain,
    powerSaveBlocker,
    shell,
    safeStorage,
    nativeTheme: nativeThemeState,
    session: {
      fromPartition: (partition) => {
        createdPartitions.push(partition);
        return {
          partition,
          webRequest: {
            onBeforeRequest: (_filter, listener) => {
              if (listener) {
                beforeRequestListeners.set(partition, listener);
              } else {
                beforeRequestListeners.delete(partition);
              }
            },
          },
          on: (_event, listener) => {
            willDownloadListeners.set(partition, listener);
          },
        };
      },
    },
    createBrowserWindow: (winOpts) => {
      browserWindowCreatedCount += 1;
      const wc = createMockWebContents();
      mainWebContents = wc;
      mainWindowVisible = true;
      mainWindowBackgroundColor = winOpts.backgroundColor ?? '#0a0a0b';
      mainWindowTitle = 'Ello';
      let destroyed = false;
      mainWindowListeners = new Map<
        string,
        Set<(...args: unknown[]) => void>
      >();
      const win: ElectronBrowserWindow = {
        // 对齐真实 Electron 40：BrowserWindow 销毁后访问 `win.webContents` getter 立即抛出 TypeError。
        get webContents() {
          if (destroyed) {
            throw new TypeError('Object has been destroyed');
          }
          return wc;
        },
        contentView: {
          addChildView: (view) => {
            childViews.add(view);
          },
          removeChildView: (view) => {
            childViews.delete(view);
          },
        },
        loadURL: async (url) => {
          await wc.loadURL(url);
        },
        loadFile: async (filePath) => {
          await wc.loadURL(`file://${filePath}`);
        },
        setBackgroundColor: (bg) => {
          mainWindowBackgroundColor = bg;
        },
        setTitle: (nextTitle) => {
          mainWindowTitle = nextTitle;
        },
        getTitle: () => mainWindowTitle,
        show: () => {
          mainWindowVisible = true;
        },
        hide: () => {
          mainWindowVisible = false;
        },
        focus: () => {
          mainWindowFocusCount += 1;
        },
        isMinimized: () => false,
        restore: () => {
          mainWindowVisible = true;
        },
        isVisible: () => mainWindowVisible,
        isDestroyed: () => destroyed,
        close: () => {
          destroyed = true;
          for (const listener of mainWindowListeners.get('closed') ?? []) {
            listener();
          }
        },
        on: (event, listener) => {
          const set = mainWindowListeners.get(event) ?? new Set();
          set.add(listener);
          mainWindowListeners.set(event, set);
        },
      };
      return win;
    },
    createWebContentsView: ({ session }) => {
      const wc = createMockWebContents();
      let bounds: ElectronRectangle = { x: 0, y: 0, width: 0, height: 0 };
      let visible = true;
      const view: ElectronWebContentsView = {
        // 真实 Electron 40 销毁 WebContentsView 后读取 `view.webContents` 返回 `undefined`
        get webContents() {
          return (wc.isDestroyed() ? undefined : wc) as ElectronWebContents;
        },
        setBounds: (nextBounds) => {
          bounds = { ...nextBounds };
        },
        getBounds: () => ({ ...bounds }),
        setVisible: (nextVisible) => {
          visible = nextVisible;
        },
      };
      createdViews.push({
        session,
        view,
        webContents: wc,
        isVisible: () => visible,
      });
      return view;
    },
    createTray: (trayOpts) => {
      trayCreatedCount += 1;
      trayLocale = trayOpts.locale ?? 'zh-CN';
      return {
        setToolTip: (tip: string) => {
          trayTooltip = tip;
        },
        setLocale: (nextLocale: DesktopLocale) => {
          trayLocale = nextLocale;
        },
        destroy: () => {
          trayDestroyedCount += 1;
        },
      };
    },
    configureApplicationMenu: (menuOptions) => {
      applicationMenuConfiguredCount += 1;
      navHistoryMenuHandler = menuOptions?.onNavHistory ?? null;
    },
    showNotification: ({ id, title, body, onClick }) => {
      shownNotifications.push({
        id,
        title,
        body,
        triggerClick: () => {
          onClick(id);
        },
      });
    },
  };

  return {
    runtime,
    ipcHandlers,
    createdPartitions,
    beforeRequestListeners,
    createdViews,
    childViews,
    openedExternalUrls,
    shownFolders,
    shownNotifications,
    protocolRegistrations,
    get trayCreatedCount() {
      return trayCreatedCount;
    },
    get trayDestroyedCount() {
      return trayDestroyedCount;
    },
    get applicationMenuConfiguredCount() {
      return applicationMenuConfiguredCount;
    },
    powerBlockerState,
    get quitCalls() {
      return quitCalls;
    },
    get appFocusCalls() {
      return appFocusCalls;
    },
    get badgeCount() {
      return badgeCount;
    },
    get dockBadgeText() {
      return dockBadgeText;
    },
    get dockShowCalls() {
      return dockShowCalls;
    },
    get trayTooltip() {
      return trayTooltip;
    },
    get trayLocale() {
      return trayLocale;
    },
    get mainWindowVisible() {
      return mainWindowVisible;
    },
    get mainWindowFocusCount() {
      return mainWindowFocusCount;
    },
    get browserWindowCreatedCount() {
      return browserWindowCreatedCount;
    },
    get mainWindowBackgroundColor() {
      return mainWindowBackgroundColor;
    },
    get mainWindowTitle() {
      return mainWindowTitle;
    },
    nativeThemeState,
    setSingleInstanceLockResult: (acquired: boolean) => {
      singleInstanceLockResult = acquired;
    },
    triggerBeforeQuit: () => {
      let prevented = false;
      const event: ElectronBeforeQuitEvent = {
        preventDefault: () => {
          prevented = true;
        },
      };
      for (const listener of beforeQuitListeners) {
        listener(event);
      }
      return { prevented };
    },
    triggerMainWindowClose: () => {
      let prevented = false;
      const event: ElectronWindowCloseEvent = {
        preventDefault: () => {
          prevented = true;
        },
      };
      for (const listener of mainWindowListeners.get('close') ?? []) {
        listener(event);
      }
      return { prevented };
    },
    triggerSecondInstance: (commandLine?: readonly string[]) => {
      for (const listener of secondInstanceListeners) {
        listener({}, commandLine, '/tmp');
      }
    },
    triggerOpenUrl: (url: string) => {
      let prevented = false;
      const event: ElectronOpenUrlEvent = {
        preventDefault: () => {
          prevented = true;
        },
      };
      for (const listener of openUrlListeners) {
        listener(event, url);
      }
      return { prevented };
    },
    triggerActivate: () => {
      for (const listener of activateListeners) {
        listener();
      }
    },
    triggerNavHistoryMenu: (direction: 'back' | 'forward') => {
      navHistoryMenuHandler?.(direction);
    },
    triggerWillDownload: (
      partition: string,
      item: ElectronDownloadItem,
      webContents: ElectronWebContents,
    ) => {
      const listener = willDownloadListeners.get(partition);
      listener?.({}, item, webContents);
    },
    getMainWebContents: () => mainWebContents,
  };
}

export class FakeWebSocket implements WebSocketLike {
  readyState = 0;
  readonly url: string;
  readonly sent: string[] = [];
  closeCalls: { code?: number; reason?: string }[] = [];
  private readonly openListeners: (() => void)[] = [];
  private readonly messageListeners: ((event: { data: unknown }) => void)[] =
    [];
  private readonly closeListeners: ((event: {
    code?: number;
    reason?: string;
  }) => void)[] = [];
  private readonly errorListeners: ((event: unknown) => void)[] = [];

  constructor(url: string) {
    this.url = url;
  }

  send(data: string): void {
    this.sent.push(data);
  }

  close(code?: number, reason?: string): void {
    this.readyState = 3;
    this.closeCalls.push({ code, reason });
    for (const listener of this.closeListeners) {
      listener({ code, reason });
    }
  }

  addEventListener(type: string, listener: (...args: never[]) => void): void {
    if (type === 'open') {
      this.openListeners.push(listener);
    } else if (type === 'message') {
      this.messageListeners.push(
        listener as (event: { data: unknown }) => void,
      );
    } else if (type === 'close') {
      this.closeListeners.push(
        listener as (event: { code?: number; reason?: string }) => void,
      );
    } else if (type === 'error') {
      this.errorListeners.push(listener as (event: unknown) => void);
    }
  }

  simulateOpen(): void {
    this.readyState = 1;
    for (const listener of this.openListeners) {
      listener();
    }
  }

  simulateMessage(payload: Record<string, unknown> | string): void {
    const data =
      typeof payload === 'string' ? payload : JSON.stringify(payload);
    for (const listener of this.messageListeners) {
      listener({ data });
    }
  }

  simulateClose(code = 1006, reason = 'network drop'): void {
    this.readyState = 3;
    for (const listener of this.closeListeners) {
      listener({ code, reason });
    }
  }
}
