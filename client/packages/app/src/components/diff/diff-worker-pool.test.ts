import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  acquireDiffWorkerPool,
  canUseDiffWorkerPool,
  getDiffWorkerPoolSnapshot,
  isPierreDiffsRuntimeSupported,
  peekOrCreateDiffWorkerPool,
  releaseDiffWorkerPool,
  resetDiffWorkerPool,
} from './diff-worker-pool';

describe('diff-worker-pool lifecycle & fallback', () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
    resetDiffWorkerPool();
  });

  it('returns false for runtime & worker support in Node and falls back gracefully without errors', () => {
    const errorSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
    try {
      expect(isPierreDiffsRuntimeSupported()).toBe(false);
      expect(canUseDiffWorkerPool()).toBe(false);

      const pool = acquireDiffWorkerPool();
      expect(pool).toBeUndefined();
      expect(getDiffWorkerPoolSnapshot()).toEqual({
        refCount: 1,
        degraded: false,
        hasManager: false,
        stats: null,
      });

      releaseDiffWorkerPool({ immediate: true });
      expect(getDiffWorkerPoolSnapshot().refCount).toBe(0);
      expect(errorSpy).not.toHaveBeenCalled();
    } finally {
      errorSpy.mockRestore();
    }
  });

  it('maintains reference count across multiple mounts and terminates cleanly after idle grace period', () => {
    vi.useFakeTimers();

    acquireDiffWorkerPool();
    acquireDiffWorkerPool();
    expect(getDiffWorkerPoolSnapshot().refCount).toBe(2);

    releaseDiffWorkerPool();
    expect(getDiffWorkerPoolSnapshot().refCount).toBe(1);

    releaseDiffWorkerPool();
    expect(getDiffWorkerPoolSnapshot().refCount).toBe(0);

    // Re-acquiring before idle timeout keeps refCount balanced without leaking timers
    acquireDiffWorkerPool();
    expect(getDiffWorkerPoolSnapshot().refCount).toBe(1);
    vi.advanceTimersByTime(10_000);
    expect(getDiffWorkerPoolSnapshot().refCount).toBe(1);

    releaseDiffWorkerPool();
    vi.advanceTimersByTime(5_500);
    expect(getDiffWorkerPoolSnapshot()).toEqual({
      refCount: 0,
      degraded: false,
      hasManager: false,
      stats: null,
    });
  });

  it('latches degraded mode immediately when Worker construction throws under CSP restrictions with zero console.error', async () => {
    class FakeCSSStyleSheet {
      replaceSync() {}
    }
    const FakeShadowRoot = function FakeShadowRoot() {};
    const BlockedWorker = function BlockedWorker() {
      throw new DOMException(
        'Failed to construct Worker: CSP blocked',
        'SecurityError',
      );
    };

    vi.stubGlobal('window', {});
    vi.stubGlobal('document', {});
    vi.stubGlobal('navigator', {
      userAgent: 'Mozilla/5.0 Chrome/130.0.0.0',
      hardwareConcurrency: 4,
    });
    vi.stubGlobal('customElements', { get: () => undefined });
    vi.stubGlobal('ShadowRoot', FakeShadowRoot);
    vi.stubGlobal('CSSStyleSheet', FakeCSSStyleSheet);
    vi.stubGlobal('requestAnimationFrame', (cb: () => void) => {
      cb();
      return 1;
    });
    vi.stubGlobal('Worker', BlockedWorker);

    const workerFactory = vi.fn<() => Worker>(() => {
      throw new DOMException(
        'Failed to construct Worker: CSP blocked',
        'SecurityError',
      );
    });
    const errorSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
    try {
      expect(isPierreDiffsRuntimeSupported()).toBe(true);
      expect(canUseDiffWorkerPool()).toBe(true);

      const pool = acquireDiffWorkerPool(workerFactory);
      // 同步探活必须立即捕获抛错、置位 degraded 并返回 undefined
      expect(workerFactory).toHaveBeenCalledTimes(1);
      expect(pool).toBeUndefined();
      expect(getDiffWorkerPoolSnapshot()).toEqual({
        refCount: 1,
        degraded: true,
        hasManager: false,
        stats: null,
      });
      expect(canUseDiffWorkerPool()).toBe(false);

      // 等待异步微任务与宏任务刷新，确保底层池绝不异步打印 console.error
      await new Promise((resolve) => setTimeout(resolve, 25));
      expect(errorSpy).not.toHaveBeenCalled();

      // 再次获取直接命中 degraded 快速路径，不再重试 workerFactory
      expect(acquireDiffWorkerPool(workerFactory)).toBeUndefined();
      expect(workerFactory).toHaveBeenCalledTimes(1);

      releaseDiffWorkerPool({ immediate: true });
      releaseDiffWorkerPool({ immediate: true });
      expect(getDiffWorkerPoolSnapshot().hasManager).toBe(false);
    } finally {
      errorSpy.mockRestore();
    }
  });

  it('synchronously prewarms singleton for first-frame binding and reuses prewarmed worker without leaks', () => {
    vi.useFakeTimers();

    class FakeCSSStyleSheet {
      replaceSync() {}
    }
    const FakeShadowRoot = function FakeShadowRoot() {};
    const terminatedWorkers: number[] = [];
    let workerSeq = 0;

    const createFakeWorker = (): Worker => {
      const id = ++workerSeq;
      return {
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        postMessage: vi.fn(),
        terminate: vi.fn(() => {
          terminatedWorkers.push(id);
        }),
      } as unknown as Worker;
    };

    vi.stubGlobal('window', {});
    vi.stubGlobal('document', {});
    vi.stubGlobal('navigator', {
      userAgent: 'Mozilla/5.0 Chrome/130.0.0.0',
      hardwareConcurrency: 4,
    });
    vi.stubGlobal('customElements', { get: () => undefined });
    vi.stubGlobal('ShadowRoot', FakeShadowRoot);
    vi.stubGlobal('CSSStyleSheet', FakeCSSStyleSheet);
    vi.stubGlobal('requestAnimationFrame', () => 1);
    vi.stubGlobal('cancelAnimationFrame', () => {});
    vi.stubGlobal('Worker', vi.fn());

    const workerFactory = vi.fn(createFakeWorker);

    // 1. 首帧 peekOrCreateDiffWorkerPool 同步返回有效 manager，不递增 refCount
    const peeked = peekOrCreateDiffWorkerPool(workerFactory);
    expect(peeked).toBeDefined();
    expect(workerFactory).toHaveBeenCalledTimes(1);
    expect(getDiffWorkerPoolSnapshot().refCount).toBe(0);
    expect(getDiffWorkerPoolSnapshot().hasManager).toBe(true);

    // 2. useEffect 提交后 acquireDiffWorkerPool 复用同一单例且不重复构造首枚 Worker
    const acquired = acquireDiffWorkerPool(workerFactory);
    expect(acquired).toBe(peeked);
    expect(workerFactory).toHaveBeenCalledTimes(1);
    expect(getDiffWorkerPoolSnapshot().refCount).toBe(1);

    // 3. 超过空闲时间但仍有引用时绝不销毁
    vi.advanceTimersByTime(10_000);
    expect(getDiffWorkerPoolSnapshot().hasManager).toBe(true);

    // 4. 释放归零并度过宽限期后干净销毁（含未消费的预热 Worker）
    releaseDiffWorkerPool();
    vi.advanceTimersByTime(5_500);
    expect(getDiffWorkerPoolSnapshot().hasManager).toBe(false);
    expect(terminatedWorkers).toContain(1);
  });
});
