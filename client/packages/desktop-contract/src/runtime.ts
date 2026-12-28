/**
 * `@ello/desktop-contract` 唯一运行时模块：
 * 严禁引入任何非 `import type` 的外部/相对依赖，确保编译为 CommonJS 后零 `require()`，
 * 以便直接内联到 Electron `sandbox: true` 单文件 Preload 产物 `dist/preload-entry.cjs` 中。
 */
import type {
  DesktopEventKey,
  DesktopEventMap,
  DesktopEventPayload,
  DesktopEventRoute,
  DesktopInvokeArgs,
  DesktopInvokeKey,
  DesktopInvokeMap,
  DesktopInvokeResult,
  DesktopInvokeRoute,
  DesktopIpcChannels,
  ElloDesktopBridge,
} from './contract.js';
import type { DesktopIpcRendererLike, DesktopWebFrameLike } from './types.js';

/** 定义一条强类型请求/响应 IPC 路由（零第三方依赖）。 */
export function defineInvokeRoute<
  const TChannel extends string,
  TArgs extends readonly unknown[] = never,
  TResult = never,
>(channel: TChannel): DesktopInvokeRoute<TChannel, TArgs, TResult> {
  return Object.freeze({ kind: 'invoke' as const, channel });
}

/** 定义一条强类型主进程推送事件 IPC 路由（零第三方依赖）。 */
export function defineEventRoute<
  const TChannel extends string,
  TPayload = never,
>(channel: TChannel): DesktopEventRoute<TChannel, TPayload> {
  return Object.freeze({ kind: 'event' as const, channel });
}

/** 全部受控请求/响应 IPC 路由注册表（与 `DesktopInvokeMap` 编译期双向锁死）。 */
export const DESKTOP_INVOKE_ROUTES: Readonly<DesktopInvokeMap> =
  Object.freeze<DesktopInvokeMap>({
    openIn: defineInvokeRoute('ello:desktop:open-in'),
    openExternalUrl: defineInvokeRoute('ello:desktop:open-external-url'),
    setKeepAwake: defineInvokeRoute('ello:desktop:set-keep-awake'),
    setQuitHold: defineInvokeRoute('ello:desktop:set-quit-hold'),
    localApiPort: defineInvokeRoute('ello:desktop:local-api-port'),
    remoteTokenSave: defineInvokeRoute('ello:desktop:token:remote-save'),
    remoteTokenClear: defineInvokeRoute('ello:desktop:token:remote-clear'),
    proxyHasToken: defineInvokeRoute('ello:desktop:proxy:has-token'),
    proxyHttp: defineInvokeRoute('ello:desktop:proxy:http'),
    proxySseStart: defineInvokeRoute('ello:desktop:proxy:sse-start'),
    proxySseStop: defineInvokeRoute('ello:desktop:proxy:sse-stop'),
    notificationShow: defineInvokeRoute('ello:desktop:notification:show'),
    desktopLog: defineInvokeRoute('ello:desktop:log'),
    browserCreateTab: defineInvokeRoute('ello:desktop:browser:create-tab'),
    browserSetBounds: defineInvokeRoute('ello:desktop:browser:set-bounds'),
    browserNavigate: defineInvokeRoute('ello:desktop:browser:navigate'),
    browserHistory: defineInvokeRoute('ello:desktop:browser:history'),
    browserReload: defineInvokeRoute('ello:desktop:browser:reload'),
    browserStop: defineInvokeRoute('ello:desktop:browser:stop'),
    browserToggleDevTools: defineInvokeRoute(
      'ello:desktop:browser:toggle-devtools',
    ),
    browserCloseTab: defineInvokeRoute('ello:desktop:browser:close-tab'),
    browserCaptureScreenshot: defineInvokeRoute(
      'ello:desktop:browser:capture-screenshot',
    ),
    browserCaptureFreezeFrame: defineInvokeRoute(
      'ello:desktop:browser:capture-freeze-frame',
    ),
    browserSetInspectMode: defineInvokeRoute(
      'ello:desktop:browser:set-inspect-mode',
    ),
    browserSyncComments: defineInvokeRoute(
      'ello:desktop:browser:sync-comments',
    ),
    browserFocusComment: defineInvokeRoute(
      'ello:desktop:browser:focus-comment',
    ),
    browserResolveDownload: defineInvokeRoute(
      'ello:desktop:browser:resolve-download',
    ),
    readLocalTextFile: defineInvokeRoute('ello:desktop:fs:read-local-text'),
    windowTitlebarDoubleClick: defineInvokeRoute(
      'ello:desktop:window:titlebar-double-click',
    ),
    windowFocus: defineInvokeRoute('ello:desktop:window:focus'),
    setThemeSource: defineInvokeRoute('ello:desktop:set-theme-source'),
    setLocale: defineInvokeRoute('ello:desktop:set-locale'),
    setUnreadBadge: defineInvokeRoute('ello:desktop:set-unread-badge'),
    setZoomFactor: defineInvokeRoute('ello:desktop:set-zoom-factor'),
    getUpdateStatus: defineInvokeRoute('ello:desktop:get-update-status'),
    checkForUpdates: defineInvokeRoute('ello:desktop:check-for-updates'),
    consumePendingDeepLinks: defineInvokeRoute(
      'ello:desktop:consume-deep-links',
    ),
  });

