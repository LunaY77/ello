import { randomBytes } from 'node:crypto';

import {
  DESKTOP_IPC_CHANNELS,
  type BrowserScreenshotResult,
  type BrowserTabBounds,
  type BrowserTabLoadError,
  type BrowserTabSnapshot,
} from '@ello/desktop-contract';

import { ElectronDebuggerLease, type CdpTargetResolver } from './cdp-proxy.js';
import { attachElloVisualFrameGuard } from './preview-protocol.js';
import type {
  ElectronBrowserWindow,
  ElectronRectangle,
  ElectronRuntime,
  ElectronWebContents,
  ElectronWebContentsView,
  ElectronWindowCloseEvent,
} from './electron-types.js';

import {
  buildClearPinsScript,
  buildDisableInspectScript,
  buildEnableInspectScript,
  buildSyncPinsScript,
  clampCaptureRect,
  generateInspectNonce,
  normalizeCommentPageKey,
  parseInspectConsoleMessage,
  parsePinConsoleMessage,
  type BrowserElementCommentDeletedPayload,
  type BrowserElementCommentPayload,
  type BrowserElementCommentUpdatedPayload,
  type BrowserSyncedCommentPin,
  type InspectUiLabels,
} from './inspect-script.js';

const PROFILE_ID_PATTERN = /^[a-zA-Z0-9_-]{1,64}$/;
const DEFAULT_PROFILE_ID = 'default';

/** 跨多 Bot Space 后台隐藏保活的原生 `WebContentsView` 最大数量（超出按 LRU 回收）。 */
export const MAX_HIDDEN_KEEP_ALIVE_TABS = 6;

/** `captureTabScreenshotResult` 返回的截图载荷。 */
export type {
  BrowserScreenshotResult,
  BrowserTabLoadError,
  BrowserTabSnapshot,
};

export type BrowserTabBoundsInput = BrowserTabBounds;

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
  faviconUrl: string;
  isLoading: boolean;
  loadError: BrowserTabLoadError | null;
  inspectMode: boolean;
  inspectNonce: string | null;
  pinNonce: string | null;
  syncedComments: BrowserSyncedCommentPin[];
  commentLabels?: InspectUiLabels;
  pendingFocusCommentId: string | null;
  /** 单调递增访问序号，用于跨 Bot Space 隐藏保活池 6-LRU 回收。 */
  lastAccessedSeq: number;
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

