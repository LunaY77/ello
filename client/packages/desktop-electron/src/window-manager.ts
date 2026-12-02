import { randomBytes } from 'node:crypto';

import { ElectronDebuggerLease, type CdpTargetResolver } from './cdp-proxy.js';
import type {
  ElectronBrowserWindow,
  ElectronRectangle,
  ElectronRuntime,
  ElectronWebContents,
  ElectronWebContentsView,
  ElectronWindowCloseEvent,
} from './electron-types.js';

const PROFILE_ID_PATTERN = /^[a-zA-Z0-9_-]{1,64}$/;
const DEFAULT_PROFILE_ID = 'default';
const DEFAULT_INITIAL_URL = 'http://localhost:5173';
const EVENT_TAB_UPDATED_CHANNEL = 'ello:desktop:event:tab-updated';

export interface BrowserTabBoundsInput {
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

export interface BrowserTabSnapshot {
  browser_tab_id: string;
  profile_id: string;
  partition_key: string;
  url: string;
  title: string;
  can_go_back: boolean;
  can_go_forward: boolean;
  devtools_open: boolean;
  is_loading: boolean;
  load_error: BrowserTabLoadError | null;
  visible: boolean;
  bounds: ElectronRectangle;
}

interface ManagedBrowserTab {
  browserTabId: string;
  profileId: string;
  partitionKey: string;
  view: ElectronWebContentsView;
  lease: ElectronDebuggerLease;
  attachedToWindow: boolean;
  visible: boolean;
  bounds: ElectronRectangle;
  lastUrl: string;
  isLoading: boolean;
  loadError: BrowserTabLoadError | null;
  detachWebContentsListeners: () => void;
}

/** 校验并构造 Electron 隔离会话分区键：`persist:ello-profile-<profileId>`。 */
export function buildProfilePartitionKey(profileId: string): {
  profileId: string;
  partitionKey: string;
} {
  const normalized = profileId.trim() || DEFAULT_PROFILE_ID;
  if (!PROFILE_ID_PATTERN.test(normalized)) {
    throw new Error(
      `Invalid browser profile id: "${profileId}". Use 1-64 alphanumeric, hyphen, or underscore characters.`,
    );
  }
  return {
    profileId: normalized,
    partitionKey: `persist:ello-profile-${normalized}`,
  };
}

/** 校验内嵌浏览器允许加载的 URL，仅放行 `http:` 与 `https:` 协议。 */
export function validateBrowserNavigationUrl(rawUrl: string): string {
  const trimmed = rawUrl.trim();
  if (!trimmed) {
    throw new Error('Navigation URL must not be empty');
  }
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    throw new Error(`Invalid URL: "${rawUrl}"`);
  }
  if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
    throw new Error(
      `Unsupported URL scheme "${parsed.protocol}". Only http and https are allowed.`,
    );
  }
  return parsed.toString();
}

/** 清理默认 User-Agent 中的 `Electron/...` 标记，避免公网站点降级或拦截。 */
export function sanitizeBrowserUserAgent(userAgent: string): string {
  return userAgent
    .replace(/\s*Electron\/[^\s]+/gi, '')
    .replace(/\s{2,}/g, ' ')
    .trim();
}

/** 判断 `loadURL` 抛错是否属于正常重定向引发的 `ERR_ABORTED`（`-3`）。 */
export function isErrAborted(error: unknown): boolean {
  if (!error || typeof error !== 'object') return false;
  const record = error as {
    code?: unknown;
    errno?: unknown;
    message?: unknown;
  };
  if (record.code === 'ERR_ABORTED' || record.errno === -3) {
    return true;
  }
  if (typeof record.message === 'string') {
    return (
      record.message.includes('ERR_ABORTED') || record.message.includes('(-3)')
    );
  }
  return false;
}