/** 全部受控主进程推送事件 IPC 路由注册表（与 `DesktopEventMap` 编译期双向锁死）。 */
export const DESKTOP_EVENT_ROUTES: Readonly<DesktopEventMap> =
  Object.freeze<DesktopEventMap>({
    eventAgentCursor: defineEventRoute('ello:desktop:event:agent-cursor'),
    eventHandoffRequired: defineEventRoute(
      'ello:desktop:event:handoff-required',
    ),
    eventTabUpdated: defineEventRoute('ello:desktop:event:tab-updated'),
    eventElementCommentAdded: defineEventRoute(
      'ello:desktop:event:element-comment-added',
    ),
    eventElementCommentUpdated: defineEventRoute(
      'ello:desktop:event:element-comment-updated',
    ),
    eventElementCommentDeleted: defineEventRoute(
      'ello:desktop:event:element-comment-deleted',
    ),
    eventQuitHoldPrompt: defineEventRoute(
      'ello:desktop:event:quit-hold-prompt',
    ),
    eventProxySse: defineEventRoute('ello:desktop:event:proxy-sse'),
    eventNotificationClick: defineEventRoute(
      'ello:desktop:event:notification-click',
    ),
    eventNavHistory: defineEventRoute('ello:desktop:event:nav-history'),
    eventDeepLink: defineEventRoute('ello:desktop:event:deep-link'),
    eventUpdateStatus: defineEventRoute('ello:desktop:event:update-status'),
  });

