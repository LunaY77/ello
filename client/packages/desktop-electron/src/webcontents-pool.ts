import type {
  ElectronRuntime,
  ElectronSession,
  ElectronWebContentsView,
} from './electron-types.js';

/** 默认允许缓存在预热隐藏池中的最大空闲 `WebContentsView` 数量，避免渲染进程无限堆叠。 */
export const DEFAULT_MAX_IDLE_VIEWS = 2;

/** 默认预热的隔离浏览器分区键（对应 `default` Profile）。 */
export const DEFAULT_WARM_PARTITION_KEY = 'persist:ello-profile-default';

/** 归还池中前强制卸载页面使用的安全空白地址。 */
export const BLANK_POOL_URL = 'about:blank';

/** `WebContentsViewPool` 构造选项。 */
export interface WebContentsViewPoolOptions {
  /** 允许驻留在空闲池中的最大视图数（设为 `0` 时完全关闭复用，释放即销毁）。 */
  maxIdle?: number;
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
}

interface PooledViewEntry {
  readonly partitionKey: string;
  readonly view: ElectronWebContentsView;
  ready: boolean;
  sanitizePromise: Promise<boolean> | null;
}

/**
 * 彻底销毁单个 `WebContentsView` 的底层 `WebContents`：
 * 先分离可能残留的 `debugger` 会话与 DevTools，再调用 `close()` / `destroy()`，
 * 防止 Electron 40 产生 Detached DOM 或 GPU 上下文泄漏。
 */
export function disposeWebContentsView(view: ElectronWebContentsView): void {
  const wc = view.webContents;
  if (wc.isDestroyed()) return;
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
    wc.removeAllListeners?.();
  } catch {
    // 忽略移除监听异常
  }
  try {
    wc.close?.();
  } catch {
    // 某些 Electron 版本仅暴露 destroy()，下方继续兜底
  }
  try {
    if (!wc.isDestroyed()) {
      wc.destroy?.();
    }
  } catch {
    // 忽略重复销毁异常
  }
}

/**
 * Electron 40 可控上限的 `WebContentsView` 预热与安全复用池：
 * - 按 `partitionKey` 严格分桶（隔离不同 Profile 的 `session`，绝不跨分区串 Cookie/Storage）；
 * - 归还池中前强制移除动态事件监听、分离 `debugger`、关闭 DevTools、重置 `windowOpenHandler`、
 *   清空导航历史并导航卸载至 `about:blank`（零状态串台、零旧页凭据/DOM 残留）；
 * - 超出 `maxIdle` 上限、重置失败或 `dispose()` 时彻底调用 `close()` / `destroy()` 释放渲染进程与 GPU 资源。
 */
export class WebContentsViewPool {
  private readonly runtime: ElectronRuntime;
  private readonly maxIdle: number;
  private readonly idleQueue: PooledViewEntry[] = [];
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
   * 按需在后台预热一个指定分区的隐藏 `WebContentsView`（默认加载 `about:blank`）。
   * 若池已满、已关闭或该分区已有可用空闲视图，则幂等跳过。
   */
  async prewarm(
    partitionKey: string,
    session: ElectronSession,
  ): Promise<boolean> {
    if (this.disposed || this.maxIdle <= 0) {
      return false;
    }
    this.pruneDestroyedEntries();
    if (
      this.idleQueue.length >= this.maxIdle ||
      this.idleQueue.some((entry) => entry.partitionKey === partitionKey)
    ) {
      return false;
    }

    const view = this.runtime.createWebContentsView({ session });
    this.prepareHiddenNeutralState(view);
    const entry: PooledViewEntry = {
      partitionKey,
      view,
      ready: false,
      sanitizePromise: null,
    };
    this.idleQueue.push(entry);
    this.prewarmed += 1;

    const resetPromise = this.resetToBlankAndVerify(entry);
    entry.sanitizePromise = resetPromise;
    return await resetPromise;
  }

