import type {
  ElectronRuntime,
  ElectronSession,
  ElectronWebContents,
  ElectronWebContentsView,
} from './electron-types.js';

/** 默认允许缓存在预热隐藏池中的最大空闲 `WebContentsView` 数量，避免渲染进程无限堆叠。 */
export const DEFAULT_MAX_IDLE_VIEWS = 2;

/** 默认预热的隔离浏览器分区键（对应 `default` Profile）。 */
export const DEFAULT_WARM_PARTITION_KEY = 'persist:ello-profile-default';

/**
 * 归还池中前强制卸载页面使用的安全中性空白地址：
 * Electron 40.10.6（Chromium 144）对加载过 `http(s)` 页面的视图调用 `loadURL('about:blank')`
 * 会抛出 `ERR_FAILED (-2)`；改用空 HTML `data:` 文档可稳定卸载任意源并保留完整复用能力。
 */
export const BLANK_POOL_URL = 'data:text/html,<!doctype html><title></title>';

/** 归还重置空白页的最大等待超时（防异常页面挂死阻塞后续 `acquire()`）。 */
export const DEFAULT_BLANK_RESET_TIMEOUT_MS = 5000;

/** `WebContentsViewPool` 构造选项。 */
export interface WebContentsViewPoolOptions {
  /** 允许驻留在空闲池中的最大视图数（设为 `0` 时完全关闭复用，释放即销毁）。 */
  maxIdle?: number;
  /** 归还卸载至中性空白页的超时毫秒数（默认 5000ms）。 */
  blankResetTimeoutMs?: number;
}

/** 预热池运行统计快照（用于可观测性与单测验证）。 */
export interface WebContentsViewPoolStats {
  idleCount: number;
  maxIdle: number;
  hits: number;
  misses: number;
  prewarmed: number;
  recycled: number;
  destroyed: number;
  sanitizeFailures: number;
}

/** 从预热池获取视图的返回结果。 */
export interface AcquirePooledViewResult {
  view: ElectronWebContentsView;
  reused: boolean;
  /** 视图来自历史页面回收重置时为 `true`，首次导航目标页后需裁剪内部空白页历史。 */
  needsHistoryTrim?: boolean;
}

interface PooledViewEntry {
  readonly partitionKey: string;
  readonly view: ElectronWebContentsView;
  readonly fromRecycle: boolean;
  ready: boolean;
  crashed: boolean;
  sanitizePromise: Promise<boolean> | null;
  detachCrashGuard: () => void;
}

/**
 * 判断 URL 是否属于内部中性空白页（`""` / `about:blank` / `BLANK_POOL_URL` / `data:text/html,`），
 * 用于 `resetToBlankAndVerify` 落地校验及 `WindowManager` 快照 URL 归一。
 */
export function isInternalBlankUrl(url: string | null | undefined): boolean {
  if (!url) return true;
  const trimmed = url.trim();
  if (!trimmed) return true;
  const lower = trimmed.toLowerCase();
  return (
    lower === 'about:blank' ||
    lower === 'data:text/html,' ||
    lower === BLANK_POOL_URL.toLowerCase()
  );
}

/** Electron 40 销毁视图后 `view.webContents` 会变为 `undefined`，统一安全读取避免空指针。 */
export function getWebContentsSafe(
  view: ElectronWebContentsView | null | undefined,
): ElectronWebContents | undefined {
  if (!view) return undefined;
  return (view as { webContents?: ElectronWebContents }).webContents;
}

/** 判断底层 `WebContents` 是否缺失或已销毁（安全兜底异常）。 */
export function isWebContentsDestroyed(
  wc: ElectronWebContents | undefined,
): boolean {
  if (!wc) return true;
  try {
    return wc.isDestroyed();
  } catch {
    return true;
  }
}

/** 判断底层 `WebContents` 是否存活且未崩溃（可安全复用的前提）。 */
export function isWebContentsAlive(
  wc: ElectronWebContents | undefined,
): wc is ElectronWebContents {
  if (!wc) return false;
  try {
    if (wc.isDestroyed()) return false;
    if (wc.isCrashed?.()) return false;
    return true;
  } catch {
    return false;
  }
}

