/**
 * Electron `sandbox: true` 单文件自包含 CJS Preload 入口（编译产物 `dist/preload-entry.cjs`）。
 *
 * 关键约束：在 `sandbox: true` 下，Electron preload 仅允许 `require('electron')`，
 * 严禁任何相对模块或 Node 内置模块的运行时 `require()`。
 */
import { contextBridge, ipcRenderer, webFrame } from 'electron';

const MIN_ZOOM_FACTOR = 0.75;
const MAX_ZOOM_FACTOR = 1.5;

function clampZoomFactor(factor: number): number {
  if (typeof factor !== 'number' || !Number.isFinite(factor)) {
    return 1;
  }
  return Math.min(MAX_ZOOM_FACTOR, Math.max(MIN_ZOOM_FACTOR, factor));
}

const CHANNELS = {
  openIn: 'ello:desktop:open-in',
  openExternalUrl: 'ello:desktop:open-external-url',
  setKeepAwake: 'ello:desktop:set-keep-awake',
  setQuitHold: 'ello:desktop:set-quit-hold',
  confirmQuit: 'ello:desktop:confirm-quit',
  getState: 'ello:desktop:get-state',
  localApiPort: 'ello:desktop:local-api-port',
  localToken: 'ello:desktop:token:local',
  remoteTokenLoad: 'ello:desktop:token:remote-load',
  remoteTokenSave: 'ello:desktop:token:remote-save',
  remoteTokenClear: 'ello:desktop:token:remote-clear',
  proxyHasToken: 'ello:desktop:proxy:has-token',
  proxyHttp: 'ello:desktop:proxy:http',
  proxySseStart: 'ello:desktop:proxy:sse-start',
  proxySseStop: 'ello:desktop:proxy:sse-stop',
  notificationShow: 'ello:desktop:notification:show',
  desktopLog: 'ello:desktop:log',
  browserCreateTab: 'ello:desktop:browser:create-tab',
  browserSetBounds: 'ello:desktop:browser:set-bounds',
  browserNavigate: 'ello:desktop:browser:navigate',
  browserHistory: 'ello:desktop:browser:history',
  browserReload: 'ello:desktop:browser:reload',
  browserStop: 'ello:desktop:browser:stop',
  browserToggleDevTools: 'ello:desktop:browser:toggle-devtools',
  browserSwitchProfile: 'ello:desktop:browser:switch-profile',
  browserCloseTab: 'ello:desktop:browser:close-tab',
  browserGetCdpEndpoint: 'ello:desktop:browser:get-cdp-endpoint',
  browserCaptureScreenshot: 'ello:desktop:browser:capture-screenshot',
  browserSetInspectMode: 'ello:desktop:browser:set-inspect-mode',
  browserSyncComments: 'ello:desktop:browser:sync-comments',
  browserFocusComment: 'ello:desktop:browser:focus-comment',
  eventAgentCursor: 'ello:desktop:event:agent-cursor',
  eventHandoffRequired: 'ello:desktop:event:handoff-required',
  eventTabUpdated: 'ello:desktop:event:tab-updated',
  eventElementCommentAdded: 'ello:desktop:event:element-comment-added',
  eventElementCommentUpdated: 'ello:desktop:event:element-comment-updated',
  eventElementCommentDeleted: 'ello:desktop:event:element-comment-deleted',
  eventQuitHoldPrompt: 'ello:desktop:event:quit-hold-prompt',
  eventProxySse: 'ello:desktop:event:proxy-sse',
  eventNotificationClick: 'ello:desktop:event:notification-click',
} as const;

function subscribe(
  channel: string,
  listener: (payload: unknown) => void,
): () => void {
  const wrapped = (_event: unknown, payload: unknown) => {
    listener(payload);
  };
  ipcRenderer.on(channel, wrapped);
  return () => {
    ipcRenderer.removeListener(channel, wrapped);
  };
}

