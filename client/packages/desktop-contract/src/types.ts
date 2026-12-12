/** 决策 A9 规定的桌面端 `Open in` 目标枚举。 */
export type OpenInTarget = 'finder' | 'vscode' | 'terminal' | 'custom';

/** 桌面诊断日志级别。 */
export type DesktopLogLevel = 'trace' | 'debug' | 'info' | 'warn' | 'error';

/** 主进程 API 代理凭据来源：`local` 读 `$ELLO_HOME/run/api.token`，`manual` 读 `safeStorage` 密文。 */
export type ProxyTokenSource = 'local' | 'manual';

export interface ProxyHttpRequest {
  source: ProxyTokenSource;
  baseUrl: string;
  method: string;
  path: string;
  headers?: Record<string, string>;
  body?: string;
  timeoutMs?: number;
  /** 仅用于连接页首次校验远端服务连通性的一次性临时 Token；落盘后主进程统一从安全存储读取。 */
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

/** 与 Electron `Rectangle` 同构的纯几何矩形结构，无 Electron 运行时依赖。 */
export interface DesktopRect {
  x: number;
  y: number;
  width: number;
  height: number;
}

export type BrowserScreenshotRect = DesktopRect;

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

export interface BrowserCreateTabOptions {
  browserTabId?: string;
  profileId?: string;
  url?: string;
  bounds?: BrowserTabBounds;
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
  bounds: DesktopRect;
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

export interface DesktopQuitHoldPromptEvent {
  remainingMs: number;
}

export interface DesktopNotificationClickEvent {
  id: number;
}

/** 申请受控本地 HTML 文件 `ello-preview://` 只读预览令牌的参数。 */
export interface DesktopAuthorizeHtmlPreviewRequest {
  /** 待预览的本地 HTML 文件路径（可为相对于 `allowedRoot` 的路径或绝对路径）。 */
  filePath: string;
  /** 工作区允许根目录绝对路径（主进程 `realpathSync` 严格校验，严禁逃逸）。 */
  allowedRoot: string;
  /** 可选令牌有效期（毫秒，主进程限幅）。 */
  ttlMs?: number;
}

/** 主进程签发的 `ello-preview://` 隔离沙箱预览授权结果。 */
export interface DesktopAuthorizeHtmlPreviewResult {
  token: string;
  previewUrl: string;
  partition: string;
  expiresAt: number;
}

/** 受控读取当前工作区之外本机只读文本文件（如内置 SKILL.md 或跨仓源码）的请求参数。 */
export interface DesktopReadLocalTextFileRequest {
  filePath: string;
}

/** 本机只读文本文件读取结果。 */
export interface DesktopReadLocalTextFileResult {
  path: string;
  content: string;
  sizeBytes: number;
}

/** 标题栏空白处双击动作结果（遵循 macOS 系统 `AppleActionOnDoubleClick` 偏好）。 */
export interface DesktopTitlebarDoubleClickResult {
  action: 'maximize' | 'unmaximize' | 'minimize' | 'none';
}

/** 最小 `ipcRenderer` 结构子集，供 Preload 桥接工厂在不依赖 Electron 类型包的条件下使用。 */
export interface DesktopIpcRendererLike {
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

/** 最小 `webFrame` 结构子集，用于渲染器真实缩放倍率设置。 */
export interface DesktopWebFrameLike {
  setZoomFactor(factor: number): void;
}