/** 桌面端主进程、Preload 与渲染器共享的全部 IPC 通道常量（唯一事实源）。 */
export const DESKTOP_IPC_CHANNELS: DesktopIpcChannels = Object.freeze({
  openIn: DESKTOP_INVOKE_ROUTES.openIn.channel,
  openExternalUrl: DESKTOP_INVOKE_ROUTES.openExternalUrl.channel,
  setKeepAwake: DESKTOP_INVOKE_ROUTES.setKeepAwake.channel,
  setQuitHold: DESKTOP_INVOKE_ROUTES.setQuitHold.channel,
  localApiPort: DESKTOP_INVOKE_ROUTES.localApiPort.channel,
  remoteTokenSave: DESKTOP_INVOKE_ROUTES.remoteTokenSave.channel,
  remoteTokenClear: DESKTOP_INVOKE_ROUTES.remoteTokenClear.channel,
  proxyHasToken: DESKTOP_INVOKE_ROUTES.proxyHasToken.channel,
  proxyHttp: DESKTOP_INVOKE_ROUTES.proxyHttp.channel,
  proxySseStart: DESKTOP_INVOKE_ROUTES.proxySseStart.channel,
  proxySseStop: DESKTOP_INVOKE_ROUTES.proxySseStop.channel,
  notificationShow: DESKTOP_INVOKE_ROUTES.notificationShow.channel,
  desktopLog: DESKTOP_INVOKE_ROUTES.desktopLog.channel,
  browserCreateTab: DESKTOP_INVOKE_ROUTES.browserCreateTab.channel,
  browserSetBounds: DESKTOP_INVOKE_ROUTES.browserSetBounds.channel,
  browserNavigate: DESKTOP_INVOKE_ROUTES.browserNavigate.channel,
  browserHistory: DESKTOP_INVOKE_ROUTES.browserHistory.channel,
  browserReload: DESKTOP_INVOKE_ROUTES.browserReload.channel,
  browserStop: DESKTOP_INVOKE_ROUTES.browserStop.channel,
  browserToggleDevTools: DESKTOP_INVOKE_ROUTES.browserToggleDevTools.channel,
  browserCloseTab: DESKTOP_INVOKE_ROUTES.browserCloseTab.channel,
  browserCaptureScreenshot:
    DESKTOP_INVOKE_ROUTES.browserCaptureScreenshot.channel,
  browserCaptureFreezeFrame:
    DESKTOP_INVOKE_ROUTES.browserCaptureFreezeFrame.channel,
  browserSetInspectMode: DESKTOP_INVOKE_ROUTES.browserSetInspectMode.channel,
  browserSyncComments: DESKTOP_INVOKE_ROUTES.browserSyncComments.channel,
  browserFocusComment: DESKTOP_INVOKE_ROUTES.browserFocusComment.channel,
  browserResolveDownload: DESKTOP_INVOKE_ROUTES.browserResolveDownload.channel,
  readLocalTextFile: DESKTOP_INVOKE_ROUTES.readLocalTextFile.channel,
  windowTitlebarDoubleClick:
    DESKTOP_INVOKE_ROUTES.windowTitlebarDoubleClick.channel,
  windowFocus: DESKTOP_INVOKE_ROUTES.windowFocus.channel,
  setThemeSource: DESKTOP_INVOKE_ROUTES.setThemeSource.channel,
  setLocale: DESKTOP_INVOKE_ROUTES.setLocale.channel,
  setUnreadBadge: DESKTOP_INVOKE_ROUTES.setUnreadBadge.channel,
  setZoomFactor: DESKTOP_INVOKE_ROUTES.setZoomFactor.channel,
  getUpdateStatus: DESKTOP_INVOKE_ROUTES.getUpdateStatus.channel,
  checkForUpdates: DESKTOP_INVOKE_ROUTES.checkForUpdates.channel,
  consumePendingDeepLinks:
    DESKTOP_INVOKE_ROUTES.consumePendingDeepLinks.channel,
  eventAgentCursor: DESKTOP_EVENT_ROUTES.eventAgentCursor.channel,
  eventHandoffRequired: DESKTOP_EVENT_ROUTES.eventHandoffRequired.channel,
  eventTabUpdated: DESKTOP_EVENT_ROUTES.eventTabUpdated.channel,
  eventElementCommentAdded:
    DESKTOP_EVENT_ROUTES.eventElementCommentAdded.channel,
  eventElementCommentUpdated:
    DESKTOP_EVENT_ROUTES.eventElementCommentUpdated.channel,
  eventElementCommentDeleted:
    DESKTOP_EVENT_ROUTES.eventElementCommentDeleted.channel,
  eventQuitHoldPrompt: DESKTOP_EVENT_ROUTES.eventQuitHoldPrompt.channel,
  eventProxySse: DESKTOP_EVENT_ROUTES.eventProxySse.channel,
  eventNotificationClick: DESKTOP_EVENT_ROUTES.eventNotificationClick.channel,
  eventNavHistory: DESKTOP_EVENT_ROUTES.eventNavHistory.channel,
  eventDeepLink: DESKTOP_EVENT_ROUTES.eventDeepLink.channel,
  eventUpdateStatus: DESKTOP_EVENT_ROUTES.eventUpdateStatus.channel,
});