/** 将前端传入的浮点矩形裁剪为非负整数布局边界。 */
export function sanitizeBounds(input: {
  x: number;
  y: number;
  width: number;
  height: number;
}): ElectronRectangle {
  const toNonNegInt = (value: number): number =>
    Number.isFinite(value) ? Math.max(0, Math.round(value)) : 0;
  return {
    x: toNonNegInt(input.x),
    y: toNonNegInt(input.y),
    width: toNonNegInt(input.width),
    height: toNonNegInt(input.height),
  };
}

/** 生成统一 `btab_` 前缀的标签页唯一标识（遵循 A2 裁决）。 */
export function generateBrowserTabId(): string {
  return `btab_${randomBytes(8).toString('hex')}`;
}

/**
 * 管理 Ello 主 `BrowserWindow` 与基于 Electron 30+ `WebContentsView` 的隔离内嵌浏览器池。
 */
export class WindowManager implements CdpTargetResolver {
  private readonly runtime: ElectronRuntime;
  private readonly platform: NodeJS.Platform;
  private mainWindow: ElectronBrowserWindow | null = null;
  private quitting = false;
  private readonly tabs = new Map<string, ManagedBrowserTab>();
  private readonly onTabClosedCallbacks = new Set<
    (browserTabId: string) => void
  >();

  constructor(
    runtime: ElectronRuntime,
    options?: { platform?: NodeJS.Platform },
  ) {
    this.runtime = runtime;
    this.platform = options?.platform ?? process.platform;
  }

  /** 标记进程正在退出，macOS 下关闭主窗口不再拦截隐藏。 */
  setQuitting(quitting: boolean): void {
    this.quitting = quitting;
  }

  /** 注册标签页销毁回调（用于联动清理 `CdpWsProxy` 连接）。 */
  onTabClosed(callback: (browserTabId: string) => void): () => void {
    this.onTabClosedCallbacks.add(callback);
    return () => {
      this.onTabClosedCallbacks.delete(callback);
    };
  }

  /** 创建并加载承载 `@ello/app` 的主窗口（支持开发 `appUrl` 与生产 `distHtmlPath`）。 */
  async createMainWindow(options: {
    appUrl?: string;
    distHtmlPath?: string;
    preloadPath?: string;
    width?: number;
    height?: number;
    minWidth?: number;
    minHeight?: number;
  }): Promise<ElectronBrowserWindow> {
    if (this.mainWindow && !this.mainWindow.isDestroyed()) {
      this.showAndFocusMainWindow();
      return this.mainWindow;
    }
    const win = this.runtime.createBrowserWindow({
      width: options.width ?? 1200,
      height: options.height ?? 800,
      minWidth: options.minWidth ?? 720,
      minHeight: options.minHeight ?? 480,
      preloadPath: options.preloadPath,
      platform: this.platform,
    });
    this.mainWindow = win;

    // macOS 上关闭窗口只是隐藏，点 Dock / 托盘可重新显示；退出时才真正销毁。
    win.on('close', (rawEvent: unknown) => {
      if (this.platform === 'darwin' && !this.quitting) {
        const closeEvent = rawEvent as ElectronWindowCloseEvent | undefined;
        closeEvent?.preventDefault();
        win.hide?.();
      }
    });

    win.on('closed', () => {
      this.disposeAllTabs();
      if (this.mainWindow === win) {
        this.mainWindow = null;
      }
    });

    if (options.distHtmlPath && win.loadFile) {
      await win.loadFile(options.distHtmlPath);
    } else if (options.appUrl) {
      await win.loadURL(options.appUrl);
    } else {
      throw new Error('createMainWindow requires appUrl or distHtmlPath');
    }
    return win;
  }

  /** 显示、取消最小化并聚焦主窗口。 */
  showAndFocusMainWindow(): void {
    const win = this.getMainWindow();
    if (!win) return;
    if (win.isMinimized?.()) {
      win.restore?.();
    }
    win.show?.();
    win.focus?.();
  }

