import type {
  BrowserAgentCursorEvent,
  BrowserCaptureFreezeFrameResult,
  BrowserCreateTabOptions,
  BrowserElementCommentDeletedEvent,
  BrowserElementCommentEvent,
  BrowserElementCommentUpdatedEvent,
  BrowserHandoffEvent,
  BrowserInspectLabels,
  BrowserScreenshotRect,
  BrowserScreenshotResult,
  BrowserSyncedCommentPin,
  BrowserTabBounds,
  BrowserTabSnapshot,
  DesktopBrowserDownloadDecision,
  DesktopDeepLinkEvent,
  DesktopLocale,
  DesktopLogLevel,
  DesktopNavHistoryEvent,
  DesktopNotificationClickEvent,
  DesktopQuitHoldPromptEvent,
  DesktopReadLocalTextFileRequest,
  DesktopReadLocalTextFileResult,
  DesktopResolveBrowserDownloadResult,
  DesktopThemeSource,
  DesktopThemeState,
  DesktopTitlebarDoubleClickResult,
  DesktopUnreadBadgeRequest,
  DesktopUnreadBadgeResult,
  DesktopUpdateStatus,
  DesktopWindowFocusResult,
  OpenInTarget,
  ProxyHttpRequest,
  ProxyHttpResponse,
  ProxySseEventPayload,
  ProxySseRequest,
  ProxySseStartResponse,
  ProxyTokenSource,
} from './types.js';

/** 借鉴 `defineRoute` 极简契约思想的请求/响应 IPC 路由描述（零运行时开销）。 */
export interface DesktopInvokeRoute<
  TChannel extends string,
  TArgs extends readonly unknown[],
  TResult,
> {
  readonly kind: 'invoke';
  readonly channel: TChannel;
  /** 仅用于 TypeScript 类型推导的幽灵字段，运行时恒为 `undefined`。 */
  readonly __args?: TArgs;
  readonly __result?: TResult;
}

/** 主进程向渲染器单向推送的 IPC 事件路由描述。 */
export interface DesktopEventRoute<TChannel extends string, TPayload> {
  readonly kind: 'event';
  readonly channel: TChannel;
  /** 仅用于 TypeScript 类型推导的幽灵字段，运行时恒为 `undefined`。 */
  readonly __payload?: TPayload;
}

/**
 * 全部受控请求/响应 IPC 契约映射表（唯一事实源）：
 * 明确不含任何明文 Token 读取通道，确保主 Bearer Token 永不离开主进程。
 */
