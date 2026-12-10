import type {
  ProxyHttpRequest,
  ProxyHttpResponse,
  ProxySseEventPayload,
  ProxySseRequest,
  ProxySseStartResponse,
  ProxyTokenSource,
} from './api-proxy.js';
import {
  DESKTOP_IPC_CHANNELS,
  type DesktopLogLevel,
  type OpenInTarget,
} from './desktop-ipc.js';
import type {
  ElectronContextBridge,
  ElectronIpcRenderer,
  ElectronRectangle,
  ElectronWebFrame,
} from './electron-types.js';
import type {
  BrowserElementCommentDeletedPayload,
  BrowserElementCommentPayload,
  BrowserElementCommentUpdatedPayload,
  BrowserSyncedCommentPin,
  InspectUiLabels,
} from './inspect-script.js';
import type {
  BrowserScreenshotResult,
  BrowserTabBoundsInput,
  BrowserTabSnapshot,
} from './window-manager.js';

export interface DesktopAgentCursorPayload {
  browser_tab_id: string;
  x: number;
  y: number;
  action: string;
  label?: string | null;
}

export interface DesktopHandoffPayload {
  browser_tab_id: string;
  reason: 'passkey' | 'captcha' | 'login' | 'payment' | 'permission' | 'other';
  origin: string;
  inbox_item_id?: string | null;
  message?: string | null;
}

/** Electron 桌面渲染进程允许的最小与最大缩放倍率（对应 12–18px 字号区间及适度裕量）。 */
export const MIN_ZOOM_FACTOR = 0.75;
export const MAX_ZOOM_FACTOR = 1.5;

/** 将缩放倍率安全限幅到 `[0.75, 1.5]`；非有限数值回退为 `1`。 */
export function clampZoomFactor(factor: number): number {
  if (typeof factor !== 'number' || !Number.isFinite(factor)) {
    return 1;
  }
  return Math.min(MAX_ZOOM_FACTOR, Math.max(MIN_ZOOM_FACTOR, factor));
}

/**
 * 经由 `contextBridge.exposeInMainWorld('elloDesktop', ...)` 暴露给 `@ello/app` 的受控桌面 API。
 * 严格隔离 `ipcRenderer` 与 Node 原语，绝不向渲染器泄漏底层句柄。
 */
