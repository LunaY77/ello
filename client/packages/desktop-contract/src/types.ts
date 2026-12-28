/** 决策 A9 规定的桌面端 `Open in` 目标枚举。 */
export type OpenInTarget = 'finder' | 'vscode' | 'terminal' | 'custom';

/** 桌面诊断日志级别。 */
export type DesktopLogLevel = 'trace' | 'debug' | 'info' | 'warn' | 'error';

/** 主进程 API 代理凭据来源：`local` 读 `$ELLO_HOME/run/api.token`，`manual`/`paired` 读 `safeStorage` 密文。 */
export type ProxyTokenSource = 'local' | 'manual' | 'paired';

export interface ProxyHttpRequest {
  source: ProxyTokenSource;
  baseUrl: string;
  method: string;
  path: string;
  headers?: Record<string, string>;
  body?: string;
  timeoutMs?: number;
  /** 多主机场景下的主机书签 ID；主进程据此隔离读取对应 `safeStorage` 密文凭据。 */
  profileId?: string;
  /** 仅用于连接页首次校验远端服务连通性的一次性临时 Token；落盘后主进程统一从安全存储读取。 */
  ephemeralToken?: string;
  /** 免旧 Bearer Token 的匿名代理标记，主进程严格白名单放行 `POST /v1/pairing/exchange`。 */
  anonymous?: boolean;
}

export interface ProxyHttpResponse {
  status: number;
  headers: [string, string][];
  /** 原生二进制响应体（Electron IPC Structured Clone 直传，优先使用）。 */
  bodyBytes?: Uint8Array;
  /** 可选 Base64 响应体（仅在未提供 `bodyBytes` 时回退解码）。 */
  bodyBase64?: string;
}

export interface ProxySseRequest {
  source: ProxyTokenSource;
  baseUrl: string;
  path: string;
  headers?: Record<string, string>;
  /** 多主机场景下的主机书签 ID；主进程据此隔离读取对应 `safeStorage` 密文凭据。 */
  profileId?: string;
  ephemeralToken?: string;
}

export interface ProxySseStartResponse {
  streamId: string;
  status: number;
  headers: [string, string][];
  /** 非 2xx 或无流响应体的原生二进制载荷；正常开启流时为 `null`。 */
  bodyBytes?: Uint8Array | null;
  /** 可选 Base64 错误载荷；正常开启流时为 `null` 或省略。 */
  bodyBase64?: string | null;
}

export type ProxySseEventPayload =
  | {
      streamId: string;
      type: 'data';
      /** 原生二进制 SSE 分片（Electron IPC Structured Clone 直传，优先使用）。 */
      chunkBytes?: Uint8Array;
      /** 可选 Base64 SSE 分片（仅在未提供 `chunkBytes` 时回退解码）。 */
      chunkBase64?: string;
    }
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

/** 侧栏推开等布局过渡动画期间捕获的轻量瞬时冻结帧（零 load-wait，不可用时安全降级为 `null`）。 */
export interface BrowserCaptureFreezeFrameResult {
  dataUrl: string;
  width: number;
  height: number;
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
  /**
   * Optional workspace root directory authorized for local `file://` navigation
   * in this tab. Main process resolves via `realpathSync` and blocks traversal
   * outside this root or into sensitive directories (`~/.ello`, `~/.ssh`, `~/.aws`, etc.).
   */
  allowedLocalRoot?: string;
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

/** 桌面端受控文件下载确认决策（允许继续下载或拦截取消）。 */
export type DesktopBrowserDownloadDecision = 'allow' | 'cancel';

/** 桌面端受控文件下载确认 IPC 返回结果。 */
export interface DesktopResolveBrowserDownloadResult {
  ok: boolean;
  download_id: string;
  decision: DesktopBrowserDownloadDecision;
  reason?: 'resolved' | 'expired' | 'not_found';
}

export interface BrowserHandoffEvent {
  browser_tab_id: string;
  reason: BrowserHandoffReason;
  origin: string;
  inbox_item_id?: string | null;
  message?: string | null;
  category?: string | null;
  reason_label?: string | null;
  trigger_action?: string | null;
  trigger_selector?: string | null;
  initiated_by_bot_id?: string | null;
  initiated_by_bot_name?: string | null;
  domain?: string | null;
  filename?: string | null;
  size_bytes?: number | null;
  download_id?: string | null;
}

/** Electron 桌面原生主题来源（对齐 `nativeTheme.themeSource`）。 */
export type DesktopThemeSource = 'system' | 'light' | 'dark';

/** Electron 桌面界面语言（与渲染层 `Locale` 保持一致）。 */
export type DesktopLocale = 'zh-CN' | 'en';

/** 桌面主题与首帧背景色同步结果。 */
export interface DesktopThemeState {
  themeSource: DesktopThemeSource;
  shouldUseDarkColors: boolean;
  backgroundColor: string;
}

/**
 * 桌面未读角标与窗口标题未读提示同步请求：
 * - `count`：未静音的未读会话数；
 * - `hasNeedsYou`：是否存在待人类拍板的 P0 `Needs you` 项；
 * - `title`：可选的基础窗口标题（缺省 `'Ello'`）。
 */
export interface DesktopUnreadBadgeRequest {
  count: number;
  hasNeedsYou?: boolean;
  title?: string;
}

/** 桌面未读角标同步结果。 */
export interface DesktopUnreadBadgeResult {
  ok: true;
  count: number;
  hasNeedsYou: boolean;
  badgeText: string;
  windowTitle: string;
}

/** 桌面主窗口唤起与聚焦结果。 */
export interface DesktopWindowFocusResult {
  ok: true;
  focused: boolean;
}

export interface DesktopQuitHoldPromptEvent {
  remainingMs: number;
}

export interface DesktopNotificationClickEvent {
  id: number;
}

/** 桌面端原生历史导航菜单触发方向。 */
export type DesktopNavHistoryDirection = 'back' | 'forward';

/** 主进程经原生应用菜单或嵌套浏览器视图转发至渲染器的历史导航事件载荷。 */
export interface DesktopNavHistoryEvent {
  direction: DesktopNavHistoryDirection;
  /** 当触发源位于嵌套原生 `WebContentsView` 时为 `true`，渲染器无需受主框架历史聚焦元素干扰。 */
  fromBrowserView?: boolean;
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

/** 桌面端轻量无证书友好的 GitHub Release 版本检测只读快照。 */
export interface DesktopUpdateStatus {
  currentVersion: string;
  latestVersion: string | null;
  updateAvailable: boolean;
  releaseUrl: string | null;
  checkedAt: string | null;
}

/** 主进程捕获并严格校验后的 `ello://` 自定义协议深链事件载荷。 */
export interface DesktopDeepLinkEvent {
  url: string;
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