export interface DesktopInvokeMap {
  openIn: DesktopInvokeRoute<
    'ello:desktop:open-in',
    [target: OpenInTarget, path: string, customApp?: string],
    { ok: true; target: OpenInTarget; path: string }
  >;
  openExternalUrl: DesktopInvokeRoute<
    'ello:desktop:open-external-url',
    [url: string],
    { ok: true }
  >;
  setKeepAwake: DesktopInvokeRoute<
    'ello:desktop:set-keep-awake',
    [enabled: boolean],
    { enabled: boolean }
  >;
  setQuitHold: DesktopInvokeRoute<
    'ello:desktop:set-quit-hold',
    [enabled: boolean],
    { enabled: boolean }
  >;
  localApiPort: DesktopInvokeRoute<'ello:desktop:local-api-port', [], number>;
  remoteTokenSave: DesktopInvokeRoute<
    'ello:desktop:token:remote-save',
    [token: string, profileId?: string],
    { ok: true }
  >;
  remoteTokenClear: DesktopInvokeRoute<
    'ello:desktop:token:remote-clear',
    [profileId?: string],
    { ok: true }
  >;
  proxyHasToken: DesktopInvokeRoute<
    'ello:desktop:proxy:has-token',
    [source: ProxyTokenSource, profileId?: string],
    boolean
  >;
  proxyHttp: DesktopInvokeRoute<
    'ello:desktop:proxy:http',
    [request: ProxyHttpRequest],
    ProxyHttpResponse
  >;
  proxySseStart: DesktopInvokeRoute<
    'ello:desktop:proxy:sse-start',
    [request: ProxySseRequest],
    ProxySseStartResponse
  >;
  proxySseStop: DesktopInvokeRoute<
    'ello:desktop:proxy:sse-stop',
    [streamId: string],
    { ok: true }
  >;
  notificationShow: DesktopInvokeRoute<
    'ello:desktop:notification:show',
    [id: number, title: string, body: string],
    { ok: true }
  >;
  desktopLog: DesktopInvokeRoute<
    'ello:desktop:log',
    [level: DesktopLogLevel, message: string, context?: Record<string, string>],
    { ok: true }
  >;
  browserCreateTab: DesktopInvokeRoute<
    'ello:desktop:browser:create-tab',
    [options?: BrowserCreateTabOptions],
    BrowserTabSnapshot
  >;
  browserSetBounds: DesktopInvokeRoute<
    'ello:desktop:browser:set-bounds',
    [browserTabId: string, bounds: BrowserTabBounds],
    BrowserTabSnapshot
  >;
  browserNavigate: DesktopInvokeRoute<
    'ello:desktop:browser:navigate',
    [browserTabId: string, url: string, allowedLocalRoot?: string],
    BrowserTabSnapshot
  >;
  browserHistory: DesktopInvokeRoute<
    'ello:desktop:browser:history',
    [browserTabId: string, direction: 'back' | 'forward'],
    BrowserTabSnapshot
  >;
  browserReload: DesktopInvokeRoute<
    'ello:desktop:browser:reload',
    [browserTabId: string],
    BrowserTabSnapshot
  >;
  browserStop: DesktopInvokeRoute<
    'ello:desktop:browser:stop',
    [browserTabId: string],
    BrowserTabSnapshot
  >;
  browserToggleDevTools: DesktopInvokeRoute<
    'ello:desktop:browser:toggle-devtools',
    [browserTabId: string, forceOpen?: boolean],
    BrowserTabSnapshot
  >;
  browserCloseTab: DesktopInvokeRoute<
    'ello:desktop:browser:close-tab',
    [browserTabId: string],
    { closed: boolean }
  >;
  browserCaptureScreenshot: DesktopInvokeRoute<
    'ello:desktop:browser:capture-screenshot',
    [browserTabId: string, rect?: BrowserScreenshotRect],
    BrowserScreenshotResult
  >;
  browserCaptureFreezeFrame: DesktopInvokeRoute<
    'ello:desktop:browser:capture-freeze-frame',
    [browserTabId: string],
    BrowserCaptureFreezeFrameResult | null
  >;
  browserSetInspectMode: DesktopInvokeRoute<
    'ello:desktop:browser:set-inspect-mode',
    [browserTabId: string, enabled: boolean, labels?: BrowserInspectLabels],
    BrowserTabSnapshot
  >;
  browserSyncComments: DesktopInvokeRoute<
    'ello:desktop:browser:sync-comments',
    [
      browserTabId: string,
      comments: readonly BrowserSyncedCommentPin[],
      labels?: BrowserInspectLabels,
    ],
    { syncedCount: number }
  >;
  browserFocusComment: DesktopInvokeRoute<
    'ello:desktop:browser:focus-comment',
    [browserTabId: string, commentId: string, labels?: BrowserInspectLabels],
    { focused: boolean }
  >;
  browserResolveDownload: DesktopInvokeRoute<
    'ello:desktop:browser:resolve-download',
    [
      browserTabId: string,
      downloadId: string,
      decision: DesktopBrowserDownloadDecision,
    ],
    DesktopResolveBrowserDownloadResult
  >;
  readLocalTextFile: DesktopInvokeRoute<
    'ello:desktop:fs:read-local-text',
    [request: DesktopReadLocalTextFileRequest],
    DesktopReadLocalTextFileResult
  >;
  windowTitlebarDoubleClick: DesktopInvokeRoute<
    'ello:desktop:window:titlebar-double-click',
    [],
    DesktopTitlebarDoubleClickResult
  >;
  windowFocus: DesktopInvokeRoute<
    'ello:desktop:window:focus',
    [],
    DesktopWindowFocusResult
  >;
  setThemeSource: DesktopInvokeRoute<
    'ello:desktop:set-theme-source',
    [theme: DesktopThemeSource],
    DesktopThemeState
  >;
  setLocale: DesktopInvokeRoute<
    'ello:desktop:set-locale',
    [locale: DesktopLocale],
    { locale: DesktopLocale }
  >;
  setUnreadBadge: DesktopInvokeRoute<
    'ello:desktop:set-unread-badge',
    [request: DesktopUnreadBadgeRequest],
    DesktopUnreadBadgeResult
  >;
  setZoomFactor: DesktopInvokeRoute<
    'ello:desktop:set-zoom-factor',
    [factor: number],
    { zoomFactor: number }
  >;
  getUpdateStatus: DesktopInvokeRoute<
    'ello:desktop:get-update-status',
    [],
    DesktopUpdateStatus
  >;
  checkForUpdates: DesktopInvokeRoute<
    'ello:desktop:check-for-updates',
    [],
    DesktopUpdateStatus
  >;
  consumePendingDeepLinks: DesktopInvokeRoute<
    'ello:desktop:consume-deep-links',
    [],
    readonly string[]
  >;
}

