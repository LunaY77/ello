/** 决策 A9 规定的桌面端 `Open in` 目标枚举。 */
export type OpenInTarget = 'finder' | 'vscode' | 'terminal' | 'custom';

export type DesktopLogLevel = 'trace' | 'debug' | 'info' | 'warn' | 'error';

export type ProxyTokenSource = 'local' | 'manual';

export interface ProxyHttpRequest {
  source: ProxyTokenSource;
  baseUrl: string;
  method: string;
  path: string;
  headers?: Record<string, string>;
  body?: string;
  timeoutMs?: number;
  ephemeralToken?: string;
}

export interface ProxyHttpResponse {
  status: number;
  headers: [string, string][];
  bodyBase64: string;
}

export interface ProxySseRequest {
  source: ProxyTokenSource;
  baseUrl: string;
  path: string;
  headers?: Record<string, string>;
  ephemeralToken?: string;
}

export interface ProxySseStartResponse {
  streamId: string;
  status: number;
  headers: [string, string][];
  bodyBase64: string | null;
}

export type ProxySseEventPayload =
  | { streamId: string; type: 'data'; chunkBase64: string }
  | { streamId: string; type: 'error'; message: string }
  | { streamId: string; type: 'end' };

export type OpenInOutcome =
  | {
      ok: true;
      mode: 'desktop' | 'clipboard';
      target: OpenInTarget;
      path: string;
    }
  | {
      ok: false;
      error: string;
    };

export interface BrowserTabBounds {
  x: number;
  y: number;
  width: number;
  height: number;
  visible: boolean;
}

export interface BrowserTabLoadError {
  code: string;
  message: string;
  url: string;
}

export interface BrowserScreenshotRect {
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface BrowserScreenshotResult {
  dataUrl: string;
  width: number;
  height: number;
  url: string;
  title: string;
}

export interface BrowserInspectLabels {
  placeholder?: string;
  cancelLabel?: string;
  submitLabel?: string;
  deleteLabel?: string;
  saveLabel?: string;
}

export interface BrowserElementCommentEvent {
  id: string;
  browser_tab_id: string;
  url: string;
  pageTitle: string;
  faviconUrl: string;
  tagName: string;
  idAttr: string;
  className: string;
  cssSelector: string;
  textSnippet: string;
  rect: BrowserScreenshotRect;
  comment: string;
  screenshotDataUrl: string;
  createdAt: string;
}

export interface BrowserSyncedCommentPin {
  id: string;
  url: string;
  cssSelector: string;
  comment: string;
  rect?: BrowserScreenshotRect;
}

export interface BrowserElementCommentUpdatedEvent {
  browser_tab_id: string;
  id: string;
  comment: string;
}

export interface BrowserElementCommentDeletedEvent {
  browser_tab_id: string;
  id: string;
}

export interface BrowserTabSnapshot {
  browser_tab_id: string;
  profile_id: string;
  partition_key: string;
  url: string;
  title: string;
  can_go_back: boolean;
  can_go_forward: boolean;
  devtools_open: boolean;
  inspect_mode?: boolean;
  is_loading?: boolean;
  load_error?: BrowserTabLoadError | null;
  visible: boolean;
  bounds: {
    x: number;
    y: number;
    width: number;
    height: number;
  };
}

export interface BrowserProfile {
  id: string;
  name: string;
  partitionKey: string;
  isDefault?: boolean;
}

export interface BrowserDevServer {
  port: number;
  host: string;
  url: string;
  processName: string;
  worktreeId?: string;
}

export interface BrowserAgentCursorEvent {
  browser_tab_id: string;
  x: number;
  y: number;
  action: string;
  label?: string | null;
}

export type BrowserHandoffReason =
  'passkey' | 'captcha' | 'login' | 'payment' | 'permission' | 'other';

export interface BrowserHandoffEvent {
  browser_tab_id: string;
  reason: BrowserHandoffReason;
  origin: string;
  inbox_item_id?: string | null;
  message?: string | null;
}

export interface DesktopShellState {
  platform: string;
  keepAwake: boolean;
  quitHold: boolean;
  tabs: BrowserTabSnapshot[];
}

/** Electron Preload 通过 `contextBridge.exposeInMainWorld('elloDesktop', ...)` 暴露的受控桌面桥接契约。 */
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
  confirmQuit(): Promise<{ ok: true }>;
  getDesktopState(): Promise<DesktopShellState>;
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
    bounds?: BrowserTabBounds;
  }): Promise<BrowserTabSnapshot>;
  setBrowserTabBounds(
    browserTabId: string,
    bounds: BrowserTabBounds,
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
    rect?: BrowserScreenshotRect,
  ): Promise<BrowserScreenshotResult>;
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
    listener: (payload: { remainingMs: number }) => void,
  ): () => void;
  onProxySseEvent(
    listener: (payload: ProxySseEventPayload) => void,
  ): () => void;
  onNotificationClick(listener: (payload: { id: number }) => void): () => void;
}

declare global {
  interface Window {
    elloDesktop?: ElloDesktopBridge;
  }
}