  /**
   * 为目标 `partitionKey` 获取一个 `WebContentsView`：
   * 优先复用池内同分区且完成 `about:blank` 重置的活视图，未命中时即时新建。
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
          const ok = await entry.sanitizePromise;
          if (!ok) {
            continue;
          }
        }
        if (entry.ready && !entry.view.webContents.isDestroyed()) {
          this.hits += 1;
          return { view: entry.view, reused: true };
        }
        this.destroyTrackedView(entry.view);
      }
    }

    const view = this.runtime.createWebContentsView({ session });
    this.misses += 1;
    return { view, reused: false };
  }

  /**
   * 将不再使用的 `WebContentsView` 归还隐藏池或超出上限时彻底销毁：
   * - 归还前同步解除动态事件监听、分离 `debugger`、关闭 DevTools、重置弹窗拦截并停止加载；
   * - 强制导航卸载至 `about:blank` 并清理导航历史，卸载失败立即销毁绝不复用脏视图；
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
    this.sanitizeWebContentsSync(view);

    if (this.disposed || this.maxIdle <= 0 || view.webContents.isDestroyed()) {
      this.destroyTrackedView(view);
      return Promise.resolve(false);
    }

    this.pruneDestroyedEntries();
    while (this.idleQueue.length >= this.maxIdle) {
      const evicted = this.idleQueue.shift();
      if (evicted) {
        this.destroyTrackedView(evicted.view);
      }
    }

    const entry: PooledViewEntry = {
      partitionKey,
      view,
      ready: false,
      sanitizePromise: null,
    };
    this.idleQueue.push(entry);
    this.recycled += 1;

    const resetPromise = this.resetToBlankAndVerify(entry);
    entry.sanitizePromise = resetPromise;
    return resetPromise;
  }

  /** 清空预热池并彻底销毁全部空闲 `WebContentsView`（主窗口关闭或应用退出时调用）。 */
  dispose(): void {
    this.disposed = true;
    const entries = this.idleQueue.splice(0, this.idleQueue.length);
    for (const entry of entries) {
      this.destroyTrackedView(entry.view);
    }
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
      if (!entry || entry.view.webContents.isDestroyed()) {
        this.idleQueue.splice(i, 1);
      }
    }
  }

  private prepareHiddenNeutralState(view: ElectronWebContentsView): void {
    view.setBounds({ x: 0, y: 0, width: 0, height: 0 });
    view.setVisible?.(false);
    if (!view.webContents.isDestroyed()) {
      view.webContents.setWindowOpenHandler?.(() => ({ action: 'deny' }));
    }
  }

  private sanitizeWebContentsSync(view: ElectronWebContentsView): void {
    this.prepareHiddenNeutralState(view);
    const wc = view.webContents;
    if (wc.isDestroyed()) return;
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
      wc.removeAllListeners?.();
    } catch {
      // 忽略监听清理异常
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

  private async resetToBlankAndVerify(
    entry: PooledViewEntry,
  ): Promise<boolean> {
    const wc = entry.view.webContents;
    if (this.isDisposed() || wc.isDestroyed()) {
      this.removeEntryIfPresent(entry);
      this.destroyTrackedView(entry.view);
      return false;
    }

    try {
      await wc.loadURL(BLANK_POOL_URL);
      if (this.isDisposed() || wc.isDestroyed()) {
        this.removeEntryIfPresent(entry);
        this.destroyTrackedView(entry.view);
        return false;
      }
      wc.navigationHistory?.clear?.();
      entry.ready = true;
      return true;
    } catch {
      this.sanitizeFailures += 1;
      this.removeEntryIfPresent(entry);
      this.destroyTrackedView(entry.view);
      return false;
    }
  }

  private removeEntryIfPresent(target: PooledViewEntry): void {
    const idx = this.idleQueue.indexOf(target);
    if (idx !== -1) {
      this.idleQueue.splice(idx, 1);
    }
  }

  private destroyTrackedView(view: ElectronWebContentsView): void {
    const alreadyDestroyed = view.webContents.isDestroyed();
    disposeWebContentsView(view);
    if (!alreadyDestroyed) {
      this.destroyed += 1;
    }
  }
}