/** 全部受控主进程推送事件 IPC 契约映射表（唯一事实源）。 */
export interface DesktopEventMap {
  eventAgentCursor: DesktopEventRoute<
    'ello:desktop:event:agent-cursor',
    BrowserAgentCursorEvent
  >;
  eventHandoffRequired: DesktopEventRoute<
    'ello:desktop:event:handoff-required',
    BrowserHandoffEvent
  >;
  eventTabUpdated: DesktopEventRoute<
    'ello:desktop:event:tab-updated',
    BrowserTabSnapshot
  >;
  eventElementCommentAdded: DesktopEventRoute<
    'ello:desktop:event:element-comment-added',
    BrowserElementCommentEvent
  >;
  eventElementCommentUpdated: DesktopEventRoute<
    'ello:desktop:event:element-comment-updated',
    BrowserElementCommentUpdatedEvent
  >;
  eventElementCommentDeleted: DesktopEventRoute<
    'ello:desktop:event:element-comment-deleted',
    BrowserElementCommentDeletedEvent
  >;
  eventQuitHoldPrompt: DesktopEventRoute<
    'ello:desktop:event:quit-hold-prompt',
    DesktopQuitHoldPromptEvent
  >;
  eventProxySse: DesktopEventRoute<
    'ello:desktop:event:proxy-sse',
    ProxySseEventPayload
  >;
  eventNotificationClick: DesktopEventRoute<
    'ello:desktop:event:notification-click',
    DesktopNotificationClickEvent
  >;
  eventNavHistory: DesktopEventRoute<
    'ello:desktop:event:nav-history',
    DesktopNavHistoryEvent
  >;
  eventDeepLink: DesktopEventRoute<
    'ello:desktop:event:deep-link',
    DesktopDeepLinkEvent
  >;
  eventUpdateStatus: DesktopEventRoute<
    'ello:desktop:event:update-status',
    DesktopUpdateStatus
  >;
}

export type DesktopInvokeKey = keyof DesktopInvokeMap;
export type DesktopEventKey = keyof DesktopEventMap;

export type DesktopInvokeArgs<K extends DesktopInvokeKey> =
  DesktopInvokeMap[K] extends DesktopInvokeRoute<string, infer TArgs, unknown>
    ? TArgs
    : never;

export type DesktopInvokeResult<K extends DesktopInvokeKey> =
  DesktopInvokeMap[K] extends DesktopInvokeRoute<
    string,
    readonly unknown[],
    infer TResult
  >
    ? TResult
    : never;

export type DesktopEventPayload<K extends DesktopEventKey> =
  DesktopEventMap[K] extends DesktopEventRoute<string, infer TPayload>
    ? TPayload
    : never;

export type DesktopIpcChannels = {
  readonly [K in DesktopInvokeKey]: DesktopInvokeMap[K]['channel'];
} & {
  readonly [K in DesktopEventKey]: DesktopEventMap[K]['channel'];
};

export type DesktopInvokeChannel =
  DesktopInvokeMap[DesktopInvokeKey]['channel'];
export type DesktopEventChannel = DesktopEventMap[DesktopEventKey]['channel'];
export type DesktopIpcChannel = DesktopInvokeChannel | DesktopEventChannel;