const api = Object.freeze({
  isElectron: true as const,
  platform: process.platform,
  setZoomFactor: (factor: number): number => {
    const clamped = clampZoomFactor(factor);
    webFrame.setZoomFactor(clamped);
    return clamped;
  },
  getLocalApiPort: () => ipcRenderer.invoke(CHANNELS.localApiPort),
  openIn: (target: string, targetPath: string, customApp?: string) =>
    ipcRenderer.invoke(CHANNELS.openIn, target, targetPath, customApp),
  openExternalUrl: (url: string) =>
    ipcRenderer.invoke(CHANNELS.openExternalUrl, url),
  setKeepAwake: (enabled: boolean) =>
    ipcRenderer.invoke(CHANNELS.setKeepAwake, enabled),
  setQuitHold: (enabled: boolean) =>
    ipcRenderer.invoke(CHANNELS.setQuitHold, enabled),
  confirmQuit: () => ipcRenderer.invoke(CHANNELS.confirmQuit),
  getDesktopState: () => ipcRenderer.invoke(CHANNELS.getState),
  readLocalToken: () => ipcRenderer.invoke(CHANNELS.localToken),
  loadRemoteToken: () => ipcRenderer.invoke(CHANNELS.remoteTokenLoad),
  saveRemoteToken: (token: string) =>
    ipcRenderer.invoke(CHANNELS.remoteTokenSave, token),
  clearRemoteToken: () => ipcRenderer.invoke(CHANNELS.remoteTokenClear),
  proxyHasToken: (source: string) =>
    ipcRenderer.invoke(CHANNELS.proxyHasToken, source),
  proxyHttp: (request: unknown) =>
    ipcRenderer.invoke(CHANNELS.proxyHttp, request),
  proxySseStart: (request: unknown) =>
    ipcRenderer.invoke(CHANNELS.proxySseStart, request),
  proxySseStop: (streamId: string) =>
    ipcRenderer.invoke(CHANNELS.proxySseStop, streamId),
  showNotification: (id: number, title: string, body: string) =>
    ipcRenderer.invoke(CHANNELS.notificationShow, id, title, body),
  desktopLog: (
    level: string,
    message: string,
    context?: Record<string, string>,
  ) => ipcRenderer.invoke(CHANNELS.desktopLog, level, message, context),
  createBrowserTab: (options?: unknown) =>
    ipcRenderer.invoke(CHANNELS.browserCreateTab, options),
  setBrowserTabBounds: (browserTabId: string, bounds: unknown) =>
    ipcRenderer.invoke(CHANNELS.browserSetBounds, browserTabId, bounds),
  navigateBrowserTab: (browserTabId: string, url: string) =>
    ipcRenderer.invoke(CHANNELS.browserNavigate, browserTabId, url),
  goBrowserHistory: (browserTabId: string, direction: 'back' | 'forward') =>
    ipcRenderer.invoke(CHANNELS.browserHistory, browserTabId, direction),
  reloadBrowserTab: (browserTabId: string) =>
    ipcRenderer.invoke(CHANNELS.browserReload, browserTabId),
  stopBrowserTab: (browserTabId: string) =>
    ipcRenderer.invoke(CHANNELS.browserStop, browserTabId),
  openDevTools: (browserTabId: string, forceOpen?: boolean) =>
    ipcRenderer.invoke(CHANNELS.browserToggleDevTools, browserTabId, forceOpen),
  switchProfile: (browserTabId: string, profileId: string) =>
    ipcRenderer.invoke(CHANNELS.browserSwitchProfile, browserTabId, profileId),
  closeBrowserTab: (browserTabId: string) =>
    ipcRenderer.invoke(CHANNELS.browserCloseTab, browserTabId),
  getBrowserCdpEndpoint: (browserTabId: string) =>
    ipcRenderer.invoke(CHANNELS.browserGetCdpEndpoint, browserTabId),
  captureBrowserScreenshot: (browserTabId: string, rect?: unknown) =>
    ipcRenderer.invoke(CHANNELS.browserCaptureScreenshot, browserTabId, rect),
  setBrowserInspectMode: (
    browserTabId: string,
    enabled: boolean,
    labels?: {
      placeholder?: string;
      cancelLabel?: string;
      submitLabel?: string;
      deleteLabel?: string;
      saveLabel?: string;
    },
  ) =>
    ipcRenderer.invoke(
      CHANNELS.browserSetInspectMode,
      browserTabId,
      enabled,
      labels,
    ),
  syncBrowserComments: (
    browserTabId: string,
    comments: readonly unknown[],
    labels?: Record<string, string | undefined>,
  ) =>
    ipcRenderer.invoke(
      CHANNELS.browserSyncComments,
      browserTabId,
      comments,
      labels,
    ),
  focusBrowserComment: (
    browserTabId: string,
    commentId: string,
    labels?: Record<string, string | undefined>,
  ) =>
    ipcRenderer.invoke(
      CHANNELS.browserFocusComment,
      browserTabId,
      commentId,
      labels,
    ),
  onAgentCursor: (listener: (payload: unknown) => void) =>
    subscribe(CHANNELS.eventAgentCursor, listener),
  onHandoffRequired: (listener: (payload: unknown) => void) =>
    subscribe(CHANNELS.eventHandoffRequired, listener),
  onTabUpdated: (listener: (payload: unknown) => void) =>
    subscribe(CHANNELS.eventTabUpdated, listener),
  onElementCommentAdded: (listener: (payload: unknown) => void) =>
    subscribe(CHANNELS.eventElementCommentAdded, listener),
  onElementCommentUpdated: (listener: (payload: unknown) => void) =>
    subscribe(CHANNELS.eventElementCommentUpdated, listener),
  onElementCommentDeleted: (listener: (payload: unknown) => void) =>
    subscribe(CHANNELS.eventElementCommentDeleted, listener),
  onQuitHoldPrompt: (listener: (payload: unknown) => void) =>
    subscribe(CHANNELS.eventQuitHoldPrompt, listener),
  onProxySseEvent: (listener: (payload: unknown) => void) =>
    subscribe(CHANNELS.eventProxySse, listener),
  onNotificationClick: (listener: (payload: unknown) => void) =>
    subscribe(CHANNELS.eventNotificationClick, listener),
});

contextBridge.exposeInMainWorld('elloDesktop', api);