function withTimeout<T>(promise: Promise<T>, timeoutMs: number): Promise<T> {
  if (!Number.isFinite(timeoutMs) || timeoutMs <= 0) {
    return promise;
  }
  return new Promise<T>((resolve, reject) => {
    const timer = setTimeout(() => {
      reject(
        new Error(
          `Timed out after ${String(timeoutMs)}ms waiting for blank pool reset`,
        ),
      );
    }, timeoutMs);
    promise.then(
      (value) => {
        clearTimeout(timer);
        resolve(value);
      },
      (err: unknown) => {
        clearTimeout(timer);
        reject(err instanceof Error ? err : new Error(String(err)));
      },
    );
  });
}

/**
 * 彻底销毁单个 `WebContentsView` 的底层 `WebContents`：
 * 先判护 Electron 40 销毁后 `view.webContents === undefined`，分离可能残留的 `debugger` 会话
 * 与 DevTools，再调用 `close()` / `destroy()`，防止 Detached DOM 或 GPU 上下文泄漏。
 * 注意：严禁无参调用 `wc.removeAllListeners()`，避免误删 Electron 内部 `-*` 桥接监听。
 */
export function disposeWebContentsView(view: ElectronWebContentsView): void {
  const wc = getWebContentsSafe(view);
  if (!wc || isWebContentsDestroyed(wc)) return;
  try {
    if (wc.debugger.isAttached()) {
      wc.debugger.detach();
    }
  } catch {
    // 忽略关闭阶段 debugger 分离异常
  }
  try {
    if (wc.isDevToolsOpened()) {
      wc.closeDevTools();
    }
  } catch {
    // 忽略 DevTools 已关闭异常
  }
  try {
    wc.stop();
  } catch {
    // 忽略停止加载异常
  }
  try {
    wc.close?.();
  } catch {
    // 某些 Electron 版本仅暴露 destroy()，下方继续兜底
  }
  try {
    if (!isWebContentsDestroyed(wc)) {
      wc.destroy?.();
    }
  } catch {
    // 忽略重复销毁异常
  }
}

/**
 * Electron 40 可控上限的 `WebContentsView` 预热与安全复用池：
 * - 按 `partitionKey` 严格分桶（隔离不同 Profile 的 `session`，绝不跨分区串 Cookie/Storage）；
 * - 预热新建视图保持纯净零导航状态，不污染后退历史、不产生尾随加载事件；
 * - 归还复用前仅通过调用方 `detachListeners()` 精确解绑 Ello 业务监听（绝不调用无参 `removeAllListeners()`），
 *   分离 `debugger`、关闭 DevTools、重置 `windowOpenHandler`、导航至中性空白页并等待 `did-stop-loading` 静止且校验落地 URL；
 * - 监听 `render-process-gone` 并统一校验 `isCrashed()`，绝不交出崩溃死视图；
 * - 对同一 `view` 的重复 `release()` 去重防重入，所有访问 `view.webContents` 均做空值判护。
 */
export class WebContentsViewPool {
  private readonly runtime: ElectronRuntime;
  private readonly maxIdle: number;
  private readonly blankResetTimeoutMs: number;
  private readonly idleQueue: PooledViewEntry[] = [];
  private readonly trackedViews = new Set<ElectronWebContentsView>();
  private readonly inFlightEntries = new Set<PooledViewEntry>();
  private disposed = false;
  private hits = 0;
  private misses = 0;
  private prewarmed = 0;
  private recycled = 0;
  private destroyed = 0;
  private sanitizeFailures = 0;

  constructor(runtime: ElectronRuntime, options?: WebContentsViewPoolOptions) {
    this.runtime = runtime;
    const rawCap = options?.maxIdle ?? DEFAULT_MAX_IDLE_VIEWS;
    this.maxIdle = Number.isFinite(rawCap)
      ? Math.max(0, Math.floor(rawCap))
      : DEFAULT_MAX_IDLE_VIEWS;
    const rawTimeout =
      options?.blankResetTimeoutMs ?? DEFAULT_BLANK_RESET_TIMEOUT_MS;
    this.blankResetTimeoutMs =
      Number.isFinite(rawTimeout) && rawTimeout > 0
        ? Math.floor(rawTimeout)
        : DEFAULT_BLANK_RESET_TIMEOUT_MS;
  }

  /** 返回当前池内空闲视图总数。 */
  get idleCount(): number {
    return this.idleQueue.length;
  }

  /** 返回预热池最大空闲容量上限。 */
  get capacity(): number {
    return this.maxIdle;
  }