  /** 返回当前主窗口实例（未创建或已销毁时返回 null）。 */
  getMainWindow(): ElectronBrowserWindow | null {
    if (!this.mainWindow || this.mainWindow.isDestroyed()) {
      return null;
    }
    return this.mainWindow;
  }

  /** 创建或复用一个按 Profile 分区隔离的 `WebContentsView` 标签页。 */
  async createTab(options?: {
    browserTabId?: string;
    profileId?: string;
    url?: string;
    bounds?: BrowserTabBoundsInput;
  }): Promise<BrowserTabSnapshot> {
    const browserTabId =
      options?.browserTabId?.trim() || generateBrowserTabId();
    if (!browserTabId.startsWith('btab_')) {
      throw new Error(
        `browser_tab_id must start with "btab_", got "${browserTabId}"`,
      );
    }

    const existing = this.tabs.get(browserTabId);
    if (existing) {
      if (options?.bounds) {
        this.setTabBounds(browserTabId, options.bounds);
      }
      if (options?.url) {
        const nextUrl = validateBrowserNavigationUrl(options.url);
        const currentUrl =
          existing.view.webContents.getURL() || existing.lastUrl;
        if (nextUrl !== currentUrl) {
          await this.navigate(browserTabId, nextUrl);
        }
      }
      return this.snapshotTab(existing);
    }

    const { profileId, partitionKey } = buildProfilePartitionKey(
      options?.profileId ?? DEFAULT_PROFILE_ID,
    );
    const targetUrl = validateBrowserNavigationUrl(
      options?.url ?? DEFAULT_INITIAL_URL,
    );
    const session = this.runtime.session.fromPartition(partitionKey);
    const view = this.runtime.createWebContentsView({ session });
    const lease = new ElectronDebuggerLease(view.webContents);

    const managed: ManagedBrowserTab = {
      browserTabId,
      profileId,
      partitionKey,
      view,
      lease,
      attachedToWindow: false,
      visible: false,
      bounds: { x: 0, y: 0, width: 0, height: 0 },
      lastUrl: targetUrl,
      isLoading: false,
      loadError: null,
      detachWebContentsListeners: () => undefined,
    };
    this.tabs.set(browserTabId, managed);
    this.configureWebContents(managed);

    if (options?.bounds) {
      this.setTabBounds(browserTabId, options.bounds);
    }

    await this.loadUrlSafe(managed, targetUrl);
    return this.snapshotTab(managed);
  }

  /** 同步渲染器 `ResizeObserver` 上报的 `WebContentsView` 布局位置与可见态。 */
  setTabBounds(
    browserTabId: string,
    boundsInput: BrowserTabBoundsInput,
  ): BrowserTabSnapshot {
    const tab = this.requireTab(browserTabId);
    const bounds = sanitizeBounds(boundsInput);
    const shouldShow =
      boundsInput.visible && bounds.width > 0 && bounds.height > 0;
    tab.bounds = bounds;
    tab.visible = shouldShow;

    const mainWindow = this.getMainWindow();
    if (mainWindow) {
      if (shouldShow && !tab.attachedToWindow) {
        mainWindow.contentView.addChildView(tab.view);
        tab.attachedToWindow = true;
      } else if (!shouldShow && tab.attachedToWindow) {
        mainWindow.contentView.removeChildView(tab.view);
        tab.attachedToWindow = false;
      }
    }

    tab.view.setBounds(
      shouldShow ? bounds : { x: 0, y: 0, width: 0, height: 0 },
    );
    tab.view.setVisible?.(shouldShow);
    return this.snapshotTab(tab);
  }

  /** 导航指定标签页至目标 http(s) URL（自动忽略重定向引发的 `ERR_ABORTED`）。 */
  async navigate(
    browserTabId: string,
    rawUrl: string,
  ): Promise<BrowserTabSnapshot> {
    const tab = this.requireTab(browserTabId);
    const validUrl = validateBrowserNavigationUrl(rawUrl);
    tab.lastUrl = validUrl;
    tab.loadError = null;
    await this.loadUrlSafe(tab, validUrl);
    return this.snapshotTab(tab);
  }