/** Electron 桌面渲染进程允许的最小与最大缩放倍率（对应 12–18px 字号区间及适度裕量）。 */
export const MIN_ZOOM_FACTOR = 0.75;
export const MAX_ZOOM_FACTOR = 1.5;

/** 将缩放倍率安全限幅到 `[0.75, 1.5]`；非有限数值或非正数回退为 `1`。 */
export function clampZoomFactor(factor: number): number {
  if (typeof factor !== 'number' || !Number.isFinite(factor) || factor <= 0) {
    return 1;
  }
  return Math.min(MAX_ZOOM_FACTOR, Math.max(MIN_ZOOM_FACTOR, factor));
}

export interface CreateDesktopBridgeOptions {
  ipcRenderer: DesktopIpcRendererLike;
  platform: string;
  webFrame?: DesktopWebFrameLike;
}

/**
 * 基于共享 IPC 契约构造冻结的 `window.elloDesktop` 桥接对象。
 * 主进程 `preload.ts` 与 `sandbox: true` 入口 `preload-entry.ts` 共同复用本工厂，消除重复手抄。
 */
export function createElloDesktopBridge(
  options: CreateDesktopBridgeOptions,
): Required<ElloDesktopBridge> {
  const { ipcRenderer, platform, webFrame } = options;

  const invoke = <K extends DesktopInvokeKey>(
    key: K,
    ...args: DesktopInvokeArgs<K>
  ): Promise<DesktopInvokeResult<K>> =>
    ipcRenderer.invoke(DESKTOP_INVOKE_ROUTES[key].channel, ...args) as Promise<
      DesktopInvokeResult<K>
    >;

  const subscribe = <K extends DesktopEventKey>(
    key: K,
    listener: (payload: DesktopEventPayload<K>) => void,
  ): (() => void) => {
    const channel = DESKTOP_EVENT_ROUTES[key].channel;
    const wrapped = (_event: unknown, payload: unknown) => {
      listener(payload as DesktopEventPayload<K>);
    };
    ipcRenderer.on(channel, wrapped);
    return () => {
      ipcRenderer.removeListener(channel, wrapped);
    };
  };

  const bridge: Required<ElloDesktopBridge> = {
    isElectron: true,
    platform,
    setZoomFactor: (factor) => {
      const clamped = clampZoomFactor(factor);
      webFrame?.setZoomFactor(clamped);
      // 同步返回 clamped 保持既有契约 100% 兼容，同时通过 FIFO IPC 通道通知主进程更新缓存并重算可见 WebContentsView DIP 边界。
      try {
        void Promise.resolve(invoke('setZoomFactor', clamped)).catch(
          () => undefined,
        );
      } catch {
        // 忽略渲染进程卸载或极简 stub 期间的同步 IPC 异常，避免打断首帧缩放。
      }
      return clamped;
    },
    getLocalApiPort: () => invoke('localApiPort'),
    openIn: (target, targetPath, customApp) =>
      invoke('openIn', target, targetPath, customApp),
    openExternalUrl: (url) => invoke('openExternalUrl', url),
    setKeepAwake: (enabled) => invoke('setKeepAwake', enabled),
    setQuitHold: (enabled) => invoke('setQuitHold', enabled),
    saveRemoteToken: (token, profileId) =>
      profileId !== undefined
        ? invoke('remoteTokenSave', token, profileId)
        : invoke('remoteTokenSave', token),
    clearRemoteToken: (profileId) =>
      profileId !== undefined
        ? invoke('remoteTokenClear', profileId)
        : invoke('remoteTokenClear'),
    proxyHasToken: (source, profileId) =>
      profileId !== undefined
        ? invoke('proxyHasToken', source, profileId)
        : invoke('proxyHasToken', source),
    proxyHttp: (request) => invoke('proxyHttp', request),
    proxySseStart: (request) => invoke('proxySseStart', request),
    proxySseStop: (streamId) => invoke('proxySseStop', streamId),
    showNotification: (id, title, body) =>
      invoke('notificationShow', id, title, body),
    desktopLog: (level, message, context) =>
      invoke('desktopLog', level, message, context),
    createBrowserTab: (tabOptions) => invoke('browserCreateTab', tabOptions),
    setBrowserTabBounds: (browserTabId, bounds) =>
      invoke('browserSetBounds', browserTabId, bounds),
    navigateBrowserTab: (browserTabId, url, allowedLocalRoot) =>
      invoke('browserNavigate', browserTabId, url, allowedLocalRoot),
    goBrowserHistory: (browserTabId, direction) =>
      invoke('browserHistory', browserTabId, direction),
    reloadBrowserTab: (browserTabId) => invoke('browserReload', browserTabId),
    stopBrowserTab: (browserTabId) => invoke('browserStop', browserTabId),
    openDevTools: (browserTabId, forceOpen) =>
      invoke('browserToggleDevTools', browserTabId, forceOpen),
    closeBrowserTab: (browserTabId) => invoke('browserCloseTab', browserTabId),
    captureBrowserScreenshot: (browserTabId, rect) =>
      invoke('browserCaptureScreenshot', browserTabId, rect),
    captureBrowserFreezeFrame: (browserTabId) =>
      invoke('browserCaptureFreezeFrame', browserTabId),
    setBrowserInspectMode: (browserTabId, enabled, labels) =>
      invoke('browserSetInspectMode', browserTabId, enabled, labels),
    syncBrowserComments: (browserTabId, comments, labels) =>
      invoke('browserSyncComments', browserTabId, comments, labels),
    focusBrowserComment: (browserTabId, commentId, labels) =>
      invoke('browserFocusComment', browserTabId, commentId, labels),
    resolveBrowserDownload: (browserTabId, downloadId, decision) =>
      invoke('browserResolveDownload', browserTabId, downloadId, decision),
    readLocalTextFile: (request) => invoke('readLocalTextFile', request),
    windowTitlebarDoubleClick: () => invoke('windowTitlebarDoubleClick'),
    focusWindow: () => invoke('windowFocus'),
    setThemeSource: (theme) => invoke('setThemeSource', theme),
    setLocale: (locale) => invoke('setLocale', locale),
    setUnreadBadge: (request) => invoke('setUnreadBadge', request),
    getUpdateStatus: () => invoke('getUpdateStatus'),
    checkForUpdates: () => invoke('checkForUpdates'),
    consumePendingDeepLinks: () => invoke('consumePendingDeepLinks'),
    onAgentCursor: (listener) => subscribe('eventAgentCursor', listener),
    onHandoffRequired: (listener) =>
      subscribe('eventHandoffRequired', listener),
    onTabUpdated: (listener) => subscribe('eventTabUpdated', listener),
    onElementCommentAdded: (listener) =>
      subscribe('eventElementCommentAdded', listener),
    onElementCommentUpdated: (listener) =>
      subscribe('eventElementCommentUpdated', listener),
    onElementCommentDeleted: (listener) =>
      subscribe('eventElementCommentDeleted', listener),
    onQuitHoldPrompt: (listener) => subscribe('eventQuitHoldPrompt', listener),
    onProxySseEvent: (listener) => subscribe('eventProxySse', listener),
    onNotificationClick: (listener) =>
      subscribe('eventNotificationClick', listener),
    onNavHistory: (listener) => subscribe('eventNavHistory', listener),
    onDeepLink: (listener) => subscribe('eventDeepLink', listener),
    onUpdateStatus: (listener) => subscribe('eventUpdateStatus', listener),
  };

  return Object.freeze(bridge);
}