  /** 返回只读运行统计指标。 */
  getStats(): WebContentsViewPoolStats {
    return {
      idleCount: this.idleQueue.length,
      maxIdle: this.maxIdle,
      hits: this.hits,
      misses: this.misses,
      prewarmed: this.prewarmed,
      recycled: this.recycled,
      destroyed: this.destroyed,
      sanitizeFailures: this.sanitizeFailures,
    };
  }

  /**
   * 按需在后台预热一个指定分区的隐藏 `WebContentsView`：
   * 新建视图天然处于纯净空历史态，无需预先导航空白页（避免污染后退栈及尾随加载事件）。
   * 若池已满、已关闭或该分区已有可用空闲视图，则幂等跳过。
   */
  prewarm(partitionKey: string, session: ElectronSession): Promise<boolean> {
    if (this.disposed || this.maxIdle <= 0) {
      return Promise.resolve(false);
    }
    this.pruneDestroyedEntries();
    if (
      this.idleQueue.length >= this.maxIdle ||
      this.idleQueue.some((entry) => entry.partitionKey === partitionKey)
    ) {
      return Promise.resolve(false);
    }

    const view = this.runtime.createWebContentsView({ session });
    if (!isWebContentsAlive(getWebContentsSafe(view))) {
      this.destroyTrackedView(view);
      return Promise.resolve(false);
    }
    this.prepareHiddenNeutralState(view);
    const entry: PooledViewEntry = {
      partitionKey,
      view,
      fromRecycle: false,
      ready: true,
      crashed: false,
      sanitizePromise: null,
      detachCrashGuard: () => undefined,
    };
    this.attachCrashGuard(entry);
    this.trackedViews.add(view);
    this.idleQueue.push(entry);
    this.prewarmed += 1;
    return Promise.resolve(true);
  }

  /**
   * 为目标 `partitionKey` 获取一个 `WebContentsView`：
   * 优先复用池内同分区且存活未崩溃、已完成重置的视图，未命中时即时新建。
   */
  async acquire(
    partitionKey: string,
    session: ElectronSession,
  ): Promise<AcquirePooledViewResult> {
    if (!this.isDisposed()) {
      for (
        let index = this.findLastIndexByPartition(partitionKey);
        index !== -1;
        index = this.findLastIndexByPartition(partitionKey)
      ) {
        const [entry] = this.idleQueue.splice(index, 1);
        if (!entry) break;
        if (entry.sanitizePromise) {
          this.inFlightEntries.add(entry);
          let ok: boolean;
          try {
            ok = await entry.sanitizePromise;
          } finally {
            this.inFlightEntries.delete(entry);
          }
          if (!ok) {
            this.detachAndUntrack(entry);
            continue;
          }
        }
        this.detachAndUntrack(entry);
        const wc = getWebContentsSafe(entry.view);
        if (
          !this.isDisposed() &&
          !entry.crashed &&
          entry.ready &&
          isWebContentsAlive(wc)
        ) {
          this.hits += 1;
          return {
            view: entry.view,
            reused: true,
            needsHistoryTrim: entry.fromRecycle,
          };
        }
        this.destroyTrackedView(entry.view);
      }
    }

    const view = this.runtime.createWebContentsView({ session });
    this.misses += 1;
    return { view, reused: false, needsHistoryTrim: false };
  }

  /**
   * 将不再使用的 `WebContentsView` 归还隐藏池或超出上限时彻底销毁：
   * - 同一 `view` 已在池中时直接幂等返回 `false`（防止重复入池与重复销毁）；
   * - 归还前仅通过调用方 `detachListeners()` 精确解绑 Ello 业务监听，绝不调用无参 `removeAllListeners()`；
   * - 强制导航卸载至 `BLANK_POOL_URL` 并等待 `did-stop-loading` 静止与落地 URL 校验，失败或 `beforeunload` 阻断立即销毁绝不回池；
   * - 超出 `maxIdle` 上限时按 FIFO 淘汰最早的空闲视图并彻底销毁。
   */
  release(
    partitionKey: string,
    view: ElectronWebContentsView,
    options?: { detachListeners?: () => void },
  ): Promise<boolean> {
    try {
      options?.detachListeners?.();
    } catch {
      // 忽略外部解绑异常，确保后续安全清理必执行
    }

    // 幂等去重：已在池中或重置中的同一视图不再重复入池
    if (this.trackedViews.has(view)) {
      return Promise.resolve(false);
    }

    this.sanitizeWebContentsSync(view);

    const wc = getWebContentsSafe(view);
    if (this.disposed || this.maxIdle <= 0 || !isWebContentsAlive(wc)) {
      this.destroyTrackedView(view);
      return Promise.resolve(false);
    }

    this.pruneDestroyedEntries();
    while (this.idleQueue.length >= this.maxIdle) {
      const evicted = this.idleQueue.shift();
      if (evicted) {
        this.detachAndUntrack(evicted);
        this.destroyTrackedView(evicted.view);
      }
    }

    const entry: PooledViewEntry = {
      partitionKey,
      view,
      fromRecycle: true,
      ready: false,
      crashed: false,
      sanitizePromise: null,
      detachCrashGuard: () => undefined,
    };
    this.attachCrashGuard(entry);
    this.trackedViews.add(view);
    this.idleQueue.push(entry);
    this.recycled += 1;

    const resetPromise = this.resetToBlankAndVerify(entry);
    entry.sanitizePromise = resetPromise;
    return resetPromise;
  }