  /** 执行前进或后退导航。 */
  navigateHistory(
    browserTabId: string,
    direction: 'back' | 'forward',
  ): BrowserTabSnapshot {
    const tab = this.requireTab(browserTabId);
    const wc = tab.view.webContents;
    tab.loadError = null;
    if (direction === 'back') {
      if (wc.navigationHistory?.canGoBack()) {
        wc.navigationHistory.goBack();
      } else if (wc.canGoBack?.()) {
        wc.goBack?.();
      }
    } else {
      if (wc.navigationHistory?.canGoForward()) {
        wc.navigationHistory.goForward();
      } else if (wc.canGoForward?.()) {
        wc.goForward?.();
      }
    }
    const snap = this.snapshotTab(tab);
    this.emitTabUpdated(tab);
    return snap;
  }

  /** 刷新指定标签页。 */
  reload(browserTabId: string): BrowserTabSnapshot {
    const tab = this.requireTab(browserTabId);
    tab.loadError = null;
    tab.view.webContents.reload();
    return this.snapshotTab(tab);
  }

  /** 停止正在加载的指定标签页。 */
  stopLoading(browserTabId: string): BrowserTabSnapshot {
    const tab = this.requireTab(browserTabId);
    tab.view.webContents.stop();
    tab.isLoading = false;
    this.emitTabUpdated(tab);
    return this.snapshotTab(tab);
  }

  /** 切换指定标签页的 Chrome DevTools 开关。 */
  toggleDevTools(
    browserTabId: string,
    forceOpen?: boolean,
  ): BrowserTabSnapshot {
    const tab = this.requireTab(browserTabId);
    const wc = tab.view.webContents;
    const nextOpen =
      forceOpen !== undefined ? forceOpen : !wc.isDevToolsOpened();
    if (nextOpen) {
      wc.openDevTools({ mode: 'detach' });
    } else {
      wc.closeDevTools();
    }
    this.emitTabUpdated(tab);
    return this.snapshotTab(tab);
  }

  /**
   * 切换标签页的隔离 Profile：在目标 `persist:ello-profile-<profileId>` 分区创建全新 `WebContentsView`，
   * 重新绑定生命周期监听与新窗口策略，保留当前 URL 与布局边界，并彻底释放旧视图与 debugger 租约。
   */
  async switchProfile(
    browserTabId: string,
    nextProfileId: string,
  ): Promise<BrowserTabSnapshot> {
    const existing = this.requireTab(browserTabId);
    const { profileId, partitionKey } = buildProfilePartitionKey(nextProfileId);
    if (existing.profileId === profileId) {
      return this.snapshotTab(existing);
    }

    const preservedUrl = existing.view.webContents.getURL() || existing.lastUrl;
    const preservedBounds: BrowserTabBoundsInput = {
      ...existing.bounds,
      visible: existing.visible,
    };

    this.destroyTabViewOnly(existing);

    const session = this.runtime.session.fromPartition(partitionKey);
    const nextView = this.runtime.createWebContentsView({ session });
    const nextLease = new ElectronDebuggerLease(nextView.webContents);

    existing.profileId = profileId;
    existing.partitionKey = partitionKey;
    existing.view = nextView;
    existing.lease = nextLease;
    existing.attachedToWindow = false;
    existing.isLoading = false;
    existing.loadError = null;
    this.configureWebContents(existing);

    this.setTabBounds(browserTabId, preservedBounds);
    const validUrl = validateBrowserNavigationUrl(preservedUrl);
    existing.lastUrl = validUrl;
    await this.loadUrlSafe(existing, validUrl);
    this.emitTabUpdated(existing);
    return this.snapshotTab(existing);
  }