/**
 * 经由 `contextBridge.exposeInMainWorld('elloDesktop', ...)` 暴露给渲染器的受控桌面桥接契约。
 * 严格隔离 `ipcRenderer`、Node 原语与明文 API Token：Renderer 只能通过主进程代理发起鉴权请求。
 */
export interface ElloDesktopBridge {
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
  saveRemoteToken(token: string, profileId?: string): Promise<{ ok: true }>;
  clearRemoteToken(profileId?: string): Promise<{ ok: true }>;
  proxyHasToken(source: ProxyTokenSource, profileId?: string): Promise<boolean>;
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
  createBrowserTab(
    options?: BrowserCreateTabOptions,
  ): Promise<BrowserTabSnapshot>;
  setBrowserTabBounds(
    browserTabId: string,
    bounds: BrowserTabBounds,
  ): Promise<BrowserTabSnapshot>;
  navigateBrowserTab(
    browserTabId: string,
    url: string,
    allowedLocalRoot?: string,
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
  closeBrowserTab(browserTabId: string): Promise<{ closed: boolean }>;
  captureBrowserScreenshot(
    browserTabId: string,
    rect?: BrowserScreenshotRect,
  ): Promise<BrowserScreenshotResult>;
  captureBrowserFreezeFrame?(
    browserTabId: string,
  ): Promise<BrowserCaptureFreezeFrameResult | null>;
  setBrowserInspectMode(
    browserTabId: string,
    enabled: boolean,
    labels?: BrowserInspectLabels,
  ): Promise<BrowserTabSnapshot>;
  syncBrowserComments(
    browserTabId: string,
    comments: readonly BrowserSyncedCommentPin[],
    labels?: BrowserInspectLabels,
  ): Promise<{ syncedCount: number }>;
  focusBrowserComment(
    browserTabId: string,
    commentId: string,
    labels?: BrowserInspectLabels,
  ): Promise<{ focused: boolean }>;
  resolveBrowserDownload?(
    browserTabId: string,
    downloadId: string,
    decision: DesktopBrowserDownloadDecision,
  ): Promise<DesktopResolveBrowserDownloadResult>;
  readLocalTextFile(
    request: DesktopReadLocalTextFileRequest,
  ): Promise<DesktopReadLocalTextFileResult>;
  windowTitlebarDoubleClick(): Promise<DesktopTitlebarDoubleClickResult>;
  focusWindow?(): Promise<DesktopWindowFocusResult>;
  setThemeSource?(theme: DesktopThemeSource): Promise<DesktopThemeState>;
  setLocale?(locale: DesktopLocale): Promise<{ locale: DesktopLocale }>;
  setUnreadBadge?(
    request: DesktopUnreadBadgeRequest,
  ): Promise<DesktopUnreadBadgeResult>;
  getUpdateStatus?(): Promise<DesktopUpdateStatus>;
  checkForUpdates?(): Promise<DesktopUpdateStatus>;
  consumePendingDeepLinks?(): Promise<readonly string[]>;
  onAgentCursor(
    listener: (payload: BrowserAgentCursorEvent) => void,
  ): () => void;
  onHandoffRequired(
    listener: (payload: BrowserHandoffEvent) => void,
  ): () => void;
  onTabUpdated(listener: (payload: BrowserTabSnapshot) => void): () => void;
  onElementCommentAdded(
    listener: (payload: BrowserElementCommentEvent) => void,
  ): () => void;
  onElementCommentUpdated(
    listener: (payload: BrowserElementCommentUpdatedEvent) => void,
  ): () => void;
  onElementCommentDeleted(
    listener: (payload: BrowserElementCommentDeletedEvent) => void,
  ): () => void;
  onQuitHoldPrompt(
    listener: (payload: DesktopQuitHoldPromptEvent) => void,
  ): () => void;
  onProxySseEvent(
    listener: (payload: ProxySseEventPayload) => void,
  ): () => void;
  onNotificationClick(
    listener: (payload: DesktopNotificationClickEvent) => void,
  ): () => void;
  onNavHistory?(
    listener: (payload: DesktopNavHistoryEvent) => void,
  ): () => void;
  onDeepLink?(listener: (payload: DesktopDeepLinkEvent) => void): () => void;
  onUpdateStatus?(listener: (payload: DesktopUpdateStatus) => void): () => void;
}