  /** 清空预热池并彻底销毁全部空闲及重置中的 `WebContentsView`（主窗口关闭或应用退出时调用）。 */
  dispose(): void {
    this.disposed = true;
    const entries = this.idleQueue.splice(0, this.idleQueue.length);
    for (const entry of entries) {
      this.detachAndUntrack(entry);
      this.destroyTrackedView(entry.view);
    }
    const inFlight = [...this.inFlightEntries];
    this.inFlightEntries.clear();
    for (const entry of inFlight) {
      this.detachAndUntrack(entry);
      this.destroyTrackedView(entry.view);
    }
    this.trackedViews.clear();
  }

  private findLastIndexByPartition(partitionKey: string): number {
    for (let i = this.idleQueue.length - 1; i >= 0; i -= 1) {
      if (this.idleQueue[i]?.partitionKey === partitionKey) {
        return i;
      }
    }
    return -1;
  }

  private pruneDestroyedEntries(): void {
    for (let i = this.idleQueue.length - 1; i >= 0; i -= 1) {
      const entry = this.idleQueue[i];
      if (
        !entry ||
        entry.crashed ||
        !isWebContentsAlive(getWebContentsSafe(entry.view))
      ) {
        this.idleQueue.splice(i, 1);
        if (entry) {
          this.detachAndUntrack(entry);
          this.destroyTrackedView(entry.view);
        }
      }
    }
  }

  private attachCrashGuard(entry: PooledViewEntry): void {
    const wc = getWebContentsSafe(entry.view);
    if (!isWebContentsAlive(wc)) {
      entry.crashed = true;
      return;
    }
    const onRenderProcessGone = () => {
      entry.crashed = true;
      entry.ready = false;
      this.removeEntryIfPresent(entry);
      this.detachAndUntrack(entry);
      this.destroyTrackedView(entry.view);
    };
    wc.on('render-process-gone', onRenderProcessGone);
    entry.detachCrashGuard = () => {
      entry.detachCrashGuard = () => undefined;
      const currentWc = getWebContentsSafe(entry.view);
      if (!currentWc || isWebContentsDestroyed(currentWc)) return;
      try {
        currentWc.removeListener('render-process-gone', onRenderProcessGone);
      } catch {
        // 忽略销毁期间解绑异常
      }
    };
  }

  private detachAndUntrack(entry: PooledViewEntry): void {
    entry.detachCrashGuard();
    this.trackedViews.delete(entry.view);
  }

  private prepareHiddenNeutralState(view: ElectronWebContentsView): void {
    try {
      view.setBounds({ x: 0, y: 0, width: 0, height: 0 });
      view.setVisible?.(false);
    } catch {
      // 忽略视图已销毁时的边界设置异常
    }
    const wc = getWebContentsSafe(view);
    if (isWebContentsAlive(wc)) {
      wc.setWindowOpenHandler?.(() => ({ action: 'deny' }));
    }
  }

  private sanitizeWebContentsSync(view: ElectronWebContentsView): void {
    this.prepareHiddenNeutralState(view);
    const wc = getWebContentsSafe(view);
    if (!isWebContentsAlive(wc)) return;
    try {
      if (wc.debugger.isAttached()) {
        wc.debugger.detach();
      }
    } catch {
      // 忽略 debugger 分离异常
    }
    try {
      if (wc.isDevToolsOpened()) {
        wc.closeDevTools();
      }
    } catch {
      // 忽略 DevTools 关闭异常
    }
    try {
      wc.stop();
    } catch {
      // 忽略停止加载异常
    }
    try {
      wc.navigationHistory?.clear?.();
    } catch {
      // 忽略导航历史清理异常
    }
  }