export interface ElloDesktopPreloadApi {
  readonly isElectron: true;
  readonly platform: string;
  setZoomFactor(factor: number): number;
  getLocalApiPort(): Promise<number>;
  openIn(
    target: OpenInTarget,
    path: string,
    customApp?: string,
  ): Promise<{ ok: true; target: OpenInTarget; path: string }>;
  openExternalUrl(url: string): Promise<{ ok: true }>;
  setKeepAwake(enabled: boolean): Promise<{ enabled: boolean }>;
  setQuitHold(enabled: boolean): Promise<{ enabled: boolean }>;
  confirmQuit(): Promise<{ ok: true }>;
  getDesktopState(): Promise<{
    platform: string;
    keepAwake: boolean;
    quitHold: boolean;
    tabs: BrowserTabSnapshot[];
  }>;
  readLocalToken(): Promise<string>;
  loadRemoteToken(): Promise<string | null>;
  saveRemoteToken(token: string): Promise<{ ok: true }>;
  clearRemoteToken(): Promise<{ ok: true }>;
  proxyHasToken(source: ProxyTokenSource): Promise<boolean>;
  proxyHttp(request: ProxyHttpRequest): Promise<ProxyHttpResponse>;
  proxySseStart(request: ProxySseRequest): Promise<ProxySseStartResponse>;
  proxySseStop(streamId: string): Promise<{ ok: true }>;
  showNotification(
    id: number,
    title: string,
    body: string,
  ): Promise<{ ok: true }>;
  desktopLog(
    level: DesktopLogLevel,
    message: string,
    context?: Record<string, string>,
  ): Promise<{ ok: true }>;
  createBrowserTab(options?: {
    browserTabId?: string;
    profileId?: string;
    url?: string;
    bounds?: BrowserTabBoundsInput;
  }): Promise<BrowserTabSnapshot>;
  setBrowserTabBounds(
    browserTabId: string,
    bounds: BrowserTabBoundsInput,
  ): Promise<BrowserTabSnapshot>;
  navigateBrowserTab(
    browserTabId: string,
    url: string,
  ): Promise<BrowserTabSnapshot>;
  goBrowserHistory(
    browserTabId: string,
    direction: 'back' | 'forward',
  ): Promise<BrowserTabSnapshot>;
  reloadBrowserTab(browserTabId: string): Promise<BrowserTabSnapshot>;
  stopBrowserTab(browserTabId: string): Promise<BrowserTabSnapshot>;
  openDevTools(
    browserTabId: string,
    forceOpen?: boolean,
  ): Promise<BrowserTabSnapshot>;
  switchProfile(
    browserTabId: string,
    profileId: string,
  ): Promise<BrowserTabSnapshot>;
  closeBrowserTab(browserTabId: string): Promise<{ closed: boolean }>;
  getBrowserCdpEndpoint(
    browserTabId: string,
  ): Promise<{ browser_tab_id: string; cdp_ws_url: string }>;
  captureBrowserScreenshot(
    browserTabId: string,
    rect?: ElectronRectangle,
  ): Promise<BrowserScreenshotResult>;
  setBrowserInspectMode(
    browserTabId: string,
    enabled: boolean,
    labels?: InspectUiLabels,
  ): Promise<BrowserTabSnapshot>;
  syncBrowserComments(
    browserTabId: string,
    comments: readonly BrowserSyncedCommentPin[],
    labels?: InspectUiLabels,
  ): Promise<{ syncedCount: number }>;
  focusBrowserComment(
    browserTabId: string,
    commentId: string,
    labels?: InspectUiLabels,
  ): Promise<{ focused: boolean }>;
  onAgentCursor(
    listener: (payload: DesktopAgentCursorPayload) => void,
  ): () => void;
  onHandoffRequired(
    listener: (payload: DesktopHandoffPayload) => void,
  ): () => void;
  onTabUpdated(listener: (payload: BrowserTabSnapshot) => void): () => void;
  onElementCommentAdded(
    listener: (payload: BrowserElementCommentPayload) => void,
  ): () => void;
  onElementCommentUpdated(
    listener: (payload: BrowserElementCommentUpdatedPayload) => void,
  ): () => void;
  onElementCommentDeleted(
    listener: (payload: BrowserElementCommentDeletedPayload) => void,
  ): () => void;
  onQuitHoldPrompt(
    listener: (payload: { remainingMs: number }) => void,
  ): () => void;
  onProxySseEvent(
    listener: (payload: ProxySseEventPayload) => void,
  ): () => void;
  onNotificationClick(listener: (payload: { id: number }) => void): () => void;
}