/** 从 Electron `loadURL` 异常中提取结构化错误码（如 `ERR_CONNECTION_REFUSED`）。 */
export function extractBrowserLoadErrorCode(error: unknown): string {
  if (error && typeof error === 'object') {
    const record = error as { code?: unknown; message?: unknown };
    if (typeof record.code === 'string' && record.code.trim()) {
      return record.code.trim();
    }
    if (typeof record.message === 'string') {
      const match = /\b(ERR_[A-Z0-9_]+)\b/.exec(record.message);
      if (match?.[1]) {
        return match[1];
      }
    }
  }
  return 'ERR_NAVIGATION_FAILED';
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
  private readonly maxHiddenKeepAliveTabs: number;
  private mainWindow: ElectronBrowserWindow | null = null;
  private quitting = false;
  private accessSeq = 0;
  private readonly tabs = new Map<string, ManagedBrowserTab>();
  private readonly onTabClosedCallbacks = new Set<
    (browserTabId: string) => void
  >();

  constructor(
    runtime: ElectronRuntime,
    options?: {
      platform?: NodeJS.Platform;
      maxHiddenKeepAliveTabs?: number;
    },
  ) {
    this.runtime = runtime;
    this.platform = options?.platform ?? process.platform;
    this.maxHiddenKeepAliveTabs = Math.max(
      1,
      Math.floor(options?.maxHiddenKeepAliveTabs ?? MAX_HIDDEN_KEEP_ALIVE_TABS),
    );
  }

  private touchTab(tab: ManagedBrowserTab): void {
    this.accessSeq += 1;
    tab.lastAccessedSeq = this.accessSeq;
  }

  /**
   * 隐藏保活池 LRU 回收：跨多个 Bot 累计隐藏视图超过上限（默认 6 个）时，
   * 仅回收最久未访问的隐藏 `WebContentsView`（绝不回收当前可见视图）。
   */
  private evictExcessHiddenTabs(protectedTabId?: string): string[] {
    const hidden = [...this.tabs.values()].filter((tab) => !tab.visible);
    if (hidden.length <= this.maxHiddenKeepAliveTabs) {
      return [];
    }
    hidden.sort((a, b) => a.lastAccessedSeq - b.lastAccessedSeq);
    const evicted: string[] = [];
    let excess = hidden.length - this.maxHiddenKeepAliveTabs;
    for (const candidate of hidden) {
      if (excess <= 0) break;
      if (candidate.browserTabId === protectedTabId) continue;
      if (this.destroyTab(candidate.browserTabId)) {
        evicted.push(candidate.browserTabId);
        excess -= 1;
      }
    }
    return evicted;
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
    const detachVisualFrameGuard = attachElloVisualFrameGuard(win.webContents);

    // macOS 上关闭窗口只是隐藏，点 Dock / 托盘可重新显示；退出时才真正销毁。
    win.on('close', (rawEvent: unknown) => {
      if (this.platform === 'darwin' && !this.quitting) {
        const closeEvent = rawEvent as ElectronWindowCloseEvent | undefined;
        closeEvent?.preventDefault();
        win.hide?.();
      }
    });

    win.on('closed', () => {
      detachVisualFrameGuard();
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
      this.touchTab(existing);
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
    const rawInitialUrl = options?.url?.trim() ?? '';
    const targetUrl = rawInitialUrl
      ? validateBrowserNavigationUrl(rawInitialUrl)
      : '';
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
      faviconUrl: '',
      isLoading: false,
      loadError: null,
      inspectMode: false,
      inspectNonce: null,
      pinNonce: null,
      syncedComments: [],
      commentLabels: undefined,
      pendingFocusCommentId: null,
      lastAccessedSeq: ++this.accessSeq,
      detachWebContentsListeners: () => undefined,
    };
    this.tabs.set(browserTabId, managed);
    this.configureWebContents(managed);

    if (options?.bounds) {
      this.setTabBounds(browserTabId, options.bounds);
    } else {
      this.evictExcessHiddenTabs(browserTabId);
    }

    if (targetUrl) {
      await this.loadUrlSafe(managed, targetUrl);
    }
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
    if (shouldShow) {
      this.touchTab(tab);
    }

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
    if (!shouldShow) {
      this.evictExcessHiddenTabs(browserTabId);
    }
    return this.snapshotTab(tab);
  }

  /** 导航指定标签页至目标 http(s) URL（自动忽略重定向引发的 `ERR_ABORTED`）。 */
  async navigate(
    browserTabId: string,
    rawUrl: string,
  ): Promise<BrowserTabSnapshot> {
    const tab = this.requireTab(browserTabId);
    this.touchTab(tab);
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
    existing.inspectMode = false;
    existing.inspectNonce = null;
    existing.pinNonce = null;
    existing.faviconUrl = '';
    this.configureWebContents(existing);

    this.setTabBounds(browserTabId, preservedBounds);
    if (preservedUrl.trim()) {
      const validUrl = validateBrowserNavigationUrl(preservedUrl);
      existing.lastUrl = validUrl;
      await this.loadUrlSafe(existing, validUrl);
    } else {
      existing.lastUrl = '';
    }
    this.emitTabUpdated(existing);
    return this.snapshotTab(existing);
  }

  private async captureTabPngWithFallback(
    tab: ManagedBrowserTab,
    clipped: ElectronRectangle | undefined,
  ): Promise<{ png: Buffer; width: number; height: number }> {
    const wc = tab.view.webContents;
    const fallbackWidth = clipped?.width ?? tab.bounds.width;
    const fallbackHeight = clipped?.height ?? tab.bounds.height;

    if (wc.capturePage) {
      try {
        const image = clipped
          ? await wc.capturePage(clipped)
          : await wc.capturePage();
        const png = image.toPNG();
        const size = image.getSize?.();
        return {
          png,
          width: size?.width ?? fallbackWidth,
          height: size?.height ?? fallbackHeight,
        };
      } catch (captureErr) {
        // macOS 锁屏/后台 Space 下 `capturePage` 可能报 display surface 不可用，临时租用 CDP 降级到 Page.captureScreenshot 保障零中断。
        let res: { data?: unknown } | null;
        const consumerId = `screenshot-${randomBytes(4).toString('hex')}`;
        let acquired = false;
        try {
          tab.lease.acquire(consumerId);
          acquired = true;
          res = (await tab.lease.sendCommand('Page.captureScreenshot', {
            format: 'png',
            ...(clipped
              ? {
                  clip: {
                    x: clipped.x,
                    y: clipped.y,
                    width: clipped.width,
                    height: clipped.height,
                    scale: 1,
                  },
                }
              : {}),
          })) as { data?: unknown } | null;
        } catch {
          res = null;
        } finally {
          if (acquired) {
            tab.lease.release(consumerId);
          }
        }
        if (res && typeof res.data === 'string' && res.data.length > 0) {
          return {
            png: Buffer.from(res.data, 'base64'),
            width: fallbackWidth,
            height: fallbackHeight,
          };
        }
        throw captureErr;
      }
    }
    throw new Error('capturePage is unavailable on this WebContents');
  }

  /** 截取指定标签页原生 `WebContentsView` 的 PNG 原始字节（可选安全裁剪矩形）。 */
  async captureTabScreenshot(
    browserTabId: string,
    rect?: ElectronRectangle,
  ): Promise<Buffer> {
    const tab = this.requireTab(browserTabId);
    const clipped = rect ? clampCaptureRect(rect, tab.bounds, 0) : undefined;
    const { png } = await this.captureTabPngWithFallback(tab, clipped);
    return png;
  }

  /** 截取指定标签页原生 `WebContentsView` 并返回结构化 `dataUrl`、尺寸与页面元数据。 */
  async captureTabScreenshotResult(
    browserTabId: string,
    rect?: ElectronRectangle,
  ): Promise<BrowserScreenshotResult> {
    const tab = this.requireTab(browserTabId);
    const wc = tab.view.webContents;
    const clipped = rect ? clampCaptureRect(rect, tab.bounds, 0) : undefined;
    const { png, width, height } = await this.captureTabPngWithFallback(
      tab,
      clipped,
    );
    return {
      dataUrl: `data:image/png;base64,${png.toString('base64')}`,
      width,
      height,
      url: wc.getURL() || tab.lastUrl,
      title: wc.getTitle(),
    };
  }

  /**
   * 开关指定标签页的元素拾取模式（Closed Shadow DOM + 一次性随机 Nonce + 原地锚定批注浮窗，零页面污染）。
   */
  async setInspectMode(
    browserTabId: string,
    enabled: boolean,
    labels?: InspectUiLabels,
  ): Promise<BrowserTabSnapshot> {
    const tab = this.requireTab(browserTabId);
    const wc = tab.view.webContents;
    if (enabled) {
      const nonce = generateInspectNonce();
      tab.inspectMode = true;
      tab.inspectNonce = nonce;
      if (wc.executeJavaScript && !wc.isDestroyed()) {
        await wc.executeJavaScript(
          buildEnableInspectScript(nonce, labels),
          true,
        );
      }
    } else {
      const prevNonce = tab.inspectNonce;
      tab.inspectMode = false;
      tab.inspectNonce = null;
      if (wc.executeJavaScript && !wc.isDestroyed()) {
        await wc
          .executeJavaScript(buildDisableInspectScript(prevNonce), true)
          .catch(() => undefined);
      }
    }
    this.emitTabUpdated(tab);
    return this.snapshotTab(tab);
  }

  /**
   * 同步当前会话的全部网页元素批注至目标标签页：仅在当前页面 URL 匹配时注入右侧边缘 Pin 图标，
   * 并在后续导航/刷新后自动重同步，避免残留幽灵图标。
   */
  async syncCommentPins(
    browserTabId: string,
    comments: readonly BrowserSyncedCommentPin[],
    labels?: InspectUiLabels,
  ): Promise<{ syncedCount: number }> {
    const tab = this.requireTab(browserTabId);
    tab.syncedComments = comments.map((item) => ({
      id: item.id,
      url: item.url,
      cssSelector: item.cssSelector,
      comment: item.comment,
      rect: item.rect ? { ...item.rect } : undefined,
    }));
    if (labels) {
      tab.commentLabels = labels;
    }
    if (
      tab.pendingFocusCommentId &&
      !tab.syncedComments.some((c) => c.id === tab.pendingFocusCommentId)
    ) {
      tab.pendingFocusCommentId = null;
    }
    const { syncedCount } = await this.refreshCommentPins(tab);
    return { syncedCount };
  }

  /**
   * 聚焦并展开指定批注在页面右侧边缘的蓝色发光 Pin 及原地编辑浮窗（`Delete / Cancel / Save Comment`）。
   * 若页面正在跳转中，自动排队至 `did-finish-load` 后立即弹出。
   */
  async focusCommentPin(
    browserTabId: string,
    commentId: string,
    labels?: InspectUiLabels,
  ): Promise<{ focused: boolean }> {
    const tab = this.requireTab(browserTabId);
    if (labels) {
      tab.commentLabels = labels;
    }
    tab.pendingFocusCommentId = commentId;
    const { focused } = await this.refreshCommentPins(tab);
    return { focused };
  }

  private async refreshCommentPins(
    tab: ManagedBrowserTab,
  ): Promise<{ syncedCount: number; focused: boolean }> {
    const wc = tab.view.webContents;
    if (!wc.executeJavaScript || wc.isDestroyed()) {
      return { syncedCount: 0, focused: false };
    }

    const currentUrl = wc.getURL() || tab.lastUrl;
    const currentKey = normalizeCommentPageKey(currentUrl);
    const matching = tab.syncedComments.filter(
      (item) => normalizeCommentPageKey(item.url) === currentKey,
    );

    if (matching.length === 0) {
      if (tab.pinNonce) {
        const prevPinNonce = tab.pinNonce;
        tab.pinNonce = null;
        await wc
          .executeJavaScript(buildClearPinsScript(prevPinNonce), false)
          .catch(() => undefined);
      }
      return { syncedCount: 0, focused: false };
    }

    if (!tab.pinNonce) {
      tab.pinNonce = generateInspectNonce();
    }
    const focusMatch =
      tab.pendingFocusCommentId &&
      matching.some((item) => item.id === tab.pendingFocusCommentId) &&
      !tab.isLoading
        ? tab.pendingFocusCommentId
        : null;

    await wc
      .executeJavaScript(
        buildSyncPinsScript(
          tab.pinNonce,
          matching,
          focusMatch,
          tab.commentLabels,
        ),
        Boolean(focusMatch),
      )
      .catch(() => undefined);

    if (focusMatch) {
      tab.pendingFocusCommentId = null;
    }
    return { syncedCount: matching.length, focused: Boolean(focusMatch) };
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
      void this.refreshCommentPins(tab);
    };

    const onNavigate = (_event: unknown, nextUrl: unknown) => {
      if (typeof nextUrl === 'string' && nextUrl) {
        try {
          const prevOrigin = new URL(tab.lastUrl).origin;
          const nextOrigin = new URL(nextUrl).origin;
          if (prevOrigin !== nextOrigin) {
            tab.faviconUrl = '';
          }
        } catch {
          tab.faviconUrl = '';
        }
        tab.lastUrl = nextUrl;
      }
      tab.loadError = null;
      if (tab.inspectMode || tab.inspectNonce) {
        tab.inspectMode = false;
        tab.inspectNonce = null;
      }
      this.emitTabUpdated(tab);
      void this.refreshCommentPins(tab);
    };

    const onTitleUpdated = () => {
      this.emitTabUpdated(tab);
    };

    const onFaviconUpdated = (_event: unknown, favicons: unknown) => {
      if (
        Array.isArray(favicons) &&
        typeof favicons[0] === 'string' &&
        favicons[0].trim()
      ) {
        tab.faviconUrl = favicons[0].trim().slice(0, 512);
      }
    };

    const onConsoleMessage = (...args: unknown[]) => {
      if (!tab.inspectNonce && !tab.pinNonce) return;
      // Electron 40 传入单一事件对象 `{ message }`，旧签名则为 `(event, level, message)`，双兼容读取。
      const first = args[0];
      let rawMessage: string | null = null;
      if (
        first &&
        typeof first === 'object' &&
        'message' in first &&
        typeof (first as { message?: unknown }).message === 'string'
      ) {
        rawMessage = (first as { message: string }).message;
      } else if (typeof args[2] === 'string') {
        rawMessage = args[2];
      }
      if (!rawMessage) return;

      // 优先检查右侧边缘 Pin 浮窗的编辑/删除回传（常量时间 Nonce 校验）
      const parsedPin = parsePinConsoleMessage(rawMessage, tab.pinNonce);
      if (parsedPin) {
        if (parsedPin.kind === 'focus-closed') {
          tab.pendingFocusCommentId = null;
          return;
        }
        if (parsedPin.kind === 'update') {
          tab.syncedComments = tab.syncedComments.map((item) =>
            item.id === parsedPin.id
              ? { ...item, comment: parsedPin.comment }
              : item,
          );
          const payload: BrowserElementCommentUpdatedPayload = {
            browser_tab_id: tab.browserTabId,
            id: parsedPin.id,
            comment: parsedPin.comment,
          };
          this.sendToRenderer(
            DESKTOP_IPC_CHANNELS.eventElementCommentUpdated,
            payload,
          );
          return;
        }
        tab.syncedComments = tab.syncedComments.filter(
          (item) => item.id !== parsedPin.id,
        );
        const payload: BrowserElementCommentDeletedPayload = {
          browser_tab_id: tab.browserTabId,
          id: parsedPin.id,
        };
        this.sendToRenderer(
          DESKTOP_IPC_CHANNELS.eventElementCommentDeleted,
          payload,
        );
        return;
      }

      const parsed = parseInspectConsoleMessage(rawMessage, tab.inspectNonce);
      if (!parsed) return;

      if (parsed.kind === 'cancelled') {
        tab.inspectMode = false;
        tab.inspectNonce = null;
        this.emitTabUpdated(tab);
        return;
      }

      if (parsed.kind === 'picked') {
        // 用户点击元素弹出原地批注浮窗后，顶栏拾取按钮立即恢复未激活态，保留 nonce 等待后续提交或取消。
        tab.inspectMode = false;
        this.emitTabUpdated(tab);
        return;
      }

      // 用户在原地浮窗提交批注：先重置状态，等待下一帧重绘确保浮窗与蓝框已彻底移除，再裁剪局部截图推送渲染器。
      tab.inspectMode = false;
      tab.inspectNonce = null;
      this.emitTabUpdated(tab);

      const captureRect = clampCaptureRect(parsed.rect, tab.bounds, 12);
      void (async () => {
        if (wc.executeJavaScript && !wc.isDestroyed()) {
          await wc
            .executeJavaScript(
              'new Promise(function(r){requestAnimationFrame(function(){requestAnimationFrame(r);});})',
              false,
            )
            .catch(() => undefined);
        }
        let screenshotDataUrl = '';
        try {
          const captured = await this.captureTabScreenshotResult(
            tab.browserTabId,
            captureRect,
          );
          screenshotDataUrl = captured.dataUrl;
        } catch {
          // 截图不可用时仍推送批注元数据，确保批注链路不中断。
        }
        const resolvedUrl = parsed.url || wc.getURL() || tab.lastUrl;
        const payload: BrowserElementCommentPayload = {
          id: `bcmt_${randomBytes(6).toString('hex')}`,
          browser_tab_id: tab.browserTabId,
          url: resolvedUrl,
          pageTitle: parsed.pageTitle || wc.getTitle(),
          faviconUrl: tab.faviconUrl || parsed.faviconUrl || '',
          tagName: parsed.tagName,
          idAttr: parsed.idAttr,
          className: parsed.className,
          cssSelector: parsed.cssSelector,
          textSnippet: parsed.textSnippet,
          rect: parsed.rect,
          comment: parsed.comment,
          screenshotDataUrl,
          createdAt: new Date().toISOString(),
        };
        this.sendToRenderer(
          DESKTOP_IPC_CHANNELS.eventElementCommentAdded,
          payload,
        );
      })();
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
    wc.on('page-favicon-updated', onFaviconUpdated);
    wc.on('did-fail-load', onFailLoad);
    wc.on('console-message', onConsoleMessage);

    tab.detachWebContentsListeners = () => {
      wc.removeListener('did-start-loading', onStartLoading);
      wc.removeListener('did-stop-loading', onStopLoading);
      wc.removeListener('did-navigate', onNavigate);
      wc.removeListener('did-navigate-in-page', onNavigate);
      wc.removeListener('page-title-updated', onTitleUpdated);
      wc.removeListener('page-favicon-updated', onFaviconUpdated);
      wc.removeListener('did-fail-load', onFailLoad);
      wc.removeListener('console-message', onConsoleMessage);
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
      // 网络拒绝（如 ERR_CONNECTION_REFUSED）、超时或 DNS 失败转为结构化 loadError，不向主进程抛未捕获异常。
      tab.isLoading = false;
      tab.loadError = {
        code: extractBrowserLoadErrorCode(err),
        message: err instanceof Error ? err.message : String(err),
        url: targetUrl,
      };
      this.emitTabUpdated(tab);
    }
  }

  private emitTabUpdated(tab: ManagedBrowserTab): void {
    if (!this.tabs.has(tab.browserTabId)) return;
    if (tab.view.webContents.isDestroyed()) return;
    this.sendToRenderer(
      DESKTOP_IPC_CHANNELS.eventTabUpdated,
      this.snapshotTab(tab),
    );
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
      inspect_mode: tab.inspectMode,
      is_loading: tab.isLoading || (wc.isLoading?.() ?? false),
      load_error: tab.loadError ? { ...tab.loadError } : null,
      visible: tab.visible,
      bounds: { ...tab.bounds },
    };
  }
}
