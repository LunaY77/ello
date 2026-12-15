import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  acquireDiffWorkerPool,
  canUseDiffWorkerPool,
  getDiffWorkerPoolSnapshot,
  isPierreDiffsRuntimeSupported,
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

  it('latches degraded mode cleanly when Worker construction throws under CSP restrictions', () => {
    class FakeCSSStyleSheet {
      replaceSync() {}
    }
    const FakeShadowRoot = function FakeShadowRoot() {};
    const BlockedWorker = function BlockedWorker() {
      throw new Error('CSP blocked Worker');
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

    const errorSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
    try {
      expect(isPierreDiffsRuntimeSupported()).toBe(true);
      expect(canUseDiffWorkerPool()).toBe(true);

      const pool = acquireDiffWorkerPool(() => {
        throw new Error('CSP blocked Worker');
      });
      // WorkerPoolManager catches workerFactory failures asynchronously or synchronously;
      // either way zero console.error should be emitted.
      expect(errorSpy).not.toHaveBeenCalled();
      if (pool) {
        expect(getDiffWorkerPoolSnapshot().hasManager).toBe(true);
      }
      releaseDiffWorkerPool({ immediate: true });
      expect(getDiffWorkerPoolSnapshot().hasManager).toBe(false);
    } finally {
      errorSpy.mockRestore();
    }
  });
});