  /** 截取指定标签页原生 `WebContentsView` 的 PNG 画面（供验收与诊断使用）。 */
  async captureTabScreenshot(browserTabId: string): Promise<Buffer> {
    const tab = this.requireTab(browserTabId);
    const wc = tab.view.webContents;
    if (!wc.capturePage) {
      throw new Error('capturePage is unavailable on this WebContents');
    }
    const image = await wc.capturePage();
    return image.toPNG();
  }

  /** 关闭单个标签页并清理其视图与 debugger 租约。 */
  destroyTab(browserTabId: string): boolean {
    const tab = this.tabs.get(browserTabId);
    if (!tab) return false;
    this.tabs.delete(browserTabId);
    this.destroyTabViewOnly(tab);
    for (const cb of this.onTabClosedCallbacks) {
      cb(browserTabId);
    }
    return true;
  }

  /** 清理全部托管的 `WebContentsView` 标签页与租约（退出/关窗时调用）。 */
  disposeAllTabs(): void {
    for (const browserTabId of [...this.tabs.keys()]) {
      this.destroyTab(browserTabId);
    }
  }

  /** 列出全部活跃标签页快照。 */
  listTabs(): BrowserTabSnapshot[] {
    return [...this.tabs.values()].map((tab) => this.snapshotTab(tab));
  }

  /** 实现 `CdpTargetResolver.listTabIds`。 */
  listTabIds(): string[] {
    return [...this.tabs.keys()];
  }

  /** 实现 `CdpTargetResolver.getLease`。 */
  getLease(browserTabId: string): ElectronDebuggerLease | null {
    const tab = this.tabs.get(browserTabId);
    if (!tab || tab.view.webContents.isDestroyed()) {
      return null;
    }
    return tab.lease;
  }

  /** 向主窗口渲染器推送桌面端事件（如 `browser.agent_cursor`、`browser.handoff_required`、`tab-updated`）。 */
  sendToRenderer(channel: string, payload: unknown): void {
    const win = this.getMainWindow();
    if (!win) return;
    win.webContents.send(channel, payload);
  }

  private configureWebContents(tab: ManagedBrowserTab): void {
    const wc: ElectronWebContents = tab.view.webContents;

    // 清理 Electron/... UA 标记，避免公网站点返回降级页或拦截。
    const currentUa = wc.getUserAgent?.();
    if (currentUa) {
      const cleanedUa = sanitizeBrowserUserAgent(currentUa);
      if (cleanedUa && cleanedUa !== currentUa) {
        wc.setUserAgent?.(cleanedUa);
      }
    }

    // 站内 http(s) 新窗口（如百度搜索结果 _blank 链接）直接在当前 WebContentsView 导航打开。
    wc.setWindowOpenHandler?.(({ url }) => {
      try {
        const validUrl = validateBrowserNavigationUrl(url);
        void this.navigate(tab.browserTabId, validUrl).catch(() => undefined);
      } catch {
        // 非 http(s) 链接直接拦截。
      }
      return { action: 'deny' };
    });

    const onStartLoading = () => {
      tab.isLoading = true;
      tab.loadError = null;
      this.emitTabUpdated(tab);
    };

    const onStopLoading = () => {
      tab.isLoading = false;
      const current = wc.getURL();
      if (current) {
        tab.lastUrl = current;
      }
      this.emitTabUpdated(tab);
    };

    const onNavigate = (_event: unknown, nextUrl: unknown) => {
      if (typeof nextUrl === 'string' && nextUrl) {
        tab.lastUrl = nextUrl;
      }
      tab.loadError = null;
      this.emitTabUpdated(tab);
    };

    const onTitleUpdated = () => {
      this.emitTabUpdated(tab);
    };

    const onFailLoad = (
      _event: unknown,
      errorCode: unknown,
      errorDescription: unknown,
      validatedURL: unknown,
      isMainFrame: unknown,
    ) => {
      // 忽略子 frame 失败与正常重定向中断（ERR_ABORTED = -3）。
      if (isMainFrame === false) return;
      if (errorCode === -3 || errorDescription === 'ERR_ABORTED') return;
      tab.isLoading = false;
      tab.loadError = {
        code:
          typeof errorDescription === 'string' && errorDescription
            ? errorDescription
            : `ERR_LOAD_${String(errorCode)}`,
        message:
          typeof errorDescription === 'string' && errorDescription
            ? errorDescription
            : 'Navigation failed',
        url:
          typeof validatedURL === 'string' && validatedURL
            ? validatedURL
            : tab.lastUrl,
      };
      this.emitTabUpdated(tab);
    };

    wc.on('did-start-loading', onStartLoading);
    wc.on('did-stop-loading', onStopLoading);
    wc.on('did-navigate', onNavigate);
    wc.on('did-navigate-in-page', onNavigate);
    wc.on('page-title-updated', onTitleUpdated);
    wc.on('did-fail-load', onFailLoad);

    tab.detachWebContentsListeners = () => {
      wc.removeListener('did-start-loading', onStartLoading);
      wc.removeListener('did-stop-loading', onStopLoading);
      wc.removeListener('did-navigate', onNavigate);
      wc.removeListener('did-navigate-in-page', onNavigate);
      wc.removeListener('page-title-updated', onTitleUpdated);
      wc.removeListener('did-fail-load', onFailLoad);
    };
  }