  private isDisposed(): boolean {
    return this.disposed;
  }

  private isEntryUnusable(entry: PooledViewEntry): boolean {
    return (
      this.disposed ||
      entry.crashed ||
      !isWebContentsAlive(getWebContentsSafe(entry.view))
    );
  }

  private async resetToBlankAndVerify(
    entry: PooledViewEntry,
  ): Promise<boolean> {
    const wc = getWebContentsSafe(entry.view);
    if (this.isEntryUnusable(entry) || !wc) {
      this.removeEntryIfPresent(entry);
      this.detachAndUntrack(entry);
      this.destroyTrackedView(entry.view);
      return false;
    }

    const loadState = { stopped: false };
    let resolveStopped: (() => void) | null = null;
    let rejectStopped: ((err: Error) => void) | null = null;

    const onStopLoading = () => {
      loadState.stopped = true;
      resolveStopped?.();
    };
    const onFailLoad = (
      _event: unknown,
      errorCode: unknown,
      errorDescription: unknown,
      _validatedURL: unknown,
      isMainFrame: unknown,
    ) => {
      if (isMainFrame === false) return;
      rejectStopped?.(
        new Error(
          `Blank pool reset failed: ${String(errorDescription ?? errorCode)}`,
        ),
      );
    };
    const onGone = () => {
      entry.crashed = true;
      rejectStopped?.(new Error('Renderer process gone during blank reset'));
    };

    wc.on('did-stop-loading', onStopLoading);
    wc.on('did-fail-load', onFailLoad);
    wc.on('render-process-gone', onGone);

    const startedAt = Date.now();
    try {
      await withTimeout(wc.loadURL(BLANK_POOL_URL), this.blankResetTimeoutMs);

      if (this.isEntryUnusable(entry)) {
        this.removeEntryIfPresent(entry);
        this.detachAndUntrack(entry);
        this.destroyTrackedView(entry.view);
        return false;
      }

      // 等待中性空白页彻底静止（did-stop-loading），杜绝尾随加载事件提前 resolve 后续目标页导航
      if (!loadState.stopped && wc.isLoading?.()) {
        const remainingMs = Math.max(
          50,
          this.blankResetTimeoutMs - (Date.now() - startedAt),
        );
        await withTimeout(
          new Promise<void>((resolve, reject) => {
            if (loadState.stopped || !wc.isLoading?.()) {
              resolve();
              return;
            }
            resolveStopped = resolve;
            rejectStopped = reject;
          }),
          remainingMs,
        );
      }

      if (this.isEntryUnusable(entry)) {
        this.removeEntryIfPresent(entry);
        this.detachAndUntrack(entry);
        this.destroyTrackedView(entry.view);
        return false;
      }

      // 落地 URL 强校验：若旧页面拦截卸载或发生重定向导致未停留在中性空白页，立刻销毁绝不回池
      const landedUrl = wc.getURL();
      if (landedUrl && !isInternalBlankUrl(landedUrl)) {
        throw new Error(
          `Blank pool reset landed on unexpected URL: ${landedUrl}`,
        );
      }

      wc.navigationHistory?.clear?.();
      entry.ready = true;
      return true;
    } catch {
      if (!this.isDisposed()) {
        this.sanitizeFailures += 1;
      }
      this.removeEntryIfPresent(entry);
      this.detachAndUntrack(entry);
      this.destroyTrackedView(entry.view);
      return false;
    } finally {
      resolveStopped = null;
      rejectStopped = null;
      if (!isWebContentsDestroyed(wc)) {
        try {
          wc.removeListener('did-stop-loading', onStopLoading);
          wc.removeListener('did-fail-load', onFailLoad);
          wc.removeListener('render-process-gone', onGone);
        } catch {
          // 忽略销毁阶段解绑异常
        }
      }
    }
  }

  private removeEntryIfPresent(target: PooledViewEntry): void {
    const idx = this.idleQueue.indexOf(target);
    if (idx !== -1) {
      this.idleQueue.splice(idx, 1);
    }
  }

  private destroyTrackedView(view: ElectronWebContentsView): void {
    const wc = getWebContentsSafe(view);
    const alreadyDestroyed = isWebContentsDestroyed(wc);
    disposeWebContentsView(view);
    if (!alreadyDestroyed) {
      this.destroyed += 1;
    }
  }
}
