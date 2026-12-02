import type {
  ElectronApp,
  ElectronBeforeQuitEvent,
  ElectronBrowserWindow,
  ElectronDebugger,
  ElectronIpcMain,
  ElectronPowerSaveBlocker,
  ElectronRectangle,
  ElectronRuntime,
  ElectronSession,
  ElectronShell,
  ElectronWebContents,
  ElectronWebContentsView,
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
  readonly reloadCount: number;
  setTitle(nextTitle: string): void;
  pushHistoryUrl(nextUrl: string): void;
}

let nextWebContentsId = 1;

export function createMockWebContents(): MockWebContents {
  const id = nextWebContentsId;
  nextWebContentsId += 1;

  const mockDebugger = createMockDebugger();
  const history: string[] = [];
  let historyIndex = -1;
  let title = '';
  let devToolsOpen = false;
  let destroyed = false;
  let reloadCount = 0;
  const sentMessages: { channel: string; args: unknown[] }[] = [];
  const listeners = new Map<string, Set<(...args: unknown[]) => void>>();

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
    get reloadCount() {
      return reloadCount;
    },
    navigationHistory: {
      canGoBack: () => historyIndex > 0,
      canGoForward: () =>
        historyIndex >= 0 && historyIndex < history.length - 1,
      goBack,
      goForward,
    },
    loadURL: (url: string) => {
      history.splice(historyIndex + 1);
      history.push(url);
      historyIndex = history.length - 1;
      return Promise.resolve();
    },
    reload: () => {
      reloadCount += 1;
    },
    stop: () => undefined,
    getURL: () => (historyIndex >= 0 ? (history[historyIndex] ?? '') : ''),
    getTitle: () => title,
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
    destroy: () => {
      destroyed = true;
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
    setTitle: (nextTitle: string) => {
      title = nextTitle;
    },
    pushHistoryUrl: (nextUrl: string) => {
      history.splice(historyIndex + 1);
      history.push(nextUrl);
      historyIndex = history.length - 1;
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
  }[];
  childViews: Set<ElectronWebContentsView>;
  openedExternalUrls: string[];
  shownFolders: string[];
  powerBlockerState: {
    activeIds: Set<number>;
    nextId: number;
  };
  quitCalls: number;
  triggerBeforeQuit(): { prevented: boolean };
  getMainWebContents(): MockWebContents | null;
}

export function createMockElectronRuntime(): MockElectronRuntimeHandle {
  const ipcHandlers = new Map<
    string,
    (event: unknown, ...args: unknown[]) => unknown
  >();
  const createdPartitions: string[] = [];
  const createdViews: {
    session: ElectronSession;
    view: ElectronWebContentsView;
    webContents: MockWebContents;
  }[] = [];
  const childViews = new Set<ElectronWebContentsView>();
  const openedExternalUrls: string[] = [];
  const shownFolders: string[] = [];
  const powerBlockerState = {
    activeIds: new Set<number>(),
    nextId: 1,
  };
  let quitCalls = 0;
  let mainWebContents: MockWebContents | null = null;
  const beforeQuitListeners = new Set<
    (event: ElectronBeforeQuitEvent) => void
  >();
  const windowAllClosedListeners = new Set<() => void>();

  const app: ElectronApp = {
    whenReady: () => Promise.resolve(),
    quit: () => {
      quitCalls += 1;
    },
    on(
      event: 'before-quit' | 'window-all-closed',
      listener: (...args: never[]) => void,
    ) {
      if (event === 'before-quit') {
        beforeQuitListeners.add(
          listener as (event: ElectronBeforeQuitEvent) => void,
        );
      } else {
        windowAllClosedListeners.add(listener);
      }
    },
    removeListener(
      event: 'before-quit' | 'window-all-closed',
      listener: (...args: never[]) => void,
    ) {
      if (event === 'before-quit') {
        beforeQuitListeners.delete(
          listener as (event: ElectronBeforeQuitEvent) => void,
        );
      } else {
        windowAllClosedListeners.delete(listener);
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

  const runtime: ElectronRuntime = {
    app,
    ipcMain,
    powerSaveBlocker,
    shell,
    session: {
      fromPartition: (partition) => {
        createdPartitions.push(partition);
        return { partition };
      },
    },
    createBrowserWindow: () => {
      const wc = createMockWebContents();
      mainWebContents = wc;
      let destroyed = false;
      const winListeners = new Map<string, Set<(...args: unknown[]) => void>>();
      const win: ElectronBrowserWindow = {
        webContents: wc,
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
        isDestroyed: () => destroyed,
        close: () => {
          destroyed = true;
          for (const listener of winListeners.get('closed') ?? []) {
            listener();
          }
        },
        on: (event, listener) => {
          const set = winListeners.get(event) ?? new Set();
          set.add(listener);
          winListeners.set(event, set);
        },
      };
      return win;
    },
    createWebContentsView: ({ session }) => {
      const wc = createMockWebContents();
      let bounds: ElectronRectangle = { x: 0, y: 0, width: 0, height: 0 };
      const view: ElectronWebContentsView = {
        webContents: wc,
        setBounds: (nextBounds) => {
          bounds = { ...nextBounds };
        },
        getBounds: () => ({ ...bounds }),
        setVisible: () => undefined,
      };
      createdViews.push({ session, view, webContents: wc });
      return view;
    },
  };

  return {
    runtime,
    ipcHandlers,
    createdPartitions,
    createdViews,
    childViews,
    openedExternalUrls,
    shownFolders,
    powerBlockerState,
    get quitCalls() {
      return quitCalls;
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