  private async loadUrlSafe(
    tab: ManagedBrowserTab,
    targetUrl: string,
  ): Promise<void> {
    try {
      await tab.view.webContents.loadURL(targetUrl);
    } catch (err) {
      if (isErrAborted(err)) {
        return;
      }
      tab.isLoading = false;
      tab.loadError = {
        code: 'ERR_NAVIGATION_FAILED',
        message: err instanceof Error ? err.message : String(err),
        url: targetUrl,
      };
      this.emitTabUpdated(tab);
      throw err;
    }
  }

  private emitTabUpdated(tab: ManagedBrowserTab): void {
    if (!this.tabs.has(tab.browserTabId)) return;
    if (tab.view.webContents.isDestroyed()) return;
    this.sendToRenderer(EVENT_TAB_UPDATED_CHANNEL, this.snapshotTab(tab));
  }

  private requireTab(browserTabId: string): ManagedBrowserTab {
    const tab = this.tabs.get(browserTabId);
    if (!tab) {
      throw new Error(`Unknown browser_tab_id: "${browserTabId}"`);
    }
    return tab;
  }

  private destroyTabViewOnly(tab: ManagedBrowserTab): void {
    tab.detachWebContentsListeners();
    tab.detachWebContentsListeners = () => undefined;
    tab.lease.forceDetach();
    const mainWindow = this.getMainWindow();
    if (mainWindow && tab.attachedToWindow) {
      mainWindow.contentView.removeChildView(tab.view);
      tab.attachedToWindow = false;
    }
    if (!tab.view.webContents.isDestroyed()) {
      tab.view.webContents.destroy?.();
    }
  }

  private snapshotTab(tab: ManagedBrowserTab): BrowserTabSnapshot {
    const wc = tab.view.webContents;
    const canGoBack =
      wc.navigationHistory?.canGoBack() ?? wc.canGoBack?.() ?? false;
    const canGoForward =
      wc.navigationHistory?.canGoForward() ?? wc.canGoForward?.() ?? false;
    return {
      browser_tab_id: tab.browserTabId,
      profile_id: tab.profileId,
      partition_key: tab.partitionKey,
      url: wc.getURL() || tab.lastUrl,
      title: wc.getTitle(),
      can_go_back: canGoBack,
      can_go_forward: canGoForward,
      devtools_open: wc.isDevToolsOpened(),
      is_loading: tab.isLoading || (wc.isLoading?.() ?? false),
      load_error: tab.loadError ? { ...tab.loadError } : null,
      visible: tab.visible,
      bounds: { ...tab.bounds },
    };
  }
}