/** 基于 `ipcRenderer` 构造冻结的 `window.elloDesktop` 桥接对象。 */
export function createPreloadApi(
  ipcRenderer: ElectronIpcRenderer,
  platform: string = process.platform,
  webFrame?: ElectronWebFrame,
): ElloDesktopPreloadApi {
  const subscribe = (
    channel: string,
    listener: (payload: unknown) => void,
  ): (() => void) => {
    const wrapped = (_event: unknown, payload: unknown) => {
      listener(payload);
    };
    ipcRenderer.on(channel, wrapped);
    return () => {
      ipcRenderer.removeListener(channel, wrapped);
    };
  };

  const api: ElloDesktopPreloadApi = {
    isElectron: true,
    platform,
    setZoomFactor: (factor) => {
      const clamped = clampZoomFactor(factor);
      webFrame?.setZoomFactor(clamped);
      return clamped;
    },
    getLocalApiPort: () =>
      ipcRenderer.invoke(DESKTOP_IPC_CHANNELS.localApiPort) as Promise<number>,
    openIn: (target, targetPath, customApp) =>
      ipcRenderer.invoke(
        DESKTOP_IPC_CHANNELS.openIn,
        target,
        targetPath,
        customApp,
      ) as Promise<{ ok: true; target: OpenInTarget; path: string }>,
    openExternalUrl: (url) =>
      ipcRenderer.invoke(DESKTOP_IPC_CHANNELS.openExternalUrl, url) as Promise<{
        ok: true;
      }>,
    setKeepAwake: (enabled) =>
      ipcRenderer.invoke(
        DESKTOP_IPC_CHANNELS.setKeepAwake,
        enabled,
      ) as Promise<{ enabled: boolean }>,
    setQuitHold: (enabled) =>
      ipcRenderer.invoke(DESKTOP_IPC_CHANNELS.setQuitHold, enabled) as Promise<{
        enabled: boolean;
      }>,
    confirmQuit: () =>
      ipcRenderer.invoke(DESKTOP_IPC_CHANNELS.confirmQuit) as Promise<{
        ok: true;
      }>,
    getDesktopState: () =>
      ipcRenderer.invoke(DESKTOP_IPC_CHANNELS.getState) as Promise<{
        platform: string;
        keepAwake: boolean;
        quitHold: boolean;
        tabs: BrowserTabSnapshot[];
      }>,
    readLocalToken: () =>
      ipcRenderer.invoke(DESKTOP_IPC_CHANNELS.localToken) as Promise<string>,
    loadRemoteToken: () =>
      ipcRenderer.invoke(DESKTOP_IPC_CHANNELS.remoteTokenLoad) as Promise<
        string | null
      >,
    saveRemoteToken: (token) =>
      ipcRenderer.invoke(
        DESKTOP_IPC_CHANNELS.remoteTokenSave,
        token,
      ) as Promise<{ ok: true }>,
    clearRemoteToken: () =>
      ipcRenderer.invoke(DESKTOP_IPC_CHANNELS.remoteTokenClear) as Promise<{
        ok: true;
      }>,
    proxyHasToken: (source) =>
      ipcRenderer.invoke(
        DESKTOP_IPC_CHANNELS.proxyHasToken,
        source,
      ) as Promise<boolean>,
    proxyHttp: (request) =>
      ipcRenderer.invoke(
        DESKTOP_IPC_CHANNELS.proxyHttp,
        request,
      ) as Promise<ProxyHttpResponse>,
    proxySseStart: (request) =>
      ipcRenderer.invoke(
        DESKTOP_IPC_CHANNELS.proxySseStart,
        request,
      ) as Promise<ProxySseStartResponse>,
    proxySseStop: (streamId) =>
      ipcRenderer.invoke(
        DESKTOP_IPC_CHANNELS.proxySseStop,
        streamId,
      ) as Promise<{ ok: true }>,
    showNotification: (id, title, body) =>
      ipcRenderer.invoke(
        DESKTOP_IPC_CHANNELS.notificationShow,
        id,
        title,
        body,
      ) as Promise<{ ok: true }>,
    desktopLog: (level, message, context) =>
      ipcRenderer.invoke(
        DESKTOP_IPC_CHANNELS.desktopLog,
        level,
        message,
        context,
      ) as Promise<{ ok: true }>,
    createBrowserTab: (options) =>
      ipcRenderer.invoke(
        DESKTOP_IPC_CHANNELS.browserCreateTab,
        options,
      ) as Promise<BrowserTabSnapshot>,
    setBrowserTabBounds: (browserTabId, bounds) =>
      ipcRenderer.invoke(
        DESKTOP_IPC_CHANNELS.browserSetBounds,
        browserTabId,
        bounds,
      ) as Promise<BrowserTabSnapshot>,
    navigateBrowserTab: (browserTabId, url) =>
      ipcRenderer.invoke(
        DESKTOP_IPC_CHANNELS.browserNavigate,
        browserTabId,
        url,
      ) as Promise<BrowserTabSnapshot>,
    goBrowserHistory: (browserTabId, direction) =>
      ipcRenderer.invoke(
        DESKTOP_IPC_CHANNELS.browserHistory,
        browserTabId,
        direction,
      ) as Promise<BrowserTabSnapshot>,
    reloadBrowserTab: (browserTabId) =>
      ipcRenderer.invoke(
        DESKTOP_IPC_CHANNELS.browserReload,
        browserTabId,
      ) as Promise<BrowserTabSnapshot>,
    stopBrowserTab: (browserTabId) =>
      ipcRenderer.invoke(
        DESKTOP_IPC_CHANNELS.browserStop,
        browserTabId,
      ) as Promise<BrowserTabSnapshot>,
    openDevTools: (browserTabId, forceOpen) =>
      ipcRenderer.invoke(
        DESKTOP_IPC_CHANNELS.browserToggleDevTools,
        browserTabId,
        forceOpen,
      ) as Promise<BrowserTabSnapshot>,
    switchProfile: (browserTabId, profileId) =>
      ipcRenderer.invoke(
        DESKTOP_IPC_CHANNELS.browserSwitchProfile,
        browserTabId,
        profileId,
      ) as Promise<BrowserTabSnapshot>,
    closeBrowserTab: (browserTabId) =>
      ipcRenderer.invoke(
        DESKTOP_IPC_CHANNELS.browserCloseTab,
        browserTabId,
      ) as Promise<{ closed: boolean }>,
    getBrowserCdpEndpoint: (browserTabId) =>
      ipcRenderer.invoke(
        DESKTOP_IPC_CHANNELS.browserGetCdpEndpoint,
        browserTabId,
      ) as Promise<{ browser_tab_id: string; cdp_ws_url: string }>,
    captureBrowserScreenshot: (browserTabId, rect) =>
      ipcRenderer.invoke(
        DESKTOP_IPC_CHANNELS.browserCaptureScreenshot,
        browserTabId,
        rect,
      ) as Promise<BrowserScreenshotResult>,
    setBrowserInspectMode: (browserTabId, enabled, labels) =>
      ipcRenderer.invoke(
        DESKTOP_IPC_CHANNELS.browserSetInspectMode,
        browserTabId,
        enabled,
        labels,
      ) as Promise<BrowserTabSnapshot>,
    syncBrowserComments: (browserTabId, comments, labels) =>
      ipcRenderer.invoke(
        DESKTOP_IPC_CHANNELS.browserSyncComments,
        browserTabId,
        comments,
        labels,
      ) as Promise<{ syncedCount: number }>,
    focusBrowserComment: (browserTabId, commentId, labels) =>
      ipcRenderer.invoke(
        DESKTOP_IPC_CHANNELS.browserFocusComment,
        browserTabId,
        commentId,
        labels,
      ) as Promise<{ focused: boolean }>,
    onAgentCursor: (listener) =>
      subscribe(DESKTOP_IPC_CHANNELS.eventAgentCursor, (payload) => {
        listener(payload as DesktopAgentCursorPayload);
      }),
    onHandoffRequired: (listener) =>
      subscribe(DESKTOP_IPC_CHANNELS.eventHandoffRequired, (payload) => {
        listener(payload as DesktopHandoffPayload);
      }),
    onTabUpdated: (listener) =>
      subscribe(DESKTOP_IPC_CHANNELS.eventTabUpdated, (payload) => {
        listener(payload as BrowserTabSnapshot);
      }),
    onElementCommentAdded: (listener) =>
      subscribe(DESKTOP_IPC_CHANNELS.eventElementCommentAdded, (payload) => {
        listener(payload as BrowserElementCommentPayload);
      }),
    onElementCommentUpdated: (listener) =>
      subscribe(DESKTOP_IPC_CHANNELS.eventElementCommentUpdated, (payload) => {
        listener(payload as BrowserElementCommentUpdatedPayload);
      }),
    onElementCommentDeleted: (listener) =>
      subscribe(DESKTOP_IPC_CHANNELS.eventElementCommentDeleted, (payload) => {
        listener(payload as BrowserElementCommentDeletedPayload);
      }),
    onQuitHoldPrompt: (listener) =>
      subscribe(DESKTOP_IPC_CHANNELS.eventQuitHoldPrompt, (payload) => {
        listener(payload as { remainingMs: number });
      }),
    onProxySseEvent: (listener) =>
      subscribe(DESKTOP_IPC_CHANNELS.eventProxySse, (payload) => {
        listener(payload as ProxySseEventPayload);
      }),
    onNotificationClick: (listener) =>
      subscribe(DESKTOP_IPC_CHANNELS.eventNotificationClick, (payload) => {
        listener(payload as { id: number });
      }),
  };

  return Object.freeze(api);
}

/** 在 Electron Preload 隔离世界中向渲染器注册 `window.elloDesktop`。 */
export function exposeDesktopBridge(
  contextBridge: ElectronContextBridge,
  ipcRenderer: ElectronIpcRenderer,
  platform: string = process.platform,
  webFrame?: ElectronWebFrame,
): ElloDesktopPreloadApi {
  const api = createPreloadApi(ipcRenderer, platform, webFrame);
  contextBridge.exposeInMainWorld('elloDesktop', api);
  return api;
}
